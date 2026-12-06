package app

import (
	"context"
	"html"
	"strconv"
	"testing"
)

// TestReactionFacilitiesResolve pins how the Reactions tools and the
// Build Planner resolve their structures: the preset default and its
// median cost index, a saved refinery's band and wormhole cost index
// override, a saved engineering complex's system, rigs and tax, and
// the refinery a Build Planner reaction runs in. A wrong factor here
// misprices every plan silently.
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
		(30000142, 'manufacturing', 0.05, now())`)
	exec(`INSERT INTO sde_groups (group_id, name, category_id) VALUES (429, 'Composite', 4), (900, 'Widgets', 6) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, published) VALUES
		(900001, 'Widget', 900, 1), (900002, 'Widget Blueprint', 900, 1),
		(900003, 'Testite', 429, 1), (900004, 'Testite Reaction Formula', 429, 1)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, is_reaction) VALUES
		(900002, 900001, 1, 100, 600, false), (900004, 900003, 200, 1000, 10800, true)`)
	exec(`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
		(900002, 900003, 2), (900004, 34, 100)`)

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")
	exec(`INSERT INTO user_industry_facilities (user_id, name, system_id, hull_type_id, activity, me_rig, te_rig, facility_tax_pct, sci_override_pct, is_default) VALUES
		(` + strconv.FormatInt(user.ID, 10) + `, 'J Tatara', 31000005, 35836, 'reaction', 't2', 't2', 0.5, 3.1, true),
		(` + strconv.FormatInt(user.ID, 10) + `, 'Jita Sotiyo', 30000142, 35827, 'manufacturing', 't2', 't2', 1, NULL, true)`)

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

	// The Build Planner: the saved default complex sets the system,
	// rigs and tax, and the reaction runs in the saved refinery.
	_, body = getPage(t, app, cookie, "/planner/?product=900001&react=1")
	body = html.UnescapeString(body)
	mustContain(t, "build planner", body,
		"Build system Jita · Jita Sotiyo · Building in Sotiyo · T2 rigs",
		"facility tax 1%",
		"Reactions run in J Tatara: material -2.64%, time -55.8% (Reactions V assumed), SCI 3.10% (entered by you), tax 0.50%.",
		`name="rig" form="plan-form" disabled`)
}
