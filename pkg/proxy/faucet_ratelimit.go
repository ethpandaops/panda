package proxy

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	faucetSessionLimit  = 30
	faucetSessionWindow = time.Hour
)

type faucetSessionRateLimiter struct {
	limit  int
	window time.Duration

	mu   sync.Mutex
	seen map[string][]time.Time
}

func newFaucetSessionRateLimiter(limit int, window time.Duration) *faucetSessionRateLimiter {
	return &faucetSessionRateLimiter{
		limit:  limit,
		window: window,
		seen:   make(map[string][]time.Time),
	}
}

func (l *faucetSessionRateLimiter) allow(user string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)

	kept := l.seen[user][:0]
	for _, t := range l.seen[user] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}

	if len(kept) >= l.limit {
		l.seen[user] = kept

		return false
	}

	l.seen[user] = append(kept, now)

	return true
}

func (l *faucetSessionRateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/startSession") {
			next.ServeHTTP(w, r)

			return
		}

		if user := faucetUserKey(r.Context()); user != "" && !l.allow(user, time.Now()) {
			http.Error(w, "faucet session rate limit exceeded for this user", http.StatusTooManyRequests)

			return
		}

		next.ServeHTTP(w, r)
	})
}

func faucetUserKey(ctx context.Context) string {
	user := GetAuthUser(ctx)
	if user == nil {
		return ""
	}

	if user.Subject != "" {
		return user.Subject
	}

	return user.Username
}
