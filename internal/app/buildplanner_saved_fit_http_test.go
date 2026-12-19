package app

// End-to-end Build Planner regression for a saved exact manufacturing
// facility with real SDE service/rig rows, persisted in Postgres and
// requested through the real /planner/ router. One rig matches the root
// product's group only, so root and child must resolve different exact
// factors rather than flattening the root's factors, legacy tiers, or no
// bonuses.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/app/buildplanner"
	"evesynapse/internal/esi"
)

const (
	bseRootProduct     int64 = 920101
	bseChildProduct    int64 = 920102
	bseMatchingRig     int64 = 920301
	bseNoModifierRig   int64 = 920302
	bseService         int64 = 35878
	bseRootOnlyService int64 = 920401
	bseCharacterID     int64 = 920001
)

const bseExactNotice = "This facility has exact rig slots whose product-specific factors are unavailable for a product in this plan. Review the facility or use a legacy-tier facility."

// seedBuildPlannerExactHTTPFixture installs a self-contained SDE fixture:
// Raitaru hull role factors, one SDE rig applying to root group 25 only
// (material -2%, time -10%, cost -4%), a service covering both products,
// a root-only service, and a rig with fitting facts but no modifiers.
func seedBuildPlannerExactHTTPFixture(t *testing.T, app *Application) {
	t.Helper()
	_, err := app.pool.Exec(context.Background(), `
		INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge');
		INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30000142, 'Jita', 10000002, 0.9);
		INSERT INTO sde_groups (group_id, name, category_id) VALUES
			(18, 'Mineral', 4), (25, 'Frigate', 6), (324, 'Assault Frigate', 6),
			(1404, 'Engineering Complex', 65), (1824, 'Structure Rig', 66), (999, 'Structure Service', 66);
		INSERT INTO sde_types (type_id, name, group_id, published) VALUES
			(34, 'Tritanium', 18, 1), (35, 'Pyerite', 18, 1), (35825, 'Raitaru', 1404, 1),
			(920101, 'Exact Fixture Hull', 25, 1), (920102, 'Exact Fixture Component', 324, 1),
			(920201, 'Exact Fixture Hull Blueprint', 0, 1), (920202, 'Exact Fixture Component Blueprint', 0, 1),
			(920301, 'Standup M-Set Fixture Manufacturing Rig', 1824, 1),
			(920302, 'Standup M-Set Fixture Rig Missing Modifiers', 1824, 1),
			(35878, 'Manufacturing Plant', 999, 1), (920401, 'Root Only Manufacturing Plant', 999, 1);
		INSERT INTO sde_attribute_types (attribute_id, name, default_value) VALUES
			(11, 'powerOutput', 0), (30, 'power', 0), (48, 'cpuOutput', 0), (50, 'cpu', 0),
			(1074, 'disallowInEmpireSpace', 0), (1132, 'upgradeCapacity', 0), (1137, 'rigSlots', 0),
			(1153, 'upgradeCost', 0), (1299, 'canFitShipGroup02', 0), (1544, 'maxGroupFitted', 0),
			(1547, 'rigSize', 0), (1970, 'disallowInHighSec', 0), (2056, 'serviceSlots', 0),
			(2355, 'highSecModifier', 1), (2356, 'lowSecModifier', 1.9), (2357, 'nullSecModifier', 2.1),
			(2431, 'maxTypeFitted', 0), (2544, 'fixtureRigMaterialSource', 0),
			(2545, 'fixtureRigTimeSource', 0), (2546, 'fixtureRigCostSource', 0),
			(2581, 'onlineMaxSecurityClass', 0), (2593, 'fixtureRigTimePercent', 0),
			(2594, 'fixtureRigMaterialPercent', 0), (2595, 'fixtureRigCostPercent', 0);
		INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35825, 1137, 3), (35825, 1547, 2), (35825, 1132, 400),
			(35825, 2600, 0.99), (35825, 2601, 0.97), (35825, 2602, 0.85),
			(35825, 2056, 3), (35825, 48, 12000), (35825, 11, 800000),
			(920301, 1547, 2), (920301, 1153, 100), (920301, 1544, 1),
			(920301, 1299, 1404), (920301, 2355, 1),
			(920301, 2594, -2), (920301, 2593, -10), (920301, 2595, -4),
			(920302, 1547, 2), (920302, 1153, 100), (920302, 1544, 1),
			(920302, 1299, 1404), (920302, 2355, 1),
			(35878, 30, 60000), (35878, 50, 300), (35878, 1299, 1404), (35878, 2431, 1),
			(920401, 30, 60000), (920401, 50, 300), (920401, 1299, 1404), (920401, 2431, 1);
		INSERT INTO sde_type_effects (type_id, effect_id) VALUES
			(920301, 2663), (920301, 6812), (920301, 6813), (920301, 6814),
			(920302, 2663), (35878, 6306), (920401, 6306);
		INSERT INTO sde_effects (effect_id, name) VALUES
			(2663, 'rigSlot'), (6306, 'service'), (6812, 'bseRigMaterial'),
			(6813, 'bseRigTime'), (6814, 'bseRigCost');
		INSERT INTO sde_effect_modifiers (effect_id, domain, func, modified_attr, modifying_attr, operation) VALUES
			(6812, 'structureID', 'ItemModifier', 2544, 2594, 6),
			(6813, 'structureID', 'ItemModifier', 2545, 2593, 6),
			(6814, 'structureID', 'ItemModifier', 2546, 2595, 6);
		INSERT INTO sde_industry_filters (filter_id, name) VALUES (5, 'Frigate hulls');
		INSERT INTO sde_industry_filter_members (filter_id, member_kind, member_id) VALUES (5, 'group', 25);
		INSERT INTO sde_industry_modifiers (type_id, activity, dimension, attribute_id, filter_id) VALUES
			(920301, 'manufacturing', 'material', 2544, 5),
			(920301, 'manufacturing', 'time', 2545, 5),
			(920301, 'manufacturing', 'cost', 2546, 5);
		INSERT INTO sde_industry_lines (line_id, activity_id, name, base_material, base_time) VALUES
			(175, 1, 'Basic Manufacturing', 1, 1), (176, 1, 'Root Only Manufacturing', 1, 1);
		INSERT INTO sde_industry_line_details (line_id, member_kind, member_id) VALUES
			(175, 'category', 6), (176, 'group', 25);
		INSERT INTO sde_industry_installation_lines (type_id, line_id) VALUES (35878, 175), (920401, 176);
		INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, is_reaction) VALUES
			(920201, 920101, 1, 100, 3600, false), (920202, 920102, 1, 100, 1800, false);
		INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(920201, 920102, 5), (920201, 34, 40), (920202, 35, 10);
		INSERT INTO industry_cost_indices (solar_system_id, activity, cost_index, fetched_at) VALUES
			(30000142, 'manufacturing', 0.05, now());
	`)
	if err != nil {
		t.Fatalf("seed exact planner SDE fixture: %v", err)
	}
}

// seedBuildPlannerExactHTTPPrices plants the stored Forge sell rows the
// planner prices materials from and the guide rows supplying adjusted
// prices for job fees. Leaf prices are 10 and 20 ISK; the child product's
// adjusted price is 250 ISK (small root fee base) and market sell 10,000 ISK.
func seedBuildPlannerExactHTTPPrices(t *testing.T, app *Application) {
	t.Helper()
	app.prices[34] = esi.MarketPrice{TypeID: 34, AveragePrice: 10, AdjustedPrice: 10}
	app.prices[35] = esi.MarketPrice{TypeID: 35, AveragePrice: 20, AdjustedPrice: 20}
	app.prices[bseRootProduct] = esi.MarketPrice{TypeID: bseRootProduct, AveragePrice: 1000000, AdjustedPrice: 100000}
	app.prices[bseChildProduct] = esi.MarketPrice{TypeID: bseChildProduct, AveragePrice: 10000, AdjustedPrice: 250}
	_, err := app.db.ExecContext(context.Background(), `
		INSERT INTO market_region_stats (region_id, type_id, best_sell, updated_at) VALUES
			(10000002, 34, 10, now()), (10000002, 35, 20, now()),
			(10000002, 920101, 1000000, now()), (10000002, 920102, 10000, now())`)
	if err != nil {
		t.Fatalf("seed exact planner prices: %v", err)
	}
}

func savedFitFindNode(n *buildplanner.NodeDTO, id int64) *buildplanner.NodeDTO {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, kid := range n.Kids {
		if hit := savedFitFindNode(kid, id); hit != nil {
			return hit
		}
	}
	return nil
}

func savedFitPlan(t *testing.T, app *Application, cookie *http.Cookie, path string) buildplanner.Payload {
	t.Helper()
	code, body := getPage(t, app, cookie, path)
	if code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200; body=%.400s", path, code, body)
	}
	var p buildplanner.Payload
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("decode %s: %v; body=%.400s", path, err, body)
	}
	return p
}

// assertSavedExactPlan asserts the hand-calculated payload of the saved exact
// Raitaru, 10 root runs, 1% facility tax and 5% Jita manufacturing index:
//
//	Root exact factors (rig applies to group 25 only):
//	  material 0.99*0.98=0.9702, time 0.85*0.90=0.765, cost 0.97*0.96=0.9312
//	Child exact factors (rig filter excludes group 324):
//	  material 0.99, time 0.85, cost 0.97
//	Root runs 10: component ceil(5*10*0.9702)=49, Tritanium 389.
//	Child runs 49: Pyerite ceil(10*49*0.99)=486.
//	Root time 3600*10*0.765=27540s; child time 1800*49*0.85=74970s.
//	Root fee 16500*(0.05*0.9312+0.01+0.04)=1593.24 ISK.
//	Child fee 9800*(0.05*0.97+0.01+0.04)=965.30 ISK.
//	Materials 389*10+486*20=13610 ISK; fees 2558.54 ISK; elapsed 27540+74970.
func assertSavedExactPlan(t *testing.T, p buildplanner.Payload) {
	t.Helper()
	if p.Root == nil || p.Root.ID != bseRootProduct || p.Name != "Exact Fixture Hull" || p.Produced != 10 {
		t.Fatalf("root = %+v name=%q produced=%d, want product %d/10", p.Root, p.Name, p.Produced, bseRootProduct)
	}
	for _, want := range []struct {
		id, need, runs, timeSec, job, materials, buildCost int64
	}{
		{bseRootProduct, 10, 10, 27540, 159324, 1361000, 1520324},
		{bseChildProduct, 49, 49, 74970, 96530, 972000, 1068530},
	} {
		n := savedFitFindNode(p.Root, want.id)
		if n == nil || n.Need != want.need || n.Runs != want.runs || n.TimeSec != want.timeSec ||
			n.Job != want.job || !n.JobKnown || n.Materials != want.materials || n.BuildCost != want.buildCost {
			t.Errorf("node %d = %+v; want need/runs %d/%d time %d job %d materials %d buildCost %d",
				want.id, n, want.need, want.runs, want.timeSec, want.job, want.materials, want.buildCost)
		}
	}
	for _, want := range []struct{ id, need, materials int64 }{{34, 389, 389000}, {35, 486, 972000}} {
		n := savedFitFindNode(p.Root, want.id)
		if n == nil || n.Need != want.need || n.Materials != want.materials {
			t.Errorf("leaf %d = %+v, want need %d materials %d", want.id, n, want.need, want.materials)
		}
	}
	for _, want := range []struct{ id, qty, unit, cost int64 }{{34, 389, 1000, 389000}, {35, 486, 2000, 972000}} {
		found := false
		for _, line := range p.Full.Shopping {
			if line.TypeID == want.id {
				found = true
				if line.Qty != want.qty || line.Unit != want.unit || line.Cost != want.cost {
					t.Errorf("shopping %d = %+v, want qty/unit/cost %d/%d/%d", want.id, line, want.qty, want.unit, want.cost)
				}
			}
		}
		if !found {
			t.Errorf("shopping line %d missing", want.id)
		}
	}
	if p.Full.Materials != 1361000 || p.Full.Fees != 255854 || p.Full.Landed != 1616854 || p.Full.Elapsed != 102510 ||
		!p.Full.FeesKnown || !p.Full.Complete || !p.Full.Known || !p.Full.ProfKnown {
		t.Errorf("full totals = %+v, want materials 1361000 fees 255854 landed 1616854 elapsed 102510 all known", p.Full)
	}
}

func TestBuildPlannerSavedExactFitHTTP(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedBuildPlannerExactHTTPFixture(t, app)
	seedBuildPlannerExactHTTPPrices(t, app)

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	ch := seedCharacter(t, q, user.ID, bseCharacterID, "Exact Fixture Pilot")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)

	// Save the exact facility through the real Structures form.
	baseForm := url.Values{
		"services": {"1"}, "name": {"Exact Fixture Raitaru"}, "system": {"Jita"}, "hull": {"35825"},
		"structure_id": {""}, "me": {"t2"}, "te": {"t2"}, "tax": {"1"}, "sci": {""},
		"courier_isk": {"0"}, "courier_m3": {"1"}, "courier_pct": {"0"},
		"auto_present": {"1"}, "default": {"1"}, "eligible_for_auto": {"1"},
		"exact_fit": {"1"}, "rig_slot": {strconv.FormatInt(bseMatchingRig, 10), "", ""},
		"service": {strconv.FormatInt(bseService, 10)},
	}
	if code, body := postForm(t, app, cookie, "/industry/structures/", baseForm); code != http.StatusSeeOther {
		t.Fatalf("create exact facility status = %d, want 303; body=%s", code, body)
	}
	id := step2AcceptanceFacilityID(t, app, user.ID, "Exact Fixture Raitaru")
	jsonPath := fmt.Sprintf("/planner/?product=%d&runs=10&structure=s:%d&format=json", bseRootProduct, id)
	assertSavedExactPlan(t, savedFitPlan(t, app, cookie, jsonPath))

	// Real page uses the exact fit, with no legacy T2 rig label.
	pagePath := fmt.Sprintf("/planner/?product=%d&runs=10&structure=s:%d", bseRootProduct, id)
	code, page := getPage(t, app, cookie, pagePath)
	if code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", pagePath, code)
	}
	mustContain(t, pagePath, page, "Exact Fixture Raitaru · exact rig fit", `data-rig-fit="exact"`, "Product-specific rigs")
	if strings.Contains(page, "Raitaru · T2 rigs") {
		t.Fatal("exact saved facility page still labels the legacy T2 rig tier")
	}

	// Courier-only edit through the real Structures form; all other settings
	// (including exact slot and service) travel unchanged.
	edit := step2AcceptanceClone(baseForm)
	edit.Set("id", strconv.FormatInt(id, 10))
	edit.Set("courier_isk", "100")
	edit.Set("courier_m3", "10")
	edit.Set("courier_pct", "2")
	if code, body := postForm(t, app, cookie, "/industry/structures/", edit); code != http.StatusSeeOther {
		t.Fatalf("courier-only edit status = %d, want 303; body=%s", code, body)
	}
	got := step2AcceptanceReadFacility(t, app, id)
	if got.Mode != "exact" || got.RigCount != 1 || got.CourierISK != 100 || got.CourierM3 != 10 || got.CourierPct != 2 {
		t.Fatalf("after courier edit = %+v, want exact rig with courier 100/10/2", got)
	}
	// Same exact expectations before and after prove the courier edit leaves
	// manufacturing quantities, time, costs and totals unchanged.
	assertSavedExactPlan(t, savedFitPlan(t, app, cookie, jsonPath))

	// Negative paths saved via the real Structures form: an explicit
	// incompatible service, missing assumed services, or a rig with no SDE
	// modifier sources must reject the plan, never use a legacy scalar.
	for _, tc := range []struct {
		name   string
		mutate func(url.Values)
	}{
		{"Incompatible Service Raitaru", func(f url.Values) { f.Set("service", strconv.FormatInt(bseRootOnlyService, 10)) }},
		{"Missing Service Fit Raitaru", func(f url.Values) { f.Del("service") }},
		{"Missing Rig Fit Raitaru", func(f url.Values) {
			f["rig_slot"] = []string{strconv.FormatInt(bseNoModifierRig, 10), "", ""}
		}},
	} {
		form := step2AcceptanceClone(baseForm)
		form.Del("default")
		form.Set("name", tc.name)
		tc.mutate(form)
		if code, body := postForm(t, app, cookie, "/industry/structures/", form); code != http.StatusSeeOther {
			t.Fatalf("%s create status = %d, want 303; body=%s", tc.name, code, body)
		}
		badID := step2AcceptanceFacilityID(t, app, user.ID, tc.name)
		path := fmt.Sprintf("/planner/?product=%d&runs=10&structure=s:%d", bseRootProduct, badID)
		code, body := getPage(t, app, cookie, path)
		if code != http.StatusOK || !strings.Contains(body, bseExactNotice) || strings.Contains(body, `id="plan-data"`) {
			t.Fatalf("%s: status=%d notice=%v planData=%v; body=%.1200s",
				tc.name, code, strings.Contains(body, bseExactNotice), strings.Contains(body, `id="plan-data"`), body)
		}
	}

	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("planner/structures requests made %d outbound ESI calls, want 0", got)
	}
}
