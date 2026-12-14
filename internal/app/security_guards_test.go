package app

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestLiveFeedPerIPCap(t *testing.T) {
	t.Run("killLiveHub", func(t *testing.T) {
		var h killLiveHub
		var subs []*killLiveSub
		for i := range maxLiveFeedPerIP {
			sub, ok := h.subscribeFrom("203.0.113.10", "", 0, false, false, nil)
			if !ok {
				t.Fatalf("subscribeFrom #%d failed, want ok", i+1)
			}
			subs = append(subs, sub)
		}
		if _, ok := h.subscribeFrom("203.0.113.10", "", 0, false, false, nil); ok {
			t.Fatalf("expected %dth stream from same IP to be rejected", maxLiveFeedPerIP+1)
		}
		// Another IP is still allowed.
		other, ok := h.subscribeFrom("203.0.113.11", "", 0, false, false, nil)
		if !ok {
			t.Fatal("expected stream from different IP to succeed")
		}
		h.unsubscribe(other)
		// Releasing one slot frees capacity for the first IP.
		h.unsubscribe(subs[0])
		if sub, ok := h.subscribeFrom("203.0.113.10", "", 0, false, false, nil); !ok {
			t.Fatal("expected stream after unsubscribe to succeed")
		} else {
			h.unsubscribe(sub)
		}
		for _, s := range subs[1:] {
			h.unsubscribe(s)
		}
	})

	t.Run("marketLiveHub", func(t *testing.T) {
		var h marketLiveHub
		var subs []*marketLiveSub
		for i := range maxLiveFeedPerIP {
			sub, ok := h.subscribeFrom("203.0.113.20", 10000002, 34)
			if !ok {
				t.Fatalf("market subscribeFrom #%d failed", i+1)
			}
			subs = append(subs, sub)
		}
		if _, ok := h.subscribeFrom("203.0.113.20", 10000002, 34); ok {
			t.Fatal("expected market per-IP cap to reject extra stream")
		}
		for _, s := range subs {
			h.unsubscribe(s)
		}
	})

	t.Run("heatLiveHub", func(t *testing.T) {
		var h heatLiveHub
		var subs []*heatLiveSub
		for i := range maxLiveFeedPerIP {
			sub, ok := h.subscribeFrom("203.0.113.30", 10000002)
			if !ok {
				t.Fatalf("heat subscribeFrom #%d failed", i+1)
			}
			subs = append(subs, sub)
		}
		if _, ok := h.subscribeFrom("203.0.113.30", 10000002); ok {
			t.Fatal("expected heat per-IP cap to reject extra stream")
		}
		for _, s := range subs {
			h.unsubscribe(s)
		}
	})

	t.Run("fleetLiveHub", func(t *testing.T) {
		var h fleetLiveHub
		var subs []*fleetLiveSub
		for i := range maxLiveFeedPerIP {
			sub, ok := h.subscribeFrom("203.0.113.40", 42)
			if !ok {
				t.Fatalf("fleet subscribeFrom #%d failed", i+1)
			}
			subs = append(subs, sub)
		}
		if _, ok := h.subscribeFrom("203.0.113.40", 42); ok {
			t.Fatal("expected fleet per-IP cap to reject extra stream")
		}
		for _, s := range subs {
			h.unsubscribe(s)
		}
	})
}

func TestAnonThrottleMapCapAndPeek(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tr := newAnonThrottle(60, 2)
	tr.now = func() time.Time { return now }

	// Peek must not consume tokens or create entries.
	if ok, _ := tr.peek("198.51.100.1"); !ok {
		t.Fatal("peek on fresh IP should be allowed")
	}
	if len(tr.clients) != 0 {
		t.Fatalf("peek created map entry, len=%d", len(tr.clients))
	}
	// Exhaust burst (2).
	if ok, _ := tr.allow("198.51.100.1"); !ok {
		t.Fatal("first allow should succeed")
	}
	if ok, _ := tr.allow("198.51.100.1"); !ok {
		t.Fatal("second allow should succeed")
	}
	if ok, _ := tr.peek("198.51.100.1"); ok {
		t.Fatal("peek after burst exhausted should be false")
	}

	// Flood unique IPs past anonThrottleMaxClients; map must remain bounded.
	for i := range anonThrottleMaxClients + 500 {
		now = now.Add(time.Millisecond)
		tr.allow("ip-" + strconv.Itoa(i))
	}
	if got := len(tr.clients); got > anonThrottleMaxClients {
		t.Fatalf("clients map grew to %d, want <= %d", got, anonThrottleMaxClients)
	}
}

func TestWebAuthnForwardedProtoLoopbackOnly(t *testing.T) {
	reqRemote := httptest.NewRequest(http.MethodPost, "http://example.com/auth/factor/finish", nil)
	reqRemote.RemoteAddr = "198.51.100.99:5555"
	reqRemote.Header.Set("X-Forwarded-Proto", "https")
	if requestIsSecure(reqRemote) {
		t.Fatal("requestIsSecure trusted X-Forwarded-Proto from non-loopback peer")
	}

	reqLocal := httptest.NewRequest(http.MethodPost, "http://example.com/auth/factor/finish", nil)
	reqLocal.RemoteAddr = "127.0.0.1:5555"
	reqLocal.Header.Set("X-Forwarded-Proto", "https")
	if !requestIsSecure(reqLocal) {
		t.Fatal("requestIsSecure ignored X-Forwarded-Proto from loopback peer")
	}
}

func TestWebAuthnQRPerUserCapProtectsOtherUsers(t *testing.T) {
	var q webauthnQRHandoffs
	now := time.Now()
	victimHash := sha256.Sum256([]byte("victim"))
	q.put("victim-id", &webauthnQRHandoff{
		userID:      100,
		desktopHash: victimHash,
		expires:     now.Add(5 * time.Minute),
	}, now)

	// Attacker user 200 creates many handoffs; per-user cap should evict
	// only user 200's own older handoffs, never victim 100.
	attackerHash := sha256.Sum256([]byte("attacker"))
	for i := range webauthnQRMaxPending + 20 {
		q.put("att-"+strconv.Itoa(i), &webauthnQRHandoff{
			userID:      200,
			desktopHash: attackerHash,
			expires:     now.Add(5 * time.Minute),
		}, now)
	}
	if got := q.get("victim-id", now); got == nil {
		t.Fatal("victim QR handoff was evicted by another user's flood")
	}
}
