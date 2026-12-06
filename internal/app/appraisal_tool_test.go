package app

// The appraisal tool (/market/appraise/, appraise module):
// anonymous pastes price through the appraisal core with the
// tier and as-of on every line and coverage beside the total;
// a signed-in user's appraisal is saved as a snapshot that
// renders verbatim (including through its share link) and
// re-prices as a new snapshot beside the old one.

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func seedAppraisalTool(t *testing.T, conn *sql.DB, q *db.Queries) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_types (type_id, name) VALUES
		(34, 'Tritanium'), (35, 'Pyerite'), (36, 'Mexallon'),
		(587, 'Rifter'), (7001, 'Rifter Blueprint'),
		(30001, 'Damage Control II'), (32001, 'Cap Booster 3200'),
		(40001, '1MN Afterburner II'), (23001, 'Antimatter Charge S')`)
	// Tritanium: a fresh book with a buy order at 5. Damage
	// Control II: a stale typical and an expired fallback, so
	// the floor rule speaks with its age. Rifter and its
	// blueprint and the afterburner: fresh typicals.
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, best_buy, updated_at) VALUES
		(10000002, 34, 6.5, 6.5, 5.0, 5.0, $1), (10000002, 587, 250000, 250000, 0, 0, $1),
		(10000002, 7001, 1000000, 1000000, 0, 0, $1), (10000002, 40001, 40000, 40000, 0, 0, $1)`, now.Add(-time.Hour))
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, updated_at)
		VALUES (10000002, 30001, 150000, 150000, 0, $1)`, now.Add(-10*24*time.Hour))
	// Pyerite: a stored estimate only (tier-backed, the only
	// kind the worker writes).
	exec(`INSERT INTO true_values (type_id, build_cost, est_sell, sell_samples, sell_source, computed_at) VALUES (35, 0, 9.25, 2, 'listing', $1)`, now)
	// Cap Booster 3200: a live fallback median; Damage
	// Control II: the same source, long expired.
	fb := func(typeID int64, median float64, asof time.Time) {
		t.Helper()
		if err := q.InsertMarketStatsFallback(ctx, db.InsertMarketStatsFallbackParams{
			RegionID: 10000002, TypeID: typeID, MedianSell: median, FivepctSell: median,
			Source: "fuzzwork", SourceAsof: asof, FetchedAt: asof,
		}); err != nil {
			t.Fatalf("seed fallback %d: %v", typeID, err)
		}
	}
	fb(32001, 1200, now.Add(-time.Hour))
	fb(30001, 999999, now.Add(-72*time.Hour))
}

func postAppraise(t *testing.T, app *Application, cookie *http.Cookie, form url.Values) (int, string, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/market/appraise/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, string(body), rec.Header()
}

func getWithCookie(t *testing.T, app *Application, cookie *http.Cookie, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, string(body)
}

func headerCookies(header http.Header) []*http.Cookie {
	return (&http.Response{Header: header}).Cookies()
}

func getWithCookies(t *testing.T, app *Application, cookies []*http.Cookie, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, string(body)
}

// postAnonAppraisal submits an anonymous paste and follows
// its redirect to the stored share page, carrying the
// history cookie the submit set.
func postAnonAppraisal(t *testing.T, app *Application, form url.Values) (string, []*http.Cookie, string) {
	t.Helper()
	code, _, header := postAppraise(t, app, nil, form)
	if code != http.StatusSeeOther {
		t.Fatalf("anonymous appraisal: status %d, want 303 to the stored result", code)
	}
	loc := header.Get("Location")
	if !strings.HasPrefix(loc, "/market/appraise/s/") {
		t.Fatalf("anonymous appraisal redirect = %q, want the share page", loc)
	}
	cookies := headerCookies(header)
	code, body := getWithCookies(t, app, cookies, loc)
	if code != http.StatusOK {
		t.Fatalf("anonymous appraisal result: status %d, want 200", code)
	}
	return body, cookies, loc
}

func TestAppraisalToolAnonymousPaste(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {`Tritanium x 1,000
Pyerite 100
Mexallon x 5
Cap Booster 3200 x 2
Damage Control II
Tritanium 500
Unknown Item XYZ x 3`}})
	// Tritanium aggregates (1,500 x 6.50), Pyerite prices off
	// its estimate (100 x 9.25), the booster off the fallback
	// (2 x 1,200), the damage control off its stale typical
	// under the floor rule (150,000): 163,075.00 in all, 4 of
	// the 6 displayed lines priced (the unknown name is the
	// sixth), and the instant sale total beside it.
	mustContain(t, "anonymous appraisal", body,
		"163,075.00", "Priced 4 of 6 lines", "7,500.00",
		"Our Forge fill buy price", "Estimated sell", "Fuzzwork aggregate", "Not priced",
		"(10 days ago)", "Unknown Item XYZ", "not in the item database")
	if n := strings.Count(body, ">Tritanium</a>"); n != 1 {
		t.Errorf("Tritanium rows = %d, want 1 aggregated row", n)
	}
	// The total is a receipt-style block at the foot of the
	// result: after the lines table, never on the coverage line.
	totalAt := strings.Index(body, `<div class="ap-total">`)
	tableAt := strings.Index(body, "</table>")
	coverageAt := strings.Index(body, "Priced 4 of 6 lines")
	if totalAt < 0 || tableAt < 0 || totalAt < tableAt {
		t.Errorf("grand total block missing or not below the lines table (total=%d table=%d)", totalAt, tableAt)
	}
	if coverageAt < 0 || coverageAt > totalAt {
		t.Errorf("coverage line should precede the total block (coverage=%d total=%d)", coverageAt, totalAt)
	}
	mustContain(t, "anonymous appraisal total", body,
		`<span class="ap-total-label">Total value</span><span class="ap-total-fig" data-ap-total>163,075.00 ISK</span>`)
	// The form rides the shared box kit with its label above the
	// textarea.
	mustContain(t, "anonymous appraisal form", body,
		`<section class="l-panel ap-form">`, `<label class="ap-label" for="ap-items">Items to appraise</label>`,
		`<section class="l-panel ap-result">`)
	// The workbench's telemetry cards: every basis total (the
	// appraisal's own basis highlighted), volume and coverage.
	mustContain(t, "anonymous appraisal cards", body,
		`<div class="l-panel ap-card hero" data-ap-card="sell"`, `data-ap-card="buy"`, `data-ap-card="split"`, `data-ap-card="mark"`,
		"Total cargo volume", "Line coverage", "2 unpriced lines")
	if tr.calls.Load() != 0 {
		t.Errorf("the appraisal page reached the network %d times; stored reads only", tr.calls.Load())
	}
}

func TestAppraisalSellItemsUndercut(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	now := time.Now().UTC()
	// Jita's current best sell for Tritanium is 6.40 (close to its
	// 6.50 typical sell). Rifter has a bait 5,000 ISK order against
	// its 250,000 ISK typical sell, which must be skipped rather
	// than undercut. Pyerite has no sell orders at Jita.
	if _, err := conn.ExecContext(ctx, `INSERT INTO market_station_stats (location_id, region_id, type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, typical_sell, typical_buy) VALUES
		(60003760, 10000002, 34, 6.40, 5.10, 3, 1, 1000, 100, $1, 6.40, 5.10),
		(60003760, 10000002, 587, 5000, 200000, 3, 3, 10, 10, $1, 250000, 200000)`, now); err != nil {
		t.Fatalf("seed station stats: %v", err)
	}
	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {"Tritanium x 100\nPyerite x 10\nRifter x 1"}})
	mustContain(t, "appraisal sell items", body,
		"Sell these items: undercut the cheapest sale order",
		"Tritanium 6.39",
		"No sale order to undercut", "Pyerite",
		"Rifter: skipped because the cheapest sell order (5,000.00 ISK) is 98% below the 250,000.00 ISK estimated value")
	if strings.Contains(body, "Rifter 4999") {
		t.Error("multi-sell undercut a bait sell order instead of skipping it")
	}
}

func TestAppraisalToolBlueprintAndAbyssalLines(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {`Rifter Blueprint (BPC, ME 10, TE 20, 5 runs)
Rifter Blueprint
Abyssal Damage Control II`}})
	mustContain(t, "blueprint and abyssal lines", body,
		"BPC · ME 10 · TE 20 · 5 runs",
		"Blueprint, priced as an original",
		"Base item price: this mutated item was pasted without its link, so its own rolls were not priced",
		"150,000.00")
}

// seedAppraisalAbyssal adds the mutated type and two corpus
// rows for it: item 900001 with a stored estimate (the same
// figure the contract pages show for it), and item 900003
// recorded with its rolls but no estimate yet.
func seedAppraisalAbyssal(t *testing.T, conn *sql.DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_types (type_id, name) VALUES (60001, 'Abyssal Damage Control II')`)
	exec(`INSERT INTO abyssal_mappings (mutator_type_id, applicable_type_id, resulting_type_id) VALUES (47735, 30001, 60001)`)
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats, est_value, est_low, est_high,
		est_basis, est_scope, est_comps, premium_mult, scored_at)
		VALUES (900001, 60001, 30001, 47735, 9001,
		'[]', $1, $1, $1, 'test_family', 0.9, '{}', '[]',
		205000000, 180000000, 240000000, 'corpus', 'module', 8, 1, $1)`, now)
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats, est_basis, est_scope, est_comps, premium_mult)
		VALUES (900003, 60001, 30001, 47735, 9001,
		'[]', $1, $1, $1, 'test_family', 0.5, '{}', '[]', '', '', 0, 1)`, now)
}

func TestAppraisalToolAbyssalItemLink(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	seedAppraisalAbyssal(t, conn)

	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {`<url=showinfo:60001//900001>Abyssal Damage Control II</url>
Tritanium x 100
Rifter Blueprint (BPC, ME 10, TE 20, 5 runs)`}})
	// The linked item prices from its stored abyssal
	// estimate (205,000,000), the tritanium at its typical
	// (100 x 6.50): 205,000,650.00 in all, and the line
	// carries the estimate's range and basis in the contract
	// pages' words. The blueprint copy prices NOWHERE: no
	// copy medians are stored in this fixture, and a copy
	// never takes its original's price (the original's
	// typical here is 1,000,000).
	mustContain(t, "abyssal item link", body,
		"205,000,650.00", "Priced 2 of 3 lines",
		"Our abyssal estimate", "205,000,000.00",
		"likely 180,000,000.00 to 240,000,000.00", "from 8 listings of this module",
		"BPC · ME 10 · TE 20 · 5 runs")
	if n := strings.Count(body, ">Abyssal Damage Control II</a>"); n != 1 {
		t.Errorf("abyssal rows = %d, want 1", n)
	}
	if tr.calls.Load() != 0 {
		t.Errorf("the appraisal page reached the network %d times; stored reads only", tr.calls.Load())
	}
}

func TestAppraisalToolAbyssalItemLinkUnknown(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	seedAppraisalAbyssal(t, conn)

	// Item 1030000900002 is not in the corpus: its LinkTypeID resolves its base
	// through abyssal_mappings even when the link text does not name the
	// exact base type, prices the base item, and queues a dogma fetch.
	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {`<url=showinfo:60001//1030000900002>Abyssal Damage Control</url>
Tritanium x 100`}})
	mustContain(t, "unknown abyssal item link", body,
		"150,650.00", "150,000.00", ">Damage Control II</a>",
		"Base item price for now: reading this item&#39;s rolls")
	if strings.Contains(body, "Our abyssal estimate") {
		t.Error("an unrecorded item was priced from an abyssal estimate")
	}
	var gotTypeID int64
	var gotKeyID sql.NullInt64
	var gotSource, gotState string
	if err := conn.QueryRowContext(context.Background(),
		`SELECT type_id, key_id, source, state FROM abyssal_wants WHERE item_id = 1030000900002`).Scan(&gotTypeID, &gotKeyID, &gotSource, &gotState); err != nil {
		t.Fatalf("abyssal_wants row for 1030000900002: %v", err)
	}
	if gotTypeID != 60001 || gotKeyID.Valid || gotSource != "appraisal" || gotState != "pending" {
		t.Errorf("abyssal_wants = (type=%d key_valid=%v source=%q state=%q), want (60001 false appraisal pending)",
			gotTypeID, gotKeyID.Valid, gotSource, gotState)
	}

	// Links that cannot be real mutated items never reach ESI (every
	// bad lookup spends the app's shared ESI error budget) and are
	// never queued: an ID below every real item's, and a type no
	// mutaplasmid makes.
	before := tr.calls.Load()
	postAnonAppraisal(t, app, url.Values{"items": {`<url=showinfo:60001//5>Abyssal Damage Control</url>
<url=showinfo:34//1030000900009>Tritanium</url>`}})
	if got := tr.calls.Load() - before; got != 0 {
		t.Errorf("junk abyssal links made %d ESI calls, want 0", got)
	}
	var junk int
	if err := conn.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM abyssal_wants WHERE item_id IN (5, 1030000900009)`).Scan(&junk); err != nil || junk != 0 {
		t.Errorf("junk abyssal wants = %d (%v), want 0", junk, err)
	}
}

func TestAppraisalToolAbyssalItemLinkNoEstimate(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	seedAppraisalAbyssal(t, conn)

	// Item 900003 is on record with its rolls but no
	// estimate: the line prices its known base type and
	// says so.
	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {`<url=showinfo:60001//900003>Abyssal Damage Control II</url>`}})
	mustContain(t, "unestimated abyssal item link", body,
		"150,000.00", ">Damage Control II</a>",
		"Base item price", "we hold this item", "no estimate for it yet")
}

func TestAppraisalToolEFTPaste(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	if _, err := conn.ExecContext(context.Background(),
		`INSERT INTO market_blueprint_prices (type_id, is_copy, runs, me, te, price, samples, evidence, computed_at) VALUES (7001, true, 5, -1, -1, 125000, 6, 'ask_only', $1)`,
		time.Now().UTC()); err != nil {
		t.Fatalf("seed copy median: %v", err)
	}

	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {`[Rifter, Test Fit]
Gravid Damage Control II
1MN Afterburner II

Antimatter Charge S x 100
Rifter Blueprint (BPC, ME 10, TE 20, 5 runs)
Nonexistent Module X`}})
	// Ship 250,000 + mutated damage control base 150,000 + afterburner
	// 40,000 + 5-run blueprint copy 125,000 (not the 1,000,000 original);
	// the charges have no price anywhere, and the unknown module is
	// reported, never dropped.
	mustContain(t, "eft appraisal", body,
		"565,000.00", "125,000.00", "Priced 4 of 6 lines",
		">Rifter</a>", ">Rifter Blueprint</a>",
		"BPC · ME 10 · TE 20 · 5 runs", "from 6 contract asks",
		"Base item price", "Nonexistent Module X")
	if strings.Contains(body, "1,000,000.00") {
		t.Error("blueprint copy in EFT cargo was priced as an original")
	}
}

func TestAppraisalToolSavedShareAndReprice(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")

	code, _, header := postAppraise(t, app, cookie, url.Values{"items": {"Tritanium x 10"}})
	if code != http.StatusSeeOther {
		t.Fatalf("signed-in appraisal: status %d, want 303", code)
	}
	loc := header.Get("Location")
	if !strings.HasPrefix(loc, "/market/appraise/?a=") {
		t.Fatalf("redirect = %q, want the saved appraisal", loc)
	}
	code, body := getWithCookie(t, app, cookie, loc)
	if code != 200 {
		t.Fatalf("saved appraisal: status %d, want 200", code)
	}
	mustContain(t, "saved appraisal", body, "65.00", "Your appraisals")

	rows, err := q.ListUserAppraisals(ctx, db.ListUserAppraisalsParams{UserID: user.ID, Limit: 20})
	if err != nil || len(rows) != 1 {
		t.Fatalf("saved rows = %v, %v; want exactly one", rows, err)
	}
	share := "/market/appraise/s/" + rows[0].ShareToken + "/"

	// The share link renders the stored snapshot to anyone,
	// verbatim.
	code, body = getAnon(t, app, share)
	if code != 200 {
		t.Fatalf("shared appraisal: status %d, want 200", code)
	}
	mustContain(t, "shared appraisal", body, "Shared appraisal", "65.00",
		`<span class="ap-total-label">Total value</span><span class="ap-total-fig" data-ap-total>65.00 ISK</span>`)

	// Another signed-in user cannot open it by id.
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create other user: %v", err)
	}
	otherCookie := sessionCookie(t, app, other.ID, fixtureCharB, "Other")
	_, body = getWithCookie(t, app, otherCookie, loc)
	mustContain(t, "foreign appraisal id", body, "That appraisal could not be found.")
	if strings.Contains(body, "65.00") {
		t.Error("another user's appraisal total leaked by id")
	}

	// Prices move; the stored snapshot does not. Re-pricing
	// writes a new appraisal beside it at the new price.
	if _, err := conn.ExecContext(ctx, `UPDATE market_region_stats SET typical_sell = 10, best_sell = 10 WHERE type_id = 34`); err != nil {
		t.Fatalf("move price: %v", err)
	}
	_, body = getAnon(t, app, share)
	mustContain(t, "shared appraisal after price move", body, "65.00")

	repriceURL := "/market/appraise/" + strings.TrimPrefix(loc, "/market/appraise/?a=") + "/reprice"
	req := httptest.NewRequest(http.MethodPost, repriceURL, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reprice: status %d, want 303", rec.Code)
	}
	newLoc := rec.Header().Get("Location")
	if newLoc == loc || !strings.HasPrefix(newLoc, "/market/appraise/?a=") {
		t.Fatalf("reprice redirect = %q, want a new appraisal", newLoc)
	}
	_, body = getWithCookie(t, app, cookie, newLoc)
	mustContain(t, "repriced appraisal", body, "100.00")
	_, body = getWithCookie(t, app, cookie, loc)
	mustContain(t, "original appraisal after reprice", body, "65.00")
	rows, err = q.ListUserAppraisals(ctx, db.ListUserAppraisalsParams{UserID: user.ID, Limit: 20})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows after reprice = %d, %v; want the old and the new", len(rows), err)
	}
}

func TestAppraisalToolRepeatSaveKeepsBothAndPaging(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")

	// Saving the same paste twice makes a second row; the first
	// keeps its own link.
	code, _, h1 := postAppraise(t, app, cookie, url.Values{"items": {"Tritanium x 10"}})
	if code != http.StatusSeeOther {
		t.Fatalf("first save: status %d, want 303", code)
	}
	loc1 := h1.Get("Location")

	code, _, h2 := postAppraise(t, app, cookie, url.Values{"items": {"Tritanium x 10"}})
	if code != http.StatusSeeOther {
		t.Fatalf("repeat save: status %d, want 303", code)
	}
	if got := h2.Get("Location"); got == loc1 {
		t.Fatalf("repeat save reused %q, want a second row", loc1)
	}
	count, err := q.CountUserAppraisals(ctx, user.ID)
	if err != nil || count != 2 {
		t.Fatalf("count after repeat save = %d, %v; want 2", count, err)
	}
	if code, _ := getWithCookie(t, app, cookie, loc1); code != http.StatusOK {
		t.Fatalf("first save after repeat: status %d, want 200", code)
	}

	// A different basis makes a row too.
	code, _, h3 := postAppraise(t, app, cookie, url.Values{"items": {"Tritanium x 10"}, "mode": {"buy"}})
	if code != http.StatusSeeOther {
		t.Fatalf("different basis save: status %d, want 303", code)
	}
	if got := h3.Get("Location"); got == loc1 {
		t.Fatalf("different basis save reused %q, want a second row", loc1)
	}
	count, err = q.CountUserAppraisals(ctx, user.ID)
	if err != nil || count != 3 {
		t.Fatalf("count after different basis = %d, %v; want 3", count, err)
	}

	// Seed 22 more rows (25 total) and verify keyset paging reaches rows past 20.
	for i := 1; i <= 22; i++ {
		qty := fmt.Sprintf("Tritanium x %d", 100+i)
		if code, _, _ := postAppraise(t, app, cookie, url.Values{"items": {qty}}); code != http.StatusSeeOther {
			t.Fatalf("seed save %d: status %d, want 303", i, code)
		}
	}
	code, body := getWithCookie(t, app, cookie, "/market/appraise/")
	if code != http.StatusOK {
		t.Fatalf("page 1: status %d, want 200", code)
	}
	mustContain(t, "saved page 1", body, "(25 stored)", "before=", ">Older</a>", `aria-disabled="true">Newer</span>`)
	if got := strings.Count(body, `class="ap-when"`); got != 20 {
		t.Fatalf("page 1 rows = %d, want 20", got)
	}

	// Follow the Older link to reach the remaining 5 rows.
	reOlder := regexp.MustCompile(`href="(/market/appraise/\?[^"]*before=\d+[^"]*)#ap-saved"[^>]*>Older</a>`)
	m := reOlder.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("page 1 missing Older link")
	}
	olderURL := strings.ReplaceAll(m[1], "&amp;", "&")
	code, body2 := getWithCookie(t, app, cookie, olderURL)
	if code != http.StatusOK {
		t.Fatalf("page 2: status %d, want 200", code)
	}
	mustContain(t, "saved page 2", body2, "(25 stored)", "after=", ">Newer</a>", `aria-disabled="true">Older</span>`)
	if got := strings.Count(body2, `class="ap-when"`); got != 5 {
		t.Fatalf("page 2 rows = %d, want 5", got)
	}

	// Follow the Newer link back to page 1.
	reNewer := regexp.MustCompile(`href="(/market/appraise/\?[^"]*after=\d+[^"]*)#ap-saved"[^>]*>Newer</a>`)
	m2 := reNewer.FindStringSubmatch(body2)
	if m2 == nil {
		t.Fatalf("page 2 missing Newer link")
	}
	newerURL := strings.ReplaceAll(m2[1], "&amp;", "&")
	code, body3 := getWithCookie(t, app, cookie, newerURL)
	if code != http.StatusOK {
		t.Fatalf("back to page 1: status %d, want 200", code)
	}
	if got := strings.Count(body3, `class="ap-when"`); got != 20 {
		t.Fatalf("back to page 1 rows = %d, want 20", got)
	}
}

func TestAppraisalToolPageAndBadShare(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	code, body := getAnon(t, app, "/market/appraise/")
	if code != 200 {
		t.Fatalf("appraisal page: status %d, want 200", code)
	}
	mustContain(t, "appraisal page", body, "Appraisal", "Items to appraise",
		"A pasted EFT fit appraises the ship, its fitted modules and charges, and the drones and cargo the fit lists",
		"Mutated (abyssal) items appraise too",
		`<textarea id="ap-items" name="items" rows="10" autofocus`, "data-clear-appraise>Clear</button>",
		// The workbench layout: sample loaders in the head, the
		// how-to-paste instructions behind their toggle, the
		// exclusion drawer, and the basis controls with
		// percent presets.
		"Load a sample paste:", `data-ap-sample="haul"`, "How to paste &amp; how pricing works",
		"One item per line", "Or paste straight from the game", "Whole fits work too",
		"never the in-game guide average", "reported unpriced rather than guessed",
		"Optional: Exclude items", "Valuation hub", "Percent modifier",
		`data-ap-pct="90"`, "Quantity multiplier", "Appraise paste")
	// Appraisal lives under Tools: its tab strip is the Tools
	// strip (Item Browser + Appraisal, itself active).
	tabs := sectionTabsBlock(t, body)
	mustContain(t, "appraisal tools tabs", tabs,
		`<a href="/market/appraise/" class="active" aria-current="page">Appraisal / Multi-Sell</a>`,
		`<a href="/items/">Item Browser</a>`)

	code, body = getAnon(t, app, "/market/appraise/s/deadbeef/")
	if code != 404 {
		t.Fatalf("bad share token: status %d, want 404", code)
	}
	mustContain(t, "bad share token", body, "That shared appraisal could not be found.")
}

// mustHubOptions asserts the paste console's Valuation hub
// picker carries all five hub options, with the given region
// chosen in its hub field. Every rendering of the page, the form
// page, a shared snapshot, an error, must offer a populated
// console, or the next appraisal cannot be run from it.
func mustHubOptions(t *testing.T, what, body, selected string) {
	t.Helper()
	start := strings.Index(body, `aria-label="Valuation hub"`)
	if start < 0 {
		t.Fatalf("%s: no Valuation hub picker in the page", what)
	}
	block := body[start:]
	if end := strings.Index(block, "</div>"); end >= 0 {
		block = block[:end]
	}
	if want := `name="hub" value="` + selected + `"`; !strings.Contains(block, want) {
		t.Errorf("%s: hub field is not %s", what, selected)
	}
	names := map[string]string{
		"10000002": "The Forge",
		"10000043": "Domain",
		"10000032": "Sinq Laison",
		"10000030": "Heimatar",
		"10000042": "Metropolis",
	}
	for id, name := range names {
		class := `class="charselector-option"`
		if id == selected {
			class = `class="charselector-option active"`
		}
		if want := class + ` data-name="` + name + `"`; !strings.Contains(block, want) || !strings.Contains(block, `data-value="`+id+`"`) {
			t.Errorf("%s: hub picker is missing %q", what, want)
		}
	}
}

func TestAppraisalToolConsoleHubsOnShareAndErrors(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	// Domain prices Tritanium, so an appraisal can be stored
	// at a non-default hub.
	if _, err := conn.ExecContext(ctx, `INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, updated_at)
		VALUES (10000043, 34, 10, 10, 8, $1)`, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("seed domain stats: %v", err)
	}

	// An anonymous appraisal at Domain redirects to its share
	// page. The console on that page is where a second
	// appraisal starts, so it must offer every hub, with the
	// viewed appraisal's own hub selected.
	body, _, share := postAnonAppraisal(t, app, url.Values{
		"items": {"Tritanium x 10"}, "hub": {"10000043"},
	})
	mustHubOptions(t, "share page console", body, "10000043")

	// The plain share-link view (no cookies) is the same.
	code, body := getAnon(t, app, share)
	if code != http.StatusOK {
		t.Fatalf("shared appraisal: status %d, want 200", code)
	}
	mustHubOptions(t, "anon share console", body, "10000043")

	// A bad share token 404s, but the console still renders
	// populated (default hub selected) beside the error.
	code, body = getAnon(t, app, "/market/appraise/s/deadbeef/")
	if code != http.StatusNotFound {
		t.Fatalf("bad share token: status %d, want 404", code)
	}
	mustContain(t, "bad share token", body, "That shared appraisal could not be found.")
	mustHubOptions(t, "bad share console", body, "10000002")

	// A submit that reads as no item list re-renders with its
	// error; the console keeps the submitted basis's hub
	// selected so the paste can be fixed and re-run.
	code, body, _ = postAppraise(t, app, nil, url.Values{
		"items": {"prose, no items here"}, "hub": {"10000032"},
	})
	if code != http.StatusOK {
		t.Fatalf("zero-line submit: status %d, want 200 with an error", code)
	}
	mustContain(t, "zero-line submit", body, "no appraisal was saved")
	mustHubOptions(t, "zero-line submit console", body, "10000032")

	// A signed-in user's appraisal at Sinq Laison: the saved
	// page (?a=) and its share page both show the stored hub
	// in the console.
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")
	code, _, header := postAppraise(t, app, cookie, url.Values{
		"items": {"Tritanium x 10"}, "hub": {"10000032"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("signed-in appraisal: status %d, want 303", code)
	}
	loc := header.Get("Location")
	code, body = getWithCookie(t, app, cookie, loc)
	if code != http.StatusOK {
		t.Fatalf("saved appraisal: status %d, want 200", code)
	}
	mustHubOptions(t, "saved page console", body, "10000032")
	rows, err := q.ListUserAppraisals(ctx, db.ListUserAppraisalsParams{UserID: user.ID, Limit: 20})
	if err != nil || len(rows) != 1 {
		t.Fatalf("saved rows = %v, %v; want exactly one", rows, err)
	}
	code, body = getAnon(t, app, "/market/appraise/s/"+rows[0].ShareToken+"/")
	if code != http.StatusOK {
		t.Fatalf("signed share page: status %d, want 200", code)
	}
	mustHubOptions(t, "signed share console", body, "10000032")
}

func appraisalRowCount(t *testing.T, conn *sql.DB) int64 {
	t.Helper()
	var n int64
	if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM user_appraisals`).Scan(&n); err != nil {
		t.Fatalf("count appraisals: %v", err)
	}
	return n
}

func postFormCookies(t *testing.T, app *Application, cookies []*http.Cookie, path string) (int, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header()
}

func TestAppraisalToolRejectsZeroLinePaste(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()

	for _, paste := range []string{
		"just some prose about my day",
		"https://example.com/some/link",
		"# only a comment\n// another comment",
	} {
		code, body, _ := postAppraise(t, app, nil, url.Values{"items": {paste}})
		if code != http.StatusOK {
			t.Fatalf("zero-line paste %q: status %d, want 200 with an error", paste, code)
		}
		mustContain(t, "zero-line paste", body, "could be read as an item list", "no appraisal was saved")
	}
	if n := appraisalRowCount(t, conn); n != 0 {
		t.Fatalf("zero-line pastes stored %d rows, want none", n)
	}

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")
	code, body, _ := postAppraise(t, app, cookie, url.Values{"items": {"prose, no items here"}})
	if code != http.StatusOK {
		t.Fatalf("signed zero-line paste: status %d, want 200 with an error", code)
	}
	mustContain(t, "signed zero-line paste", body, "no appraisal was saved")
	if n := appraisalRowCount(t, conn); n != 0 {
		t.Fatalf("signed zero-line paste stored %d rows, want none", n)
	}

	// One resolved line is enough: the rest are reported.
	body, _, _ = postAnonAppraisal(t, app, url.Values{"items": {"Tritanium x 10\nprose, no items here"}})
	mustContain(t, "one good line", body, "65.00")
	if n := appraisalRowCount(t, conn); n != 1 {
		t.Fatalf("one-good-line paste stored %d rows, want 1", n)
	}
}

func TestAppraisalToolAnonymousStoredHistoryAndDelete(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	code, _, header := postAppraise(t, app, nil, url.Values{"items": {"Tritanium x 10"}})
	if code != http.StatusSeeOther {
		t.Fatalf("anonymous appraisal: status %d, want 303", code)
	}
	share := header.Get("Location")
	cookies := headerCookies(header)
	var history *http.Cookie
	for _, c := range cookies {
		if c.Name == "evesynapse-appraisals" {
			history = c
		}
	}
	if history == nil || !history.HttpOnly {
		t.Fatalf("history cookie = %v, want an HttpOnly evesynapse-appraisals cookie", history)
	}

	// The creator sees the result with its delete control;
	// a stranger with the link does not.
	code, body := getWithCookies(t, app, cookies, share)
	if code != http.StatusOK {
		t.Fatalf("creator result: status %d, want 200", code)
	}
	mustContain(t, "creator result", body, "65.00", "Delete this appraisal")
	_, body = getAnon(t, app, share)
	if strings.Contains(body, "Delete this appraisal") {
		t.Error("a stranger's share view offered the delete control")
	}

	// The appraise page lists it from the cookie, with the
	// expiry policy in one sentence.
	_, body = getWithCookies(t, app, cookies, "/market/appraise/")
	mustContain(t, "anonymous history", body, "Your recent appraisals", "65.00",
		// The saved table names each appraisal's hub and basis
		// from its stored snapshot.
		"The Forge • Cost to buy",
		"Appraisals you make while signed out are kept for 180 days after they were last viewed, then deleted.")

	// A forged cookie (the real token, no valid signature)
	// shows no history and cannot delete.
	token := strings.TrimSuffix(strings.TrimPrefix(share, "/market/appraise/s/"), "/")
	forged := []*http.Cookie{{Name: "evesynapse-appraisals", Value: token}}
	_, body = getWithCookies(t, app, forged, "/market/appraise/")
	if strings.Contains(body, "Your recent appraisals") {
		t.Error("a forged history cookie listed appraisals")
	}
	if code, _ := postFormCookies(t, app, forged, share+"delete"); code != http.StatusSeeOther {
		t.Fatalf("forged delete: status %d, want 303", code)
	}
	if code, _ := getAnon(t, app, share); code != http.StatusOK {
		t.Fatalf("share after forged delete: status %d, want 200 (still there)", code)
	}

	// The creator deletes it; the link 404s and the history
	// forgets it.
	if code, _ := postFormCookies(t, app, cookies, share+"delete"); code != http.StatusSeeOther {
		t.Fatalf("creator delete: status %d, want 303", code)
	}
	if code, _ := getAnon(t, app, share); code != http.StatusNotFound {
		t.Fatalf("deleted share: status %d, want 404", code)
	}
	if n := appraisalRowCount(t, conn); n != 0 {
		t.Fatalf("rows after delete = %d, want 0", n)
	}
}

func TestAppraisalToolSignedDeleteAndExpirySweep(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")

	code, _, header := postAppraise(t, app, cookie, url.Values{"items": {"Tritanium x 10"}})
	if code != http.StatusSeeOther {
		t.Fatalf("signed appraisal: status %d, want 303", code)
	}
	loc := header.Get("Location")
	rows, err := q.ListUserAppraisals(ctx, db.ListUserAppraisalsParams{UserID: user.ID, Limit: 20})
	if err != nil || len(rows) != 1 {
		t.Fatalf("saved rows = %v, %v; want one", rows, err)
	}
	share := "/market/appraise/s/" + rows[0].ShareToken + "/"
	del := "/market/appraise/" + strconv.FormatInt(rows[0].ID, 10) + "/delete"

	// Another user cannot delete it.
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create other user: %v", err)
	}
	otherCookie := sessionCookie(t, app, other.ID, fixtureCharB, "Other")
	postFormCookies(t, app, []*http.Cookie{otherCookie}, del)
	if code, _ := getAnon(t, app, share); code != http.StatusOK {
		t.Fatalf("share after foreign delete: status %d, want 200", code)
	}

	// The owner's result view carries the delete control.
	_, body := getWithCookie(t, app, cookie, loc)
	mustContain(t, "owner result", body, "Delete this appraisal")

	// The owner deletes it; the link 404s.
	postFormCookies(t, app, []*http.Cookie{cookie}, del)
	if code, _ := getAnon(t, app, share); code != http.StatusNotFound {
		t.Fatalf("deleted signed share: status %d, want 404", code)
	}

	// The expiry sweep removes only stale anonymous rows.
	ownerID, err := func() (int64, error) {
		u, err := q.CreateUser(ctx)
		return u.ID, err
	}()
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	old := time.Now().UTC().Add(-200 * 24 * time.Hour)
	recent := time.Now().UTC().Add(-10 * 24 * time.Hour)
	insert := func(anon bool, viewed time.Time, token string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, `INSERT INTO user_appraisals
			(user_id, input_text, input_hash, share_token, snapshot, total_value, priced_lines, total_lines, is_anonymous, last_viewed_at)
			VALUES ($1, 'x', 'h', $2, '{}', 1, 1, 1, $3, $4)`, ownerID, token, anon, viewed); err != nil {
			t.Fatalf("insert appraisal: %v", err)
		}
	}
	insert(true, old, strings.Repeat("a", 48))
	insert(true, recent, strings.Repeat("b", 48))
	insert(false, old, strings.Repeat("c", 48))
	n, err := q.DeleteExpiredAnonymousAppraisals(ctx, time.Now().UTC().Add(-180*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("sweep deleted %d rows (%v), want exactly the stale anonymous one", n, err)
	}
	if got := appraisalRowCount(t, conn); got != 2 {
		t.Fatalf("rows after sweep = %d, want the recent anonymous and the signed one", got)
	}
}

func TestAppraisalToolEscapesPastedPayloads(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {
		"Tritanium x 5\n<script>alert(1)</script> x 2\n<img src=x onerror=alert(2)>",
	}})
	for _, raw := range []string{"<script>alert(1)</script>", "<img src=x onerror=alert(2)>"} {
		if strings.Contains(body, raw) {
			t.Errorf("appraisal page rendered pasted payload %q unescaped", raw)
		}
	}
	mustContain(t, "escaped paste", body, "&lt;script&gt;alert(1)&lt;/script&gt;", "32.50")
}

func postAppraiseCookies(t *testing.T, app *Application, cookies []*http.Cookie, form url.Values) (int, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/market/appraise/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header()
}

// withoutHubStrip cuts the hub-comparison pills out of a
// rendered appraisal page, for assertions about the appraisal
// itself rather than the pills' per-hub totals.
func withoutHubStrip(body string) string {
	start := strings.Index(body, `<div class="ap-hubs">`)
	if start < 0 {
		return body
	}
	end := strings.Index(body[start:], "</div>")
	if end < 0 {
		return body
	}
	return body[:start] + body[start+end+len("</div>"):]
}

func TestAppraisalToolPricingBasis(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	now := time.Now().UTC()
	// Domain: Tritanium best sell 10, best buy 8, fresh.
	if _, err := conn.ExecContext(ctx, `INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, best_buy, updated_at)
		VALUES (10000043, 34, 10, 10, 8, 8, $1)`, now.Add(-time.Hour)); err != nil {
		t.Fatalf("seed domain stats: %v", err)
	}

	// Split at Domain is the 9.00 midpoint; at 90% the unit
	// is 8.10, so 100 Tritanium appraise to 810.00 under the
	// Domain split label, with the basis stated on the page.
	body, cookies, share := postAnonAppraisal(t, app, url.Values{
		"items": {"Tritanium x 100"}, "hub": {"10000043"}, "mode": {"split"}, "pct": {"90"},
	})
	mustContain(t, "domain split appraisal", body,
		"810.00", "Halfway between Domain buy and sell", "Priced halfway between buying and selling in Domain at 90%: the cost of buying each line from the sell orders and the instant sale into the buy orders.")

	// The remembered basis (basis cookie) drives a second
	// appraisal that names no basis at all.
	code, header := postAppraiseCookies(t, app, cookies, url.Values{"items": {"Tritanium x 100"}})
	if code != http.StatusSeeOther {
		t.Fatalf("remembered-basis appraisal: status %d, want 303", code)
	}
	_, body = getWithCookies(t, app, headerCookies(header), header.Get("Location"))
	mustContain(t, "remembered basis", body, "810.00", "Halfway between Domain buy and sell")

	// A hub with no stored typical for the type does not
	// borrow The Forge's: Heimatar has no Tritanium row, no
	// estimate and no fallback, so the line is unpriced there.
	body, _, _ = postAnonAppraisal(t, app, url.Values{
		"items": {"Tritanium x 100"}, "hub": {"10000030"}, "mode": {"sell"}, "pct": {"100"},
	})
	mustContain(t, "unpriced at hub", body, "Not priced", "Priced 0 of 1 lines")
	// The hub-comparison strip legitimately prints The
	// Forge's total for these same lines; the appraisal itself
	// must not have used it. Judge the page without the strip.
	if strings.Contains(withoutHubStrip(body), "650.00") {
		t.Error("a Heimatar appraisal silently used The Forge's price")
	}

	// URL parameters pre-select the form for a linked preset.
	code, body = getAnon(t, app, "/market/appraise/?hub=Domain&mode=buy&pct=110")
	if code != http.StatusOK {
		t.Fatalf("preset page: status %d, want 200", code)
	}
	mustHubOptions(t, "preset form", body, "10000043")
	mustContain(t, "preset form", body,
		`<option value="buy" selected>Instant sale</option>`, `value="110"`)

	// Repricing the Domain appraisal at The Forge sell 100%
	// makes a new appraisal beside the original, which keeps
	// its own basis and total.
	req := httptest.NewRequest(http.MethodPost, share+"reprice", strings.NewReader(url.Values{
		"hub": {"10000002"}, "mode": {"sell"}, "pct": {"100"},
	}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reprice: status %d, want 303", rec.Code)
	}
	newShare := rec.Header().Get("Location")
	if newShare == share || !strings.HasPrefix(newShare, "/market/appraise/s/") {
		t.Fatalf("reprice redirect = %q, want a new share page", newShare)
	}
	_, body = getAnon(t, app, newShare)
	mustContain(t, "repriced at forge", body, "650.00", "Our Forge fill buy price")
	_, body = getAnon(t, app, share)
	mustContain(t, "original after reprice", body, "810.00", "Halfway between Domain buy and sell")
	if n := appraisalRowCount(t, conn); n < 3 {
		t.Fatalf("rows = %d, want the originals and the reprice stored separately", n)
	}

	// Buy mode is an instant sale: it walks open buy orders from the
	// highest price down, skipping bids whose min_volume exceeds the
	// remaining quantity or that a trader at the hub cannot use (outside
	// Jita with a range that does not reach Jita 4-4), and
	// reports partial fills plainly.
	if _, err := conn.ExecContext(ctx, `INSERT INTO market_book_orders (region_id, type_id, is_buy_order, rank, price, volume_remain, min_volume, location_id, system_id, order_range, updated_at) VALUES
		(10000002, 34, 1, 1, 9.50, 500, 500, 60003760, 30000142, 'station', $1),
		(10000002, 34, 1, 2, 9.00, 500, 1, 60003466, 30000145, 'station', $1),
		(10000002, 34, 1, 3, 5.20, 60, 1, 60003760, 30000142, 'station', $1),
		(10000002, 34, 1, 4, 4.80, 100, 1, 60003761, 30000142, 'solarsystem', $1)`, now.Add(-10*time.Minute)); err != nil {
		t.Fatalf("seed buy book orders: %v", err)
	}
	// Full fill: 60 * 5.20 + 40 * 4.80 = 504.00.
	body, _, _ = postAnonAppraisal(t, app, url.Values{
		"items": {"Tritanium x 100"}, "hub": {"10000002"}, "mode": {"buy"}, "pct": {"100"},
	})
	mustContain(t, "buy-order depth full fill", body,
		"504.00", `<div class="l-panel ap-card hero" data-ap-card="buy"`, "Walked Forge buy orders", "Filled across 2 buy orders")
	// Partial fill: 60 * 5.20 + 100 * 4.80 = 792.00 across 160 of 200 units, 40 unfilled.
	body, _, _ = postAnonAppraisal(t, app, url.Values{
		"items": {"Tritanium x 200"}, "hub": {"10000002"}, "mode": {"buy"}, "pct": {"100"},
	})
	mustContain(t, "buy-order depth partial fill", body,
		"792.00", "Partial fill: 160 of 200 units filled", "40 unfilled")
}

func TestAppraisalToolReprocessAndVolume(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	now := time.Now().UTC()
	// A fake ore: type 12345 "Test Ore", portion 100, volume
	// 0.1 m3, reprocessing into 700 Tritanium + 300 Pyerite
	// per portion. Direct price 10 sell at The Forge.
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_types (type_id, name) VALUES (12345, 'Test Ore')`)
	exec(`INSERT INTO sde_type_physics (type_id, mass, volume, capacity, portion_size) VALUES (12345, 0, 0.1, 0, 100), (34, 0, 0.01, 0, 0)`)
	exec(`INSERT INTO sde_reprocessing (type_id, material_type_id, quantity) VALUES (12345, 34, 700), (12345, 35, 300)`)
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, updated_at) VALUES (10000002, 12345, 10, 10, 0, $1)`, now.Add(-time.Hour))

	// 250 ore direct: 2,500. Volume 25 m3, 100 ISK/m3.
	body, _, share := postAnonAppraisal(t, app, url.Values{"items": {"Test Ore x 250"}})
	mustContain(t, "ore appraisal", body,
		"2,500.00", "25 m³", "0.1 m³ each", "Total volume 25 m³", "100.00 ISK/m³", "Reprocessing view")

	// At perfect refine: 2 full batches -> 1,400 Tritanium
	// (x6.50) and 600 Pyerite (x9.25 estimate) = 14,650.
	code, body := getAnon(t, app, share+"reprocess")
	if code != http.StatusOK {
		t.Fatalf("reprocess view: status %d, want 200", code)
	}
	mustContain(t, "reprocess view", body,
		"Reprocessing", "Tritanium × 1,400", "Pyerite × 600",
		"14,650.00", "Total reprocess value", "Perfect refine (max skills)",
		"Prune leftover ores below one refine batch", "Only full 100-unit batches reprocess")

	// At 50%: half the yield, 7,325.
	_, body = getAnon(t, app, share+"reprocess?refine=1&rate=50&prune=1")
	mustContain(t, "reprocess at 50%", body, "7,325.00")

	// Below one batch with prune on: pruned, no yield.
	body, _, share2 := postAnonAppraisal(t, app, url.Values{"items": {"Test Ore x 50"}})
	_ = body
	_, body = getAnon(t, app, share2+"reprocess")
	mustContain(t, "pruned ore", body, "Below one refine batch, pruned.", "Total reprocess value")
	if strings.Contains(body, "Tritanium × 350") {
		t.Error("a pruned stack still yielded")
	}
	// With prune off the partial batch counts in proportion:
	// 350 Tritanium x 6.50 + 150 Pyerite x 9.25 = 3,662.50.
	_, body = getAnon(t, app, share2+"reprocess?refine=1&rate=100")
	mustContain(t, "unpruned ore", body, "3,662.50")

	// A non-reprocessable line is listed as such, not dropped.
	body, _, share3 := postAnonAppraisal(t, app, url.Values{"items": {"Rifter x 1"}})
	_ = body
	_, body = getAnon(t, app, share3+"reprocess")
	mustContain(t, "non-reprocessable", body, "Does not reprocess.", "Not reprocessable: Rifter")
}

func TestAppraisalToolMoonScan(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	// 60% Tritanium (6,000 x 6.50) and 40% Pyerite
	// (4,000 x 9.25 estimate) of 10,000 units: 76,000.
	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {"Tritanium 60%\nPyerite 40%"}})
	mustContain(t, "moon scan appraisal", body,
		"76,000.00", "Moon survey: each ore is appraised at its survey share of 10,000 units")
}

func TestAppraisalToolExclusionList(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	// 100 Tritanium minus 40 leaves 60 (390.00); the Pyerite
	// line is untouched, and the subtraction is stated.
	body, _, _ := postAnonAppraisal(t, app, url.Values{
		"items":   {"Tritanium x 100\nPyerite x 10"},
		"exclude": {"Tritanium x 40"},
	})
	mustContain(t, "exclusion appraisal", body,
		"390.00", "Excluded 40 unit(s) from the second list.")
	if strings.Contains(body, "650.00") {
		t.Error("the exclusion was not subtracted from the Tritanium line")
	}

	// Excluding everything leaves no item lines, which is a
	// rejection, not an empty stored appraisal.
	code, body, _ := postAppraise(t, app, nil, url.Values{
		"items": {"Tritanium x 10"}, "exclude": {"Tritanium x 10"},
	})
	if code != http.StatusOK {
		t.Fatalf("exclude-all: status %d, want 200 with an error", code)
	}
	mustContain(t, "exclude-all", body, "no appraisal was saved")
	if n := appraisalRowCount(t, conn); n != 1 {
		t.Fatalf("rows = %d, want only the first appraisal stored", n)
	}
}

func TestAppraisalToolQuantityMultiplier(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	// x3 of 10 Tritanium appraises 30 units: 195.00, stated.
	body, _, _ := postAnonAppraisal(t, app, url.Values{
		"items": {"Tritanium x 10"}, "multiplier": {"3"},
	})
	mustContain(t, "multiplied appraisal", body, "195.00", "Quantities multiplied ×3.")
}

func TestAppraisalToolMultisellExport(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)

	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {"Tritanium x 10\nPyerite x 10"}})
	mustContain(t, "multisell export", body,
		"Copy multi-sell list", "Tritanium 6.50", "Pyerite 9.25",
		// The export lives in the results panel's second tab,
		// beside the itemized tab.
		"Itemized appraisal (2)", `id="ap-panel-multisell"`)
}

func TestAppraisalToolHubComparisonStrip(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, updated_at)
		VALUES (10000043, 34, 10, 10, 8, $1)`, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("seed domain stats: %v", err)
	}

	// The share page prices the same lines at every hub's
	// typical sell in one glance: Forge 650, Domain 1,000,
	// the unswept hubs at no typical (estimate/fallback-free
	// for Tritanium, so 0 of the typical total shows as 0.00
	// only where nothing prices -- here the strip still lists
	// every hub).
	_, _, share := postAnonAppraisal(t, app, url.Values{"items": {"Tritanium x 100"}})
	_, body := getAnon(t, app, share)
	mustContain(t, "hub strip", body,
		"Cost to buy at each hub:", "The Forge <span data-ap-hub-total>650.00 ISK</span>", "Domain <span data-ap-hub-total>1,000.00 ISK</span>",
		"Sinq Laison", "Heimatar", "Metropolis")
	// The pills are the strip as re-price controls: each posts
	// its hub to the appraisal's re-price path, the current hub
	// is marked, and each total carries its delta against The
	// Forge (Domain's 1,000 against 650 is +53.8%; the plus
	// renders as an HTML entity in the source).
	mustContain(t, "hub pills", body,
		`name="hub" value="10000043"`, `class="ap-hub on"`,
		`ap-hub-delta">(&#43;53.8%)`)
}

func TestAppraisalToolHubStripPricesCopiesAsCopies(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	if _, err := q.UpsertMarketBlueprintPrices(ctx, db.UpsertMarketBlueprintPricesParams{
		TypeIds: []int64{7001}, IsCopies: []bool{true}, Runs: []int32{5},
		Mes: []int16{-1}, Tes: []int16{-1}, Prices: []float64{42_000},
		Samples: []int64{12}, Evidences: []string{"ask_only"},
		ComputedAts: []time.Time{time.Now().UTC().Add(-time.Hour)},
	}); err != nil {
		t.Fatalf("seed copy median: %v", err)
	}

	// The strip's Forge cell totals the copy at its median,
	// never at the original's 1,000,000 typical.
	_, _, share := postAnonAppraisal(t, app, url.Values{"items": {"Rifter Blueprint (BPC, ME 10, TE 20, 5 runs)"}})
	_, body := getAnon(t, app, share)
	mustContain(t, "hub strip copy", body, "The Forge <span data-ap-hub-total>42,000.00 ISK</span>")

	// A copy with no median stays unpriced in every cell:
	// its original's typical appears nowhere on the page.
	_, _, share = postAnonAppraisal(t, app, url.Values{"items": {"Rifter Blueprint (BPC, ME 10, TE 20, 9 runs)"}})
	_, body = getAnon(t, app, share)
	if strings.Contains(body, "1,000,000.00") {
		t.Error("hub strip priced a copy with no median at its original's typical")
	}
}

func TestPublicFitEscapesUserText(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedFitUniverse(t, func(stmt string) error {
		_, err := conn.ExecContext(ctx, stmt)
		return err
	})
	now := time.Now().UTC()
	payload := `<script>alert(1)</script>`
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: payload, ShipTypeID: 1001, IsPublic: true,
		CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"` + payload + `","shipTypeId":1001,"description":"<img src=x onerror=alert(2)>","tags":["<b>tag</b>"],` +
			`"items":[{"typeId":3001,"qty":1}]}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}
	app.refreshPublicFitPages(ctx)
	code, body := getSwapPage(t, app, nil, publicFitsPath+"fit/"+strconv.FormatInt(row.ID, 10)+"/")
	if code != http.StatusOK {
		t.Fatalf("public fit page: status %d, want 200", code)
	}
	for _, raw := range []string{"<script>alert(1)</script>", "<img src=x onerror=alert(2)>", "<b>tag</b>"} {
		if strings.Contains(body, raw) {
			t.Errorf("public fit page rendered user text %q unescaped", raw)
		}
	}
	mustContain(t, "escaped fit page", body, "&lt;script&gt;alert(1)&lt;/script&gt;")
}

// PLEX trades only on ESI's global market, so its stored
// stat lives at the global region and no hub carries a row:
// an appraisal at The Forge still prices it -- from the
// global book, worded as the global market's price, with
// the instant sale total following the same rule.
func TestAppraisalToolGlobalMarketPLEX(t *testing.T) {
	tr := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedAppraisalTool(t, conn, q)
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_types (type_id, name) VALUES (44992, 'PLEX')`)
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, best_buy, updated_at) VALUES (19000001, 44992, 5000000, 5000000, 4900000, 4900000, $1)`, now.Add(-time.Hour))

	body, _, _ := postAnonAppraisal(t, app, url.Values{"items": {"PLEX x 10"}})
	mustContain(t, "PLEX appraisal", body,
		"Priced 1 of 1 lines",
		"50,000,000.00", // 10 x the global best sell
		"49,000,000.00", // 10 x the global best buy
		"Our global PLEX market fill buy price",
		"priced from the global PLEX market",
		"100% from our own sweeps",
	)
	if strings.Contains(body, "Our Forge fill buy price") {
		t.Error("PLEX line worded as a Forge typical; its book is the global market's")
	}
	if strings.Contains(body, "The Forge typical verified") {
		t.Error("coverage credits The Forge for a global-market price")
	}
	if strings.Contains(body, "No typical buys on the priced lines") {
		t.Error("PLEX buy total missing: typical buys did not follow the global rule")
	}
	if tr.calls.Load() != 0 {
		t.Errorf("the appraisal page reached the network %d times; stored reads only", tr.calls.Load())
	}
}
