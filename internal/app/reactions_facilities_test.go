package app

import (
	"context"
	"html"
	"math"
	"strconv"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// TestReactionFacilitiesResolve pins how My Structures, Reactions,
// Build Planner and Profit resolve structures: preset defaults,
// saved refineries and engineering complexes (including mixed ME/TE
// rigs and wormhole SCI overrides), corp complex rig detection, and
// Profit material bonus inheritance vs manual override.
func TestReactionFacilitiesResolve(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, sql); err != nil {
			t.Fatalf("seed: %v\n%s", err, sql)
		}
	}
	exec(`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES
		(30000142, 'Jita', 10000002, 0.946), (30002813, 'Tama', 10000033, 0.3),
		(30004759, 'X-7OMU', 10000060, -0.4), (30004760, 'Null Two', 10000060, -0.5),
		(30004761, 'Null Idle', 10000060, -0.6), (31000005, 'Thera', 11000031, -1.0)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO industry_cost_indices (solar_system_id, activity, cost_index, fetched_at) VALUES
		(30004759, 'reaction', 0.042, now()), (30004760, 'reaction', 0.02, now()),
		(30004761, 'reaction', 0.0014, now()), (30002813, 'reaction', 0.031, now()),
		(30000142, 'manufacturing', 0.05, now()), (30002813, 'manufacturing', 0.04, now())`)
	exec(`INSERT INTO sde_groups (group_id, name, category_id) VALUES
		(429, 'Composite', 4), (900, 'Widgets', 6),
		(1826, 'Structure Engineering Rig M - Basic Medium Ship ME', 66),
		(1827, 'Structure Engineering Rig M - Basic Medium Ship TE', 66)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, published) VALUES
		(900001, 'Widget', 900, 1), (900002, 'Widget Blueprint', 900, 1),
		(900003, 'Testite', 429, 1), (900004, 'Testite Reaction Formula', 429, 1),
		(35825, 'Raitaru', 900, 1), (35827, 'Sotiyo', 900, 1),
		(37146, 'Standup M-Set Basic Medium Ship Manufacturing Material Efficiency I', 1826, 1),
		(37147, 'Standup M-Set Basic Medium Ship Manufacturing Material Efficiency II', 1826, 1),
		(37162, 'Standup M-Set Basic Small Ship Manufacturing Time Efficiency I', 1827, 1),
		(37153, 'Standup M-Set Basic Medium Ship Manufacturing Time Efficiency II', 1827, 1)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
		(35825, 2600, 0.99), (35825, 2601, 0.97), (35825, 2602, 0.85),
		(35827, 2600, 0.99), (35827, 2601, 0.95), (35827, 2602, 0.70),
		(37146, 2594, -2), (37146, 2355, 1.0), (37146, 2356, 1.9), (37146, 2357, 2.1),
		(37147, 2594, -2.4), (37147, 2355, 1.0), (37147, 2356, 1.9), (37147, 2357, 2.1),
		(37162, 2593, -20), (37162, 2355, 1.0), (37162, 2356, 1.9), (37162, 2357, 2.1),
		(37153, 2593, -24), (37153, 2355, 1.0), (37153, 2356, 1.9), (37153, 2357, 2.1)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, is_reaction) VALUES
		(900002, 900001, 1, 100, 600, false), (900004, 900003, 200, 1000, 10800, true)`)
	exec(`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
		(900002, 900003, 2), (900004, 34, 100)`)

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")

	const (
		savedSotiyoSID = int64(1035000000201)
		corpRaitaruSID = int64(1035000000202)
	)
	exec(`INSERT INTO user_industry_facilities (user_id, name, structure_id, system_id, hull_type_id, activity, me_rig, te_rig, facility_tax_pct, sci_override_pct, is_default) VALUES
		(` + strconv.FormatInt(user.ID, 10) + `, 'J Tatara', NULL, 31000005, 35836, 'reaction', 't2', 't2', 0.5, 3.1, true),
		(` + strconv.FormatInt(user.ID, 10) + `, 'Jita Sotiyo', ` + strconv.FormatInt(savedSotiyoSID, 10) + `, 30000142, 35827, 'manufacturing', 't2', 't2', 1, NULL, true),
		(` + strconv.FormatInt(user.ID, 10) + `, 'Thera Azbel', NULL, 31000005, 35826, 'manufacturing', 't2', 't1', 0.5, 2.5, false)`)

	// Seed a corp Raitaru in Tama (Lowsec) fitted with T1 ME + T2 TE rigs.
	seedSnapshot(t, q, fixtureCharA, esi.SnapCorpStructures, esi.CorpStructures{
		{
			StructureID: corpRaitaruSID, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30002813,
			Name: "Tama Corp Raitaru", State: "shield_vulnerable",
			Services: []esi.CorpStructureService{{Name: "Manufacturing (Standard)", State: "online"}},
		},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 8001, TypeID: 37146, LocationID: corpRaitaruSID, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 8002, TypeID: 37153, LocationID: corpRaitaruSID, LocationType: "item", LocationFlag: "RigSlot1", Quantity: 1},
	})
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)

	// Signed out: the Nullsec Tatara preset at the median reaction
	// cost index of the null systems that run reactions (0.042 and
	// 0.02; the idle floor system is left out).
	_, body := getAnon(t, app, "/industry/reactions/plan/")
	mustContain(t, "reaction planner, signed out", html.UnescapeString(body),
		"Tatara (Nullsec) · Mat -2.64% · Time -55.8% · SCI 3.10% + Tax 0.00% + 4% SCC",
		"median Nullsec system with reaction jobs")

	// Signed in: the saved default refinery, a wormhole with the
	// cost index entered by hand.
	_, body = getPage(t, app, cookie, "/industry/reactions/plan/")
	mustContain(t, "reaction planner, signed in", html.UnescapeString(body),
		"Tatara (Wormhole) · Mat -2.64% · Time -55.8% · SCI 3.10% + Tax 0.50% + 4% SCC",
		"SCI: entered by you")

	// My Structures: split into Engineering complexes (manufacturing
	// SCI and real Mat/Time) and Refineries, plus detected corp complex.
	_, body = getPage(t, app, cookie, "/industry/structures/")
	body = html.UnescapeString(body)
	mustContain(t, "my structures", body,
		"Engineering complexes",
		"Refineries",
		"Jita Sotiyo",
		"5.00% / 1.00%",
		"-3.38% / -46.8%",
		"Legacy tier estimate",
		"J Tatara",
		"3.10% / 0.50%",
		"-2.64% / -44.8%")
	if strings.Contains(body, "ME T1 / TE T2") {
		t.Fatal("detected corporation rigs were presented as a saved facility")
	}

	// The Build Planner: the saved default complex sets the system,
	// rigs and tax; detected corp structures are not configured facilities.
	_, body = getPage(t, app, cookie, "/planner/?product=900001&react=1")
	body = html.UnescapeString(body)
	mustContain(t, "build planner", body,
		"Build system Jita · Jita Sotiyo · Building in Sotiyo · T2 rigs",
		"facility tax 1%",
		"Reactions run in J Tatara: material -2.64%, time -55.8% (Reactions V assumed), SCI 3.10% (entered by you), tax 0.50%.",
		`name="rig" form="plan-form" disabled`)
	if strings.Contains(body, "Tama Corp Raitaru (corp") {
		t.Fatal("detected corp structure was offered as a configured facility")
	}

	// Build Planner with saved wormhole complex (mixed T2 ME / T1 TE
	// and entered wormhole SCI override).
	rows, err := q.ListUserIndustryFacilities(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	var whID int64
	for _, r := range rows {
		if r.Name == "Thera Azbel" {
			whID = r.ID
		}
	}
	_, body = getPage(t, app, cookie, "/planner/?product=900001&structure=s:"+strconv.FormatInt(whID, 10))
	body = html.UnescapeString(body)
	mustContain(t, "build planner wormhole mixed rigs", body,
		"Build system Thera · Thera Azbel · Building in Azbel · T2 ME / T1 TE",
		"Index 2.50%")

	// Profit Analysis bonus resolution: linked saved Sotiyo (Highsec
	// T2 ME = 3.376%), no automatic bonus for a detected corp structure,
	// and manual override precedence.
	bonuses := app.resolveFacilityBonuses(ctx, user.ID, []int64{fixtureCharA})
	gotSaved, ok := bonuses[savedSotiyoSID]
	if !ok || gotSaved.Source != "saved_structure" || math.Abs(gotSaved.Bonus-3.376) > 0.01 {
		t.Fatalf("saved structure bonus = %+v (ok=%v), want saved_structure ~3.376%%", gotSaved, ok)
	}
	if gotCorp, ok := bonuses[corpRaitaruSID]; ok {
		t.Fatalf("detected corp structure supplied a configured bonus: %+v", gotCorp)
	}
	if err := q.UpsertFacilityBonus(ctx, db.UpsertFacilityBonusParams{
		UserID: user.ID, FacilityID: savedSotiyoSID, MaterialBonus: 7.5,
	}); err != nil {
		t.Fatal(err)
	}
	overridden := app.resolveFacilityBonuses(ctx, user.ID, []int64{fixtureCharA})[savedSotiyoSID]
	if !overridden.Manual || overridden.Source != "user_declared" || overridden.Bonus != 7.5 {
		t.Fatalf("manual override bonus = %+v, want user_declared 7.5%%", overridden)
	}
}
