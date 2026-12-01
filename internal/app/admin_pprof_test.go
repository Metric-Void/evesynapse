package app

// The Go profiler (admin_pprof.go) is admin-only: a signed-out visitor
// and a signed-in non-admin get a refusal, never a profile; an admin
// gets the index and a named profile.

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestPprofIsAdminOnly(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	grantTestAdmin(app, fixtureCharA)
	ctx := context.Background()
	admin, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create admin account: %v", err)
	}
	seedCharacter(t, q, admin.ID, fixtureCharA, "Admin Main")
	asAdmin := sessionCookie(t, app, admin.ID, fixtureCharA, "Admin Main")
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	seedCharacter(t, q, other.ID, fixtureMember, "Plain Member")
	asOther := sessionCookie(t, app, other.ID, fixtureMember, "Plain Member")
	anonymous := &http.Cookie{Name: "evesynapse_session", Value: "none", Path: "/"}

	paths := []string{"/admin/debug/pprof/", "/admin/debug/pprof/goroutine?debug=1", "/admin/debug/pprof/cmdline"}
	for _, who := range []struct {
		name   string
		cookie *http.Cookie
	}{{"a non-admin account", asOther}, {"an anonymous visitor", anonymous}} {
		for _, path := range paths {
			code, body := getPage(t, app, who.cookie, path)
			if code != http.StatusForbidden || strings.Contains(body, "goroutine") {
				t.Errorf("GET %s from %s: status %d, want 403 and no profile", path, who.name, code)
			}
		}
	}
	code, body := getPage(t, app, asAdmin, "/admin/debug/pprof/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/debug/pprof/ as admin: status %d, want 200", code)
	}
	mustContain(t, "pprof index", body, "goroutine?debug=1")
	code, body = getPage(t, app, asAdmin, "/admin/debug/pprof/goroutine?debug=1")
	if code != http.StatusOK {
		t.Fatalf("GET goroutine profile as admin: status %d, want 200", code)
	}
	mustContain(t, "goroutine profile", body, "goroutine profile: total")
}
