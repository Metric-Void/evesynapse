package swarm

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	swarmRatePerMinute  = 120
	swarmRateBurst      = 60
	swarmRateMaxClients = 4096
)

type swarmRateBucket struct {
	tokens float64
	at     time.Time
}

type swarmIPRateLimiter struct {
	mu        sync.Mutex
	perSecond float64
	burst     float64
	clients   map[string]*swarmRateBucket
	lastSweep time.Time
	now       func() time.Time
}

func newSwarmIPRateLimiter(perMinute, burst int) *swarmIPRateLimiter {
	return &swarmIPRateLimiter{
		perSecond: float64(perMinute) / 60,
		burst:     float64(burst),
		clients:   make(map[string]*swarmRateBucket),
		now:       time.Now,
	}
}

func (l *swarmIPRateLimiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastSweep) >= time.Minute {
		l.lastSweep = now
		l.sweepExpired(now)
	}
	b, ok := l.clients[key]
	if !ok {
		if len(l.clients) >= swarmRateMaxClients {
			l.lastSweep = now
			l.sweepExpired(now)
			if len(l.clients) >= swarmRateMaxClients {
				var oldestKey string
				var oldestAt time.Time
				for k, v := range l.clients {
					if oldestKey == "" || v.at.Before(oldestAt) {
						oldestKey, oldestAt = k, v.at
					}
				}
				if oldestKey != "" {
					delete(l.clients, oldestKey)
				}
			}
		}
		b = &swarmRateBucket{tokens: l.burst, at: now}
		l.clients[key] = b
	}
	b.tokens += now.Sub(b.at).Seconds() * l.perSecond
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.at = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / l.perSecond * float64(time.Second))
	return false, wait
}

func (l *swarmIPRateLimiter) sweepExpired(now time.Time) {
	full := time.Duration(l.burst / l.perSecond * float64(time.Second))
	for k, b := range l.clients {
		if now.Sub(b.at) >= full {
			delete(l.clients, k)
		}
	}
}

func swarmClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(host)
	if peer == nil || !peer.IsLoopback() {
		return host
	}
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); ip != nil {
		return ip.String()
	}
	fwd := r.Header.Values("X-Forwarded-For")
	if len(fwd) == 0 {
		return host
	}
	parts := strings.Split(fwd[len(fwd)-1], ",")
	if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
		return ip.String()
	}
	return host
}

func swarmRateLimitMiddleware() func(http.Handler) http.Handler {
	limiter := newSwarmIPRateLimiter(swarmRatePerMinute, swarmRateBurst)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ok, wait := limiter.allow(swarmClientIP(r)); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
				http.Error(w, "too many requests", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
