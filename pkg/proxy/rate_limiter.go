package proxy

import (
	"net/http"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"golang.org/x/time/rate"
)

type RateLimiter struct {
	log      logrus.FieldLogger
	cfg      RateLimiterConfig
	limiters map[string]*rate.Limiter
	mu       sync.RWMutex
	stopCh   chan struct{}
	stopped  bool
}

type RateLimiterConfig struct {
	RequestsPerMinute int

	BurstSize int
}

func NewRateLimiter(log logrus.FieldLogger, cfg RateLimiterConfig) *RateLimiter {
	rl := &RateLimiter{
		log:      log.WithField("component", "rate-limiter"),
		cfg:      cfg,
		limiters: make(map[string]*rate.Limiter, 64),
		stopCh:   make(chan struct{}),
	}

	go rl.cleanupLoop()

	return rl
}

func (rl *RateLimiter) getLimiter(userID string) *rate.Limiter {
	rl.mu.RLock()
	limiter, ok := rl.limiters[userID]
	rl.mu.RUnlock()

	if ok {
		return limiter
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if limiter, ok := rl.limiters[userID]; ok {
		return limiter
	}

	ratePerSecond := rate.Limit(float64(rl.cfg.RequestsPerMinute) / 60.0)
	limiter = rate.NewLimiter(ratePerSecond, rl.cfg.BurstSize)
	rl.limiters[userID] = limiter

	return limiter
}

func (rl *RateLimiter) Allow(userID string) bool {
	return rl.getLimiter(userID).Allow()
}

func (rl *RateLimiter) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID := GetUserID(r.Context())
			if userID == "" {
				next.ServeHTTP(w, r)

				return
			}

			if !rl.Allow(userID) {
				rl.log.WithField("user_id", userID).Debug("Rate limit exceeded")

				ProxyRateLimitRejectionsTotal.WithLabelValues(extractDatasourceType(r.URL.Path)).Inc()

				w.Header().Set("Retry-After", "60")
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)

				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func (rl *RateLimiter) Stop() {
	rl.mu.Lock()
	if rl.stopped {
		rl.mu.Unlock()

		return
	}

	rl.stopped = true
	rl.mu.Unlock()

	close(rl.stopCh)
}

func (rl *RateLimiter) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-rl.stopCh:
			return
		case <-ticker.C:
			rl.cleanup()
		}
	}
}

func (rl *RateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	for userID, limiter := range rl.limiters {
		if limiter.Tokens() >= float64(rl.cfg.BurstSize) {
			delete(rl.limiters, userID)
		}
	}

	rl.log.WithField("active_limiters", len(rl.limiters)).Debug("Rate limiter cleanup complete")
}
