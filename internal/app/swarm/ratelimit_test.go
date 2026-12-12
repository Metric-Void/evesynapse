package swarm

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSwarmRateLimitMiddleware(t *testing.T) {
	mw := swarmRateLimitMiddleware()
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := range swarmRateBurst {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/swarm/members", nil)
		req.RemoteAddr = "198.51.100.77:12345"
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d got %d, want 200", i+1, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/swarm/members", nil)
	req.RemoteAddr = "198.51.100.77:12345"
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after burst exhausted, got %d", rec.Code)
	}
}
