package pipeline

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func rawTestEntry() ReactionCatalogEntry {
	return ReactionCatalogEntry{
		Pair: ReactionPair{
			ProductID:      92001,
			NormalFormula:  91001,
			NormalOutput:   200,
			RawFormula:     91002,
			RawProductID:   93001,
			RawOutput:      1,
			RawPortionSize: 1,
		},
		NormalInputs: []Ingredient{{TypeID: 94003, Quantity: 10}},
		RawInputs:    []Ingredient{{TypeID: 94001, Quantity: 100}, {TypeID: 94002, Quantity: 5}},
		RawOutputs:   []Ingredient{{TypeID: 92001, Quantity: 73}, {TypeID: 94004, Quantity: 173}},
	}
}

func TestPlanUnrefinedConfigUsesRawDefaultsFallbackOverridesAndSiteRoute(t *testing.T) {
	entry := rawTestEntry()
	route := Route{ProductID: 92001, Kind: "reaction", RecipeID: 91001}
	rawRoute := Route{ProductID: 93001, Kind: "reaction", RecipeID: 91002}
	normalFacility, rawFacility, overrideFacility := int64(11), int64(22), int64(33)
	detail := resolvedRecipe{
		Recipe:      Recipe{ProductID: 92001, Output: 200, Inputs: append([]Ingredient(nil), entry.RawInputs...)},
		BaseSeconds: 1800,
	}
	raw := &UnrefinedRecipe{Entry: entry, ScrapYield: .55}
	defaults := map[string]BlueprintDefault{
		defaultKey("reaction", 91001): {
			RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true,
			MaxRunsPerLine: 2, FacilityID: &normalFacility,
		},
	}
	type siteCall struct {
		route            Route
		explicit, copied int64
	}
	var calls []siteCall
	lookupSite := func(route Route, explicit, copied int64) (Site, error) {
		calls = append(calls, siteCall{route: route, explicit: explicit, copied: copied})
		id := explicit
		if id == 0 {
			id = copied
		}
		return Site{ID: id, Source: "test", Material: .9, Time: .8, Cost: 1}, nil
	}
	selection := intermediateSelection{route: route, source: "default"}

	// No raw formula default: the normal formula's copied settings are the
	// fallback, while eligibility/factors use the actual raw product/recipe.
	cfg, err := intermediatePlanConfig(92001, selection, detail, defaults, nil, nil, nil, lookupSite, raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Route != route || cfg.Recipe.ProductID != 92001 || cfg.Recipe.Output != 200 ||
		!reflect.DeepEqual(cfg.Recipe.Inputs, entry.RawInputs) || cfg.BaseSeconds != 1800 ||
		cfg.Unrefined != raw || cfg.MaxRunsPerLine != 2 || cfg.CapSource != "copied" ||
		cfg.Site.Material != .9 || cfg.Site.Time != .8 || cfg.Site.ID != normalFacility {
		t.Fatalf("raw config with normal fallback = %+v", cfg)
	}
	if len(calls) != 1 || calls[0].route != rawRoute || calls[0].explicit != 0 || calls[0].copied != normalFacility {
		t.Fatalf("fallback site resolution calls = %+v, want raw route and copied normal facility", calls)
	}

	// A raw formula default takes precedence over the normal copied settings.
	defaults[defaultKey("reaction", 91002)] = BlueprintDefault{
		RecipeKind: "reaction", RecipeID: 91002, MaxRunsPerLine: 3, FacilityID: &rawFacility,
	}
	calls = nil
	cfg, err = intermediatePlanConfig(92001, selection, detail, defaults, nil, nil, nil, lookupSite, raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxRunsPerLine != 3 || cfg.Site.ID != rawFacility ||
		len(calls) != 1 || calls[0].route != rawRoute || calls[0].copied != rawFacility {
		t.Fatalf("raw default config = %+v calls=%+v", cfg, calls)
	}

	// Job-wide overrides are stored under the logical normal product ID and
	// still select the raw product/recipe for site validation.
	maxRuns := int64(4)
	overrides := map[overrideKey]Override{
		{TargetID: 0, ProductID: 92001}: {
			TargetID: 0, ProductID: 92001, MaxRunsPerLine: &maxRuns, FacilityID: &overrideFacility,
		},
	}
	calls = nil
	cfg, err = intermediatePlanConfig(92001, selection, detail, defaults, overrides, nil, nil, lookupSite, raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxRunsPerLine != 4 || cfg.CapSource != "override" || cfg.Site.ID != overrideFacility ||
		len(calls) != 1 || calls[0].route != rawRoute || calls[0].explicit != overrideFacility || calls[0].copied != rawFacility {
		t.Fatalf("raw override config = %+v calls=%+v", cfg, calls)
	}

	// Root targets apply the same copied preference and raw site route.
	target := jobTarget{ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001, RunsPerLine: 2, Lines: 1}
	calls = nil
	root, err := targetPlanConfig(target, route, detail, defaults, nil, nil, lookupSite, raw)
	if err != nil {
		t.Fatal(err)
	}
	if root.Route != route || root.Unrefined != raw || root.Recipe.ProductID != 92001 ||
		root.Recipe.Output != 200 || !reflect.DeepEqual(root.Recipe.Inputs, entry.RawInputs) ||
		root.BaseSeconds != 1800 || root.MaxRunsPerLine != 3 || root.CapSource != "copied" ||
		len(calls) != 1 || calls[0].route != rawRoute || calls[0].copied != rawFacility {
		t.Fatalf("raw root config = %+v calls=%+v", root, calls)
	}
}

func newUnrefinedTestStore(t *testing.T) (Store, *pgxpool.Pool, int64) {
	t.Helper()
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (91001,'Normal Reaction Formula',1),(91002,'Raw Reaction Formula',1),
		 (91003,'Raw Input Blueprint',1),(91005,'Root Blueprint',1),
		 (92001,'Normal Product',1),(93001,'Raw Intermediate',1),
		 (94001,'Raw Input A',1),(94002,'Raw Input B',1),(94003,'Normal Only Input',1),
		 (94004,'Raw Byproduct',1),(94005,'Deep Input',1),
		 (92009,'Root Product',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91001,92001,200,3600,true),(91002,93001,1,1800,true),
		 (91003,94002,1,600,false),(91005,92009,1,300,false)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
		 (93001,92001,73),(93001,94004,173)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (93001,1)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,94003,10),(91002,94001,100),(91002,94002,5),
		 (91003,94005,2),(91005,92001,200)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed unrefined SDE: %v", err)
		}
	}
	var owner int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&owner); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	return Store{Pool: pool}, pool, owner
}

func rawTestDefaults(t *testing.T, blueprints []BlueprintDefault) json.RawMessage {
	t.Helper()
	raw, err := marshalCopiedDefaults(copiedDefaultsSnapshot{Blueprints: blueprints})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// rawTestGlobalSettings seeds the account-global reaction route and scrap
// yield used by every job layout for this owner. Direct SQL is used so tests
// can also represent stale stored routes without SaveReactionChoices rejecting
// them.
func rawTestGlobalSettings(t *testing.T, pool *pgxpool.Pool, owner int64, routes []ReactionChoice, scrapYield float64) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM pipeline_reaction_routes WHERE user_id=$1`, owner); err != nil {
		t.Fatalf("clear reaction routes: %v", err)
	}
	for _, route := range routes {
		if _, err := pool.Exec(ctx, `INSERT INTO pipeline_reaction_routes
			(user_id,product_type_id,normal_formula_id,raw_formula_id,use_raw)
			VALUES($1,$2,$3,$4,$5)`,
			owner, route.ProductID, route.NormalFormula, route.RawFormula, route.UseRaw); err != nil {
			t.Fatalf("seed reaction route: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_reprocessing_settings(user_id,scrap_yield)
		VALUES($1,$2) ON CONFLICT(user_id) DO UPDATE SET scrap_yield=EXCLUDED.scrap_yield`,
		owner, scrapYield); err != nil {
		t.Fatalf("seed reprocessing settings: %v", err)
	}
}

func rawTestCreate(t *testing.T, s Store, owner int64, defaults json.RawMessage, targets []Target) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Create(context.Background(), owner, rev, Definition{
		Name: "Raw route", Mode: "build_new", Defaults: defaults, Targets: targets,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func rawTestLayout(t *testing.T, s Store, owner, jobID int64) (Layout, error) {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	return s.BuildJobLayout(ctx, tx, owner, jobID)
}

func rawTestStep(layout Layout, productID int64, root bool) *Step {
	for i := range layout.Steps {
		step := &layout.Steps[i]
		if step.ProductID == productID && step.Root == root {
			return step
		}
	}
	return nil
}

func rawTestRow(layout Layout, typeID int64) *Requirement {
	for i := range layout.Rows {
		if layout.Rows[i].TypeID == typeID {
			return &layout.Rows[i]
		}
	}
	return nil
}

func TestStep7DiscoveryTraversesRawInputsTimeAndUsesRawSiteRoute(t *testing.T) {
	ctx := context.Background()
	base, pool, owner := newUnrefinedTestStore(t)
	normalFacility := int64(701)
	defaults := rawTestDefaults(t, []BlueprintDefault{
		{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2, FacilityID: &normalFacility},
		{RecipeKind: "blueprint", RecipeID: 91003, MakeProduct: true},
	})
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
	}, .55)
	targets := []Target{{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1}}
	jobID := rawTestCreate(t, base, owner, defaults, targets)

	// Direct discovery check: raw inputs/time replace the normal formula chain
	// and raw inputs are themselves discovered as candidate intermediates.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoverJobRoutes(ctx, tx, map[string]BlueprintDefault{
		defaultKey("reaction", 91001):  {RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2, FacilityID: &normalFacility},
		defaultKey("blueprint", 91003): {RecipeKind: "blueprint", RecipeID: 91003, MakeProduct: true},
	}, map[int64]routeChoice{}, []jobTarget{
		{ID: 1, ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1},
	}, reactionSettings{
		routes:     map[int64]ReactionChoice{92001: {ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true}},
		scrapYield: .55,
	})
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatal(err)
	}
	normalRoute := Route{ProductID: 92001, Kind: "reaction", RecipeID: 91001}
	rawDetail, ok := discovery.details[normalRoute]
	if !ok {
		t.Fatalf("raw logical route missing from discovery details: %+v", discovery.details)
	}
	entry := rawTestEntry()
	if rawDetail.Recipe.ProductID != 92001 || rawDetail.Recipe.Output != 200 ||
		!reflect.DeepEqual(rawDetail.Recipe.Inputs, entry.RawInputs) || rawDetail.BaseSeconds != 1800 {
		t.Fatalf("discovery raw detail = %+v", rawDetail)
	}
	raw, ok := discovery.unrefined[normalRoute]
	if !ok || raw.ScrapYield != .55 || raw.Entry.Pair != entry.Pair ||
		!reflect.DeepEqual(raw.Entry.RawInputs, entry.RawInputs) || !reflect.DeepEqual(raw.Entry.RawOutputs, entry.RawOutputs) {
		t.Fatalf("discovery raw config = %+v", raw)
	}
	if selection, ok := discovery.intermediate[94002]; !ok || selection.route != (Route{ProductID: 94002, Kind: "blueprint", RecipeID: 91003}) {
		t.Fatalf("raw input 94002 not discovered as made intermediate: %+v", discovery.intermediate)
	}
	if _, ok := discovery.details[normalRoute]; !ok {
		t.Fatal("normal logical route missing")
	}

	var calls []Route
	resolve := func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		if route == (Route{ProductID: 93001, Kind: "reaction", RecipeID: 91002}) {
			calls = append(calls, route)
		}
		if route == (Route{ProductID: 92001, Kind: "reaction", RecipeID: 91001}) {
			t.Fatalf("site resolver called with logical normal route for raw step: %+v", route)
		}
		return Site{ID: copiedID, Source: "test", Material: .9, Time: .8, Cost: 1}, nil
	}
	s := Store{Pool: pool, ResolveSite: resolve}
	layout, err := rawTestLayout(t, s, owner, jobID)
	if err != nil {
		t.Fatal(err)
	}
	step := rawTestStep(layout, 92001, false)
	if step == nil {
		t.Fatalf("missing unrefined intermediate step: %+v", layout.Steps)
	}
	if step.RecipeID != 91002 || step.Kind != "reaction" || step.Unrefined == nil ||
		step.Unrefined.Pair != entry.Pair || step.Unrefined.ScrapYield != .55 {
		t.Fatalf("unrefined step = %+v unrefined=%+v", step, step.Unrefined)
	}
	if step.MaxRunsPerLine != 2 || step.CapSource != "copied" ||
		step.Site.Material != .9 || step.Site.Time != .8 || step.Site.ID != normalFacility {
		t.Fatalf("unrefined defaults/site = %+v", step)
	}
	if len(calls) != 1 {
		t.Fatalf("raw site resolution calls = %+v", calls)
	}
	if rawTestRow(layout, 94003) != nil {
		t.Fatalf("normal formula input 94003 leaked into raw plan: %+v", layout.Rows)
	}
	for _, id := range []int64{94001, 94002, 94005} {
		if row := rawTestRow(layout, id); row == nil || row.Intermediate <= 0 {
			t.Fatalf("raw input chain missing type %d: %+v", id, layout.Rows)
		}
	}
	if made := rawTestStep(layout, 94002, false); made == nil || made.RecipeID != 91003 {
		t.Fatalf("raw input 94002 was not expanded as a manufactured intermediate: %+v", layout.Steps)
	}
}

func TestStep7RootRawPreferenceBuyUnchangedAndLegacyNormal(t *testing.T) {
	_, pool, owner := newUnrefinedTestStore(t)
	normalFacility := int64(701)
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
	}, .55)
	rawDefaults := rawTestDefaults(t, []BlueprintDefault{
		{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2, FacilityID: &normalFacility},
	})
	var calls []Route
	resolve := func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		if route.Kind == "reaction" {
			calls = append(calls, route)
		}
		return Site{ID: copiedID, Source: "test", Material: .9, Time: .8, Cost: 1}, nil
	}
	s := Store{Pool: pool, ResolveSite: resolve}

	// Root target uses the account-global raw preference.
	jobID := rawTestCreate(t, s, owner, rawDefaults, []Target{
		{ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
	})
	layout, err := rawTestLayout(t, s, owner, jobID)
	if err != nil {
		t.Fatal(err)
	}
	root := rawTestStep(layout, 92001, true)
	if root == nil || root.RecipeID != 91002 || root.Unrefined == nil || root.Unrefined.Pair != rawTestEntry().Pair ||
		root.Unrefined.ScrapYield != .55 {
		t.Fatalf("raw root step = %+v", root)
	}
	if rawTestRow(layout, 94003) != nil || rawTestRow(layout, 94001) == nil || rawTestRow(layout, 94002) == nil {
		t.Fatalf("raw root inputs = %+v", layout.Rows)
	}
	if len(calls) == 0 || calls[0] != (Route{ProductID: 93001, Kind: "reaction", RecipeID: 91002}) {
		t.Fatalf("raw root site calls = %+v", calls)
	}

	// Legacy copied_defaults with historical reaction keys still uses the
	// current global route and yield, while its blueprint default facility is
	// preserved.
	legacy := json.RawMessage(`{"blueprints":[{"recipe_kind":"reaction","recipe_id":91001,"make_product":true,"max_runs_per_line":2,"facility_id":701}],"reaction_routes":[{"product_id":92001,"normal_formula_id":91001,"raw_formula_id":91002,"use_raw":false}],"scrap_yield":0.2}`)
	calls = nil
	legacyJob := rawTestCreate(t, s, owner, legacy, []Target{
		{ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
	})
	layout, err = rawTestLayout(t, s, owner, legacyJob)
	if err != nil {
		t.Fatal(err)
	}
	legacyStep := rawTestStep(layout, 92001, true)
	if legacyStep == nil || legacyStep.RecipeID != 91002 || legacyStep.Unrefined == nil ||
		legacyStep.Unrefined.ScrapYield != .55 {
		t.Fatalf("legacy historical keys not ignored: %+v", legacyStep)
	}
	if legacyStep.Site.ID != normalFacility {
		t.Fatalf("legacy copied facility = %+v", legacyStep.Site)
	}
	if rawTestRow(layout, 94003) != nil || rawTestRow(layout, 94001) == nil {
		t.Fatalf("legacy raw inputs = %+v", layout.Rows)
	}

	// Changing the global route changes an existing job immediately without
	// reapplying blueprint defaults.
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: false},
	}, .55)
	layout, err = rawTestLayout(t, s, owner, legacyJob)
	if err != nil {
		t.Fatal(err)
	}
	normalStep := rawTestStep(layout, 92001, true)
	if normalStep == nil || normalStep.RecipeID != 91001 || normalStep.Unrefined != nil {
		t.Fatalf("normal global route step = %+v", normalStep)
	}
	if normalStep.Site.ID != normalFacility {
		t.Fatalf("normal copied facility = %+v", normalStep.Site)
	}
	if rawTestRow(layout, 94003) == nil || rawTestRow(layout, 94001) != nil {
		t.Fatalf("normal inputs = %+v", layout.Rows)
	}

	// A stale global raw preference for a product explicitly chosen as Buy is
	// inert (even with a zero global yield).
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 99999, UseRaw: true},
	}, 0)
	buyDefaults := rawTestDefaults(t, []BlueprintDefault{
		{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2},
	})
	calls = nil
	buyJob := rawTestCreate(t, s, owner, buyDefaults, []Target{
		{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1},
	})
	if _, err := pool.Exec(context.Background(), `INSERT INTO pipeline_recipe_choices
		(job_id,product_type_id,recipe_kind,recipe_id,make_product)
		VALUES($1,92001,'reaction',91001,FALSE)`, buyJob); err != nil {
		t.Fatal(err)
	}
	layout, err = rawTestLayout(t, s, owner, buyJob)
	if err != nil {
		t.Fatal(err)
	}
	if rawTestStep(layout, 92001, false) != nil {
		t.Fatalf("Buy product was made: %+v", layout.Steps)
	}
	row := rawTestRow(layout, 92001)
	if row == nil || row.Intermediate != 180 || row.Runs != 0 || row.Produced != 0 {
		t.Fatalf("Buy row changed: %+v", row)
	}
	for _, call := range calls {
		if call == (Route{ProductID: 93001, Kind: "reaction", RecipeID: 91002}) {
			t.Fatalf("Buy product resolved raw site: %+v", calls)
		}
	}

	// A stale global raw preference with UseRaw=false keeps the normal route
	// working.
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 99999, UseRaw: false},
	}, 0)
	normalChoiceDefaults := rawTestDefaults(t, []BlueprintDefault{
		{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2, FacilityID: &normalFacility},
	})
	normalChoiceJob := rawTestCreate(t, s, owner, normalChoiceDefaults, []Target{
		{ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
	})
	layout, err = rawTestLayout(t, s, owner, normalChoiceJob)
	if err != nil {
		t.Fatal(err)
	}
	if step := rawTestStep(layout, 92001, true); step == nil || step.RecipeID != 91001 || step.Unrefined != nil {
		t.Fatalf("normal choice step = %+v", step)
	}
}

func TestStep7RawRouteRejectsStaleAmbiguousAndZeroYield(t *testing.T) {
	t.Run("stale formula", func(t *testing.T) {
		s, pool, owner := newUnrefinedTestStore(t)
		rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
			{ProductID: 92001, NormalFormula: 91001, RawFormula: 99999, UseRaw: true},
		}, .55)
		defaults := rawTestDefaults(t, []BlueprintDefault{
			{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2},
		})
		jobID := rawTestCreate(t, s, owner, defaults, []Target{
			{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1},
		})
		_, err := rawTestLayout(t, s, owner, jobID)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "stale") {
			t.Fatalf("stale raw formula error = %v", err)
		}
	})
	t.Run("zero yield", func(t *testing.T) {
		s, pool, owner := newUnrefinedTestStore(t)
		rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
			{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
		}, 0)
		defaults := rawTestDefaults(t, []BlueprintDefault{
			{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2},
		})
		jobID := rawTestCreate(t, s, owner, defaults, []Target{
			{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1},
		})
		_, err := rawTestLayout(t, s, owner, jobID)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "yield") {
			t.Fatalf("zero scrap yield error = %v", err)
		}
	})
	t.Run("ambiguous pair", func(t *testing.T) {
		s, pool, owner := newUnrefinedTestStore(t)
		ctx := context.Background()
		for _, query := range []string{
			`INSERT INTO sde_types(type_id,name,published) VALUES (91004,'Second Raw Formula',1),(93002,'Second Raw Intermediate',1)`,
			`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES (91004,93002,1,1800,true)`,
			`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (93002,92001,73)`,
			`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (93002,1)`,
			`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES (91004,94001,1)`,
		} {
			if _, err := pool.Exec(ctx, query); err != nil {
				t.Fatal(err)
			}
		}
		rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
			{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
		}, .55)
		defaults := rawTestDefaults(t, []BlueprintDefault{
			{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2},
		})
		jobID := rawTestCreate(t, s, owner, defaults, []Target{
			{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1},
		})
		_, err := rawTestLayout(t, s, owner, jobID)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "ambiguous") {
			t.Fatalf("ambiguous raw pair error = %v", err)
		}
	})
}

func TestStep7RawDefaultsOverrideAndSetProductSiteValidation(t *testing.T) {
	ctx := context.Background()
	_, pool, owner := newUnrefinedTestStore(t)
	normalFacility, rawFacility, overrideFacility := int64(701), int64(702), int64(703)
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
	}, .55)
	defaults := rawTestDefaults(t, []BlueprintDefault{
		{RecipeKind: "reaction", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2, FacilityID: &normalFacility},
		{RecipeKind: "reaction", RecipeID: 91002, MaxRunsPerLine: 3, FacilityID: &rawFacility},
	})
	var calls []struct {
		route            Route
		explicit, copied int64
	}
	resolve := func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		calls = append(calls, struct {
			route            Route
			explicit, copied int64
		}{route, explicitID, copiedID})
		id := explicitID
		if id == 0 {
			id = copiedID
		}
		return Site{ID: id, Source: "test", Material: 1, Time: 1, Cost: 1}, nil
	}
	storeWithResolver := Store{Pool: pool, ResolveSite: resolve}
	jobID := rawTestCreate(t, storeWithResolver, owner, defaults, []Target{
		{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1},
	})
	layout, err := rawTestLayout(t, storeWithResolver, owner, jobID)
	if err != nil {
		t.Fatal(err)
	}
	step := rawTestStep(layout, 92001, false)
	if step == nil || step.MaxRunsPerLine != 3 || step.CapSource != "copied" || step.Site.ID != rawFacility {
		t.Fatalf("raw default step = %+v", step)
	}
	rawRoute := Route{ProductID: 93001, Kind: "reaction", RecipeID: 91002}
	foundRaw := false
	for _, call := range calls {
		if call.route == rawRoute && call.explicit == 0 && call.copied == rawFacility {
			foundRaw = true
		}
	}
	if !foundRaw {
		t.Fatalf("raw default site calls = %+v", calls)
	}

	// A job-wide override row under the logical normal product controls the raw
	// cap and explicit site while the raw copied default remains the fallback.
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,max_runs_per_line,facility_id,updated_at)
		VALUES($1,0,92001,4,$2,now())`, jobID, overrideFacility); err != nil {
		t.Fatal(err)
	}
	calls = nil
	layout, err = rawTestLayout(t, storeWithResolver, owner, jobID)
	if err != nil {
		t.Fatal(err)
	}
	step = rawTestStep(layout, 92001, false)
	if step == nil || step.MaxRunsPerLine != 4 || step.CapSource != "override" || step.Site.ID != overrideFacility {
		t.Fatalf("raw override step = %+v", step)
	}
	foundOverride := false
	for _, call := range calls {
		if call.route == rawRoute && call.explicit == overrideFacility && call.copied == rawFacility {
			foundOverride = true
		}
	}
	if !foundOverride {
		t.Fatalf("raw override site calls = %+v", calls)
	}

	// SetProductSite must validate the real raw product/recipe, not logical
	// normal product/formula.
	rootDefaults := rawTestDefaults(t, nil)
	rootJob := rawTestCreate(t, Store{Pool: pool}, owner, rootDefaults, []Target{
		{ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
	})
	goodFacility := rawTestFacility(t, pool, owner, "Good Raw Reaction", "reaction")
	badFacility := rawTestFacility(t, pool, owner, "Bad Raw Reaction", "reaction")
	var validated []Route
	validating := Store{Pool: pool, ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		validated = append(validated, route)
		if route == rawRoute && explicitID == goodFacility {
			return Site{ID: explicitID, Source: "explicit", Material: 1, Time: 1, Cost: 1}, nil
		}
		if route == rawRoute && explicitID == badFacility {
			return Site{ID: explicitID, Source: "explicit", Material: 1, Time: 1, Cost: 1, Review: true, Explanation: "raw product not eligible"}, nil
		}
		if route == (Route{ProductID: 92001, Kind: "reaction", RecipeID: 91001}) {
			return Site{ID: explicitID, Source: "explicit", Material: 1, Time: 1, Cost: 1, Review: true, Explanation: "logical normal route must not be validated"}, nil
		}
		return Site{ID: explicitID, Source: "automatic", Material: 1, Time: 1, Cost: 1}, nil
	}}
	rev, _, err := validating.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	validated = nil
	if err := validating.SetProductSite(ctx, owner, rev, rootJob, 92001, goodFacility); err != nil {
		t.Fatalf("good raw facility rejected: %v (calls=%+v)", err, validated)
	}
	foundValidation := false
	for _, route := range validated {
		if route == rawRoute {
			foundValidation = true
		}
		if route == (Route{ProductID: 92001, Kind: "reaction", RecipeID: 91001}) {
			t.Fatalf("SetProductSite validated logical normal route: %+v", validated)
		}
	}
	if !foundValidation {
		t.Fatalf("SetProductSite did not validate raw route: %+v", validated)
	}
	var facility *int64
	if err := pool.QueryRow(ctx, `SELECT facility_override FROM pipeline_targets WHERE job_id=$1 AND product_type_id=92001`,
		rootJob).Scan(&facility); err != nil || facility == nil || *facility != goodFacility {
		t.Fatalf("target facility after raw site update = %v, %v", facility, err)
	}
	rev, _, err = validating.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := validating.SetProductSite(ctx, owner, rev, rootJob, 92001, badFacility); err == nil {
		t.Fatal("ineligible raw facility accepted")
	}
	var afterRevision int64
	if err := pool.QueryRow(ctx, `SELECT revision FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, rootJob, owner).Scan(&afterRevision); err != nil {
		t.Fatal(err)
	}
	revAfter, _, err := validating.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if revAfter != rev {
		t.Fatalf("rejected raw site changed revision: %d -> %d", rev, revAfter)
	}
	if err := pool.QueryRow(ctx, `SELECT facility_override FROM pipeline_targets WHERE job_id=$1 AND product_type_id=92001`,
		rootJob).Scan(&facility); err != nil || facility == nil || *facility != goodFacility {
		t.Fatalf("rejected raw site changed target facility = %v, %v", facility, err)
	}
	_ = afterRevision
}

func TestStep7LegacyJobUsesGlobalReactionSettingsInSameReadTransaction(t *testing.T) {
	ctx := context.Background()
	base, pool, owner := newUnrefinedTestStore(t)
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
	}, .55)
	// Historical job JSON carries stale copied reaction preferences, like T21.
	legacy := json.RawMessage(`{"blueprints":[{"recipe_kind":"reaction","recipe_id":91001,"make_product":true,"max_runs_per_line":2}],"reaction_routes":[{"product_id":92001,"normal_formula_id":91001,"raw_formula_id":91002,"use_raw":false}],"scrap_yield":0.2}`)
	jobID := rawTestCreate(t, base, owner, legacy, []Target{
		{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1},
	})
	rawStep := func(tx pgx.Tx) Step {
		t.Helper()
		layout, err := base.BuildJobLayout(ctx, tx, owner, jobID)
		if err != nil {
			t.Fatal(err)
		}
		step := rawTestStep(layout, 92001, false)
		if step == nil {
			t.Fatalf("missing raw step: %+v", layout.Steps)
		}
		return *step
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	initial := rawStep(tx)
	if initial.RecipeID != 91002 || initial.Unrefined == nil || initial.Unrefined.ScrapYield != .55 {
		t.Fatalf("initial legacy step = %+v", initial)
	}
	// Another connection changes both global settings after this snapshot began.
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: false},
	}, .25)
	sameSnapshot := rawStep(tx)
	if sameSnapshot.RecipeID != 91002 || sameSnapshot.Unrefined == nil ||
		sameSnapshot.Unrefined.ScrapYield != .55 {
		t.Fatalf("same transaction saw changed reaction settings: %+v", sameSnapshot)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	// A fresh read applies global route changes to the existing job immediately.
	tx2, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	normal := rawStep(tx2)
	tx2.Rollback(ctx) //nolint:errcheck
	if normal.RecipeID != 91001 || normal.Unrefined != nil {
		t.Fatalf("global route change not applied: %+v", normal)
	}

	// Switching the global route back also uses the current global scrap yield.
	rawTestGlobalSettings(t, pool, owner, []ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
	}, .25)
	tx3, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	updated := rawStep(tx3)
	tx3.Rollback(ctx) //nolint:errcheck
	if updated.RecipeID != 91002 || updated.Unrefined == nil || updated.Unrefined.ScrapYield != .25 {
		t.Fatalf("fresh global scrap yield not applied: %+v", updated)
	}
}

func rawTestFacility(t *testing.T, pool *pgxpool.Pool, userID int64, name, activity string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity) VALUES($1,$2,1,35825,$3) RETURNING id`,
		userID, name, activity).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
