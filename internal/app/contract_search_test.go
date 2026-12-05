package app

// The public contract search + detail pages and the View in
// game handler (contracts module, search.go): anonymous
// stored reads, both-direction contents search, blueprint and
// deal filters, courier privacy, auction bids, and the
// scope present/absent paths for openwindow.

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pricing"
)

// openWindowTransport records the requests the app makes and
// answers openwindow the way ESI does (204, no body).
type openWindowTransport struct {
	mu    sync.Mutex
	paths []string
}

func (tr *openWindowTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.mu.Lock()
	tr.paths = append(tr.paths, req.Method+" "+req.URL.Path+"?"+req.URL.RawQuery)
	tr.mu.Unlock()
	if strings.HasPrefix(req.URL.Path, "/ui/openwindow/") {
		return &http.Response{StatusCode: 204, Body: http.NoBody, Header: make(http.Header)}, nil
	}
	return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
}

func (tr *openWindowTransport) sawOpenWindow() bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, p := range tr.paths {
		if strings.Contains(p, "/ui/openwindow/contract/") {
			return true
		}
	}
	return false
}

// seedContractCorpus stores a small public corpus directly:
// the pages read stored rows, so the sweep is not under test
// here (PR 1 covers it). Issuer names are primed into the ESI
// name cache the way the startup entity_names load does it.
func seedContractCorpus(t *testing.T, app *Application, conn *sql.DB) {
	app.esi.PrimeName(esi.NameCharacter, 9001, "Issuer One")
	app.esi.PrimeName(esi.NameCorporation, 9801, "Issuer Corp")
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge'), (10000001, 'Domain')`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id) VALUES (30000142, 'Jita', 10000002), (30000144, 'Urlen', 10000002)`)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Jita IV - Moon 4 - Caldari Navy Assembly Plant', 30000142), (60003761, 'Urlen - Test Station', 30000144)`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES (34, 'Tritanium'), (35, 'Pyerite'), (9999, 'Test Blueprint')`)
	exec(`INSERT INTO entity_names (kind, id, name) VALUES ('character', 9001, 'Issuer One'), ('corporation', 9801, 'Issuer Corp')`)

	contract := func(id int64, typ, title string, price, buyout, reward, collateral, volume float64,
		startLoc, endLoc int64, state string) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, $2, 9001, 9801, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 1, $13, 1, $11, $11)`,
			id, typ, title, price, buyout, reward, collateral, volume, startLoc, endLoc,
			now.Add(-time.Hour), now.Add(7*24*time.Hour), state)
	}
	item := func(rec, contractID, typeID, qty int64, included bool) {
		t.Helper()
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
			VALUES ($1, $2, $3, $4, $5)`, rec, contractID, typeID, qty, included)
	}
	appraise := func(contractID int64, offered, want float64, priced, total int64, ratio sql.NullFloat64, mix string) {
		t.Helper()
		ev := ""
		if ratio.Valid {
			ev = "order_book"
		}
		exec(`UPDATE pub_contracts SET offered_value=$2, want_value=$3, priced_lines=$4, total_lines=$5,
			deal_ratio=$6, deal_evidence=$7, tier_mix=$8, priced_at=$9 WHERE contract_id=$1`,
			contractID, offered, want, priced, total, ratio, ev, mix, now)
	}
	priceLine := func(rec int64, unit, line float64, tier string) {
		t.Helper()
		exec(`UPDATE pub_contract_items SET unit_price=$2, line_value=$3, price_tier=$4, price_asof=$5 WHERE record_id=$1`,
			rec, unit, line, tier, now)
	}

	// A: a fully priced exchange at exactly 85% of value.
	contract(7001, "item_exchange", "Cheap Tritanium", 850, 0, 0, 0, 0, 60003760, 0, "stored")
	item(1, 7001, 34, 10, true)
	priceLine(1, 100, 1000, "typical")
	appraise(7001, 1000, 0, 1, 1, sql.NullFloat64{Float64: 0.85, Valid: true}, "typical:1")

	// B: wants Tritanium, offers Pyerite.
	contract(7002, "item_exchange", "Swap Meet", 0, 0, 0, 0, 0, 60003760, 0, "stored")
	item(2, 7002, 35, 5, true)
	item(3, 7002, 34, 100, false)
	priceLine(3, 100, 10000, "typical")
	appraise(7002, 0, 10000, 0, 1, sql.NullFloat64{}, "typical:1")

	// C: a courier; cargo private by design.
	contract(7003, "courier", "Move My Stuff", 0, 0, 5000000, 100000, 1000, 60003760, 60003761, "private")

	// D: an auction with two bids.
	contract(7004, "auction", "Rare Relic", 100, 2000, 0, 0, 0, 60003760, 0, "stored")
	item(4, 7004, 35, 1, true)
	exec(`INSERT INTO pub_contract_bids (bid_id, contract_id, amount, date_bid) VALUES (1, 7004, 500, $1), (2, 7004, 700, $2)`,
		now.Add(-2*time.Hour), now.Add(-time.Hour))

	// E1/E2: a BPO listing and a BPC listing.
	contract(7005, "item_exchange", "Original For Sale", 5000, 0, 0, 0, 0, 60003760, 0, "stored")
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included,
		is_blueprint_copy, material_efficiency, time_efficiency) VALUES (5, 7005, 9999, 1, true, false, 10, 20)`)
	contract(7006, "item_exchange", "Copy For Sale", 500, 0, 0, 0, 0, 60003760, 0, "stored")
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included,
		is_blueprint_copy, runs, material_efficiency, time_efficiency) VALUES (6, 7006, 9999, 1, true, true, 5, 5, 10)`)

	// G: a partially priced exchange: cheap, but no deal flag
	// may ever hang off half an appraisal.
	contract(7007, "item_exchange", "Half Known", 10, 0, 0, 0, 0, 60003760, 0, "stored")
	item(7, 7007, 34, 1, true)
	item(8, 7007, 35, 1, true)
	priceLine(7, 100, 100, "typical")
	appraise(7007, 100, 0, 1, 2, sql.NullFloat64{}, "typical:1")
}

func getAnon(t *testing.T, app *Application, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, string(body)
}

func TestContractSearchPages(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	code, body := getAnon(t, app, "/contracts/search/")
	if code != 200 {
		t.Fatalf("anonymous search: status %d, want 200", code)
	}
	mustContain(t, "/contracts/search/", body,
		"Cheap Tritanium", "Swap Meet", "Move My Stuff", "Rare Relic", "Half Known")

	// Contents search runs in both directions.
	_, body = getAnon(t, app, "/contracts/search/?q_item=Tritanium&item_dir=wanted")
	mustContain(t, "wanted search", body, "Swap Meet")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("wanted-side search must not match contracts merely offering the item")
	}
	_, body = getAnon(t, app, "/contracts/search/?q_item=Tritanium&item_dir=offered")
	mustContain(t, "offered search", body, "Cheap Tritanium")
	if strings.Contains(body, "Swap Meet") {
		t.Error("offered-side search must not match contracts merely wanting the item")
	}

	// Deals only: the full-coverage 85% contract, never the
	// partially priced one.
	_, body = getAnon(t, app, "/contracts/search/?deals=1")
	mustContain(t, "deals search", body, "Cheap Tritanium")
	if strings.Contains(body, "Half Known") {
		t.Error("a partially priced contract must never appear under deals only")
	}

	// Blueprint filters.
	_, body = getAnon(t, app, "/contracts/search/?bp=bpo&me_min=10")
	mustContain(t, "bpo search", body, "Original For Sale", "▦ BPO")
	if strings.Contains(body, "Copy For Sale") {
		t.Error("BPO filter matched a copy")
	}
	_, body = getAnon(t, app, "/contracts/search/?bp=bpc&runs_min=3")
	mustContain(t, "bpc search", body, "Copy For Sale", "▦ BPC")
	if strings.Contains(body, "Original For Sale") {
		t.Error("BPC filter matched an original")
	}

	// Courier type filter.
	_, body = getAnon(t, app, "/contracts/search/?type=courier")
	mustContain(t, "courier search", body, "Move My Stuff")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("courier filter matched an exchange")
	}
}

func TestContractDetailPages(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	code, body := getAnon(t, app, "/contracts/search/7001/")
	if code != 200 {
		t.Fatalf("anonymous detail: status %d, want 200", code)
	}
	mustContain(t, "detail 7001", body,
		"Cheap Tritanium", "Tritanium", "Retired Forge typical sell (old appraisal)",
		"Asking 85% of what the items cost to buy now", "Issuer One", "Issuer Corp")

	// The courier page shows the route and the economics, and
	// says plainly why there is no contents list.
	code, body = getAnon(t, app, "/contracts/search/7003/")
	if code != 200 {
		t.Fatalf("courier detail: status %d, want 200", code)
	}
	mustContain(t, "detail 7003", body,
		"Move My Stuff", "Urlen - Test Station", "private")
	if strings.Contains(body, "<h3>Offered</h3>") {
		t.Error("courier detail must not render a contents section")
	}

	// The auction page lists its bids, top first.
	_, body = getAnon(t, app, "/contracts/search/7004/")
	mustContain(t, "detail 7004", body, "Top bid", "700.00 ISK")
	if strings.Index(body, "700.00 ISK") > strings.Index(body, "500.00 ISK") {
		t.Error("bids should list the top bid before the lower one")
	}

	// A contract outside the corpus is a clean 404.
	if code, _ := getAnon(t, app, "/contracts/search/999999/"); code != 404 {
		t.Errorf("unknown contract: status %d, want 404", code)
	}

	// Over-asking phrasing: past 100% of value the detail
	// note names the excess instead of a share over the
	// whole. (The 85% "of value" wording is pinned above.)
	// The results row carries no asking-framing note at
	// all after the redesign, value, coverage and a
	// positive spread are its whole vocabulary.
	if _, err := conn.ExecContext(context.Background(),
		`UPDATE pub_contracts SET deal_ratio=1.54 WHERE contract_id=7001`); err != nil {
		t.Fatalf("re-ratio 7001: %v", err)
	}
	_, body = getAnon(t, app, "/contracts/search/")
	if strings.Contains(body, "asking 54% above value") || strings.Contains(body, "asking 154% of value") {
		t.Error("the results row still frames the ask against value")
	}
	_, body = getAnon(t, app, "/contracts/search/7001/")
	mustContain(t, "detail above value", body, "Asking 54% above what the items cost to buy now")
}

// TestOpenContractInGame covers the View in game handler:
// anonymous readers bounce off auth, a character whose grant
// predates the scope gets the sign-in-again path with no ESI
// call, and a scoped character's click reaches ESI.
func TestOpenContractInGame(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)
	ctx := context.Background()

	// Anonymous: RequireAuth stops the POST before any ESI call.
	req := httptest.NewRequest(http.MethodPost, "/ui/openwindow/contract/7001", nil)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code == 200 {
		t.Error("anonymous openwindow POST must not succeed")
	}
	if tr.sawOpenWindow() {
		t.Fatal("anonymous POST reached ESI")
	}

	mkUser := func(characterID int64, scopes string) (*http.Cookie, string) {
		t.Helper()
		user, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatalf("create user: %v", err)
		}
		name := "Pilot " + strings.TrimSpace(strings.Split(scopes, " ")[0])
		if _, err := q.UpsertCharacter(ctx, db.UpsertCharacterParams{
			CharacterID: characterID, UserID: user.ID, Name: name,
			AccessToken: "fixture", RefreshToken: "fixture",
			TokenExpiry: mustNullTime("2999-01-01T00:00:00Z"),
			Scopes:      scopes, LinkState: "ok",
		}); err != nil {
			t.Fatalf("seed character: %v", err)
		}
		return sessionCookie(t, app, user.ID, characterID, name), name
	}
	post := func(cookie *http.Cookie) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/ui/openwindow/contract/7001", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec.Code
	}

	// Grant predates the scope: redirect back, no ESI call, and
	// the detail page says to sign in again.
	oldCookie, _ := mkUser(9101, "esi-contracts.read_character_contracts.v1")
	if code := post(oldCookie); code != http.StatusSeeOther {
		t.Errorf("pre-scope POST: status %d, want 303 back to the contract", code)
	}
	if tr.sawOpenWindow() {
		t.Fatal("pre-scope character reached ESI")
	}
	code, body := getPage(t, app, oldCookie, "/contracts/search/7001/")
	if code != 200 {
		t.Fatalf("detail for pre-scope user: status %d", code)
	}
	mustContain(t, "pre-scope detail", body,
		"were linked before EveSynapse could open contracts in the game", "Sign in again")

	// Scoped character: the click reaches ESI's openwindow.
	newCookie, _ := mkUser(9102, "esi-contracts.read_character_contracts.v1 esi-ui.open_window.v1")
	if code := post(newCookie); code != http.StatusSeeOther {
		t.Errorf("scoped POST: status %d, want 303 back to the contract", code)
	}
	if !tr.sawOpenWindow() {
		t.Error("scoped character's POST never reached ESI openwindow")
	}
}

// TestContractSearchRowSpreadCountsWants pins the search
// row's spread to the same effective cost the deal ratio
// judges: the ask plus the valued wanted side. A row whose
// wants wash out the value shows no spread, and a row with
// an unpriced want shows none either; neither reads as the
// ask-only +900.
func TestContractSearchRowSpreadCountsWants(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id) VALUES (30000142, 'Jita', 10000002)`)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Jita IV - Moon 4 - Caldari Navy Assembly Plant', 30000142)`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES (34, 'Tritanium'), (35, 'Pyerite')`)

	contract := func(id int64, title string, price float64) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, 'item_exchange', 9001, 9801, $2, $3, 0, 0, 0, 0, 60003760, 0, $4, $5, 1, 'stored', 1, $4, $4)`,
			id, title, price, now.Add(-time.Hour), now.Add(7*24*time.Hour))
	}
	stamp := func(rec, contractID, typeID, qty int64, included bool, unit, line float64, tier string) {
		t.Helper()
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included,
			unit_price, line_value, price_tier, price_asof)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			rec, contractID, typeID, qty, included, unit, line, tier, now)
	}
	appraise := func(contractID int64, offered, want float64, ratio sql.NullFloat64) {
		t.Helper()
		ev := ""
		if ratio.Valid {
			ev = "order_book"
		}
		exec(`UPDATE pub_contracts SET offered_value=$2, want_value=$3, priced_lines=1, total_lines=1,
			deal_ratio=$4, deal_evidence=$5, tier_mix='typical:2', priced_at=$6 WHERE contract_id=$1`,
			contractID, offered, want, ratio, ev, now)
	}

	// Offered 1000, ask 100, wants worth 500: the spread is
	// over the 600 the buyer hands over, not the 100 ask.
	contract(8001, "Wants Counted", 100)
	stamp(1, 8001, 34, 10, true, 100, 1000, "typical")
	stamp(2, 8001, 35, 5, false, 100, 500, "typical")
	appraise(8001, 1000, 500, sql.NullFloat64{Float64: 0.6, Valid: true})

	// Offered 1000, ask 100, wants worth 900: cost equals
	// value, so there is no spread to show.
	contract(8002, "Wants Wash", 100)
	stamp(3, 8002, 34, 10, true, 100, 1000, "typical")
	stamp(4, 8002, 35, 9, false, 100, 900, "typical")
	appraise(8002, 1000, 900, sql.NullFloat64{Float64: 1.0, Valid: true})

	// Offered 1000, ask 100, and a want nobody could price:
	// the true cost is unknowable, so no spread poses as one.
	contract(8003, "Wants Unpriced", 100)
	stamp(5, 8003, 34, 10, true, 100, 1000, "typical")
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
		VALUES (6, 8003, 35, 5, false)`)
	appraise(8003, 1000, 0, sql.NullFloat64{})

	code, body := getAnon(t, app, "/contracts/search/")
	if code != 200 {
		t.Fatalf("anonymous search: status %d, want 200", code)
	}
	// (The template escapes the spread's leading + as &#43;.)
	mustContain(t, "wants spread", body,
		"Wants Counted", "Wants Wash", "Wants Unpriced", "&#43;400 ISK spread")
	if strings.Contains(body, "&#43;900.00 ISK spread") {
		t.Error("a wanted side was left out of a row's cost: price-only +900 spread still shows")
	}
}

// TestContractDealEvidenceGating pins weakest-evidence Deal vs Estimated deal
// gating across appraisal storage, automatic backfill of empty deal_evidence,
// the default Deals filter, search rows, and contract detail pages.
func TestContractDealEvidenceGating(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, q := buildCorpTestApp(t, tr)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}

	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id) VALUES (30000142, 'Jita', 10000002)`)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Jita IV - Moon 4 - Caldari Navy Assembly Plant', 30000142)`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES
		(34, 'Tritanium'),
		(28606, 'Confirmed Hull'),
		(28607, 'Vanished Hull'),
		(28608, 'Listed Hull'),
		(28609, 'Build Cost Hull'),
		(17481, 'Procurer Blueprint')`)

	seedItemPrice := func(typeID int64, price float64, conf, src string) {
		t.Helper()
		exec(`INSERT INTO market_item_prices (
			region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
			h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
			sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at
		) VALUES (10000002, $1, $2, $3, $3, $2, $3, $3, $2, $3, 0.5, 1, 1, 5, 5, 10, $4, $5, $6)`,
			typeID, price*0.9, price, conf, src, now)
	}
	seedItemPrice(34, 100, pricing.ConfidenceHigh, pricing.SourceRegionMicrostructure)
	seedItemPrice(28606, 1000, pricing.ConfidenceFallback, pricing.SourceContractHistory)
	seedItemPrice(28607, 1000, pricing.ConfidenceFallback, pricing.SourceContractHistory)
	seedItemPrice(28608, 1000, pricing.ConfidenceFallback, pricing.SourceContractHistory)
	seedItemPrice(28609, 1000, pricing.ConfidenceFallback, pricing.SourceBuildCost)

	exec(`INSERT INTO true_values (type_id, build_cost, est_sell, sell_samples, sell_source, computed_at, profile_version) VALUES
		(28606, 0, 1000, 4, 'fulfilled', $1, $2),
		(28607, 0, 1000, 6, 'vanished', $1, $2),
		(28608, 0, 1000, 8, 'listing', $1, $2)`, now, trueValueProfileVersion)

	if _, err := q.UpsertMarketBlueprintPrices(ctx, db.UpsertMarketBlueprintPricesParams{
		TypeIds: []int64{17481}, IsCopies: []bool{true}, Runs: []int32{10},
		Mes: []int16{-1}, Tes: []int16{-1}, Prices: []float64{1000},
		Samples: []int64{8}, Evidences: []string{pricing.EvidenceAskOnly},
		ComputedAts: []time.Time{now},
	}); err != nil {
		t.Fatalf("seed blueprint price: %v", err)
	}

	// Verify GetItemPrices populates Evidence accurately across all item tiers.
	gotPrices, err := app.GetItemPrices(ctx, 10000002, []int64{34, 28606, 28607, 28608, 28609})
	if err != nil {
		t.Fatalf("GetItemPrices: %v", err)
	}
	for typeID, wantEv := range map[int64]string{
		34:    pricing.EvidenceOrderBook,
		28606: pricing.EvidenceConfirmedSale,
		28607: pricing.EvidenceLikelySale,
		28608: pricing.EvidenceAskOnly,
		28609: pricing.EvidenceEstimate,
	} {
		if got := gotPrices[typeID].Evidence; got != wantEv {
			t.Errorf("GetItemPrices[%d].Evidence = %q, want %q", typeID, got, wantEv)
		}
	}

	contract := func(id int64, title string, price float64) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, 'item_exchange', 9001, 9801, $2, $3, 0, 0, 0, 0, 60003760, 0, $4, $5, 1, 'stored', 1, $4, $4)`,
			id, title, price, now.Add(-time.Hour), now.Add(7*24*time.Hour))
	}
	item := func(rec, contractID, typeID, qty int64, included, isCopy bool, runs any) {
		t.Helper()
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included, is_blueprint_copy, runs)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, rec, contractID, typeID, qty, included, isCopy, runs)
	}

	contract(9101, "Strong Order Book", 700)
	item(101, 9101, 34, 10, true, false, nil)

	contract(9102, "Strong Confirmed Sale", 700)
	item(102, 9102, 28606, 1, true, false, nil)

	contract(9103, "Strong Likely Sale", 700)
	item(103, 9103, 28607, 1, true, false, nil)

	contract(9104, "Weak Ask Only BP", 700)
	item(104, 9104, 17481, 1, true, true, int64(10))

	contract(9105, "Weak Estimate Runs", 500)
	item(105, 9105, 17481, 1, true, true, int64(7))

	contract(9106, "Weak Build Cost", 700)
	item(106, 9106, 28609, 1, true, false, nil)

	// Mixed contract: strong order-book line plus ask-only line -> weakest wins (ask_only).
	contract(9107, "Mixed Weakest Wins", 1050)
	item(107, 9107, 34, 5, true, false, nil)
	item(108, 9107, 28608, 1, true, false, nil)

	// A deal appraised before schema 212: no evidence, its stamp moved
	// back past the refresh age by the step, so the pass reprices it.
	contract(9108, "Backfill Empty Evidence", 700)
	item(109, 9108, 34, 10, true, false, nil)
	exec(`UPDATE pub_contracts SET offered_value=1000, offered_cost=1000, offered_buy=900,
		priced_lines=1, total_lines=1, deal_ratio=0.70, deal_evidence='', priced_at=$2 WHERE contract_id=$1`,
		9108, now.Add(-5*time.Hour))

	// An abyssal module alone, valued 1000 by the abyssal model: abyssal
	// deals stay deals.
	contract(9109, "Abyssal Deal", 700)
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, item_id, quantity, is_included, is_blueprint_copy)
		VALUES (110, 9109, 60001, 900109, 1, true, false)`)
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats, est_value, est_low, est_high,
		est_basis, est_scope, est_comps, premium_mult, cap_attribute_id, cap_kind, scored_at)
		VALUES (900109, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'test_damage_thing', 0.5, '{}', '[]',
		1000, 900, 1100, 'corpus', 'module', 8, 1, 0, '', $1)`, now)

	if n := app.appraisePublicContractsWithin(ctx, 10*time.Second); n != 9 {
		t.Fatalf("appraised %d contracts, want 9", n)
	}

	for id, wantEv := range map[int64]string{
		9101: pricing.EvidenceOrderBook,
		9102: pricing.EvidenceConfirmedSale,
		9103: pricing.EvidenceLikelySale,
		9104: pricing.EvidenceAskOnly,
		9105: pricing.EvidenceEstimate,
		9106: pricing.EvidenceEstimate,
		9107: pricing.EvidenceAskOnly,
		9108: pricing.EvidenceOrderBook,
		9109: pricing.DealEvidenceAbyssal,
	} {
		c, err := q.GetPublicContract(ctx, id)
		if err != nil {
			t.Fatalf("GetPublicContract(%d): %v", id, err)
		}
		if c.DealEvidence != wantEv {
			t.Errorf("contract %d deal_evidence = %q, want %q", id, c.DealEvidence, wantEv)
		}
	}

	// Default Deals filter includes only strong-evidence deals.
	_, dealsBody := getAnon(t, app, "/contracts/search/?deals=1")
	mustContain(t, "deals=1 strong", dealsBody,
		"Strong Order Book", "Strong Confirmed Sale", "Strong Likely Sale", "Backfill Empty Evidence", "Abyssal Deal")
	for _, excluded := range []string{"Weak Ask Only BP", "Weak Estimate Runs", "Weak Build Cost", "Mixed Weakest Wins"} {
		if strings.Contains(dealsBody, excluded) {
			t.Errorf("deals=1 must exclude weak-evidence contract %q", excluded)
		}
	}

	// Unfiltered search shows Deal for strong evidence and Estimated deal for weak evidence.
	_, allBody := getAnon(t, app, "/contracts/search/")
	mustContain(t, "search badges", allBody,
		`<span class="cs-deal">↗ Deal -30%</span>`,
		`<span class="cs-deal-est" title="Valued from contract asks">Estimated deal -30%</span>`,
		`<span class="cs-deal-est" title="Valued from estimates">Estimated deal -30%</span>`)

	// Contract detail pages distinguish strong deals from estimated deals.
	_, strongDetail := getAnon(t, app, "/contracts/search/9101/")
	mustContain(t, "strong detail", strongDetail, `<span class="cd-dealbadge">Asking 70% of what the items cost to buy now</span>`)

	_, askDetail := getAnon(t, app, "/contracts/search/9104/")
	mustContain(t, "ask detail", askDetail,
		`<span class="cd-estbadge" title="Valued from contract asks">Estimated deal</span>`,
		`Valued from contract asks.`)

	_, estDetail := getAnon(t, app, "/contracts/search/9105/")
	mustContain(t, "est detail", estDetail,
		`<span class="cd-estbadge" title="Valued from estimates">Estimated deal</span>`,
		`Valued from estimates.`)

	_, mixedDetail := getAnon(t, app, "/contracts/search/9107/")
	mustContain(t, "mixed detail", mixedDetail,
		`<span class="cd-estbadge" title="Valued from contract asks">Estimated deal</span>`,
		`Valued from contract asks.`)
}
