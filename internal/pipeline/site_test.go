package pipeline

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func newSiteTestStore(t *testing.T) (Store, *pgxpool.Pool, int64, int64) {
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
		 (91001,'Root A Blueprint',1),(92001,'Root A',1),
		 (91002,'Root B Blueprint',1),(92002,'Root B',1),
		 (91003,'Mid Blueprint',1),(93001,'Mid',1),
		 (94001,'Raw',1),(92009,'PI Product',1),(94009,'PI Input',1),
		 (91111,'Origin Blueprint',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91001,92001,1,600,false),(91002,92002,1,600,false),(91003,93001,1,120,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,93001,2),(91002,93001,3),(91003,94001,10)`,
		`INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES(99001,'PI',600)`,
		`INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity) VALUES
		 (99001,92009,false,1),(99001,94009,true,10)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed site test SDE: %v", err)
		}
	}
	createUser := func() int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&id); err != nil {
			t.Fatalf("create test user: %v", err)
		}
		return id
	}
	return Store{Pool: pool}, pool, createUser(), createUser()
}

func siteTestFacility(t *testing.T, pool *pgxpool.Pool, userID int64, name, activity string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity) VALUES($1,$2,1,35825,$3) RETURNING id`,
		userID, name, activity).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func siteTestDefault(t *testing.T, pool *pgxpool.Pool, userID, recipeID, facilityID int64) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line,facility_id)
		VALUES($1,'blueprint',$2,true,7,9,5,NULLIF($3::bigint,0))`,
		userID, recipeID, facilityID); err != nil {
		t.Fatal(err)
	}
}

func siteTestRevision(t *testing.T, s Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func siteTestLayout(t *testing.T, s Store, userID, jobID int64) Layout {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func siteTestTargetFacility(t *testing.T, pool *pgxpool.Pool, jobID, productID int64) *int64 {
	t.Helper()
	var facility *int64
	if err := pool.QueryRow(context.Background(), `SELECT facility_override FROM pipeline_targets
		WHERE job_id=$1 AND product_type_id=$2`, jobID, productID).Scan(&facility); err != nil {
		t.Fatal(err)
	}
	return facility
}

func siteTestOverrideRow(t *testing.T, pool *pgxpool.Pool, jobID, productID int64) (bool, *int64, *int32, *int32, *int64, string) {
	t.Helper()
	var facility *int64
	var me, te *int32
	var maxRuns *int64
	var science string
	err := pool.QueryRow(context.Background(), `SELECT facility_id,material_efficiency,time_efficiency,
		max_runs_per_line,science_mode FROM pipeline_overrides
		WHERE job_id=$1 AND target_id=0 AND product_type_id=$2`, jobID, productID).
		Scan(&facility, &me, &te, &maxRuns, &science)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil, nil, nil, ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return true, facility, me, te, maxRuns, science
}

func TestSetProductSiteUpdatesTargetsAndPreservesIntermediateOverride(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := newSiteTestStore(t)
	if _, err := pool.Exec(ctx, `INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		VALUES(91111,91003,1,0.5)`); err != nil {
		t.Fatal(err)
	}
	mfg := siteTestFacility(t, pool, owner, "Owned Mfg", "manufacturing")
	otherMfg := siteTestFacility(t, pool, other, "Other Mfg", "manufacturing")
	react := siteTestFacility(t, pool, owner, "Owned Reaction", "reaction")
	siteTestDefault(t, pool, owner, 91003, 0)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{Name: "Sites", Mode: "build_new", Targets: []Target{
		{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
		{ProductID: 92002, RecipeKind: "blueprint", RecipeID: 91002, RunsPerLine: 1, Lines: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rev := siteTestRevision(t, s, owner)
	me, te, maxRuns := int32(3), int32(4), int64(2)
	if err := s.SetOverride(ctx, owner, rev, jobID, Override{
		ProductID: 93001, MaterialEfficiency: &me, TimeEfficiency: &te, MaxRunsPerLine: &maxRuns, ScienceMode: "existing",
	}); err != nil {
		t.Fatal(err)
	}
	rev++

	if err := s.SetProductSite(ctx, owner, rev, jobID, 92001, mfg); err != nil {
		t.Fatalf("set target site: %v", err)
	}
	rev++
	if got := siteTestRevision(t, s, owner); got != rev {
		t.Fatalf("queue revision = %d, want %d", got, rev)
	}
	if got := siteTestTargetFacility(t, pool, jobID, 92001); got == nil || *got != mfg {
		t.Fatalf("target facility = %v, want %d", got, mfg)
	}
	if got := siteTestTargetFacility(t, pool, jobID, 92002); got != nil {
		t.Fatalf("other product target facility changed: %v", got)
	}
	if found, _, _, _, _, _ := siteTestOverrideRow(t, pool, jobID, 92001); found {
		t.Fatal("root-only product created an intermediate override")
	}
	if found, facility, gotME, gotTE, gotMax, science := siteTestOverrideRow(t, pool, jobID, 93001); !found ||
		facility != nil || gotME == nil || *gotME != me || gotTE == nil || *gotTE != te ||
		gotMax == nil || *gotMax != maxRuns || science != "existing" {
		t.Fatalf("other product override changed: found=%v facility=%v me=%v te=%v max=%v science=%q",
			found, facility, gotME, gotTE, gotMax, science)
	}

	if err := s.SetProductSite(ctx, owner, rev, jobID, 93001, mfg); err != nil {
		t.Fatalf("set intermediate site: %v", err)
	}
	rev++
	if got := siteTestTargetFacility(t, pool, jobID, 92001); got == nil || *got != mfg {
		t.Fatalf("target facility changed after intermediate update: %v", got)
	}
	if got := siteTestTargetFacility(t, pool, jobID, 92002); got != nil {
		t.Fatalf("other product target facility changed after intermediate update: %v", got)
	}
	if found, facility, gotME, gotTE, gotMax, science := siteTestOverrideRow(t, pool, jobID, 93001); !found ||
		facility == nil || *facility != mfg || gotME == nil || *gotME != me || gotTE == nil || *gotTE != te ||
		gotMax == nil || *gotMax != maxRuns || science != "existing" {
		t.Fatalf("intermediate override not preserved: found=%v facility=%v me=%v te=%v max=%v science=%q",
			found, facility, gotME, gotTE, gotMax, science)
	}
	for _, step := range siteTestLayout(t, s, owner, jobID).Steps {
		if !step.Root && step.ProductID == 93001 && (step.ME != int64(me) || step.TE != int64(te) || step.MaxRunsPerLine != maxRuns) {
			t.Fatalf("job-wide override not applied across roots: %+v", step)
		}
	}

	// Rejections preserve the stored state and revision.
	before := rev
	if err := s.SetProductSite(ctx, owner, rev-1, jobID, 92001, mfg); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale SetProductSite = %v, want ErrConflict", err)
	}
	if err := s.SetProductSite(ctx, other, siteTestRevision(t, s, other), jobID, 92001, mfg); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign SetProductSite = %v, want ErrNotFound", err)
	}
	for _, tc := range []struct {
		name       string
		facilityID int64
	}{
		{"foreign facility", otherMfg},
		{"incompatible activity", react},
		{"negative facility", -1},
	} {
		if err := s.SetProductSite(ctx, owner, rev, jobID, 92001, tc.facilityID); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
	if got := siteTestRevision(t, s, owner); got != before {
		t.Fatalf("rejected SetProductSite changed revision: %d -> %d", before, got)
	}

	// Explicit automatic zero is stored as non-null zero on targets and overrides.
	if err := s.SetProductSite(ctx, owner, rev, jobID, 92001, 0); err != nil {
		t.Fatal(err)
	}
	rev++
	if got := siteTestTargetFacility(t, pool, jobID, 92001); got == nil || *got != 0 {
		t.Fatalf("automatic target facility = %v, want explicit 0", got)
	}
	if err := s.SetProductSite(ctx, owner, rev, jobID, 93001, 0); err != nil {
		t.Fatal(err)
	}
	rev++
	if found, facility, gotME, gotTE, gotMax, science := siteTestOverrideRow(t, pool, jobID, 93001); !found ||
		facility == nil || *facility != 0 || gotME == nil || *gotME != me ||
		gotTE == nil || *gotTE != te || gotMax == nil || *gotMax != maxRuns || science != "existing" {
		t.Fatalf("automatic intermediate site not preserved: found=%v facility=%v me=%v te=%v max=%v science=%q",
			found, facility, gotME, gotTE, gotMax, science)
	}
}

func TestSetProductSiteResolverValidationAndAutomaticBypassesCopied(t *testing.T) {
	ctx := context.Background()
	base, pool, owner, other := newSiteTestStore(t)
	eligible := siteTestFacility(t, pool, owner, "Eligible", "manufacturing")
	ineligible := siteTestFacility(t, pool, owner, "Ineligible", "manufacturing")
	copied := siteTestFacility(t, pool, owner, "Copied", "manufacturing")
	foreign := siteTestFacility(t, pool, other, "Foreign", "manufacturing")
	siteTestDefault(t, pool, owner, 91003, copied)
	jobID, err := base.CreateValidated(ctx, owner, 1, Definition{Name: "Resolver", Mode: "build_new", Targets: []Target{
		{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}

	type resolveCall struct {
		route            Route
		explicit, copied int64
	}
	var calls []resolveCall
	s := Store{Pool: pool, ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		calls = append(calls, resolveCall{route: route, explicit: explicitID, copied: copiedID})
		if explicitID == ineligible {
			return Site{ID: explicitID, Review: true, Explanation: "ineligible explicit"}, nil
		}
		if explicitID > 0 {
			return Site{ID: explicitID, Source: "explicit", Material: 1, Time: 1, Cost: 1}, nil
		}
		if copiedID > 0 {
			return Site{ID: copiedID, Source: "blueprint", Material: 1, Time: 1, Cost: 1}, nil
		}
		return Site{Source: "automatic", Material: 1, Time: 1, Cost: 1}, nil
	}}

	intermediateSite := func(layout Layout) Site {
		for _, step := range layout.Steps {
			if !step.Root && step.ProductID == 93001 {
				return step.Site
			}
		}
		t.Fatalf("missing intermediate step: %+v", layout.Steps)
		return Site{}
	}
	if got := intermediateSite(siteTestLayout(t, s, owner, jobID)); got.ID != copied || got.Source != "blueprint" {
		t.Fatalf("initial copied site = %+v", got)
	}

	rev := siteTestRevision(t, s, owner)
	calls = nil
	if err := s.SetProductSite(ctx, owner, rev, jobID, 93001, ineligible); err == nil {
		t.Fatal("ineligible explicit facility accepted")
	}
	foundIneligibleCall := false
	for _, call := range calls {
		if call.route.ProductID == 93001 && call.explicit == ineligible && call.copied == 0 {
			foundIneligibleCall = true
		}
	}
	if !foundIneligibleCall {
		t.Fatalf("ineligible validation did not resolve explicit with no copied fallback: %+v", calls)
	}
	if err := s.SetProductSite(ctx, owner, rev, jobID, 93001, foreign); err == nil {
		t.Fatal("foreign facility accepted")
	}
	if got := siteTestRevision(t, s, owner); got != rev {
		t.Fatalf("rejected resolver sites changed revision: %d -> %d", rev, got)
	}
	if found, facility, _, _, _, _ := siteTestOverrideRow(t, pool, jobID, 93001); found {
		t.Fatalf("rejected site stored override: facility=%v", facility)
	}

	if err := s.SetProductSite(ctx, owner, rev, jobID, 93001, eligible); err != nil {
		t.Fatalf("eligible explicit facility rejected: %v", err)
	}
	rev++
	if found, facility, _, _, _, _ := siteTestOverrideRow(t, pool, jobID, 93001); !found || facility == nil || *facility != eligible {
		t.Fatalf("eligible explicit site override: found=%v facility=%v", found, facility)
	}
	if got := intermediateSite(siteTestLayout(t, s, owner, jobID)); got.ID != eligible || got.Source != "explicit" {
		t.Fatalf("explicit site layout = %+v", got)
	}

	calls = nil
	if err := s.SetProductSite(ctx, owner, rev, jobID, 93001, 0); err != nil {
		t.Fatalf("automatic site rejected: %v", err)
	}
	foundAutomaticCall := false
	for _, call := range calls {
		if call.route.ProductID == 93001 && call.explicit == 0 && call.copied == 0 {
			foundAutomaticCall = true
		}
	}
	if !foundAutomaticCall {
		t.Fatalf("automatic site did not bypass copied default: calls=%+v", calls)
	}
	if got := intermediateSite(siteTestLayout(t, s, owner, jobID)); got.ID != 0 || got.Source != "automatic" {
		t.Fatalf("automatic site layout = %+v", got)
	}
}

func TestSetProductSiteRejectsBuyOnlyAndPlanetaryOnlyProducts(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, _ := newSiteTestStore(t)
	facility := siteTestFacility(t, pool, owner, "Owned", "manufacturing")
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{Name: "Buy only", Mode: "build_new", Targets: []Target{
		{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rev := siteTestRevision(t, s, owner)
	for _, productID := range []int64{93001, 94001, 999999} {
		if err := s.SetProductSite(ctx, owner, rev, jobID, productID, facility); err == nil {
			t.Fatalf("buy-only/unknown product %d accepted", productID)
		}
	}
	if got := siteTestRevision(t, s, owner); got != rev {
		t.Fatalf("rejected product changed revision: %d -> %d", rev, got)
	}

	piJob, err := s.CreateValidated(ctx, owner, siteTestRevision(t, s, owner), Definition{Name: "Planetary", Mode: "build_new", Targets: []Target{
		{ProductID: 92009, RecipeKind: "planetary", RecipeID: 99001, RunsPerLine: 1, Lines: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rev = siteTestRevision(t, s, owner)
	if err := s.SetProductSite(ctx, owner, rev, piJob, 92009, facility); err == nil {
		t.Fatal("planetary-only product accepted")
	}
	if got := siteTestRevision(t, s, owner); got != rev {
		t.Fatalf("rejected planetary product changed revision: %d -> %d", rev, got)
	}
	if got := siteTestTargetFacility(t, pool, piJob, 92009); got != nil {
		t.Fatalf("planetary target facility changed: %v", got)
	}
}

func TestSetProductSiteRootAndIntermediateWithLegacyBranchRowsInert(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, _ := newSiteTestStore(t)
	facility := siteTestFacility(t, pool, owner, "Owned", "manufacturing")
	siteTestDefault(t, pool, owner, 91003, 0)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{Name: "Root and mid", Mode: "build_new", Targets: []Target{
		{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
		{ProductID: 93001, RecipeKind: "blueprint", RecipeID: 91003, RunsPerLine: 1, Lines: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, owner)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 2 {
		t.Fatalf("load targets: %+v %v", jobs, err)
	}
	rootMID := jobs[0].Targets[1].ID
	rev := siteTestRevision(t, s, owner)
	me, te, maxRuns := int32(3), int32(4), int64(2)
	if err := s.SetOverride(ctx, owner, rev, jobID, Override{
		ProductID: 93001, MaterialEfficiency: &me, TimeEfficiency: &te, MaxRunsPerLine: &maxRuns,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	legacyME := int32(9)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,material_efficiency) VALUES($1,$2,93001,$3)`,
		jobID, rootMID, legacyME); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	overrides, err := ReadOverrides(ctx, tx, owner, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil || len(overrides) != 1 || overrides[0].TargetID != 0 ||
		overrides[0].MaterialEfficiency == nil || *overrides[0].MaterialEfficiency != me {
		t.Fatalf("legacy branch override not inert: %+v %v", overrides, err)
	}
	if err := s.SetOverride(ctx, owner, rev, jobID, Override{
		TargetID: rootMID, ProductID: 93001, MaterialEfficiency: &legacyME,
	}); err == nil {
		t.Fatal("target-specific SetOverride accepted")
	}

	if err := s.SetProductSite(ctx, owner, rev, jobID, 93001, facility); err != nil {
		t.Fatalf("set root+intermediate site: %v", err)
	}
	rev++
	if got := siteTestTargetFacility(t, pool, jobID, 92001); got != nil {
		t.Fatalf("other target changed: %v", got)
	}
	if got := siteTestTargetFacility(t, pool, jobID, 93001); got == nil || *got != facility {
		t.Fatalf("root target facility = %v, want %d", got, facility)
	}
	found, gotFacility, gotME, gotTE, gotMax, _ := siteTestOverrideRow(t, pool, jobID, 93001)
	if !found || gotFacility == nil || *gotFacility != facility || gotME == nil || *gotME != me ||
		gotTE == nil || *gotTE != te || gotMax == nil || *gotMax != maxRuns {
		t.Fatalf("intermediate override changed: found=%v facility=%v me=%v te=%v max=%v",
			found, gotFacility, gotME, gotTE, gotMax)
	}
	var legacyCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_overrides WHERE job_id=$1 AND target_id=$2`,
		jobID, rootMID).Scan(&legacyCount); err != nil || legacyCount != 1 {
		t.Fatalf("legacy branch row not preserved: %d %v", legacyCount, err)
	}

	siteStore := Store{Pool: pool, ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		return Site{ID: explicitID, Source: "explicit", Material: 1, Time: 1, Cost: 1}, nil
	}}
	var rootStep, intermediateStep *Step
	layout := siteTestLayout(t, siteStore, owner, jobID)
	for i := range layout.Steps {
		step := &layout.Steps[i]
		if step.ProductID != 93001 {
			continue
		}
		if step.Root {
			rootStep = step
		} else {
			intermediateStep = step
		}
	}
	if rootStep == nil || intermediateStep == nil {
		t.Fatalf("missing root/intermediate steps for 93001: %+v", layout.Steps)
	}
	if rootStep.Site.ID != facility || rootStep.ME != 7 || rootStep.TE != 9 {
		t.Fatalf("root step semantics changed: %+v", rootStep)
	}
	if intermediateStep.Site.ID != facility || intermediateStep.ME != int64(me) ||
		intermediateStep.TE != int64(te) || intermediateStep.MaxRunsPerLine != maxRuns {
		t.Fatalf("intermediate step did not use job-wide override/legacy ignore: %+v", intermediateStep)
	}
	_ = rev
}
