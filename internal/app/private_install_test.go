package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// multiAffiliationTransport answers POST /characters/affiliation/ with
// per-character corporation/alliance mappings, or fails when fail=true.
type multiAffiliationTransport struct {
	byChar map[int64]esiAffiliation
	fail   bool
}

func (m *multiAffiliationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if m.fail || req.URL.Path != "/characters/affiliation/" {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"esi down"}`)),
			Request:    req,
		}, nil
	}
	var ids []int64
	if err := json.NewDecoder(req.Body).Decode(&ids); err != nil {
		return nil, err
	}
	var out []esiAffiliation
	for _, id := range ids {
		if aff, ok := m.byChar[id]; ok {
			out = append(out, aff)
		}
	}
	raw, _ := json.Marshal(out)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
		Request:    req,
	}, nil
}

func TestLoadEnforceAndPublicToolsPolicy(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	for _, mode := range []string{"", "off", "park", "block", "remove"} {
		p := loadSignUpPolicy(env(map[string]string{"EVE_ALLOWED_ENFORCE": mode}))
		if p.err != nil {
			t.Errorf("EVE_ALLOWED_ENFORCE=%q: unexpected err %v", mode, p.err)
		}
	}
	if p := loadSignUpPolicy(env(map[string]string{"EVE_ALLOWED_ENFORCE": "ban"})); p.err == nil {
		t.Error("invalid EVE_ALLOWED_ENFORCE was accepted")
	}

	pt := loadPublicToolsPolicy(env(map[string]string{"PUBLIC_TOOLS": "off"}))
	if pt.err != nil || !pt.Disabled(pubToolMarket) || !pt.Disabled(pubToolDemo) {
		t.Fatalf("PUBLIC_TOOLS=off: err=%v market=%v demo=%v", pt.err, pt.Disabled(pubToolMarket), pt.Disabled(pubToolDemo))
	}
	pt = loadPublicToolsPolicy(env(map[string]string{"PUBLIC_TOOLS_DISABLED": "market, demo, trading"}))
	if pt.err != nil || !pt.Disabled(pubToolMarket) || !pt.Disabled(pubToolDemo) || !pt.Disabled(pubToolScanner) || pt.Disabled(pubToolMap) {
		t.Fatalf("PUBLIC_TOOLS_DISABLED parse mismatch: err=%v", pt.err)
	}
	if bad := loadPublicToolsPolicy(env(map[string]string{"PUBLIC_TOOLS_DISABLED": "not_a_tool"})); bad.err == nil {
		t.Error("unknown PUBLIC_TOOLS_DISABLED token was accepted")
	}
}

// Enforcement differentiates transient ESI errors from verified loss of
// affiliation (corp kicked from alliance, member left corp/alliance)
// and never parks, blocks, or removes an account on ESI failure.
func TestEnforceAllowedMemberships(t *testing.T) {
	const (
		memberChar  = int64(90000101)
		adminChar   = int64(90000102)
		allowedCorp = int64(98000101)
		otherCorp   = int64(98000102)
		allowedAlly = int64(99000101)
	)
	ctx := context.Background()

	t.Run("ESI failure and missing records leave accounts untouched", func(t *testing.T) {
		tr := &multiAffiliationTransport{fail: true}
		app, _, q := buildCorpTestApp(t, tr)
		app.cfg.signUp = signUpPolicy{allianceIDs: map[int64]bool{allowedAlly: true}, enforce: enforceRemove}
		u, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seedCharacter(t, q, u.ID, memberChar, "Pilot")

		app.enforceAllowedMemberships(ctx)
		if _, err := q.GetUser(ctx, u.ID); err != nil {
			t.Fatalf("account was removed during ESI outage: %v", err)
		}
		ch, _ := q.GetCharacter(ctx, memberChar)
		if ch.LinkState != linkStateOK {
			t.Fatalf("character link_state=%q after ESI outage, want ok", ch.LinkState)
		}

		// ESI returns 200 OK but omits the character: still unverified, leave alone.
		tr.fail = false
		tr.byChar = map[int64]esiAffiliation{}
		app.enforceAllowedMemberships(ctx)
		if _, err := q.GetUser(ctx, u.ID); err != nil {
			t.Fatalf("account was removed on partial ESI response: %v", err)
		}
	})

	t.Run("corp kicked from alliance parks, blocks, and restores on rejoin", func(t *testing.T) {
		tr := &multiAffiliationTransport{
			byChar: map[int64]esiAffiliation{
				// Still in allowedCorp, but corp was kicked from allowedAlly (alliance_id=0).
				memberChar: {CharacterID: memberChar, CorporationID: allowedCorp, AllianceID: 0},
				adminChar:  {CharacterID: adminChar, CorporationID: otherCorp, AllianceID: 0},
			},
		}
		app, _, q := buildCorpTestApp(t, tr)
		grantTestAdmin(app, adminChar)
		app.cfg.signUp = signUpPolicy{allianceIDs: map[int64]bool{allowedAlly: true}, enforce: enforceBlock}

		member, _ := q.CreateUser(ctx)
		seedCharacter(t, q, member.ID, memberChar, "Former Member")
		admin, _ := q.CreateUser(ctx)
		seedCharacter(t, q, admin.ID, adminChar, "Admin Pilot")

		app.enforceAllowedMemberships(ctx)

		// Member is parked as not_allowed; admin is never parked.
		ch, _ := q.GetCharacter(ctx, memberChar)
		if ch.LinkState != linkStateNotAllowed || characterSyncs(ch) {
			t.Fatalf("kicked member state=%q syncs=%v, want not_allowed/false", ch.LinkState, characterSyncs(ch))
		}
		ach, _ := q.GetCharacter(ctx, adminChar)
		if ach.LinkState != linkStateOK {
			t.Fatalf("admin character was parked: %q", ach.LinkState)
		}

		// Active session is blocked and signed out in block mode.
		memberCookie := sessionCookie(t, app, member.ID, memberChar, "Former Member")
		req := httptest.NewRequest(http.MethodGet, "/characters/", nil)
		req.AddCookie(memberCookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?error=notallowed" {
			t.Fatalf("blocked session: status=%d loc=%q, want 303 /?error=notallowed", rec.Code, rec.Header().Get("Location"))
		}

		// Returning login while still outside alliance is refused.
		if _, err := app.resolveSignInUser(ctx, 0, memberChar, ""); !errors.Is(err, errSignUpNotAllowed) {
			t.Fatalf("returning login while kicked: err=%v, want errSignUpNotAllowed", err)
		}

		// Rejoining an allowed alliance corp restores syncing automatically.
		tr.byChar[memberChar] = esiAffiliation{CharacterID: memberChar, CorporationID: allowedCorp, AllianceID: allowedAlly}
		app.enforceAllowedMemberships(ctx)
		ch, _ = q.GetCharacter(ctx, memberChar)
		if ch.LinkState != linkStateOK || !characterSyncs(ch) {
			t.Fatalf("rejoined member state=%q syncs=%v, want ok/true", ch.LinkState, characterSyncs(ch))
		}
	})

	t.Run("remove mode deletes verified former member when leaving corp", func(t *testing.T) {
		tr := &multiAffiliationTransport{
			byChar: map[int64]esiAffiliation{
				memberChar: {CharacterID: memberChar, CorporationID: otherCorp, AllianceID: 0},
			},
		}
		app, _, q := buildCorpTestApp(t, tr)
		app.cfg.signUp = signUpPolicy{corporationIDs: map[int64]bool{allowedCorp: true}, enforce: enforceRemove}
		member, _ := q.CreateUser(ctx)
		seedCharacter(t, q, member.ID, memberChar, "Departed Pilot")

		app.enforceAllowedMemberships(ctx)
		if _, err := q.GetUser(ctx, member.ID); err == nil {
			t.Fatal("departed member account still exists under EVE_ALLOWED_ENFORCE=remove")
		}
	})
}

func TestPublicToolsLockdown(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	u, _ := q.CreateUser(ctx)
	seedCharacter(t, q, u.ID, fixtureCharA, "Alliance Pilot")
	signedCookie := sessionCookie(t, app, u.ID, fixtureCharA, "Alliance Pilot")

	// Selective disable: disable market and demo only.
	app.cfg.publicTools = loadPublicToolsPolicy(func(k string) string {
		if k == "PUBLIC_TOOLS_DISABLED" {
			return "market,demo"
		}
		return ""
	})

	getAnon := func(path string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}

	// Landing page hides Market Browser and Try the demo, keeps Universe Map and Public tools modal.
	code, body := getAnon("/")
	if code != http.StatusOK {
		t.Fatalf("GET /: %d", code)
	}
	if strings.Contains(body, `href="/market/"`) {
		t.Error("landing page still links /market/ when market is disabled")
	}
	if strings.Contains(body, `href="/auth/demo"`) {
		t.Error("landing page still links /auth/demo when demo is disabled")
	}
	mustContain(t, "/ (selective lockdown)", body, `href="/map/"`, `id="ldToolsModal"`)

	// Anonymous /market/ redirects to /; /auth/demo redirects to /?error=demooff.
	req := httptest.NewRequest(http.MethodGet, "/market/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("anon GET /market/: status=%d loc=%q, want 303 /", rec.Code, rec.Header().Get("Location"))
	}

	req = httptest.NewRequest(http.MethodGet, "/auth/demo", nil)
	rec = httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?error=demooff" {
		t.Fatalf("anon GET /auth/demo: status=%d loc=%q, want 303 /?error=demooff", rec.Code, rec.Header().Get("Location"))
	}

	// Signed-in users keep full access to /market/.
	if code, _ := getPage(t, app, signedCookie, "/market/"); code != http.StatusOK {
		t.Fatalf("signed-in GET /market/: %d, want 200", code)
	}

	// Full PUBLIC_TOOLS=off hides Tools button, Public tools modal, and Demo from landing page.
	app.cfg.publicTools = loadPublicToolsPolicy(func(k string) string {
		if k == "PUBLIC_TOOLS" {
			return "off"
		}
		return ""
	})
	code, body = getAnon("/")
	if code != http.StatusOK {
		t.Fatalf("GET / (PUBLIC_TOOLS=off): %d", code)
	}
	for _, hidden := range []string{`id="ldToolsModal"`, `data-open-tools`, `href="/auth/demo"`, `href="/map/"`, `Public data, no login`} {
		if strings.Contains(body, hidden) {
			t.Errorf("landing page still contains %q when PUBLIC_TOOLS=off", hidden)
		}
	}
}
