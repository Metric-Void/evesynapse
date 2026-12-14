package app

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------------------------------------------------------------------------
// Anonymous throttle: how often one client address may call the
// routes that serve visitors without a session and cost real work
// (the public fit browser and pages, the simulator, ship and item
// pages). Signed-in requests are never counted.
//
// What it buys: one host (a scraper, a loop, a broken client) can no
// longer keep the simulator and the public pages busy for everyone.
// What it does not: many hosts, each under the limit, still get
// through, and visitors behind one shared address (a carrier NAT, an
// office) share one allowance. Each address costs a few dozen bytes
// of memory while it is active.
// ---------------------------------------------------------------------------

// The allowances. Pages: a burst of 60, then two a second. The
// simulator, which runs the fitting engine on every edit: a burst of
// 30, then one a second.
const (
	anonPagesPerMinute     = 120
	anonPagesBurst         = 60
	anonSimPerMinute       = 60
	anonSimBurst           = 30
	anonThrottleMaxClients = 16384
)

// anonThrottle is a token bucket per client address.
type anonThrottle struct {
	mu        sync.Mutex
	perSecond float64
	burst     float64
	clients   map[string]*throttleBucket
	lastSweep time.Time
	now       func() time.Time // tests set the clock
}

type throttleBucket struct {
	tokens float64
	at     time.Time
}

func newAnonThrottle(perMinute, burst int) *anonThrottle {
	return &anonThrottle{
		perSecond: float64(perMinute) / 60,
		burst:     float64(burst),
		clients:   make(map[string]*throttleBucket),
		now:       time.Now,
	}
}

// allow spends one token of key's bucket. When none is left it
// reports how long until one is.
func (t *anonThrottle) allow(key string) (bool, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.sweep(now)
	b, ok := t.clients[key]
	if !ok {
		if len(t.clients) >= anonThrottleMaxClients {
			t.evictOverflow(now)
		}
		b = &throttleBucket{tokens: t.burst, at: now}
		t.clients[key] = b
	}
	b.tokens += now.Sub(b.at).Seconds() * t.perSecond
	if b.tokens > t.burst {
		b.tokens = t.burst
	}
	b.at = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / t.perSecond * float64(time.Second))
	return false, wait
}

// peek reports whether key currently has at least one token available
// without consuming a token or inserting a new bucket.
func (t *anonThrottle) peek(key string) (bool, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b, ok := t.clients[key]
	if !ok {
		return true, 0
	}
	now := t.now()
	tokens := b.tokens + now.Sub(b.at).Seconds()*t.perSecond
	if tokens > t.burst {
		tokens = t.burst
	}
	if tokens >= 1 {
		return true, 0
	}
	wait := time.Duration((1 - tokens) / t.perSecond * float64(time.Second))
	return false, wait
}

// sweep forgets addresses whose bucket has filled up again: they are
// back where a new address starts. At most once a minute.
func (t *anonThrottle) sweep(now time.Time) {
	if now.Sub(t.lastSweep) < time.Minute {
		return
	}
	t.lastSweep = now
	t.sweepExpired(now)
}

func (t *anonThrottle) sweepExpired(now time.Time) {
	full := time.Duration(t.burst / t.perSecond * float64(time.Second))
	for key, b := range t.clients {
		if now.Sub(b.at) >= full {
			delete(t.clients, key)
		}
	}
}

// evictOverflow bounds t.clients to anonThrottleMaxClients by first
// dropping expired buckets and, if still full, evicting the oldest entries.
func (t *anonThrottle) evictOverflow(now time.Time) {
	t.lastSweep = now
	t.sweepExpired(now)
	if len(t.clients) < anonThrottleMaxClients {
		return
	}
	var oldestKey string
	var oldestAt time.Time
	for k, b := range t.clients {
		if oldestKey == "" || b.at.Before(oldestAt) {
			oldestKey, oldestAt = k, b.at
		}
	}
	if oldestKey != "" {
		delete(t.clients, oldestKey)
	}
	// If still at capacity, also evict a small batch of near-oldest
	// entries so sustained unique-IP floods stay amortized O(1).
	if len(t.clients) >= anonThrottleMaxClients-1 {
		cutoff := oldestAt.Add(now.Sub(oldestAt) / 4)
		evicted := 0
		for k, b := range t.clients {
			if !b.at.After(cutoff) {
				delete(t.clients, k)
				evicted++
				if evicted >= 1024 {
					break
				}
			}
		}
	}
}

// trustCFConnectingIP is the TRUST_CF_CONNECTING_IP setting, set
// once when the application starts (New); on until then.
var trustCFConnectingIP = func() *atomic.Bool { b := &atomic.Bool{}; b.Store(true); return b }()

// clientAddr is the address a request came from. The app sits behind
// something on the same machine that connects from loopback: a
// reverse proxy such as Ferron or Caddy (README), which passes the
// visitor through in CF-Connecting-IP (Cloudflare) or appends them
// to X-Forwarded-For. So for a loopback peer
// CF-Connecting-IP wins, then the last X-Forwarded-For entry. From
// any other peer both headers are the client's own say-so and are
// ignored. CF-Connecting-IP is read only while trustCFConnectingIP
// holds (TRUST_CF_CONNECTING_IP, on by default): an install with no
// Cloudflare in front turns it off, so a local process cannot name
// its own address.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(host)
	if peer == nil || !peer.IsLoopback() {
		return host
	}
	if trustCFConnectingIP.Load() {
		if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); ip != nil {
			return ip.String()
		}
	}
	fwd := r.Header.Values("X-Forwarded-For")
	if len(fwd) == 0 {
		return host
	}
	parts := strings.Split(fwd[len(fwd)-1], ",")
	last := strings.TrimSpace(parts[len(parts)-1])
	if ip := net.ParseIP(last); ip != nil {
		return ip.String()
	}
	return host
}

// throttleAnon wraps routes in t: requests without a signed-in
// session spend from their address's bucket and get 429 Too Many
// Requests, with Retry-After, once it is empty.
func (app *Application) throttleAnon(t *anonThrottle) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The shared demo account is open to anyone, so its
			// sessions spend from the address's bucket too.
			if app.sessions.GetBool(r.Context(), sessionAuthenticated) && !app.sessionIsDemo(r.Context()) {
				next.ServeHTTP(w, r)
				return
			}
			if ok, wait := t.allow(clientAddr(r)); !ok {
				secs := int(wait/time.Second) + 1
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				http.Error(w, "Too many requests from your address. Try again in a minute, or sign in.", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// anonThrottles returns the page and simulator throttles, made on
// first use (the test rig builds an Application without New).
func (app *Application) anonThrottles() (pages, sim *anonThrottle) {
	app.anonThrottleOnce.Do(func() {
		app.anonPageThrottle = newAnonThrottle(anonPagesPerMinute, anonPagesBurst)
		app.anonSimThrottle = newAnonThrottle(anonSimPerMinute, anonSimBurst)
	})
	return app.anonPageThrottle, app.anonSimThrottle
}
