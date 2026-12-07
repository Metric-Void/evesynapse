package app

// The contract search redesign's server-side behavior:
// the buyout cap (not floor), the price window testing the
// figure each row shows, courier-drawer gating, the roll
// quality preset and position floor, the net-spread sort,
// active-filter chips and drawer state, and the inline
// expansion panel fragment.

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"
)

func TestContractSearchBuyoutCap(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// The auction's 2,000 ISK buyout breaks a 1,000 cap;
	// contracts with no buyout pass any cap.
	_, body := getAnon(t, app, "/contracts/search/?buyout_max=1000")
	mustContain(t, "buyout cap pass", body, "Cheap Tritanium")
	if strings.Contains(body, "Rare Relic") {
		t.Error("buyout cap 1000 matched a 2000 buyout")
	}
	_, body = getAnon(t, app, "/contracts/search/?buyout_max=2500")
	mustContain(t, "buyout cap 2500", body, "Rare Relic")
}

func TestContractSearchPriceWindowUsesRowFigure(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// The courier's price figure is its 5,000,000 reward:
	// a 1m floor keeps it and drops every cheap exchange.
	_, body := getAnon(t, app, "/contracts/search/?price_min=1000000")
	mustContain(t, "price floor on reward", body, "Move My Stuff")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("price floor 1m matched an 850 ISK exchange")
	}
	_, body = getAnon(t, app, "/contracts/search/?price_min=6000000")
	if strings.Contains(body, "Move My Stuff") {
		t.Error("price floor 6m matched a 5m reward")
	}
}

func TestContractSearchCourierFiltersGateToCouriers(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// Any courier-drawer filter narrows to couriers alone.
	_, body := getAnon(t, app, "/contracts/search/?volume_min=500")
	mustContain(t, "courier volume gate", body, "Move My Stuff")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("a courier filter matched an exchange contract")
	}
	_, body = getAnon(t, app, "/contracts/search/?volume_min=2000")
	if strings.Contains(body, "Move My Stuff") {
		t.Error("volume floor 2000 matched a 1000 m3 courier")
	}
}

func TestContractSearchMarginSort(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// Net spread: 7001 spreads 150 (1000 value, 850 ask),
	// 7007 spreads 90 (100 value, 10 ask).
	_, body := getAnon(t, app, "/contracts/search/?sort=margin_desc")
	i, j := strings.Index(body, "Cheap Tritanium"), strings.Index(body, "Half Known")
	if i < 0 || j < 0 || i > j {
		t.Error("margin sort should rank the 150 ISK spread above the 90 ISK spread")
	}
}

func TestContractSearchChipsAndDrawerState(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	_, body := getAnon(t, app, "/contracts/search/?me_min=10&spec=blueprints")
	mustContain(t, "chips and drawer", body,
		"Min ME: 10", "Reset Blueprint Filters",
		"Reset Abyssal Filters", "Reset Courier Filters",
		"Abyssal mutaplasmid roll &amp; valuation filters",
		"Courier logistic &amp; hauling filters")
	// The blueprints drawer renders open, the others closed.
	if !strings.Contains(body, `<section class="cs-drawer" data-drawer-panel="blueprints">`) {
		t.Error("blueprints drawer should render open")
	}
	if !strings.Contains(body, `<section class="cs-drawer" data-drawer-panel="abyssal" hidden>`) {
		t.Error("abyssal drawer should render closed")
	}
	// The chip removes just its own filter, keeping the rest.
	if !strings.Contains(body, `href="/contracts/search/?spec=blueprints"`) {
		t.Error("the ME chip should link to the search without me_min")
	}
	// The active drawer is derivable without the spec param.
	_, body = getAnon(t, app, "/contracts/search/?me_min=10")
	if !strings.Contains(body, `<section class="cs-drawer" data-drawer-panel="blueprints">`) {
		t.Error("an active blueprint filter should open the blueprints drawer")
	}
}

func TestContractSearchRollPositionAndQuality(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedAbyssalPage(t, conn)

	// The seed item's primary roll (damage, weight 1.0) sits
	// at the 80th percentile; the CPU penalty roll does not
	// count as a position.
	_, body := getAnon(t, app, "/contracts/search/?pos_min=70")
	mustContain(t, "position floor 70", body, "Bricked But Pretty")
	_, body = getAnon(t, app, "/contracts/search/?pos_min=85")
	if strings.Contains(body, "Bricked But Pretty") {
		t.Error("position floor 85 matched a primary roll at 80")
	}
	// The quality preset is a score floor: the 45-score item
	// fails both presets, and an unknown preset is ignored.
	_, body = getAnon(t, app, "/contracts/search/?quality=75")
	if strings.Contains(body, "Bricked But Pretty") {
		t.Error("quality 75 matched a 45 roll score")
	}
	_, body = getAnon(t, app, "/contracts/search/?quality=40")
	mustContain(t, "unknown quality ignored", body, "Bricked But Pretty")
	// The row pill carries the score and position figures.
	_, body = getAnon(t, app, "/contracts/search/")
	mustContain(t, "row abyssal pill", body, "Roll Score: 45/100", "<span>Top 20%</span>")
}

func TestContractSearchStructure(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// The structured zones: the control band's segmented
	// type selector and deals box, the specs band, and the
	// results in their own section.
	_, body := getAnon(t, app, "/contracts/search/?deals=1&spec=couriers")
	mustContain(t, "search structure", body,
		`<div class="seg cs-types"`,
		`<label class="box cs-deals">`,
		`<div class="band cs-specs">`,
		`<section class="box cs-results">`,
		`class="cs-region-search"`)
	// Four equal filter boxes, one per territory.
	if n := strings.Count(body, `<div class="box cs-fbox">`); n != 4 {
		t.Errorf("filter boxes: got %d, want 4", n)
	}
	// Every filter field survives the restructure.
	for _, name := range []string{
		"q_item", "item_dir", "type", "deals", "region", "place",
		"price_min", "price_max", "buyout_max", "q_title", "q_issuer",
		"for_corp", "issued_hrs", "expiring_hrs", "sort", "place_end",
	} {
		if !strings.Contains(body, `name="`+name+`"`) {
			t.Errorf("field %q missing after restructure", name)
		}
	}
	// The page title is the styled h1 every other page
	// renders, not bare text in the page head.
	mustContain(t, "styled page title", body,
		`<h1><span class="gt">Public contracts</span></h1>`)
	// The quick hunts sit in the intro row, each chip
	// carrying its glyph (the flame shown here).
	mustContain(t, "intro hunts", body,
		`<div class="cs-intro">`,
		`<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M12 2c1 4-3 5-3 8`)
	// The open spec tab carries its icon, and the result
	// rows render inside the results section.
	if !strings.Contains(body, `data-drawer-tab="couriers" aria-expanded="true"><svg`) {
		t.Error("the open courier tab should carry its icon")
	}
	// The results render as one table inside the results
	// section, its five columns headed per the redesign,
	// and the content lines carry no item icons.
	_, plain := getAnon(t, app, "/contracts/search/")
	mustContain(t, "results table", plain,
		`<table class="cs-table" data-nosort data-cards="off">`,
		`<th>Contract</th>`, `<th>Contents &amp; Specs</th>`,
		`<th><a class="cs-sorthead" href="/contracts/search/?sort=price_desc" aria-label="Sort by price or reward">Price / Reward <span class="cs-sortchev" aria-hidden="true">↕</span></a></th>`,
		`<th><a class="cs-sorthead" href="/contracts/search/?sort=margin_desc" aria-label="Sort by cost to buy and spread">Cost to buy &amp; Spread <span class="cs-sortchev" aria-hidden="true">↕</span></a></th>`, `<th>Location</th>`)
	if strings.Contains(plain, "images.evetech.net/types/") {
		t.Error("result rows still render item icons")
	}
	i, j := strings.Index(body, `class="box cs-results"`), strings.Index(body, `class="cs-table"`)
	if i < 0 || j < 0 || i > j {
		t.Error("the results table should render inside the results section")
	}
}

// TestContractSearchCardRows pins the fields the phone
// card form (contracts.css, 45rem) is built from: each row
// of the one result set carries its card face in the row
// markup itself -- an exchange shows issuer, deal badge,
// its cost to buy under its "Cost to buy" label, the priced
// coverage and the spread; a courier shows reward,
// collateral under its own label, the sealed wrap and its
// volume, and no appraised value, coverage or spread at
// all (its cargo is private and never appraised).
func TestContractSearchCardRows(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	_, body := getAnon(t, app, "/contracts/search/")
	row := func(id string) string {
		t.Helper()
		start := strings.Index(body, `data-contract="`+id+`"`)
		if start < 0 {
			t.Fatalf("row %s missing from the results", id)
		}
		rest := body[start:]
		if next := strings.Index(rest[1:], `data-contract="`); next >= 0 {
			rest = rest[:next+1]
		} else if end := strings.Index(rest, "</tbody>"); end >= 0 {
			rest = rest[:end]
		}
		return rest
	}

	exchange := row("7001")
	mustContain(t, "exchange card face", exchange,
		"Cheap Tritanium",
		`<div class="cs-row-issuer">Issuer One</div>`,
		"↗ Deal -15%",
		`data-th="Cost to buy"`,
		"1.00\u00a0K ISK", "priced 1 of 1 lines", "&#43;150 ISK spread",
		"Jita IV - Moon 4")

	courier := row("7003")
	mustContain(t, "courier card face", courier,
		"Move My Stuff",
		`<div class="cs-row-issuer">Issuer One</div>`,
		`data-th="Collateral"`,
		"Reward", "5.00\u00a0M ISK", "Collat: 100.00\u00a0K ISK",
		"Sealed Plastic Wrap (1,000 m³)",
		"🚚 1,000 m³ <span>•</span> <span>5000 ISK/m³</span>",
		"collateral")
	// The spread element renders only with a spread figure,
	// and the coverage only as a text node ("priced N of M
	// lines"); the cs-priced class itself is expected here --
	// it carries the collateral note.
	for _, banned := range []string{`class="cs-spread`, ">priced ", `data-th="Cost to buy"`} {
		if strings.Contains(courier, banned) {
			t.Errorf("courier card face carries %q; couriers have no appraised value, coverage or spread", banned)
		}
	}
}

// TestContractSearchSwapRewiring pins the contracts.js
// swap contract: an in-page swap replaces the results DOM
// without re-running the script, so the page wiring must
// re-run on the shell's content-ready event (guarded by the
// form's identity, like pi.js), without it, row expansion
// and every other wired behavior are dead after any
// same-page navigation such as a quick-hunt click.
func TestContractSearchSwapRewiring(t *testing.T) {
	raw, err := fs.ReadFile(staticFS, "static/contracts.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, want := range []string{
		`document.addEventListener("evesynapse:content-ready", init)`,
		"form === wiredForm",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("contracts.js missing swap re-wiring pin %q", want)
		}
	}
}

func TestContractPanelFragment(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	code, body := getAnon(t, app, "/contracts/search/7001/panel")
	if code != 200 {
		t.Fatalf("panel: status %d, want 200", code)
	}
	mustContain(t, "panel 7001", body,
		"Contract Line Appraisal (Forge Sweep)", "Tritanium",
		"Retired Forge sell price (old appraisal): 1.00\u00a0K ISK",
		"ID: 7001", "Issued by Issuer One (Pilot)",
		"Deal Execution Summary", "Asking Price:", "850 ISK",
		"Cost to buy:", "Spread vs cost to buy:", "150 ISK (15.0%)",
		"Full contract page",
		"Copy Contract Link", "contract:10000002//7001")
	if strings.Contains(body, "<html") || strings.Contains(body, "pagetitle") {
		t.Error("the panel must be a bare fragment, not a full page")
	}

	// The courier drawer sets the reward against the
	// collateral; collateral minus reward is not a spread, so
	// none renders.
	_, body = getAnon(t, app, "/contracts/search/7003/panel")
	mustContain(t, "panel 7003", body,
		"Contract Line Appraisal (Route Hauling Rate)",
		"Asking Price:", "5.00\u00a0M ISK", "Cost to buy:", "100.00\u00a0K ISK")
	if strings.Contains(body, "Spread vs cost to buy:") {
		t.Error("the courier drawer renders a spread figure")
	}

	if code, _ := getAnon(t, app, "/contracts/search/999999/panel"); code != 404 {
		t.Errorf("unknown panel: status %d, want 404", code)
	}
}

func TestContractPanelAbyssal(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedAbyssalPage(t, conn)

	code, body := getAnon(t, app, "/contracts/search/8501/panel")
	if code != 200 {
		t.Fatalf("abyssal panel: status %d, want 200", code)
	}
	// The drawer: the appraisal card credits the abyssal
	// model and prices the line from the stored estimate;
	// the attributes card carries the stored range and
	// every roll with its percentile bar, inline.
	mustContain(t, "panel 8501", body,
		"Contract Line Appraisal (Abyssal Neural Model)",
		"Abyssal Test Damage", "[Roll 45/100]",
		"Our abyssal estimate: 205.00\u00a0M ISK",
		"Mutaplasmid Attributes", "Est Range: 180.00\u00a0M – 240.00\u00a0M ISK",
		"Damage Multiplier", `attr-delta">&#43;18.0%`, `attr-pos">80%`,
		"Capacitor Need", "CPU", `attr-rollbar-fill" width="80"`, `attr-rollbar-fill" width="2"`)
}

// TestContractPanelUnchangedRollsHidden pins the
// attributes card's filter: a roll that left its stat at
// the base module's value is not a mutation and earns no
// row, while the rolls that moved theirs stay -- and the
// detail page, out of this change's scope, keeps every
// roll.
func TestContractPanelUnchangedRollsHidden(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedAbyssalPage(t, conn)

	// The fixture's capacitor roll sits a hair off its
	// base (10.2 against 10); store the roll at the base
	// value itself, so the roll changed nothing.
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `UPDATE abyssal_items SET attributes =
		'[{"attribute_id":64,"value":2.36},{"attribute_id":6,"value":10},{"attribute_id":50,"value":27.9}]'
		WHERE item_id = 900001`); err != nil {
		t.Fatal(err)
	}

	code, body := getAnon(t, app, "/contracts/search/8501/panel")
	if code != 200 {
		t.Fatalf("abyssal panel: status %d, want 200", code)
	}
	mustContain(t, "panel unchanged rolls", body,
		"Mutaplasmid Attributes", "Est Range: 180.00\u00a0M – 240.00\u00a0M ISK",
		"Damage Multiplier", "CPU")
	if strings.Contains(body, "Capacitor Need") {
		t.Error("the attributes card still lists a roll that changed nothing")
	}

	_, body = getAnon(t, app, "/contracts/search/8501/")
	mustContain(t, "detail unchanged rolls", body, "Capacitor Need")
}

// TestContractSearchNegativeSpread pins the spread's
// other direction: a contract whose stored value falls
// short of its cost shows the shortfall, signed and in
// the negative tone, in the row's value column and the
// drawer's summary alike -- while a courier of the same
// shape stays spread-free, as couriers always are.
func TestContractSearchNegativeSpread(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("spread seed %q: %v", query, err)
		}
	}
	contract := func(id int64, typ, title string, price, reward, collateral, volume float64,
		endLoc int64, state string) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, $2, 9001, 9801, $3, $4, 0, $5, $6, $7, 60003760, $8, $9, $10, 1, $11, 1, $9, $9)`,
			id, typ, title, price, reward, collateral, volume, endLoc,
			now.Add(-time.Hour), now.Add(7*24*time.Hour), state)
	}

	// Priced at 2000, appraised at 1000: a 1000 shortfall.
	contract(7021, "item_exchange", "Underwater Lot", 2000, 0, 0, 0, 0, "stored")
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included,
		unit_price, line_value, price_tier, price_asof)
		VALUES (201, 7021, 34, 20, true, 50, 1000, 'typical', $1)`, now)
	exec(`UPDATE pub_contracts SET offered_value=1000, want_value=0, priced_lines=1, total_lines=1,
		tier_mix='typical:1', priced_at=$1 WHERE contract_id=7021`, now)

	// A courier in the same shape: reward over the
	// collateral it asks the hauler to risk.
	contract(7022, "courier", "Heavy Haul Light Pay", 0, 5000, 1000, 1000, 60003761, "private")

	_, body := getAnon(t, app, "/contracts/search/")
	mustContain(t, "negative spread row", body,
		"judged against what they cost to buy now",
		"-1.00\u00a0K ISK spread")
	if n := strings.Count(body, `class="cs-spread neg"`); n != 1 {
		t.Errorf("negative spread rows: got %d, want 1 (the underwater exchange only)", n)
	}

	_, body = getAnon(t, app, "/contracts/search/7021/panel")
	mustContain(t, "panel 7021", body,
		"Spread vs cost to buy:", "-1.00\u00a0K ISK (-100.0%)", `cs-srow sp neg`)

	_, body = getAnon(t, app, "/contracts/search/7022/panel")
	mustContain(t, "panel 7022", body,
		"Asking Price:", "5.00\u00a0K ISK", "Cost to buy:", "1.00\u00a0K ISK")
	if strings.Contains(body, "Spread vs cost to buy:") {
		t.Error("the courier summary renders a spread")
	}
}

// TestContractSearchBarterSpread pins the barter cost basis:
// an exchange asking ISK plus wanted items judges the
// offered value against the full cost -- price plus the
// valued wanted side -- in the row's spread and the
// drawer's summary alike. The asking line shows that same
// total, never the ISK alone.
func TestContractSearchBarterSpread(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("spread seed %q: %v", query, err)
		}
	}

	// Offered at 2000, asking 10 ISK plus 7000 of wanted
	// items: a 5010 shortfall against the 7010 total cost.
	exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
		title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
		date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
		VALUES (7031, 10000002, 'item_exchange', 9001, 9801, 'Barter Lot', 10, 0, 0, 0, 0, 60003760, 0,
		$1, $2, 1, 'stored', 1, $1, $1)`,
		now.Add(-time.Hour), now.Add(7*24*time.Hour))
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included,
		unit_price, line_value, price_tier, price_asof)
		VALUES (301, 7031, 34, 20, true, 100, 2000, 'typical', $1),
		(302, 7031, 35, 10, false, 700, 7000, 'typical', $1)`, now)
	exec(`UPDATE pub_contracts SET offered_value=2000, want_value=7000, priced_lines=1, total_lines=1,
		tier_mix='typical:2', priced_at=$1 WHERE contract_id=7031`, now)

	_, body := getAnon(t, app, "/contracts/search/")
	mustContain(t, "barter spread row", body, "-5.01\u00a0K ISK spread")
	if n := strings.Count(body, `class="cs-spread neg"`); n != 1 {
		t.Errorf("negative spread rows: got %d, want 1 (the barter exchange only)", n)
	}

	_, body = getAnon(t, app, "/contracts/search/7031/panel")
	mustContain(t, "panel 7031", body,
		"Asking Price:", "7.01\u00a0K ISK",
		"Cost to buy:", "2.00\u00a0K ISK",
		"Spread vs cost to buy:", "-5.01\u00a0K ISK (-250.5%)", `cs-srow sp neg`)
}

// TestContractSearchContentsCap pins the contents cell's
// five-line cap: offered lines first, then wanted, counted
// together; the lines past the cap never render in the
// cell at all -- the "And N more items" line under the
// head is a drawer toggle (the drawer lists the full
// contents), not an in-cell reveal.
func TestContractSearchContentsCap(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("cap seed %q: %v", query, err)
		}
	}
	contract := func(id int64, title string) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, 'item_exchange', 9001, 9801, $2, 100, 0, 0, 0, 0, 60003760, 0, $3, $4, 1, 'stored', 1, $3, $3)`,
			id, title, now.Add(-30*time.Minute), now.Add(7*24*time.Hour))
	}
	item := func(rec, contractID, typeID, qty int64, included bool) {
		t.Helper()
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
			VALUES ($1, $2, $3, $4, $5)`, rec, contractID, typeID, qty, included)
	}

	// Eight offered lines: five show, three ride hidden.
	contract(7010, "Bulk Haul")
	for i := int64(0); i < 8; i++ {
		item(100+i, 7010, 34+i%2, 11+i, true)
	}
	// Three offered and four wanted share the one budget
	// of five: three offered and two wanted show, two hide.
	contract(7011, "Mixed Swap")
	for i := int64(0); i < 3; i++ {
		item(120+i, 7011, 34, 21+i, true)
	}
	for i := int64(0); i < 4; i++ {
		item(130+i, 7011, 35, 31+i, false)
	}

	_, body := getAnon(t, app, "/contracts/search/")
	mustContain(t, "contents cap", body,
		"And 3 more items", "And 2 more items")
	// The overflow control is a drawer toggle, one per over-cap
	// row.
	if n := strings.Count(body, `<button type="button" class="cs-morelines" data-more-toggle aria-expanded="false">`); n != 2 {
		t.Errorf("more-toggles: got %d, want 2 (one per over-cap row)", n)
	}

	// Row-scoped checks: the cell renders the five-line
	// head only. rowChunk slices one result row (plus its
	// empty drawer row) out of the results table.
	rowChunk := func(id string) string {
		t.Helper()
		start := strings.Index(body, `data-contract="`+id+`"`)
		if start < 0 {
			t.Fatalf("row %s not in the results page", id)
		}
		rest := body[start:]
		if next := strings.Index(rest[len(`data-contract="`):], `data-contract="`); next >= 0 {
			rest = rest[:next+len(`data-contract="`)]
		}
		if end := strings.Index(rest, "</tbody>"); end >= 0 {
			rest = rest[:end]
		}
		return rest
	}
	// Eight offered lines: quantities x11..x18, the head
	// stops at x15 and the remainder stays out of the cell
	// entirely (the drawer panel carries it instead).
	bulk := rowChunk("7010")
	if !strings.Contains(bulk, "×15") || !strings.Contains(bulk, "And 3 more items") {
		t.Error("the bulk row lost its visible head or its more-line")
	}
	for _, hiddenQty := range []string{"×16", "×17", "×18"} {
		if strings.Contains(bulk, hiddenQty) {
			t.Errorf("the bulk row's cell renders the capped line %s", hiddenQty)
		}
	}
	// The mixed row shares the one budget: three offered
	// and two wanted show, the last two wanted lines
	// (x33, x34) stay out of the cell.
	mixed := rowChunk("7011")
	if !strings.Contains(mixed, "And 2 more items") {
		t.Error("the mixed row lost its more-line")
	}
	for _, hiddenQty := range []string{"×33", "×34"} {
		if strings.Contains(mixed, hiddenQty) {
			t.Errorf("the mixed row's cell renders the capped line %s", hiddenQty)
		}
	}
	// The full contents still live one click away: the
	// drawer panel for the bulk contract lists all eight.
	_, panel := getAnon(t, app, "/contracts/search/7010/panel")
	if !strings.Contains(panel, "×18") {
		t.Error("the bulk contract's drawer panel lost its eighth line")
	}
}
