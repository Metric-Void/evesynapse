package app

import (
	"context"
	"html"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/reactionplan"
)

// TestReactionExactFacilityIntegration covers the Reactions backend with a
// saved exact refinery: the picker offers it without flattening, screener
// rows and planner lines resolve product-specific factors, legacy tier
// facilities keep their old factors, and an unsupported exact fit is omitted
// with an explanation instead of being guessed.
func TestReactionExactFacilityIntegration(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, sql)
		}
	}
	exec(`INSERT INTO sde_groups (group_id, name, category_id) VALUES
		(1406, 'Refinery', 65), (1934, 'Structure Composite Reactor Rig M - ME', 66),
		(1322, 'Structure Resource Processing Service Module', 66),
		(428, 'Intermediate Materials', 4), (429, 'Composite', 4), (4932, 'Unrefined Mineral', 4),
		(974, 'Hybrid Polymers', 4), (712, 'Biochemical Material', 4), (4096, 'Molecular-Forged Materials', 4),
		(900, 'Raw Materials', 4)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, published) VALUES
		(35835, 'Athanor', 1406, 1), (35836, 'Tatara', 1406, 1),
		(46486, 'Standup M-Set Composite Reactor Material Efficiency I', 1934, 1),
		(45537, 'Standup Composite Reactor I', 1322, 1),
		(45538, 'Standup Hybrid Reactor I', 1322, 1),
		(45539, 'Standup Biochemical Reactor I', 1322, 1),
		(900003, 'Composite Product', 429, 1), (900004, 'Composite Formula', 429, 1),
		(900005, 'Simple Product', 428, 1), (900006, 'Simple Formula', 428, 1),
		(900010, 'Raw A', 900, 1), (900011, 'Raw B', 900, 1)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_attribute_types (attribute_id, name, default_value) VALUES
		(1137, 'rigSlots', 0), (1547, 'rigSize', 0), (1132, 'upgradeCapacity', 0),
		(1153, 'upgradeCost', 0), (1544, 'maxGroupFitted', 0), (1298, 'canFitShipGroup01', 0),
		(1300, 'canFitShipGroup03', 0), (1970, 'disallowInHighSec', 0),
		(2721, 'strReactionTimeMultiplier', 1), (2714, 'RefRigMatBonus', 0),
		(2718, 'reactionCompMatMultiplier', 0),
		(2355, 'hiSecModifier', 1), (2356, 'lowSecModifier', 1), (2357, 'nullSecModifier', 1),
		(2056, 'serviceSlots', 0), (48, 'cpuOutput', 0), (11, 'powerOutput', 0),
		(30, 'power', 0), (50, 'cpu', 0), (2431, 'maxTypeFitted', 0),
		(2581, 'onlineMaxSecurityClass', 2)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
		(35835, 1137, 3), (35835, 1547, 2), (35835, 1132, 400),
		(35835, 2056, 3), (35835, 48, 14000), (35835, 11, 900000),
		(35836, 1137, 3), (35836, 1547, 3), (35836, 1132, 400), (35836, 2721, 0.75),
		(35836, 2056, 5), (35836, 48, 29000), (35836, 11, 2200000),
		(46486, 1547, 2), (46486, 1153, 100), (46486, 1544, 1), (46486, 1300, 1406), (46486, 1970, 1),
		(46486, 2356, 1), (46486, 2357, 1.1), (46486, 2714, -2),
		(45537, 30, 40000), (45537, 50, 200), (45537, 1298, 1406), (45537, 1970, 1), (45537, 2581, 1), (45537, 2431, 1),
		(45538, 30, 40000), (45538, 50, 200), (45538, 1298, 1406), (45538, 1970, 1), (45538, 2581, 1), (45538, 2431, 1),
		(45539, 30, 40000), (45539, 50, 200), (45539, 1298, 1406), (45539, 1970, 1), (45539, 2581, 1), (45539, 2431, 1)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_type_effects (type_id, effect_id) VALUES
		(46486, 2663), (46486, 6973), (46486, 6976),
		(45537, 6306), (45538, 6306), (45539, 6306)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_effects (effect_id, name) VALUES
		(2663, 'rigSlot'), (6973, 'rigReactionCompMatBonus'),
		(6976, 'structureReactionRigSecurityModification'), (6306, 'serviceSlot')
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_effect_modifiers (effect_id, domain, func, modified_attr, modifying_attr, operation) VALUES
		(6973, 'structureID', 'ItemModifier', 2718, 2714, 6)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_industry_filters (filter_id, name) VALUES (18, 'Composite Reactions')
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_industry_filter_members (filter_id, member_kind, member_id) VALUES
		(18, 'group', 428), (18, 'group', 429), (18, 'group', 4932) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_industry_modifiers (type_id, activity, dimension, attribute_id, filter_id) VALUES
		(46486, 'reaction', 'material', 2718, 18) ON CONFLICT DO NOTHING`)
	// Reactor service modules map to their real SDE lines only; line 182
	// covers the composite groups 428/429/4932.
	exec(`INSERT INTO sde_industry_lines (line_id, activity_id, name, base_material, base_time) VALUES
		(182, 9, 'Standup Composite Reactor', 1, 1),
		(183, 9, 'Standup Hybrid Reactor', 1, 1),
		(184, 9, 'Standup Biochemical Reactor', 1, 1)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_industry_line_details (line_id, member_kind, member_id) VALUES
		(182, 'group', 428), (182, 'group', 429), (182, 'group', 4932),
		(183, 'group', 974), (184, 'group', 712), (184, 'group', 4096)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_industry_installation_lines (type_id, line_id) VALUES
		(45537, 182), (45538, 183), (45539, 184) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES
		(30004759, 'X-7OMU', 10000060, -0.4), (30000142, 'Jita', 10000002, 0.9)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO industry_cost_indices (solar_system_id, activity, cost_index, fetched_at) VALUES
		(30004759, 'reaction', 0.042, now())`)
	exec(`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, is_reaction) VALUES
		(900004, 900003, 200, 1000, 10800, true),
		(900006, 900005, 100, 1000, 10800, true)`)
	exec(`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
		(900004, 900005, 200), (900004, 900010, 50),
		(900006, 900011, 100)`)

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Exact Reaction Pilot")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Exact Reaction Pilot")

	var exactID int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id, name, system_id, hull_type_id, activity, me_rig, te_rig, facility_tax_pct, is_default)
		VALUES ($1, 'Exact Athanor', 30004759, 35835, 'reaction', 't1', 't2', 0.5, true) RETURNING id`, user.ID).Scan(&exactID); err != nil {
		t.Fatal(err)
	}
	var legacyID int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id, name, system_id, hull_type_id, activity, me_rig, te_rig, facility_tax_pct, is_default)
		VALUES ($1, 'Legacy Tatara', 30004759, 35836, 'reaction', 't2', 't2', 0.5, false) RETURNING id`, user.ID).Scan(&legacyID); err != nil {
		t.Fatal(err)
	}
	var tataraEmptyID int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id, name, system_id, hull_type_id, activity, me_rig, te_rig, facility_tax_pct, is_default)
		VALUES ($1, 'Tatara Hull Time', 30004759, 35836, 'reaction', 't1', 't2', 0.5, false) RETURNING id`, user.ID).Scan(&tataraEmptyID); err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, exactID, []industryfac.FittedRig{{Slot: 0, TypeID: 46486}}); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	// Valid assumed reaction service so service-aware exact resolution accepts
	// the saved site.
	if err := industryfac.SaveAssumedServices(ctx, tx, user.ID, exactID, []int64{45537}); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	// Rig 46486 is a size-2 M-Set rig: Tatara (size 3) must reject it, while
	// a valid empty exact fit preserves Tatara's 0.75 hull time multiplier.
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, tataraEmptyID, []industryfac.FittedRig{{Slot: 0, TypeID: 46486}}); err == nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal("Tatara accepted size-2 composite reactor rig 46486")
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, tataraEmptyID, []industryfac.FittedRig{}); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	if err := industryfac.SaveAssumedServices(ctx, tx, user.ID, tataraEmptyID, []int64{45537}); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// The shared picker keeps legacy-tier Refineries free of exact rows for
	// tier-only consumers, while ProductRefineries lists both in one read.
	exactKey := "s:" + strconv.FormatInt(exactID, 10)
	legacyKey := "s:" + strconv.FormatInt(legacyID, 10)
	tataraEmptyKey := "s:" + strconv.FormatInt(tataraEmptyID, 10)
	legacySeen, productSeen := map[string]industryfac.Option{}, map[string]industryfac.Option{}
	for _, o := range industryfac.Refineries(ctx, app, user.ID, nil) {
		legacySeen[o.Key] = o
	}
	for _, o := range industryfac.ProductRefineries(ctx, app, user.ID, nil) {
		productSeen[o.Key] = o
	}
	if _, ok := legacySeen[exactKey]; ok {
		t.Fatal("legacy Refineries included a saved exact refinery")
	}
	if _, ok := legacySeen[legacyKey]; !ok {
		t.Fatal("legacy Refineries lost the legacy saved refinery")
	}
	exactOpt, ok := productSeen[exactKey]
	if !ok || !exactOpt.ExactFit || exactOpt.RigFitMode != "exact" || exactOpt.Label != "Exact Athanor (exact rig fit) (default)" ||
		exactOpt.Fac.MERig != reactionplan.RigNone || exactOpt.Fac.TERig != reactionplan.RigNone {
		t.Fatalf("ProductRefineries exact option = %+v (ok=%v)", exactOpt, ok)
	}
	if _, ok := productSeen[legacyKey]; !ok {
		t.Fatal("ProductRefineries lost the legacy saved refinery")
	}
	if emptyOpt, ok := productSeen[tataraEmptyKey]; !ok || !emptyOpt.ExactFit || emptyOpt.Label != "Tatara Hull Time (exact rig fit)" {
		t.Fatalf("ProductRefineries empty Tatara option = %+v (ok=%v)", emptyOpt, ok)
	}

	// Exact M-Set composite reactor rig on Athanor: both reactor products
	// (groups 429 and 428) match the real composite filter and get 0.978
	// material; time is Athanor 1.0 x Reactions V 0.8 = 2h 24m each.
	exactFac := exactKey
	code, raw := getPage(t, app, cookie, "/industry/reactions/plan/?target=900003&mode=runs&runs=1&rx=5&sub=0&hangar=0&fac="+exactFac)
	if code != 200 {
		t.Fatalf("exact planner status %d", code)
	}
	body := html.UnescapeString(raw)
	mustContain(t, "exact reaction planner", body,
		"Exact Athanor (exact rig fit)",
		"Exact rig fit: product-specific factors",
		"2h 24m each")
	if strings.Contains(body, "1h 19m each") {
		t.Fatal("exact planner used flattened legacy tier time")
	}

	// 200 x 0.978 = 196 composite inputs; the simple product (group 428) is
	// also a real composite reactor product, so 2 runs x 100 x 0.978 = 196.
	code, csvBody := getPage(t, app, cookie, "/industry/reactions/plan/?target=900003&mode=runs&runs=1&rx=5&sub=0&hangar=0&format=csv&fac="+exactFac)
	if code != 200 || !strings.Contains(csvBody, "need 196") || !strings.Contains(csvBody, "need 49") {
		t.Fatalf("exact plan CSV missing per-product needs (status %d):\n%s", code, csvBody)
	}
	if lineFor(csvBody, "Simple Product") == "" || !strings.Contains(lineFor(csvBody, "Simple Product"), "need 196") {
		t.Fatalf("exact Simple Product line:\n%s", lineFor(csvBody, "Simple Product"))
	}
	if lineFor(csvBody, "Raw A") == "" || !strings.Contains(lineFor(csvBody, "Raw A"), "need 49") {
		t.Fatalf("exact Raw A line:\n%s", lineFor(csvBody, "Raw A"))
	}
	if lineFor(csvBody, "Raw B") == "" || !strings.Contains(lineFor(csvBody, "Raw B"), "need 196") {
		t.Fatalf("exact Raw B line:\n%s", lineFor(csvBody, "Raw B"))
	}

	// Valid empty exact Tatara keeps the 0.75 hull time multiplier:
	// 10800 x 0.75 x 0.8 = 6480s (1h 48m each) with neutral material.
	code, raw = getPage(t, app, cookie, "/industry/reactions/plan/?target=900003&mode=runs&runs=1&rx=5&sub=0&hangar=0&fac="+tataraEmptyKey)
	if code != 200 {
		t.Fatalf("empty Tatara planner status %d", code)
	}
	body = html.UnescapeString(raw)
	mustContain(t, "empty Tatara planner", body,
		"Tatara Hull Time (exact rig fit)",
		"Exact rig fit: product-specific factors",
		"1h 48m each")
	code, csvBody = getPage(t, app, cookie, "/industry/reactions/plan/?target=900003&mode=runs&runs=1&rx=5&sub=0&hangar=0&format=csv&fac="+tataraEmptyKey)
	if code != 200 ||
		!strings.Contains(lineFor(csvBody, "Simple Product"), "need 200") ||
		!strings.Contains(lineFor(csvBody, "Raw B"), "need 200") {
		t.Fatalf("empty Tatara plan CSV missing neutral needs (status %d):\n%s", code, csvBody)
	}

	// A legacy saved refinery still uses its tier factors (null T2 = 0.9736).
	legacyFac := "s:" + strconv.FormatInt(legacyID, 10)
	code, csvBody = getPage(t, app, cookie, "/industry/reactions/plan/?target=900003&mode=runs&runs=1&rx=5&sub=0&hangar=0&format=csv&fac="+legacyFac)
	if code != 200 {
		t.Fatalf("legacy planner CSV status %d", code)
	}
	if !strings.Contains(lineFor(csvBody, "Simple Product"), "need 195") ||
		!strings.Contains(lineFor(csvBody, "Raw B"), "need 195") {
		t.Fatalf("legacy plan did not keep tier factors:\n%s", csvBody)
	}

	// Screener: exact facility is selectable, both supported formulas appear,
	// and the row duration uses the exact product time factor.
	code, raw = getPage(t, app, cookie, "/industry/reactions/?fac="+exactFac+"&rx=5")
	if code != 200 {
		t.Fatalf("exact screener status %d", code)
	}
	body = html.UnescapeString(raw)
	mustContain(t, "exact reaction screener", body,
		"Exact Athanor (exact rig fit)",
		"Exact rig fit: product-specific factors",
		"Composite Product",
		"Simple Product",
		"x200 / run · 2h 24m",
		"x100 / run · 2h 24m")
	if strings.Contains(body, "x200 / run · 1h 19m") {
		t.Fatal("exact screener flattened the composite row time factor")
	}

	// An exact saved refinery in high security cannot resolve any reaction:
	// omit its estimates rather than falling back to legacy tiers.
	var highID int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id, name, system_id, hull_type_id, activity, me_rig, te_rig, facility_tax_pct)
		VALUES ($1, 'Highsec Exact Athanor', 30000142, 35835, 'reaction', 't1', 't2', 0.5) RETURNING id`, user.ID).Scan(&highID); err != nil {
		t.Fatal(err)
	}
	tx, err = app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, highID, []industryfac.FittedRig{{Slot: 0, TypeID: 46486}}); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	// The real composite reactor service carries disallowInHighSec, so
	// SaveAssumedServices rejects it in high security; seed a stale saved
	// service row to exercise the high-security omission path.
	if _, err := tx.Exec(ctx, `INSERT INTO industry_facility_services(facility_id,slot,service_type_id) VALUES($1,0,45537)`, highID); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE user_industry_facilities SET service_fit_mode='assumed' WHERE id=$1`, highID); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	highFac := "s:" + strconv.FormatInt(highID, 10)
	code, raw = getPage(t, app, cookie, "/industry/reactions/?fac="+highFac+"&rx=5")
	if code != 200 {
		t.Fatalf("highsec exact screener status %d", code)
	}
	body = html.UnescapeString(raw)
	mustContain(t, "highsec exact screener omission", body,
		"Exact rig fit: 2 formulas unsupported by this fitting omitted.",
		"No formula matches these filters.")
	if strings.Contains(body, `data-row-sel`) {
		t.Fatal("highsec exact screener rendered a flattened formula row")
	}
	code, raw = getPage(t, app, cookie, "/industry/reactions/plan/?target=900003&mode=runs&runs=1&rx=5&fac="+highFac)
	if code != 200 {
		t.Fatalf("highsec exact planner status %d", code)
	}
	body = html.UnescapeString(raw)
	mustContain(t, "highsec exact planner omission", body,
		"This exact facility cannot resolve reaction factors for Composite Product.")
}

// lineFor returns the first newline-delimited line containing needle.
func lineFor(text, needle string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	return ""
}
