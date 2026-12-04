package hosted

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	rateLimiterIdle       = 10 * time.Minute
	rateLimiterMaxClients = 100_000
)

type ipRateLimiter struct {
	limit rate.Limit
	burst int

	mu        sync.Mutex
	clients   map[netip.Prefix]*ipRateEntry
	lastSweep time.Time
}

type ipRateEntry struct {
	limiter *rate.Limiter
	seen    time.Time
}

func newIPRateLimiter(perMinute float64, burst int) *ipRateLimiter {
	return &ipRateLimiter{
		limit:   rate.Limit(perMinute / 60),
		burst:   burst,
		clients: map[netip.Prefix]*ipRateEntry{},
	}
}

func clientPrefix(remoteAddr string) netip.Prefix {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}

	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Prefix{}
	}

	ip = ip.Unmap()
	if ip.Is4() {
		return netip.PrefixFrom(ip, 32)
	}

	p, _ := ip.Prefix(64)

	return p
}

func (l *ipRateLimiter) allow(remoteAddr string) (bool, time.Duration) {
	key := clientPrefix(remoteAddr)
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastSweep) > time.Minute {
		for k, e := range l.clients {
			if now.Sub(e.seen) > rateLimiterIdle {
				delete(l.clients, k)
			}
		}

		l.lastSweep = now
	}

	e, ok := l.clients[key]
	if !ok {
		if len(l.clients) >= rateLimiterMaxClients {
			return false, time.Minute
		}

		e = &ipRateEntry{limiter: rate.NewLimiter(l.limit, l.burst)}
		l.clients[key] = e
	}

	e.seen = now

	r := e.limiter.ReserveN(now, 1)
	if !r.OK() {
		return false, time.Minute
	}

	if delay := r.DelayFrom(now); delay > 0 {
		r.CancelAt(now)

		return false, delay
	}

	return true, 0
}

func (l *ipRateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, retry := l.allow(r.RemoteAddr)
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
			writeOAuthError(w, http.StatusTooManyRequests, "slow_down", "too many requests; try again later")

			return
		}

		next.ServeHTTP(w, r)
	})
}
