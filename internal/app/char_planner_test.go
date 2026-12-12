package app

// Hermetic tests for industry build planner:
//
//   - Importer: the SDE's blueprints table parses with the
//     manufacturing-activity filter into blueprint rows.
//   - Engine: BOM expansion against fixture recipes, the EVE
//     material formula (ME curve, base-1 floor), whole-run child
//     production, cycle guard, node cap, owned-blueprint ME/TE
//     autofill vs explicit overrides, single-allocation stockpile
//     netting, and price honesty (missing prices are unknowns,
//     never invented zeros).
//   - Pages: /planner/ renders from local data only (counting
//     transport proves zero outbound calls), with the warm state
//     before the industry tables land.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/buildplanner"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// ---------------------------------------------------------------------------
// Importer fixtures: small but real-shaped records of the SDE's
// blueprints table, as JSON Lines.
// ---------------------------------------------------------------------------

// fixtureBlueprints: 2001 manufactures (with copying, research, and
// invention activities), 2002 manufactures, 2003 only reacts.
const fixtureBlueprints = `{"blueprintTypeID":2001,"maxProductionLimit":300,"activities":{"manufacturing":{"time":600,"materials":[{"typeID":1002,"quantity":2},{"typeID":34,"quantity":10}],"products":[{"typeID":1001,"quantity":1}],"skills":[{"typeID":3380,"level":1}]},"copying":{"time":210},"research_material":{"time":105},"research_time":{"time":115},"invention":{"time":100,"products":[{"typeID":2011,"quantity":10,"probability":0.34}],"skills":[{"typeID":11442,"level":2}]}}}
{"blueprintTypeID":2002,"maxProductionLimit":60,"activities":{"manufacturing":{"time":300,"materials":[{"typeID":34,"quantity":5}],"products":[{"typeID":1002,"quantity":1}],"skills":[{"typeID":3380,"level":4}]}}}
{"blueprintTypeID":2003,"maxProductionLimit":0,"activities":{"reaction":{"time":120,"materials":[{"typeID":34,"quantity":7}],"products":[{"typeID":1003,"quantity":1}]}}}
`

// parseFixtureSDE feeds JSON Lines tables to the importer's parser and
// builds the derived rows, as an import does.
func parseFixtureSDE(t *testing.T, tables map[string]string) *parsedSDE {
	t.Helper()
	parsed := &parsedSDE{}
	for name, body := range tables {
		if err := parseSDEJSONLTable(name, strings.NewReader(body), parsed); err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
	}
	parsed.finishJSONL()
	parsed.buildIndustryRows()
	parsed.buildInventionRows()
	return parsed
}

func TestIndustryImportJoinsBlueprints(t *testing.T) {
	parsed := parseFixtureSDE(t, map[string]string{"blueprints": fixtureBlueprints})

	// Manufacturing blueprints (2001, 2002) and reaction formulas (2003)
	// are both stored, separated by isReaction.
	if len(parsed.blueprints) != 3 {
		t.Fatalf("blueprints: got %d rows, want 3 (2001, 2002, 2003)", len(parsed.blueprints))
	}
	bp := parsed.blueprints[0]
	if bp.blueprintTypeID != 2001 || bp.productTypeID != 1001 || bp.productQuantity != 1 ||
		bp.maxProductionLimit != 300 || bp.manufacturingTimeSeconds != 600 ||
		bp.copyingTimeSeconds != 210 || bp.researchMETimeSeconds != 105 ||
		bp.researchTETimeSeconds != 115 || bp.inventionTimeSeconds != 100 || bp.isReaction {
		t.Errorf("blueprint 2001 joined wrong: %+v", bp)
	}
	if parsed.blueprints[1].manufacturingTimeSeconds != 300 || parsed.blueprints[1].isReaction {
		t.Errorf("blueprint 2002 wrong: %+v", parsed.blueprints[1])
	}
	rx := parsed.blueprints[2]
	if rx.blueprintTypeID != 2003 || rx.productTypeID != 1003 || rx.manufacturingTimeSeconds != 120 || !rx.isReaction {
		t.Errorf("reaction 2003 wrong: %+v", rx)
	}

	// Invention probability and runs from blueprints.jsonl.
	if len(parsed.invention) != 1 || parsed.invention[0].blueprintTypeID != 2001 ||
		parsed.invention[0].productTypeID != 2011 || parsed.invention[0].runs != 10 ||
		parsed.invention[0].probability != 0.34 {
		t.Errorf("invention rows wrong: %+v", parsed.invention)
	}

	// Materials: manufacturing and reaction materials both stored.
	mats := map[[2]int64]int64{}
	for _, m := range parsed.bpMaterials {
		mats[[2]int64{m.blueprintTypeID, m.materialTypeID}] = m.quantity
	}
	if mats[[2]int64{2001, 1002}] != 2 || mats[[2]int64{2001, 34}] != 10 ||
		mats[[2]int64{2002, 34}] != 5 || mats[[2]int64{2003, 34}] != 7 {
		t.Errorf("materials wrong: %v", mats)
	}

	// Skills: manufacturing only, the invention skill under 2001
	// must not appear.
	skills := map[[2]int64]int64{}
	for _, s := range parsed.bpSkills {
		skills[[2]int64{s.blueprintTypeID, s.skillTypeID}] = s.level
	}
	if len(skills) != 2 || skills[[2]int64{2001, 3380}] != 1 || skills[[2]int64{2002, 3380}] != 4 {
		t.Errorf("skills wrong: %v", skills)
	}
}

// TestBlueprintActivityImport pins the schema-243 tables: an activity
// the dump lists is supported even when it carries no skills (a Bantam
// copying line), an activity it omits never becomes a row (a Miner II
// never invents a reaction), per-activity skill lists stay distinct,
// a repeated skill merges to the higher level, and the flattened rows
// are ordered blueprint first in the SDE's own activity order.
func TestBlueprintActivityImport(t *testing.T) {
	const bps = `{"blueprintTypeID":784,"maxProductionLimit":100,"activities":{"manufacturing":{"time":1800,"products":[{"typeID":785,"quantity":1}],"skills":[{"typeID":3415,"level":3}]},"copying":{"time":360,"skills":[{"typeID":3415,"level":3}]},"research_material":{"time":120,"skills":[{"typeID":3413,"level":1},{"typeID":3415,"level":3}]},"research_time":{"time":130,"skills":[{"typeID":3413,"level":1},{"typeID":3415,"level":3},{"typeID":3416,"level":2}]}}}
{"blueprintTypeID":683,"maxProductionLimit":30,"activities":{"manufacturing":{"time":60,"products":[{"typeID":621,"quantity":1}]},"copying":{"time":12},"research_material":{"time":4},"research_time":{"time":4}}}
{"blueprintTypeID":46157,"maxProductionLimit":1,"activities":{"reaction":{"time":900,"materials":[{"typeID":34,"quantity":450}],"products":[{"typeID":46158,"quantity":1}],"skills":[{"typeID":3415,"level":5},{"typeID":3415,"level":3}]}}}
{"blueprintTypeID":999,"maxProductionLimit":0,"activities":{}}
`
	parsed := parseFixtureSDE(t, map[string]string{"blueprints": bps})

	acts := map[[2]any]int64{} // {bp, activity} -> time
	var order []string
	for _, r := range parsed.bpActivities {
		acts[[2]any{r.blueprintTypeID, r.activity}] = r.time
		order = append(order, fmt.Sprintf("%d/%s", r.blueprintTypeID, r.activity))
	}
	// 784: four activities, no reaction; 683: four with zero skills;
	// 46157: reaction only; 999: nothing.
	if len(parsed.bpActivities) != 9 {
		t.Fatalf("activity rows = %d, want 9 (%v)", len(parsed.bpActivities), order)
	}
	if _, ok := acts[[2]any{int64(784), "reaction"}]; ok {
		t.Error("784 lists a reaction it never had")
	}
	if acts[[2]any{int64(784), "copying"}] != 360 || acts[[2]any{int64(46157), "reaction"}] != 900 {
		t.Errorf("activity times wrong: %v", acts)
	}
	// Supported with no skills still reads as a row (683's copying).
	if _, ok := acts[[2]any{int64(683), "copying"}]; !ok {
		t.Error("683 copying (no skills) must still read as supported")
	}
	wantOrder := []string{
		"683/manufacturing", "683/copying", "683/research_material", "683/research_time",
		"784/manufacturing", "784/copying", "784/research_material", "784/research_time",
		"46157/reaction",
	}
	for i := range wantOrder {
		if i >= len(order) || order[i] != wantOrder[i] {
			t.Fatalf("row order = %v, want %v", order, wantOrder)
		}
	}

	sk := map[[3]any]int64{}
	for _, r := range parsed.bpActivitySkillRows {
		if _, dup := sk[[3]any{r.blueprintTypeID, r.activity, r.skillTypeID}]; dup {
			t.Fatalf("duplicate skill row %v", r)
		}
		sk[[3]any{r.blueprintTypeID, r.activity, r.skillTypeID}] = r.level
	}
	// Per-activity lists stay distinct: TE carries the level-2
	// Calibration (3416) that Copying does not.
	if sk[[3]any{int64(784), "research_time", int64(3416)}] != 2 {
		t.Error("784 TE calibration missing")
	}
	if _, ok := sk[[3]any{int64(784), "copying", int64(3416)}]; ok {
		t.Error("3416 leaked from TE into copying")
	}
	// A repeated skill inside one activity keeps the higher level.
	if sk[[3]any{int64(46157), "reaction", int64(3415)}] != 5 {
		t.Error("reaction skill did not merge to the higher level")
	}
	// 683 supports four activities and requires none of them.
	for _, r := range parsed.bpActivitySkillRows {
		if r.blueprintTypeID == 683 {
			t.Fatalf("683 gained a skill requirement it never had: %+v", r)
		}
	}
}

// ---------------------------------------------------------------------------
// Page rendering.
// ---------------------------------------------------------------------------

// seedPlannerSDE writes the planner's SDE rows straight into the
// tables (importer output without the network).
func seedPlannerSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	stmts := []string{
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(34, 'Tritanium', 18, 0, 1), (1001, 'Fixture Widget', 0, 0, 1),
			(1002, 'Fixture Component', 0, 0, 1), (2001, 'Fixture Widget Blueprint', 0, 0, 1),
			(2002, 'Fixture Component Blueprint', 0, 0, 1), (3380, 'Industry', 0, 0, 1)`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds) VALUES
			(2001, 1001, 1, 300, 600), (2002, 1002, 1, 60, 300)`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(2001, 1002, 2), (2001, 34, 10), (2002, 34, 5)`,
		`INSERT INTO sde_blueprint_skills (blueprint_type_id, skill_type_id, level) VALUES
			(2001, 3380, 1), (2002, 3380, 4)`,
		`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`,
	}
	for _, stmt := range stmts {
		if _, err := app.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed planner sde: %v", err)
		}
	}
}

func TestPlannerWarmState(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	user, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")

	code, body := getPage(t, app, cookie, "/planner/")
	if code != http.StatusOK {
		t.Fatalf("planner warm page: status %d", code)
	}
	mustContain(t, "/planner/", body, "isn't loaded yet")
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("handler made %d outbound calls, want 0", got)
	}
}

func TestPlannerRendersFromLocalData(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	seedPlannerSDE(t, app)

	// Owned Component blueprint (ME 8 / TE 12) and 15 Tritanium
	// in the hangar; the plan must prefill from both.
	seedSnapshot(t, q, fixtureCharA, esi.SnapBlueprints, esi.Blueprints{
		{ItemID: 1, TypeID: 2002, Quantity: -1, MaterialEfficiency: 8, TimeEfficiency: 12, Runs: -1},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 2, TypeID: 34, Quantity: 15, LocationID: 60003760, LocationType: "station"},
	})
	app.prices[34] = esi.MarketPrice{TypeID: 34, AveragePrice: 5, AdjustedPrice: 5}
	app.prices[1001] = esi.MarketPrice{TypeID: 1001, AveragePrice: 1000, AdjustedPrice: 1000}
	app.prices[1002] = esi.MarketPrice{TypeID: 1002, AveragePrice: 500, AdjustedPrice: 500}
	seedPlannerTypicals(t, app, map[int64]float64{34: 5, 1001: 1000, 1002: 500})
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: 30000142, Activity: "manufacturing", CostIndex: 0.064,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}

	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")

	code, body := getPage(t, app, cookie, "/planner/?q=Fixture")
	if code != http.StatusOK {
		t.Fatalf("planner search: status %d", code)
	}
	mustContain(t, "/planner/?q=Fixture", body, "/planner/?product=1001", "Fixture Widget")

	// The bare planner opens to a blank planner frame, not just
	// a search box on an empty page.
	code, body = getPage(t, app, cookie, "/planner/")
	if code != http.StatusOK {
		t.Fatalf("planner bare page: status %d", code)
	}
	mustContain(t, "/planner/ (blank)", body,
		"Nothing planned yet", "l-tiles", "Landed cost")

	code, body = getPage(t, app, cookie, "/planner/?product=1001&runs=1")
	if code != http.StatusOK {
		t.Fatalf("planner plan: status %d", code)
	}
	mustContain(t, "/planner/?product=1001", body,
		"Fixture Widget",
		"Fixture Component",
		// Fees at an NPC station: 6.4% index + 0.25% facility tax
		// + 4% SCC = 10.65% of each job's estimated item value
		// (1,050 at the widget, 50 at the component): 111.83 + 5.33.
		"142.16 ISK", // landed: 25.00 materials + 117.16 fees
		"857.84 ISK", // margin: 1,000.00 value − 142.16 landed
		"2.74\u00a0K ISK/hour",
		"facility tax 0.25% · SCC surcharge 4%",
		"materials &#43; fees", // html/template escapes the plus
		"Building saves 857.84 ISK",
		"Landed cost",
		"Build tree",
		"Double-click to expand/collapse a node",
	)
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("handler made %d outbound calls, want 0", got)
	}

	// A direct pick with no blueprint is a friendly dead end.
	code, body = getPage(t, app, cookie, "/planner/?product=999999")
	if code != http.StatusOK {
		t.Fatalf("planner unknown product: status %d", code)
	}
	mustContain(t, "/planner/?product=999999", body, "no manufacturing blueprint")
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("handler made %d outbound calls, want 0", got)
	}
}

// TestPlannerJSONPayload serves the interactive blob: the tree
// with canonical preset totals the client cross-checks.
func TestPlannerJSONPayload(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPlannerSDE(t, app)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	seedSnapshot(t, q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 2, TypeID: 34, Quantity: 15, LocationID: 60003760, LocationType: "station"},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapBlueprints, esi.Blueprints{
		{ItemID: 1, TypeID: 2002, Quantity: -1, MaterialEfficiency: 8, TimeEfficiency: 12, Runs: -1},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapIndustryJobs, `[]`)
	app.prices[34] = esi.MarketPrice{TypeID: 34, AveragePrice: 5, AdjustedPrice: 5}
	app.prices[1001] = esi.MarketPrice{TypeID: 1001, AveragePrice: 1000, AdjustedPrice: 1000}
	app.prices[1002] = esi.MarketPrice{TypeID: 1002, AveragePrice: 500, AdjustedPrice: 500}
	seedPlannerTypicals(t, app, map[int64]float64{34: 5, 1001: 1000, 1002: 500})
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: 30000142, Activity: "manufacturing", CostIndex: 0.064,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	code, body := getPage(t, app, cookie, "/planner/?product=1001&runs=1&format=json")
	if code != http.StatusOK {
		t.Fatalf("planner json status = %d, want 200", code)
	}
	var p buildplanner.Payload
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("planner json decodes: %v", err)
	}
	if p.Root == nil || p.Root.ID != 1001 || len(p.Root.Kids) != 2 {
		t.Fatalf("payload root = %+v, want product 1001 with 2 kids", p.Root)
	}
	// The inspector's blueprint overlay rides the nodes: the
	// owned component BPO reports ME8/TE12 from the snapshot.
	var comp *buildplanner.NodeDTO
	for _, k := range p.Root.Kids {
		if k.ID == 1002 {
			comp = k
		}
	}
	if comp == nil {
		t.Fatal("component node missing from payload tree")
	}
	if comp.ME != 8 || comp.TE != 12 || comp.MESource != "owned" {
		t.Errorf("component blueprint = ME%v/TE%v %q, want ME8/TE12 owned", comp.ME, comp.TE, comp.MESource)
	}
	// Fifteen mineral cover the direct ten; the component branch
	// (ME8) buys five at 5 ISK. Materials 25; fees 117.16 (10.65%
	// of an estimated item value of 1,050 at the widget and 50 at
	// the component, each rounded to the cent); value 1,000.
	if p.Optimized.Landed != 14216 || p.Optimized.Profit != 85784 {
		t.Errorf("optimized landed/profit = %v/%v, want 14216/85784", p.Optimized.Landed, p.Optimized.Profit)
	}
	if p.Optimized.Fees != 11716 || !p.Optimized.FeesKnown {
		t.Errorf("optimized fees = %v (known %v), want 11716/true", p.Optimized.Fees, p.Optimized.FeesKnown)
	}
	if p.Optimized.Elapsed != 1128 {
		t.Errorf("optimized elapsed = %v, want 1128 (528 + 600)", p.Optimized.Elapsed)
	}
	if len(p.Optimized.Jobs) != 2 {
		t.Errorf("optimized jobs = %d, want 2", len(p.Optimized.Jobs))
	}
	if p.Full.Materials != p.Optimized.Materials || p.Full.Elapsed != p.Optimized.Elapsed {
		t.Error("full and optimized disagree where building saves everywhere")
	}
	// Buying the components prunes the subtree: the two
	// components at 500 against a 1,000 hull (the direct
	// mineral is stock-covered). Building wins, and the preset
	// says exactly that.
	if !p.BuyComp.Complete || !p.BuyComp.ProfKnown {
		t.Error("buycomp should be fully priced")
	}
	if p.BuyComp.Landed != 111183 || p.BuyComp.Profit != -11183 {
		t.Errorf("buycomp landed/profit = %v/%v, want 111183/-11183", p.BuyComp.Landed, p.BuyComp.Profit)
	}
	if p.BuyComp.Bought != 100000 || p.BuyComp.Built != 0 {
		t.Errorf("buycomp bought/built = %v/%v, want 100000/0", p.BuyComp.Bought, p.BuyComp.Built)
	}
	// Every preset's bought+built equals its materials: the
	// unit the client cross-checks.
	for name, preset := range map[string]buildplanner.PresetTotals{"full": p.Full, "optimized": p.Optimized, "buycomp": p.BuyComp} {
		if preset.Bought+preset.Built != preset.Materials {
			t.Errorf("%s bought+built != materials", name)
		}
	}
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("handler made %d outbound calls, want 0", got)
	}
}

// plannerEmbeddedPayload returns the plan data block of a
// rendered planner page.
func plannerEmbeddedPayload(t *testing.T, page string) string {
	t.Helper()
	const open = `<script type="application/json" id="plan-data">`
	i := strings.Index(page, open)
	if i < 0 {
		t.Fatalf("page carries no plan data block")
	}
	rest := page[i+len(open):]
	j := strings.Index(rest, "</script>")
	if j < 0 {
		t.Fatalf("plan data block is not closed")
	}
	return rest[:j]
}

// TestPlannerJitaMarket switches the price source to Forge
// sell rows; missing rows stay missing, never silent.
func TestPlannerJitaMarket(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPlannerSDE(t, app)
	ctx := context.Background()
	if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_regions (region_id, name) VALUES (10000043, 'Domain') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("seed domain region: %v", err)
	}
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	seedSnapshot(t, q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 2, TypeID: 34, Quantity: 15, LocationID: 60003760, LocationType: "station"},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapBlueprints, esi.Blueprints{
		{ItemID: 1, TypeID: 2002, Quantity: -1, MaterialEfficiency: 8, TimeEfficiency: 12, Runs: -1},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapIndustryJobs, `[]`)
	stamp := time.Now().UTC()
	for _, row := range []struct {
		regionID, typeID int64
		sell             float64
	}{
		{10000002, 34, 6}, {10000002, 1001, 1100}, {10000043, 34, 7},
	} {
		stat := tfRegionStat(row.regionID, row.typeID, 0, row.sell, 0, 100, 0, stamp)
		stat.SweptAt = stamp
		seedTFRegionStat(t, app, stat)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	code, body := getPage(t, app, cookie, "/planner/?product=1001&runs=1&market=jita&format=json")
	if code != http.StatusOK {
		t.Fatalf("planner jita json status = %d, want 200", code)
	}
	var p buildplanner.Payload
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("planner jita json decodes: %v", err)
	}
	// Five mineral at 6 ISK Forge sell; the finished hull at
	// 1,100. The component has no Forge row and no stored price,
	// so it stays unpriced and the plan builds it.
	if p.Optimized.Landed != 3000 || p.Optimized.Value != 110000 {
		t.Errorf("jita landed/value = %v/%v, want 3000/110000", p.Optimized.Landed, p.Optimized.Value)
	}
	if p.Market != "10000002" || !strings.Contains(p.PricesNote, "Inputs at The Forge sell walk; output at sell as of") {
		t.Errorf("market/note = %q/%q, want region id + walk note", p.Market, p.PricesNote)
	}
	code, body = getPage(t, app, cookie, "/planner/?product=1001&runs=1&market=jita")
	if code != http.StatusOK {
		t.Fatalf("planner jita page status = %d, want 200", code)
	}
	mustContain(t, "/planner/", body, "30.00 ISK", "The Forge")
	// One plan, one set of figures: the page carries the very
	// payload the JSON route serves, so plan.js has nothing to
	// ask for again.
	_, blob := getPage(t, app, cookie, "/planner/?product=1001&runs=1&market=jita&format=json")
	if embedded := plannerEmbeddedPayload(t, body); embedded != blob {
		t.Errorf("embedded plan data differs from the JSON route: page %.200s, json %.200s", embedded, blob)
	}
	// The CSV comes from that same build, so it prices the
	// mineral at the swept Forge sell price the header used.
	code, csv := getPage(t, app, cookie, "/planner/?product=1001&runs=1&market=jita&format=csv")
	if code != http.StatusOK {
		t.Fatalf("planner jita csv status = %d, want 200", code)
	}
	mustContain(t, "/planner/ csv", csv, "6.00 ISK", "30.00 ISK")
	// A chosen region prices from its own swept rows.
	code, body = getPage(t, app, cookie, "/planner/?product=1001&runs=1&market=10000043&format=json")
	if code != http.StatusOK {
		t.Fatalf("planner domain json status = %d, want 200", code)
	}
	var d buildplanner.Payload
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("planner domain json decodes: %v", err)
	}
	if d.Market != "10000043" || !strings.Contains(d.PricesNote, "Inputs at Domain sell walk; output at sell as of") {
		t.Errorf("domain market/note = %q/%q, want region id + walk note", d.Market, d.PricesNote)
	}
	code, csv = getPage(t, app, cookie, "/planner/?product=1001&runs=1&market=10000043&format=csv")
	if code != http.StatusOK {
		t.Fatalf("planner domain csv status = %d, want 200", code)
	}
	mustContain(t, "/planner/ domain csv", csv, "7.00 ISK")
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("handler made %d outbound calls, want 0", got)
	}
}

// TestPlannerRegionWithoutRowsFallsBackToGuide pins the
// capital-plan bug: picking a region with no sell rows on file
// must degrade to guide prices, never zero the plan (the old
// all-or-nothing Jita mode left every unpriced item at zero and
// the header at "partial" until a preset was clicked).
func TestPlannerRegionWithoutRowsFallsBackToGuide(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPlannerSDE(t, app)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	seedSnapshot(t, q, fixtureCharA, esi.SnapBlueprints, esi.Blueprints{
		{ItemID: 1, TypeID: 2002, Quantity: -1, MaterialEfficiency: 8, TimeEfficiency: 12, Runs: -1},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 2, TypeID: 34, Quantity: 15, LocationID: 60003760, LocationType: "station"},
	})
	app.prices[34] = esi.MarketPrice{TypeID: 34, AveragePrice: 5, AdjustedPrice: 5}
	app.prices[1001] = esi.MarketPrice{TypeID: 1001, AveragePrice: 1000, AdjustedPrice: 1000}
	app.prices[1002] = esi.MarketPrice{TypeID: 1002, AveragePrice: 500, AdjustedPrice: 500}
	seedPlannerTypicals(t, app, map[int64]float64{34: 5, 1001: 1000, 1002: 500})
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: 30000142, Activity: "manufacturing", CostIndex: 0.064,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	code, body := getPage(t, app, cookie, "/planner/?product=1001&runs=1&market=10000043&format=json")
	if code != http.StatusOK {
		t.Fatalf("planner region json status = %d, want 200", code)
	}
	var p buildplanner.Payload
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("planner region json decodes: %v", err)
	}
	if p.Market != "10000043" {
		t.Errorf("market = %q, want the picked region id", p.Market)
	}
	if !strings.Contains(p.PricesNote, "has no market prices on file yet; default prices shown.") {
		t.Errorf("prices note = %q, want the fallback note", p.PricesNote)
	}
	// Same totals as the plain Jita-market plan: 142.16 landed
	// (25.00 materials + 117.16 fees), 1,000.00 value.
	if p.Optimized.Landed != 14216 || p.Optimized.Value != 100000 || !p.Optimized.Known {
		t.Errorf("fallback landed/value/known = %v/%v/%v, want 14216/100000/true",
			p.Optimized.Landed, p.Optimized.Value, p.Optimized.Known)
	}
}

// TestPlannerStructureBonuses pins the facility math end to
// end: a Raitaru with T1 rigs in a high-sec system applies the
// SDE role bonus (materials ×0.99, time ×0.85, cost ×0.97) and
// the rig bonuses at the high-sec multiplier (materials −2%,
// time −20%), all read from sde_type_attributes.
func TestPlannerStructureBonuses(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPlannerSDE(t, app)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30000142, 'Jita', 10000002, 0.9457)`,
		// Raitaru role bonus: mat 0.99, cost 0.97, time 0.85.
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35825, 2600, 0.99), (35825, 2601, 0.97), (35825, 2602, 0.85)`,
		// T1 ME rig: −2% materials; sec multipliers 1.0/1.9/2.1.
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(37146, 2594, -2), (37146, 2355, 1.0), (37146, 2356, 1.9), (37146, 2357, 2.1)`,
		// T1 TE rig: −20% time.
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(37162, 2593, -20), (37162, 2355, 1.0), (37162, 2356, 1.9), (37162, 2357, 2.1)`,
	} {
		if _, err := app.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed facility sde: %v", err)
		}
	}
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	seedSnapshot(t, q, fixtureCharA, esi.SnapBlueprints, esi.Blueprints{
		{ItemID: 1, TypeID: 2002, Quantity: -1, MaterialEfficiency: 8, TimeEfficiency: 12, Runs: -1},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 2, TypeID: 34, Quantity: 15, LocationID: 60003760, LocationType: "station"},
	})
	app.prices[34] = esi.MarketPrice{TypeID: 34, AveragePrice: 5, AdjustedPrice: 5}
	app.prices[1001] = esi.MarketPrice{TypeID: 1001, AveragePrice: 1000, AdjustedPrice: 1000}
	app.prices[1002] = esi.MarketPrice{TypeID: 1002, AveragePrice: 500, AdjustedPrice: 500}
	seedPlannerTypicals(t, app, map[int64]float64{34: 5, 1001: 1000, 1002: 500})
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: 30000142, Activity: "manufacturing", CostIndex: 0.064,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	shoppingQty := func(url string) (buildplanner.Payload, int64) {
		code, body := getPage(t, app, cookie, url)
		if code != http.StatusOK {
			t.Fatalf("planner %s status = %d, want 200", url, code)
		}
		var p buildplanner.Payload
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatalf("planner json decodes: %v", err)
		}
		for _, line := range p.Optimized.Shopping {
			if line.TypeID == 34 {
				return p, line.Qty
			}
		}
		return p, -1
	}

	// Baseline (NPC station): 20 needed, 15 on hand, 5 to buy.
	_, qty := shoppingQty("/planner/?product=1001&runs=1&format=json")
	if qty != 5 {
		t.Fatalf("station tritanium qty = %d, want 5", qty)
	}
	// Raitaru + T1 rigs: widget ceil(10 × 0.9702) = 10, component
	// ceil(5×2×0.92 × 0.9702) = 9 → 19 needed, 4 to buy; the job
	// also lands cheaper and faster than the station plan.
	p, qty := shoppingQty("/planner/?product=1001&runs=1&structure=35825&rig=t1&format=json")
	if qty != 4 {
		t.Errorf("raitatru tritanium qty = %d, want 4", qty)
	}
	if p.Optimized.Landed >= 14216 {
		t.Errorf("raitatru landed = %d, want below the station plan's 14216", p.Optimized.Landed)
	}
	code, body := getPage(t, app, cookie, "/planner/?product=1001&runs=1&structure=35825&rig=t1")
	if code != http.StatusOK {
		t.Fatalf("planner structure page status = %d, want 200", code)
	}
	mustContain(t, "/planner/ structure", body, "Building in Raitaru · T1 rigs", `value="35825" selected`)
}
