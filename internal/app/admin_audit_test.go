package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestAdminAuditRecordsAdminWrites: an account removal and a flip of
// the anonymous market switch each land in the audit log under the
// admin who made them, and the action filter narrows the list.
func TestAdminAuditRecordsAdminWrites(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	grantTestAdmin(app, fixtureCharA)
	admin, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create admin account: %v", err)
	}
	seedCharacter(t, q, admin.ID, fixtureCharA, "Admin Main")
	adminCookie := sessionCookie(t, app, admin.ID, fixtureCharA, "Admin Main")
	gone, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create account to remove: %v", err)
	}
	seedCharacter(t, q, gone.ID, fixtureCharB, "Leaving Pilot")
	goneID := strconv.FormatInt(gone.ID, 10)

	if code, _ := postForm(t, app, adminCookie, "/admin/accounts/remove", url.Values{"account": {goneID}, "confirm": {goneID}}); code != http.StatusSeeOther {
		t.Fatalf("POST /admin/accounts/remove: status %d, want 303", code)
	}
	if code, _ := postForm(t, app, adminCookie, "/admin/market-anon", url.Values{"state": {"off"}}); code != http.StatusSeeOther {
		t.Fatalf("POST /admin/market-anon: status %d, want 303", code)
	}

	code, body := getPage(t, app, adminCookie, "/admin/audit/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/audit/: status %d", code)
	}
	mustContain(t, "/admin/audit/", body,
		"<td>Account removed</td>", "<td>Account "+goneID+"</td>", "Leaving Pilot",
		"<td>Anonymous market turned off</td>", "Admin Main, ")

	_, body = getPage(t, app, adminCookie, "/admin/audit/?action=market_anon.off")
	mustContain(t, "/admin/audit/?action=market_anon.off", body, "<td>Anonymous market turned off</td>")
	if strings.Contains(body, "<td>Account removed</td>") {
		t.Error("the action filter still lists the account removal")
	}
}


// TestAdminSwitchesTakeEffectLive: pausing sign-ups refuses a new
// account while an existing one still signs in, closing the heavy
// tools turns away a visitor but not a signed-in account, and each
// flip is in the audit log.
func TestAdminSwitchesTakeEffectLive(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	grantTestAdmin(app, fixtureCharA)
	admin, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create admin account: %v", err)
	}
	seedCharacter(t, q, admin.ID, fixtureCharA, "Admin Main")
	adminCookie := sessionCookie(t, app, admin.ID, fixtureCharA, "Admin Main")
	flip := func(key, state string) {
		t.Helper()
		if code, _ := postForm(t, app, adminCookie, "/admin/switch", url.Values{"switch": {key}, "state": {state}}); code != http.StatusSeeOther {
			t.Fatalf("POST /admin/switch %s=%s: status %d, want 303", key, state, code)
		}
	}

	flip("signups_paused", "on")
	if _, err := app.resolveSignInUser(ctx, 0, 90000099, "hash"); !errors.Is(err, errSignUpPaused) {
		t.Fatalf("new character while sign-ups are paused: err %v, want errSignUpPaused", err)
	}
	if id, err := app.resolveSignInUser(ctx, 0, fixtureCharA, ""); err != nil || id != admin.ID {
		t.Fatalf("existing character while sign-ups are paused: id %d err %v, want account %d", id, err, admin.ID)
	}

	flip("heavy_tools_off", "on")
	req := httptest.NewRequest(http.MethodGet, "/contracts/search/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?error=busytool" {
		t.Fatalf("visitor at Contract Search with heavy tools closed: %d to %q, want 303 to /?error=busytool", rec.Code, rec.Header().Get("Location"))
	}
	if code, _ := getPage(t, app, adminCookie, "/contracts/search/"); code != http.StatusOK {
		t.Fatalf("signed-in Contract Search with heavy tools closed: status %d, want 200", code)
	}

	_, body := getPage(t, app, adminCookie, "/admin/audit/")
	mustContain(t, "/admin/audit/ (switches)", body, "<td>New sign-ups paused</td>", "<td>Heavy tools closed to visitors</td>")
}
