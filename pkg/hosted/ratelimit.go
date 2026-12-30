package hosted

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	rateLimiterIdle       = 10 * time.Minute
	rateLimiterMaxClients = 100_000
)

type clientIP struct {
	header  string
	trusted []netip.Prefix
}

func newClientIP(cfg ClientIPConfig) clientIP {
	c := clientIP{header: cfg.Header}
	for _, p := range cfg.TrustedProxies {
		c.trusted = append(c.trusted, netip.MustParsePrefix(p).Masked())
	}

	return c
}

func (c clientIP) of(r *http.Request) string {
	if c.header == "" {
		return r.RemoteAddr
	}

	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}

	peer, err := netip.ParseAddr(host)
	if err != nil || !slices.ContainsFunc(c.trusted, func(p netip.Prefix) bool { return p.Contains(peer.Unmap()) }) {
		return r.RemoteAddr
	}

	if ip, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(c.header))); err == nil {
		return ip.String()
	}

	return r.RemoteAddr
}

type ipRateLimiter struct {
	*rateLimiter
	perMinute, burst int
	clientIP         clientIP
}

type rateLimiter struct {
	mu        sync.Mutex
	clients   map[string]*ipRateEntry
	lastSweep time.Time
}

type ipRateEntry struct {
	limiter *rate.Limiter
	seen    time.Time
}

func newIPRateLimiter(perMinute, burst int, ip clientIP) *ipRateLimiter {
	return &ipRateLimiter{rateLimiter: newRateLimiter(), perMinute: perMinute, burst: burst, clientIP: ip}
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{clients: map[string]*ipRateEntry{}}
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

func (l *rateLimiter) allow(key string, perMinute, burst int) (bool, time.Duration) {
	now := time.Now()
	limit := rate.Limit(perMinute) / 60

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

		e = &ipRateEntry{limiter: rate.NewLimiter(limit, burst)}
		l.clients[key] = e
	}

	e.seen = now
	e.limiter.SetLimitAt(now, limit)
	e.limiter.SetBurstAt(now, burst)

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
		ok, retry := l.allow(clientPrefix(l.clientIP.of(r)).String(), l.perMinute, l.burst)
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
			writeOAuthError(w, http.StatusTooManyRequests, "slow_down", "too many requests; try again later")

			return
		}

		next.ServeHTTP(w, r)
	})
}
