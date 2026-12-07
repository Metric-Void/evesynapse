package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestItemPageArtVariants: the item page's art is the type's
// render with its icon as fallback, except blueprint-category
// types (blueprints, reaction formulas), which have neither
// asset on the image server and must use the /bp image with no
// fallback.
func TestItemPageArtVariants(t *testing.T) {
	ctx := context.Background()
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (900, 'Fixture Category')`,
		`INSERT INTO sde_categories (category_id, name) VALUES (9, 'Blueprint')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (910, 'Fixture Minerals', 900)`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (920, 'Fixture Blueprints', 9)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (34, 'Tritanium', 910, 2, 1)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (7001, 'Fixture Blueprint', 920, 0, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}

	code, body := getPage(t, app, cookie, "/items/type/7001/")
	if code != http.StatusOK {
		t.Fatalf("blueprint item page: status %d", code)
	}
	mustContain(t, "/items/type/7001/", body,
		`src="https://images.evetech.net/types/7001/bp?size=128"`)
	for _, bad := range []string{"types/7001/render", "types/7001/icon"} {
		if strings.Contains(body, bad) {
			t.Errorf("blueprint item page references %s, which the image server does not have", bad)
		}
	}

	code, body = getPage(t, app, cookie, "/items/type/34/")
	if code != http.StatusOK {
		t.Fatalf("mineral item page: status %d", code)
	}
	mustContain(t, "/items/type/34/", body,
		`src="https://images.evetech.net/types/34/icon?size=128"`)

	// Seed a reaction formula, reaction product, blueprint with
	// invention, reprocessing ore, and PI commodity to verify
	// kind-specific item pages render their recipes and yields.
	for _, stmt := range []string{
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(46166, 'Titanium Carbide Reaction Formula', 920, 0, 1),
			(16670, 'Titanium Carbide', 910, 2, 1),
			(16634, 'Atmospheric Gases', 910, 2, 1),
			(7002, 'Fixture Ship', 910, 2, 1),
			(7003, 'Fixture T2 Blueprint', 920, 0, 1),
			(1230, 'Veldspar', 910, 2, 1),
			(2393, 'Bacteria', 910, 2, 1),
			(2073, 'Microorganisms', 910, 2, 1),
			(45746, 'Reactions', 910, 2, 1)
			ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_type_physics (type_id, mass, volume, capacity, portion_size) VALUES
			(1230, 0, 0.1, 0, 100) ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, copying_time_seconds, is_reaction) VALUES
			(46166, 16670, 10000, 1000, 10800, 0, true),
			(7001, 7002, 1, 10, 3600, 1800, false)
			ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(46166, 16634, 100),
			(7001, 34, 500)
			ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprint_skills (blueprint_type_id, skill_type_id, level) VALUES
			(46166, 45746, 1)
			ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_invention (blueprint_type_id, product_type_id, runs) VALUES
			(7001, 7003, 10) ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_reprocessing (type_id, material_type_id, quantity) VALUES
			(1230, 34, 415) ON CONFLICT DO NOTHING`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed industry sde: %v", err)
		}
	}

	// Reaction formula page: output, cycle time, input, skill, planner link, no /icon for itself.
	_, body = getPage(t, app, cookie, "/items/type/46166/")
	mustContain(t, "reaction formula", body,
		"Reaction formula", "Titanium Carbide", "10,000", "Atmospheric Gases", "Reactions",
		`href="/industry/reactions/plan/?target=16670"`)
	if strings.Contains(body, "types/46166/icon") {
		t.Error("reaction formula page references /icon for itself")
	}

	// Reaction product page: links back to formula and Reaction Planner.
	_, body = getPage(t, app, cookie, "/items/type/16670/")
	mustContain(t, "reaction product", body,
		"Produced by reaction", "Titanium Carbide Reaction Formula", "Atmospheric Gases",
		`href="/industry/reactions/plan/?target=16670"`)

	// Blueprint page: activity times, BOM, invention target, Build Planner link.
	_, body = getPage(t, app, cookie, "/items/type/7001/")
	mustContain(t, "blueprint", body,
		"Fixture Ship", "Tritanium", "500", "Fixture T2 Blueprint", "10 runs",
		`href="/planner/?product=7002"`)

	// Ore page: batch tag and reprocessing yield table.
	_, body = getPage(t, app, cookie, "/items/type/1230/")
	mustContain(t, "ore reprocessing", body,
		"Batch 100", "0.1 m³", "Reprocessing yield", "Tritanium", "415")

	// PI commodity page: tier, schematic inputs, processor, PI Planner link.
	_, body = getPage(t, app, cookie, "/items/type/2393/")
	mustContain(t, "pi commodity", body,
		"Planetary Industry", "P1", "Basic Industry Facility", "Microorganisms",
		`href="/industry/pi/?product=Bacteria"`)
}
