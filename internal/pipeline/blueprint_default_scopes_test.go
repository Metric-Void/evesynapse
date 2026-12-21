package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

type scopedDefaultsFixture struct {
	store       Store
	pool        *pgxpool.Pool
	owner       int64
	other       int64
	mfgFacility int64
	rxnFacility int64
	decryptor   int64
	origin      int64
}

func newScopedDefaultsFixture(t *testing.T) scopedDefaultsFixture {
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
	createUser := func() int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&id); err != nil {
			t.Fatalf("create user: %v", err)
		}
		return id
	}
	owner, other := createUser(), createUser()
	for _, query := range []string{
		`INSERT INTO sde_groups(group_id,name,category_id) VALUES
		 (25,'Frigate',6),(334,'Components',17),(428,'Intermediate Materials',4),
		 (429,'Composite',4),(974,'Hybrid Polymers',4),(4932,'Unrefined Mineral',4),
		 (1136,'Fuel Block',4),(1304,'Decryptors',1)`,
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (81001,'Root Blueprint',1,1),(82001,'Root Product',25,1),
		 (81002,'Component Blueprint',1,1),(82002,'Component Product',334,1),
		 (81003,'Fuel Blueprint',1,1),(4312,'Fuel Block',1136,1),
		 (81005,'Plain Blueprint',1,1),(82005,'Plain Product',25,1),
		 (81006,'Invented Blueprint',1,1),(82006,'Invented Product',25,1),
		 (81007,'Consumer Blueprint',1,1),(82007,'Consumer Product',25,1),
		 (81101,'Basic Formula',1,1),(82101,'Basic Product',428,1),
		 (81102,'Advanced Formula',1,1),(82102,'Advanced Product',429,1),
		 (81103,'Gas Formula',1,1),(82103,'Gas Product',974,1),
		 (81110,'Paired Normal Formula',1,1),(82110,'Paired Normal Product',429,1),
		 (81111,'Paired Raw Formula',1,1),(82111,'Paired Raw Intermediate',4932,1),
		 (81901,'Origin Blueprint',1,1),(34201,'Decryptor',1304,1),
		 (84500,'Raw Input',1,1),(84501,'Invention Input',1,1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (81001,82001,1,600,false),(81002,82002,1,600,false),(81003,4312,1,600,false),
		 (81005,82005,1,600,false),(81006,82006,1,600,false),(81007,82007,1,600,false),
		 (81101,82101,1,60,true),(81102,82102,1,60,true),(81103,82103,1,60,true),
		 (81110,82110,1,60,true),(81111,82111,1,60,true)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (81001,84500,1),(81002,84500,1),(81003,84500,1),(81005,84500,1),
		 (81006,84500,1),(81007,82101,1),
		 (81101,84500,1),(81102,84500,1),(81103,84500,1),(81110,84500,1),(81111,84500,1)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (82111,82110,100)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (82111,1)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES (81901,81006,10,0.5)`,
		`INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity) VALUES (81901,84501,1)`,
		`INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		 (1112,'inventionProbabilityMultiplier',1),(1113,'inventionMEModifier',0),
		 (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		 (34201,1112,1.2),(34201,1113,2),(34201,1114,4),(34201,1124,1)
		 ON CONFLICT DO NOTHING`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed scoped defaults SDE: %v", err)
		}
	}
	mfgFacility := siteTestFacility(t, pool, owner, "Manufacturing Site", "manufacturing")
	rxnFacility := siteTestFacility(t, pool, owner, "Reaction Site", "reaction")
	s := Store{
		Pool: pool,
		ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
			id := explicitID
			if id == 0 {
				id = copiedID
			}
			return Site{ID: id, Material: .99, Time: 1, Cost: 1}, nil
		},
	}
	return scopedDefaultsFixture{
		store: s, pool: pool, owner: owner, other: other,
		mfgFacility: mfgFacility, rxnFacility: rxnFacility,
		decryptor: 34201, origin: 81901,
	}
}

func scopedDefaultsRevision(t *testing.T, s Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatalf("list queue: %v", err)
	}
	return rev
}

func scopedDefaultsLayout(t *testing.T, s Store, userID, jobID int64) Layout {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatalf("build layout: %v", err)
	}
	return layout
}

func scopedDefaultsCreate(t *testing.T, s Store, userID int64, targets ...Target) int64 {
	t.Helper()
	rev := scopedDefaultsRevision(t, s, userID)
	id, err := s.CreateValidated(context.Background(), userID, rev, Definition{
		Name: "Scoped defaults", Mode: "build_new", Targets: targets,
	})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	return id
}

func scopedDefaultsStep(t *testing.T, layout Layout, productID int64, root bool) Step {
	t.Helper()
	for _, step := range layout.Steps {
		if step.ProductID == productID && step.Root == root {
			return step
		}
	}
	t.Fatalf("missing step product=%d root=%v in %+v", productID, root, layout.Steps)
	return Step{}
}

func TestBlueprintDefaultScopesContract(t *testing.T) {
	scopes := BlueprintDefaultScopes()
	if len(scopes) != 8 {
		t.Fatalf("scopes = %+v", scopes)
	}
	byKey := map[string]BlueprintDefaultScope{}
	for _, scope := range scopes {
		if scope.Key == "" || scope.Name == "" {
			t.Fatalf("invalid scope %+v", scope)
		}
		byKey[scope.Key] = scope
	}
	if byKey["all"].Kind != "" || byKey["unrefined_reaction"].Kind != "reaction" ||
		byKey["basic_reaction"].Kind != "reaction" || byKey["advanced_reaction"].Kind != "reaction" ||
		byKey["gas"].Kind != "reaction" || byKey["fuel"].Kind != "blueprint" ||
		byKey["components"].Kind != "blueprint" || byKey["manufacturing"].Kind != "blueprint" {
		t.Fatalf("scope kinds = %+v", byKey)
	}
	scopes[0].Key = "mutated"
	if BlueprintDefaultScopes()[0].Key != "all" {
		t.Fatal("BlueprintDefaultScopes returned a shared slice")
	}
}

func TestBlueprintDefaultsBatchSaveListRemoveTokensAndAtomicity(t *testing.T) {
	ctx := context.Background()
	f := newScopedDefaultsFixture(t)
	exact := BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 81001, MakeProduct: true,
		MaterialEfficiency: 7, TimeEfficiency: 12, MaxRunsPerLine: 5,
		FacilityID: &f.mfgFacility,
	}
	manufacturing := BlueprintDefault{
		MakeProduct: true, MaterialEfficiency: 5, TimeEfficiency: 10, MaxRunsPerLine: 4,
		FacilityID: &f.mfgFacility,
	}
	all := BlueprintDefault{
		MakeProduct: false, MaterialEfficiency: 3, TimeEfficiency: 6, MaxRunsPerLine: 2,
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Default: exact},
		{Scope: "manufacturing", Default: manufacturing},
		{Scope: "all", Default: all},
	}); err != nil {
		t.Fatalf("save batch: %v", err)
	}
	var exactCount, ruleCount int
	if err := f.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pipeline_blueprint_defaults WHERE user_id=$1),
		(SELECT count(*) FROM pipeline_blueprint_default_rules WHERE user_id=$1)`, f.owner).Scan(&exactCount, &ruleCount); err != nil {
		t.Fatal(err)
	}
	if exactCount != 1 || ruleCount != 2 {
		t.Fatalf("stored rows exact=%d rules=%d", exactCount, ruleCount)
	}
	exactList, err := f.store.ListBlueprintDefaults(ctx, f.owner)
	if err != nil || len(exactList) != 1 || exactList[0].RecipeID != 81001 {
		t.Fatalf("exact list = %+v %v", exactList, err)
	}
	list, err := f.store.ListBlueprintDefaultRules(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("rule list = %+v", list)
	}
	byScope := map[string]BlueprintDefaultChange{}
	for _, change := range list {
		byScope[change.Scope] = change
		if change.Token == "" || change.Remove {
			t.Fatalf("listed change = %+v", change)
		}
	}
	if byScope[""].Default.RecipeID != 81001 || byScope["manufacturing"].Default.MaterialEfficiency != 5 ||
		byScope["all"].Default.MakeProduct {
		t.Fatalf("listed changes = %+v", byScope)
	}
	if byScope["manufacturing"].Default.RecipeKind != "" || byScope["manufacturing"].Default.RecipeID != 0 {
		t.Fatalf("scoped default carried recipe identity: %+v", byScope["manufacturing"].Default)
	}
	exactListed := byScope[""].Default
	if byScope[""].Token != BlueprintDefaultToken(&exactListed) {
		t.Fatal("exact token mismatch")
	}

	// A stale token anywhere rolls back the complete batch.
	staleExact := byScope[""].Default
	staleExact.MaxRunsPerLine = 99
	fuel := BlueprintDefault{MakeProduct: true, MaxRunsPerLine: 1}
	err = f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Default: staleExact, Token: "stale"},
		{Scope: "fuel", Default: fuel},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("stale batch error = %v", err)
	}
	var fuelCount int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_blueprint_default_rules WHERE user_id=$1 AND scope='fuel'`, f.owner).Scan(&fuelCount); err != nil || fuelCount != 0 {
		t.Fatalf("stale batch wrote fuel count=%d err=%v", fuelCount, err)
	}
	current, _ := f.store.ListBlueprintDefaults(ctx, f.owner)
	if current[0].MaxRunsPerLine != 5 {
		t.Fatalf("stale batch changed exact row: %+v", current)
	}

	// Later validation failure also rolls back earlier writes in the batch.
	err = f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Scope: "fuel", Default: fuel},
		{Default: BlueprintDefault{RecipeKind: "blueprint", RecipeID: 999999, MaxRunsPerLine: 1}},
	})
	if err == nil {
		t.Fatal("unpublished recipe accepted in batch")
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_blueprint_default_rules WHERE user_id=$1 AND scope='fuel'`, f.owner).Scan(&fuelCount); err != nil || fuelCount != 0 {
		t.Fatalf("failed batch wrote fuel count=%d err=%v", fuelCount, err)
	}

	// Duplicate keys, bad scopes and blueprint-only fields on reaction scopes
	// are rejected.
	for _, tc := range []struct {
		name    string
		changes []BlueprintDefaultChange
	}{
		{"duplicate scope", []BlueprintDefaultChange{{Scope: "fuel", Default: fuel}, {Scope: "fuel", Default: fuel}}},
		{"unknown scope", []BlueprintDefaultChange{{Scope: "bogus", Default: fuel}}},
		{"reaction blueprint fields", []BlueprintDefaultChange{{Scope: "basic_reaction", Default: BlueprintDefault{
			MaterialEfficiency: 1, MaxRunsPerLine: 1,
		}}}},
		{"reaction decryptor", []BlueprintDefaultChange{{Scope: "gas", Default: BlueprintDefault{
			DecryptorTypeID: &f.decryptor, MaxRunsPerLine: 1,
		}}}},
		{"wrong facility activity", []BlueprintDefaultChange{{Scope: "manufacturing", Default: BlueprintDefault{
			MaxRunsPerLine: 1, FacilityID: &f.rxnFacility,
		}}}},
	} {
		if err := f.store.SaveBlueprintDefaults(ctx, f.owner, tc.changes); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.other, nil); err == nil {
		t.Fatal("empty batch accepted")
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.other, []BlueprintDefaultChange{{Scope: "all", Remove: true}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove missing scoped rule = %v", err)
	}
	// The owner cannot be given a foreign facility.
	if _, err := f.pool.Exec(ctx, `UPDATE user_industry_facilities SET user_id=$1 WHERE id=$2`, f.other, f.mfgFacility); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{{Scope: "manufacturing", Default: BlueprintDefault{
		MaxRunsPerLine: 1, FacilityID: &f.mfgFacility,
	}}}); err == nil {
		t.Fatal("foreign facility accepted")
	}
	if _, err := f.pool.Exec(ctx, `UPDATE user_industry_facilities SET user_id=$1 WHERE id=$2`, f.owner, f.mfgFacility); err != nil {
		t.Fatal(err)
	}

	// Valid update and batched exact/scoped removal use the listed tokens.
	updated := byScope["manufacturing"]
	updated.Default.MaxRunsPerLine = 6
	updated.Token = ""
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{updated}); err != nil {
		t.Fatalf("update scoped rule: %v", err)
	}
	list, err = f.store.ListBlueprintDefaultRules(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	byScope = map[string]BlueprintDefaultChange{}
	for _, change := range list {
		byScope[change.Scope] = change
	}
	if byScope["manufacturing"].Default.MaxRunsPerLine != 6 {
		t.Fatalf("scoped update not stored: %+v", byScope["manufacturing"])
	}
	staleRemove := byScope["all"]
	staleRemove.Token = "stale"
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{staleRemove}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale scoped remove = %v", err)
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Default: byScope[""].Default, Token: byScope[""].Token, Remove: true},
		{Scope: "all", Token: byScope["all"].Token, Remove: true},
	}); err != nil {
		t.Fatalf("batch remove: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pipeline_blueprint_defaults WHERE user_id=$1),
		(SELECT count(*) FROM pipeline_blueprint_default_rules WHERE user_id=$1)`, f.owner).Scan(&exactCount, &ruleCount); err != nil || exactCount != 0 || ruleCount != 1 {
		t.Fatalf("after batch remove exact=%d rules=%d err=%v", exactCount, ruleCount, err)
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{{
		Default: BlueprintDefault{RecipeKind: "blueprint", RecipeID: 81001}, Remove: true,
	}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove missing exact = %v", err)
	}
}

func TestBlueprintDefaultsResolutionPrecedenceAndSafeInheritance(t *testing.T) {
	ctx := context.Background()
	f := newScopedDefaultsFixture(t)

	exact := BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 81001, MakeProduct: true,
		MaterialEfficiency: 9, TimeEfficiency: 18, MaxRunsPerLine: 9,
	}
	rules := []BlueprintDefaultChange{
		{Default: exact},
		{Scope: "manufacturing", Default: BlueprintDefault{
			MakeProduct: true, MaterialEfficiency: 6, TimeEfficiency: 12, MaxRunsPerLine: 3,
			FacilityID: &f.mfgFacility,
		}},
		{Scope: "components", Default: BlueprintDefault{
			MakeProduct: true, MaterialEfficiency: 4, TimeEfficiency: 8, MaxRunsPerLine: 2,
		}},
		{Scope: "fuel", Default: BlueprintDefault{
			MakeProduct: true, MaterialEfficiency: 2, TimeEfficiency: 4, MaxRunsPerLine: 2,
		}},
		{Scope: "basic_reaction", Default: BlueprintDefault{
			MakeProduct: true, MaxRunsPerLine: 4, FacilityID: &f.rxnFacility,
		}},
		{Scope: "advanced_reaction", Default: BlueprintDefault{
			MakeProduct: true, MaxRunsPerLine: 5, FacilityID: &f.rxnFacility,
		}},
		{Scope: "gas", Default: BlueprintDefault{
			MakeProduct: true, MaxRunsPerLine: 6, FacilityID: &f.rxnFacility,
		}},
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, rules); err != nil {
		t.Fatalf("save scoped rules: %v", err)
	}
	jobID := scopedDefaultsCreate(t, f.store, f.owner,
		Target{ProductID: 82001, RecipeKind: "blueprint", RecipeID: 81001, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 82002, RecipeKind: "blueprint", RecipeID: 81002, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 4312, RecipeKind: "blueprint", RecipeID: 81003, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 82005, RecipeKind: "blueprint", RecipeID: 81005, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 82101, RecipeKind: "reaction", RecipeID: 81101, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 82102, RecipeKind: "reaction", RecipeID: 81102, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 82103, RecipeKind: "reaction", RecipeID: 81103, RunsPerLine: 1, Lines: 1},
	)
	layout := scopedDefaultsLayout(t, f.store, f.owner, jobID)
	root := func(productID int64) Step { return scopedDefaultsStep(t, layout, productID, true) }
	if step := root(82001); step.ME != 9 || step.TE != 18 || step.MESource != "copied" || step.TESource != "copied" {
		t.Fatalf("exact default did not win: %+v", step)
	}
	if step := root(82002); step.ME != 4 || step.TE != 8 {
		t.Fatalf("components rule not applied: %+v", step)
	}
	if step := root(4312); step.ME != 2 || step.TE != 4 {
		t.Fatalf("fuel rule not applied: %+v", step)
	}
	if step := root(82005); step.ME != 6 || step.TE != 12 || step.Site.ID != f.mfgFacility {
		t.Fatalf("manufacturing rule not applied: %+v", step)
	}
	if step := root(82101); step.ME != 0 || step.TE != 0 || step.OriginID != 0 ||
		step.DecryptorID != 0 || step.Site.ID != f.rxnFacility {
		t.Fatalf("basic reaction rule not applied safely: %+v", step)
	}
	if step := root(82102); step.Site.ID != f.rxnFacility || step.OriginID != 0 {
		t.Fatalf("advanced reaction rule not applied safely: %+v", step)
	}
	if step := root(82103); step.Site.ID != f.rxnFacility || step.OriginID != 0 {
		t.Fatalf("gas reaction rule not applied safely: %+v", step)
	}

	// Unrefined pairs classify before their normal reaction group: the raw
	// formula uses the unrefined rule rather than the advanced rule.
	unrefinedFacility := siteTestFacility(t, f.pool, f.owner, "Unrefined Site", "reaction")
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{{
		Scope:   "unrefined_reaction",
		Default: BlueprintDefault{MakeProduct: true, MaxRunsPerLine: 2, FacilityID: &unrefinedFacility},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveReactionChoice(ctx, f.owner, 82110, 81110, 81111, true); err != nil {
		t.Fatalf("save raw choice: %v", err)
	}
	rawJob := scopedDefaultsCreate(t, f.store, f.owner,
		Target{ProductID: 82110, RecipeKind: "reaction", RecipeID: 81110, RunsPerLine: 1, Lines: 1})
	rawLayout := scopedDefaultsLayout(t, f.store, f.owner, rawJob)
	rawStep := scopedDefaultsStep(t, rawLayout, 82110, true)
	if rawStep.RecipeID != 81111 || rawStep.Unrefined == nil {
		t.Fatalf("raw route not selected: %+v", rawStep)
	}
	if rawStep.CapSource != "copied" || rawStep.Site.ID != unrefinedFacility {
		t.Fatalf("unrefined scope not applied before normal group: %+v", rawStep)
	}

	// Catch-all applies when no recipe or group rule matches, and never leaks
	// blueprint-only fields into reactions.
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Scope: "manufacturing", Remove: true},
		{Scope: "components", Remove: true},
		{Scope: "fuel", Remove: true},
		{Scope: "basic_reaction", Remove: true},
		{Scope: "advanced_reaction", Remove: true},
		{Scope: "gas", Remove: true},
		{Scope: "unrefined_reaction", Remove: true},
		{Default: exact, Remove: true},
		{Scope: "all", Default: BlueprintDefault{
			MakeProduct: true, MaterialEfficiency: 7, TimeEfficiency: 12, MaxRunsPerLine: 3,
			DecryptorTypeID: &f.decryptor, OriginID: &f.origin, FacilityID: &f.rxnFacility,
		}},
	}); err != nil {
		t.Fatalf("replace with catch-all: %v", err)
	}
	catchAllJob := scopedDefaultsCreate(t, f.store, f.owner,
		Target{ProductID: 82005, RecipeKind: "blueprint", RecipeID: 81005, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 82006, RecipeKind: "blueprint", RecipeID: 81006, RunsPerLine: 1, Lines: 1},
		Target{ProductID: 82007, RecipeKind: "blueprint", RecipeID: 81007, RunsPerLine: 1, Lines: 1},
	)
	catchAllLayout := scopedDefaultsLayout(t, f.store, f.owner, catchAllJob)
	plain := scopedDefaultsStep(t, catchAllLayout, 82005, true)
	if plain.ME != 7 || plain.TE != 12 || plain.DecryptorID != 0 || plain.OriginID != 0 || plain.Site.ID != 0 {
		t.Fatalf("catch-all leaked blueprint-only fields into non-inventable blueprint: %+v", plain)
	}
	invented := scopedDefaultsStep(t, catchAllLayout, 82006, true)
	if invented.DecryptorID != f.decryptor || invented.OriginID != f.origin ||
		invented.DecryptorSource != "copied" || invented.OriginSource != "copied" ||
		invented.ME != 4 || invented.TE != 8 || invented.MESource != "invention" || invented.TESource != "invention" {
		t.Fatalf("catch-all invention inheritance = %+v", invented)
	}
	consumer := scopedDefaultsStep(t, catchAllLayout, 82007, true)
	if consumer.ME != 7 || consumer.TE != 12 {
		t.Fatalf("consumer blueprint= %+v", consumer)
	}
	reaction := scopedDefaultsStep(t, catchAllLayout, 82101, false)
	if reaction.Kind != "reaction" || reaction.RecipeID != 81101 ||
		reaction.ME != 0 || reaction.TE != 0 || reaction.OriginID != 0 || reaction.DecryptorID != 0 ||
		reaction.MaxRunsPerLine != 3 || reaction.CapSource != "copied" || reaction.Site.ID != f.rxnFacility {
		t.Fatalf("catch-all reaction inheritance = %+v", reaction)
	}
}

func TestBlueprintDefaultsCopyOnJobPreviewReapplyWithScopedRules(t *testing.T) {
	ctx := context.Background()
	f := newScopedDefaultsFixture(t)
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Default: BlueprintDefault{
			RecipeKind: "blueprint", RecipeID: 81005, MakeProduct: true,
			MaterialEfficiency: 1, TimeEfficiency: 2, MaxRunsPerLine: 1,
		}},
		{Scope: "manufacturing", Default: BlueprintDefault{
			MakeProduct: true, MaterialEfficiency: 6, TimeEfficiency: 12, MaxRunsPerLine: 3,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	jobID := scopedDefaultsCreate(t, f.store, f.owner,
		Target{ProductID: 82005, RecipeKind: "blueprint", RecipeID: 81005, RunsPerLine: 1, Lines: 1})
	layout := scopedDefaultsLayout(t, f.store, f.owner, jobID)
	if step := scopedDefaultsStep(t, layout, 82005, true); step.ME != 1 || step.TE != 2 {
		t.Fatalf("initial exact copied default = %+v", step)
	}
	var raw []byte
	if err := f.pool.QueryRow(ctx, `SELECT copied_defaults FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, jobID, f.owner).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	snapshot, err := parseCopiedDefaults(raw)
	if err != nil || len(snapshot.Blueprints) != 1 || len(snapshot.Rules) != 1 || snapshot.Rules[0].Scope != "manufacturing" {
		t.Fatalf("copied snapshot = %+v err=%v", snapshot, err)
	}
	if !json.Valid(raw) {
		t.Fatalf("copied defaults not JSON: %s", raw)
	}
	// Change the account rules after job creation; the job keeps its snapshot.
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Scope: "manufacturing", Default: BlueprintDefault{
			MakeProduct: true, MaterialEfficiency: 8, TimeEfficiency: 16, MaxRunsPerLine: 4,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	layout = scopedDefaultsLayout(t, f.store, f.owner, jobID)
	if step := scopedDefaultsStep(t, layout, 82005, true); step.ME != 1 || step.TE != 2 {
		t.Fatalf("account rule change leaked into existing job: %+v", step)
	}
	preview := func() DefaultsPreview {
		t.Helper()
		tx, err := f.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		preview, err := PreviewDefaults(ctx, tx, f.owner, jobID)
		if err != nil {
			t.Fatal(err)
		}
		return preview
	}
	first := preview()
	if len(first.BeforeRules) != 2 || len(first.AfterRules) != 2 {
		t.Fatalf("preview rules = %+v", first)
	}
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{
		{Scope: "manufacturing", Default: BlueprintDefault{
			MakeProduct: true, MaterialEfficiency: 9, TimeEfficiency: 18, MaxRunsPerLine: 5,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	second := preview()
	if second.Token == first.Token {
		t.Fatal("scoped rule change did not invalidate preview token")
	}
	rev := scopedDefaultsRevision(t, f.store, f.owner)
	if err := f.store.ReapplyDefaults(ctx, f.owner, rev, jobID, first.Token, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale scoped reapply = %v", err)
	}
	if err := f.store.ReapplyDefaults(ctx, f.owner, rev, jobID, second.Token, false); err != nil {
		t.Fatalf("scoped reapply: %v", err)
	}
	layout = scopedDefaultsLayout(t, f.store, f.owner, jobID)
	if step := scopedDefaultsStep(t, layout, 82005, true); step.ME != 1 || step.TE != 2 {
		t.Fatalf("reapply should preserve exact rule over changed group: %+v", step)
	}
	// Removing the exact default then reapplying exposes the new group rule.
	if err := f.store.SaveBlueprintDefaults(ctx, f.owner, []BlueprintDefaultChange{{
		Default: BlueprintDefault{RecipeKind: "blueprint", RecipeID: 81005}, Remove: true,
	}}); err != nil {
		t.Fatal(err)
	}
	third := preview()
	if third.Token == second.Token {
		t.Fatal("removing exact rule did not invalidate preview token")
	}
	rev = scopedDefaultsRevision(t, f.store, f.owner)
	if err := f.store.ReapplyDefaults(ctx, f.owner, rev, jobID, third.Token, false); err != nil {
		t.Fatal(err)
	}
	layout = scopedDefaultsLayout(t, f.store, f.owner, jobID)
	if step := scopedDefaultsStep(t, layout, 82005, true); step.ME != 9 || step.TE != 18 {
		t.Fatalf("reapplied group rule = %+v", step)
	}
	var exactCount, ruleCount int
	if err := f.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pipeline_blueprint_defaults WHERE user_id=$1),
		(SELECT count(*) FROM pipeline_blueprint_default_rules WHERE user_id=$1)`, f.owner).Scan(&exactCount, &ruleCount); err != nil || exactCount != 0 || ruleCount != 1 {
		t.Fatalf("rules expanded into per-recipe rows exact=%d rules=%d err=%v", exactCount, ruleCount, err)
	}
}
