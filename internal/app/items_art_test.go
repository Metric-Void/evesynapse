package app

import (
	"context"
	"net/http"
	"net/http/httptest"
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

// TestItemPageSpecialtySections pins structure slots/defense/service
// slot mapping, skill training profiles and unlocks, mutaplasmid roll
// bands and abyssal compatibility, and NPC LP store offers on item pages.
func TestItemPageSpecialtySections(t *testing.T) {
	ctx := context.Background()
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")

	stmts := []string{
		// Categories and groups.
		`INSERT INTO sde_categories (category_id, name) VALUES
			(7, 'Module'), (9, 'Blueprint'), (16, 'Skill'), (17, 'Commodity'),
			(65, 'Structure'), (66, 'Structure Module')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES
			(46, 'Propulsion Module', 7),
			(920, 'Ship Blueprint', 9),
			(255, 'Gunnery', 16),
			(1964, 'Mutaplasmids', 17),
			(1404, 'Engineering Complex', 65),
			(1321, 'Structure Engineering Service Module', 66)`,
		// Types: structure, service module, skill, unlocked blueprint,
		// mutaplasmid, base module, abyssal result, LP requirement & reward.
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(35827, 'Sotiyo', 1404, 2200, 1),
			(35878, 'Standup Manufacturing Plant I', 1321, 2201, 1),
			(3300, 'Gunnery', 255, 150, 1),
			(7002, 'Fixture Cruiser Blueprint', 920, 0, 1),
			(47297, 'Unstable 50MN Microwarpdrive Mutaplasmid', 1964, 2400, 1),
			(12076, '50MN Microwarpdrive II', 46, 500, 1),
			(47408, '50MN Abyssal Microwarpdrive', 46, 0, 1),
			(31942, 'Federation Navy Warp Scrambler', 46, 600, 1),
			(448, 'Warp Scrambler I', 46, 601, 1)`,
		// Structure dogma attributes (slots + defense) and mutator attrs.
		`INSERT INTO sde_attribute_types (attribute_id, name, display_name, high_is_good, published, category_id) VALUES
			(9, 'hp', 'Structure Hitpoints', 1, 1, 4),
			(14, 'hiSlots', 'High Slots', 1, 1, 1),
			(1154, 'upgradeSlotsLeft', 'Rig Slots', 1, 1, 1),
			(2056, 'serviceSlots', 'Service Slots', 1, 1, 1),
			(263, 'shieldCapacity', 'Shield Capacity', 1, 1, 2),
			(265, 'armorHP', 'Armor Hitpoints', 1, 1, 3),
			(271, 'shieldEmDamageResonance', 'Shield EM Damage Resistance', 0, 1, 2),
			(6, 'capacitorNeed', 'Activation Cost', 0, 1, 5),
			(20, 'speedFactor', 'Maximum Velocity Bonus', 1, 1, 7)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35827, 14, 6), (35827, 1154, 3), (35827, 2056, 6),
			(35827, 263, 22500000), (35827, 265, 18000000), (35827, 9, 72000000),
			(35827, 271, 0.8)`,
		// Structure service slot effect (6306).
		`INSERT INTO sde_type_effects (type_id, effect_id, is_default) VALUES (35878, 6306, 0)`,
		// Skill metadata and reverse requirement (unlocks blueprint 7002).
		`INSERT INTO sde_skill_meta (type_id, rank, primary_attr, secondary_attr) VALUES (3300, 1, 167, 168)`,
		`INSERT INTO sde_requirements (type_id, skill_type_id, level) VALUES (7002, 3300, 3)`,
		// Mutaplasmid ranges and mappings.
		`INSERT INTO abyssal_ranges (mutator_type_id, attribute_id, min_mult, max_mult, sde_build) VALUES
			(47297, 6, 0.6, 1.4, 'test'),
			(47297, 20, 0.9, 1.1, 'test')`,
		`INSERT INTO abyssal_mappings (mutator_type_id, applicable_type_id, resulting_type_id, sde_build) VALUES
			(47297, 12076, 47408, 'test')`,
		// LP store corporation, offer, requirement, and regional valuation.
		`INSERT INTO lp_store_corps (corporation_id, name, state, offer_count) VALUES (1000181, 'Federal Defense Union', 'ok', 1)`,
		`INSERT INTO lp_offers (corporation_id, offer_id, type_id, quantity, lp_cost, isk_cost, ak_cost) VALUES (1000181, 14683, 31942, 1, 10000, 4000000, 0)`,
		`INSERT INTO lp_offer_requirements (corporation_id, offer_id, type_id, quantity) VALUES (1000181, 14683, 448, 1)`,
		`INSERT INTO lp_offer_values (region_id, corporation_id, offer_id, type_id, quantity, lp_cost, isk_cost, required_cost, unit_sell, unit_buy, isk_per_lp_sell, isk_per_lp_buy, unpriced_reason, daily_volume, updated_at)
			VALUES (10000002, 1000181, 14683, 31942, 1, 10000, 4000000, 50000, 12000000, 9000000, 750.5, 495.0, '', 25, NOW())`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed specialty fixture: %v\n%s", err, stmt)
		}
	}

	// 1. Structure page: slots, defense resists, My Structures link; no ship workbench.
	code, body := getPage(t, app, cookie, "/items/type/35827/")
	if code != http.StatusOK {
		t.Fatalf("structure page: status %d", code)
	}
	mustContain(t, "/items/type/35827/", body,
		"Service slots", "Rig slots", "High slots",
		"Defense", "22,500,000 HP", "20%",
		`href="/industry/structures/"`, "Manage in My Structures")
	if strings.Contains(body, "Open in the workbench") {
		t.Errorf("structure page must not show ship workbench link")
	}

	// 2. Structure service module: Service slot in Fits to.
	code, body = getPage(t, app, cookie, "/items/type/35878/")
	if code != http.StatusOK {
		t.Fatalf("structure module page: status %d", code)
	}
	mustContain(t, "/items/type/35878/", body, "Fits to", "Service slot")

	// 3. Skill page: training profile, SP table, Skill Plans link, blueprint unlock uses /bp.
	code, body = getPage(t, app, cookie, "/items/type/3300/")
	if code != http.StatusOK {
		t.Fatalf("skill page: status %d", code)
	}
	mustContain(t, "/items/type/3300/", body,
		"Training", "Perception", "Willpower", "256,000",
		"Required by", "Fixture Cruiser Blueprint", "Level III",
		`types/7002/bp?size=64`)
	if strings.Contains(body, "types/7002/icon") {
		t.Errorf("skill unlock blueprint row must use /bp, not /icon")
	}

	// 4. Mutaplasmid page: roll ranges and compatible modules.
	code, body = getPage(t, app, cookie, "/items/type/47297/")
	if code != http.StatusOK {
		t.Fatalf("mutaplasmid page: status %d", code)
	}
	mustContain(t, "/items/type/47297/", body,
		"Stat roll ranges", "Activation Cost", "0.60x to 1.40x", "-40%", "&#43;40%",
		"Compatible modules", "50MN Abyssal Microwarpdrive", "50MN Microwarpdrive II")

	// 5. Abyssal result page: mutaplasmids, base modules, contracts CTA.
	code, body = getPage(t, app, cookie, "/items/type/47408/")
	if code != http.StatusOK {
		t.Fatalf("abyssal page: status %d", code)
	}
	mustContain(t, "/items/type/47408/", body,
		"Created by mutaplasmids", "Unstable 50MN Microwarpdrive Mutaplasmid",
		"Compatible base modules", "50MN Microwarpdrive II",
		`href="/contracts/search/?item_type=47408"`)

	// 6. Mutable base module page: Abyssal mutation section.
	code, body = getPage(t, app, cookie, "/items/type/12076/")
	if code != http.StatusOK {
		t.Fatalf("base module page: status %d", code)
	}
	mustContain(t, "/items/type/12076/", body,
		"Abyssal mutation", "50MN Abyssal Microwarpdrive", "Unstable 50MN Microwarpdrive Mutaplasmid")

	// 7. LP store item page: offers, corp link, required item, ISK/LP.
	code, body = getPage(t, app, cookie, "/items/type/31942/")
	if code != http.StatusOK {
		t.Fatalf("lp item page: status %d", code)
	}
	mustContain(t, "/items/type/31942/", body,
		"LP Store offers", "Federal Defense Union",
		"10,000", "4,000,000.00", "Warp Scrambler I", "495.00",
		`href="/market/lp/?item=Federation&#43;Navy&#43;Warp&#43;Scrambler&amp;minvol=0"`)

	// 8. Section fragment endpoint returns the data-frag-root panel with noindex header.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/items/type/3300/section/unlocks?page=1", nil)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unlocks fragment: status %d", rec.Code)
	}
	if got := rec.Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
		t.Errorf("unlocks fragment X-Robots-Tag = %q, want noindex, nofollow", got)
	}
	mustContain(t, "/items/type/3300/section/unlocks", rec.Body.String(),
		`id="ib-unlocks" data-frag-root`, "Fixture Cruiser Blueprint")
}
