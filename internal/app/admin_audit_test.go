package app

import (
	"context"
	"net/http"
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
