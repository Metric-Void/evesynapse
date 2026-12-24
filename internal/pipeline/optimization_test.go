package pipeline

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func newOptimizationTestStore(t *testing.T) (*Store, *pgxpool.Pool, int64) {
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
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return &Store{
		Pool: pool,
		ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
			return Site{ID: 1, Material: 0.99, Time: 1, Cost: 1}, nil
		},
	}, pool, userID
}

func optimizationExec(t *testing.T, pool *pgxpool.Pool, queries ...string) {
	t.Helper()
	ctx := context.Background()
	for _, query := range queries {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed optimization fixture: %v\n%s", err, query)
		}
	}
}

func optimizationCreateJob(t *testing.T, s *Store, userID, productID, recipeID int64) int64 {
	t.Helper()
	ctx := context.Background()
	rev, _, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := s.CreateValidated(ctx, userID, rev, Definition{
		Name: "Optimization", Mode: "build_new",
		Targets: []Target{{ProductID: productID, RecipeKind: "blueprint", RecipeID: recipeID, RunsPerLine: 2, Lines: 1}},
	})
	if err != nil {
		t.Fatalf("create optimization job: %v", err)
	}
	return jobID
}

func loadOptimizationForTest(t *testing.T, s *Store, userID, jobID int64) *Optimization {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	opt, err := s.LoadOptimization(ctx, tx, userID, jobID)
	if err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("load optimization: %v", err)
	}
	// Roll back before returning to prove Layout uses only loaded memory state.
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback optimization load: %v", err)
	}
	return opt
}

func optimizationStep(t *testing.T, layout Layout, productID int64, root bool) Step {
	t.Helper()
	for _, step := range layout.Steps {
		if step.ProductID == productID && step.Root == root {
			return step
		}
	}
	t.Fatalf("missing step product=%d root=%v in %+v", productID, root, layout.Steps)
	return Step{}
}

func optimizationRowExists(layout Layout, typeID int64) bool {
	for _, row := range layout.Rows {
		if row.TypeID == typeID {
			return true
		}
	}
	return false
}

func TestLoadOptimizationTraversesHiddenBoughtIntermediatesAndPreservesRoutes(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newOptimizationTestStore(t)
	optimizationExec(t, pool,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91001,'Root BP',1,0),(92001,'Root',1,0),
		 (91002,'B BP',1,0),(91004,'B Alt BP',1,0),(92002,'B',1,0),
		 (91003,'C BP',1,0),(92003,'C',1,0),
		 (94001,'Raw',1,0),(94002,'Alt Raw',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91001,92001,1,600,false),(91002,92002,1,600,false),
		 (91004,92002,1,600,false),(91003,92003,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,92002,1),(91002,92003,1),(91003,94001,3),(91004,92003,5)`,
	)
	jobID := optimizationCreateJob(t, s, owner, 92001, 91001)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
		VALUES($1,92002,'blueprint',91004,false)`, jobID); err != nil {
		t.Fatal(err)
	}

	opt := loadOptimizationForTest(t, s, owner, jobID)
	current := opt.Current()
	wantCurrent := map[int64]bool{92002: false, 92003: false}
	if !reflect.DeepEqual(current, wantCurrent) {
		t.Fatalf("current optimization = %v, want %v", current, wantCurrent)
	}
	routes := opt.Routes()
	wantRoutes := map[int64]Route{
		92002: {ProductID: 92002, Kind: "blueprint", RecipeID: 91004},
		92003: {ProductID: 92003, Kind: "blueprint", RecipeID: 91003},
	}
	if !reflect.DeepEqual(routes, wantRoutes) {
		t.Fatalf("optimization routes = %v, want %v", routes, wantRoutes)
	}

	// Loaded memory layout must exactly match the persisted layout for the
	// current state.
	built := planEditLayout(t, s, owner, jobID)
	loaded, err := opt.Layout(current)
	if err != nil {
		t.Fatalf("layout current: %v", err)
	}
	if !reflect.DeepEqual(loaded, built) {
		t.Fatalf("current optimization layout differs from BuildJobLayout\nopt:   %+v\nbuilt: %+v", loaded, built)
	}

	// Making the saved-buy intermediate uses its preserved saved route, not the
	// other discovered route, and exposes the hidden child as a bought input.
	madeB := map[int64]bool{92002: true}
	layoutB, err := opt.Layout(madeB)
	if err != nil {
		t.Fatalf("layout B made: %v", err)
	}
	stepB := optimizationStep(t, layoutB, 92002, false)
	if stepB.RecipeID != 91004 {
		t.Fatalf("saved buy route switched: B recipe = %d, want 91004", stepB.RecipeID)
	}
	foundHidden := false
	for _, edge := range layoutB.Edges {
		if edge.ConsumerKey == stepB.Key && edge.ProductID == 92003 {
			foundHidden = true
		}
	}
	if !foundHidden {
		t.Fatalf("B made layout missing hidden intermediate input 92003: %+v", layoutB.Edges)
	}

	// The hidden intermediate under bought B is changeable too.
	madeBC := map[int64]bool{92002: true, 92003: true}
	layoutBC, err := opt.Layout(madeBC)
	if err != nil {
		t.Fatalf("layout BC made: %v", err)
	}
	stepC := optimizationStep(t, layoutBC, 92003, false)
	if stepC.RecipeID != 91003 {
		t.Fatalf("C recipe = %d, want 91003", stepC.RecipeID)
	}
	if !optimizationRowExists(layoutBC, 94001) {
		t.Fatalf("C made layout missing raw row 94001: %+v", layoutBC.Rows)
	}
}

func TestLoadOptimizationRejectsUnavailableActiveSavedMakeRoute(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newOptimizationTestStore(t)
	optimizationExec(t, pool,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91061,'Root BP',1,0),(92061,'Root',1,0),
		 (91062,'B BP',1,0),(92062,'B',1,0),(94061,'Raw 61',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91061,92061,1,600,false),(91062,92062,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91061,92062,1),(91062,94061,1)`,
	)
	jobID := optimizationCreateJob(t, s, owner, 92061, 91061)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
		VALUES($1,92062,'blueprint',91099,true)`, jobID); err != nil {
		t.Fatal(err)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := s.LoadOptimization(ctx, tx, owner, jobID); err == nil {
		t.Fatal("LoadOptimization silently turned an invalid active saved Make into Buy")
	}
}

func TestLoadOptimizationDoesNotGuessAmbiguousRoutes(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newOptimizationTestStore(t)
	optimizationExec(t, pool,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91011,'Root BP',1,0),(92011,'Root',1,0),
		 (91012,'Ambiguous Default A BP',1,0),(91013,'Ambiguous Default B BP',1,0),(92012,'Ambiguous Default',1,0),
		 (91014,'Ambiguous Buy A BP',1,0),(91015,'Ambiguous Buy B BP',1,0),(92013,'Ambiguous Buy',1,0),
		 (91016,'Default Made BP',1,0),(92014,'Default Made',1,0),
		 (91017,'Saved Route A BP',1,0),(91018,'Saved Route B BP',1,0),(92015,'Saved Route',1,0),
		 (94012,'Raw 12',1,0),(94013,'Raw 13',1,0),(94014,'Raw 14',1,0),(94015,'Raw 15',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91011,92011,1,600,false),(91012,92012,1,600,false),(91013,92012,1,600,false),
		 (91014,92013,1,600,false),(91015,92013,1,600,false),(91016,92014,1,600,false),
		 (91017,92015,1,600,false),(91018,92015,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91011,92012,1),(91011,92013,1),(91011,92014,1),(91011,92015,1),
		 (91012,94012,1),(91013,94012,1),(91014,94013,1),(91015,94013,1),
		 (91016,94014,1),(91017,94015,1),(91018,94015,1)`,
	)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line) VALUES
		($1,'blueprint',91012,true,0,0,5),($1,'blueprint',91013,true,0,0,5),
		($1,'blueprint',91016,true,0,0,5),
		($1,'blueprint',91017,true,0,0,5),($1,'blueprint',91018,true,0,0,5)`, owner); err != nil {
		t.Fatal(err)
	}
	jobID := optimizationCreateJob(t, s, owner, 92011, 91011)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
		VALUES($1,92015,'blueprint',91017,false)`, jobID); err != nil {
		t.Fatal(err)
	}

	opt := loadOptimizationForTest(t, s, owner, jobID)
	current := opt.Current()
	wantCurrent := map[int64]bool{92014: true, 92015: false}
	if !reflect.DeepEqual(current, wantCurrent) {
		t.Fatalf("current optimization = %v, want %v", current, wantCurrent)
	}
	if _, ok := opt.Routes()[92012]; ok {
		t.Fatal("ambiguous default product 92012 was treated as changeable")
	}
	if _, ok := opt.Routes()[92013]; ok {
		t.Fatal("ambiguous buy product 92013 was treated as changeable")
	}
	if got := opt.Routes()[92015]; got.RecipeID != 91017 {
		t.Fatalf("saved route = %+v, want recipe 91017", got)
	}
	if got := opt.Routes()[92014]; got.RecipeID != 91016 {
		t.Fatalf("unique default route = %+v, want recipe 91016", got)
	}
	built := planEditLayout(t, s, owner, jobID)
	loaded, err := opt.Layout(current)
	if err != nil {
		t.Fatalf("layout current: %v", err)
	}
	if !reflect.DeepEqual(loaded, built) {
		t.Fatalf("current optimization layout differs from BuildJobLayout\nopt:   %+v\nbuilt: %+v", loaded, built)
	}
	if _, err := opt.Layout(map[int64]bool{92012: true}); err == nil {
		t.Fatal("ambigously defaulted product was accepted by Layout")
	}
	rev := planEditRevision(t, s, owner)
	if err := s.ApplyOptimization(ctx, owner, rev, jobID, map[int64]bool{92012: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ambiguous apply = %v, want ErrNotFound", err)
	}
	if err := s.ApplyOptimization(ctx, owner, rev, jobID, map[int64]bool{92015: true}); err != nil {
		t.Fatalf("apply saved route toggle: %v", err)
	}
	var kind string
	var recipeID int64
	var makeProduct bool
	if err := pool.QueryRow(ctx, `SELECT recipe_kind,recipe_id,make_product FROM pipeline_recipe_choices
		WHERE job_id=$1 AND product_type_id=92015`, jobID).Scan(&kind, &recipeID, &makeProduct); err != nil {
		t.Fatal(err)
	}
	if kind != "blueprint" || recipeID != 91017 || !makeProduct {
		t.Fatalf("saved route was not preserved: %s %d make=%v", kind, recipeID, makeProduct)
	}
}

func TestApplyOptimizationSavesOnlyChangedPreservesOverridesAndChecksRevision(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newOptimizationTestStore(t)
	optimizationExec(t, pool,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91041,'Root BP',1,0),(92041,'Root',1,0),
		 (91042,'Default Made BP',1,0),(92042,'Default Made',1,0),
		 (91043,'Changed BP',1,0),(92043,'Changed',1,0),
		 (94042,'Raw 42',1,0),(94043,'Raw 43',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91041,92041,1,600,false),(91042,92042,1,600,false),(91043,92043,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91041,92042,1),(91041,92043,1),(91042,94042,1),(91043,94043,1)`,
	)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
		VALUES($1,'blueprint',91042,true,0,0,5)`, owner); err != nil {
		t.Fatal(err)
	}
	jobID := optimizationCreateJob(t, s, owner, 92041, 91041)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,material_efficiency,time_efficiency,updated_at)
		VALUES($1,0,92043,5,6,now())`, jobID); err != nil {
		t.Fatal(err)
	}

	opt := loadOptimizationForTest(t, s, owner, jobID)
	current := opt.Current()
	if got, want := current, (map[int64]bool{92042: true, 92043: false}); !reflect.DeepEqual(got, want) {
		t.Fatalf("current optimization = %v, want %v", got, want)
	}
	rev := planEditRevision(t, s, owner)
	// 92042 is already made by default and must not get a saved row; only the
	// changed 92043 toggle is persisted.
	if err := s.ApplyOptimization(ctx, owner, rev, jobID, map[int64]bool{92042: true, 92043: true}); err != nil {
		t.Fatalf("apply optimization: %v", err)
	}
	if got := planEditRevision(t, s, owner); got != rev+1 {
		t.Fatalf("revision after apply = %d, want %d", got, rev+1)
	}
	rows, err := pool.Query(ctx, `SELECT product_type_id,recipe_id,make_product FROM pipeline_recipe_choices
		WHERE job_id=$1 ORDER BY product_type_id`, jobID)
	if err != nil {
		t.Fatal(err)
	}
	type choiceRow struct {
		productID int64
		recipeID  int64
		make      bool
	}
	var choices []choiceRow
	for rows.Next() {
		var row choiceRow
		if err := rows.Scan(&row.productID, &row.recipeID, &row.make); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		choices = append(choices, row)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	wantChoices := []choiceRow{{productID: 92043, recipeID: 91043, make: true}}
	if !reflect.DeepEqual(choices, wantChoices) {
		t.Fatalf("saved choices = %+v, want %+v", choices, wantChoices)
	}
	override, ok := planEditReadOverride(t, pool, jobID, 92043)
	if !ok || override.ME == nil || *override.ME != 5 || override.TE == nil || *override.TE != 6 {
		t.Fatalf("override not preserved: %+v ok=%v", override, ok)
	}
	layout := planEditLayout(t, s, owner, jobID)
	step := optimizationStep(t, layout, 92043, false)
	if step.ME != 5 || step.TE != 6 || step.RecipeID != 91043 {
		t.Fatalf("applied step lost override/route: %+v", step)
	}
	optimizationStep(t, layout, 92042, false)

	// A no-op request performs no write and no revision bump.
	revAfter := planEditRevision(t, s, owner)
	if err := s.ApplyOptimization(ctx, owner, revAfter, jobID, map[int64]bool{92042: true, 92043: true}); err != nil {
		t.Fatalf("no-op apply: %v", err)
	}
	if got := planEditRevision(t, s, owner); got != revAfter {
		t.Fatalf("no-op apply changed revision: %d -> %d", revAfter, got)
	}
	if err := s.ApplyOptimization(ctx, owner, revAfter-1, jobID, map[int64]bool{92043: false}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale apply = %v, want ErrConflict", err)
	}
	var makeProduct bool
	if err := pool.QueryRow(ctx, `SELECT make_product FROM pipeline_recipe_choices
		WHERE job_id=$1 AND product_type_id=92043`, jobID).Scan(&makeProduct); err != nil {
		t.Fatal(err)
	}
	if !makeProduct {
		t.Fatal("stale apply changed a saved choice")
	}

	var other int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_queues(user_id,revision) VALUES($1,1)`, other); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyOptimization(ctx, other, 1, jobID, map[int64]bool{92043: false}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign apply = %v, want ErrNotFound", err)
	}
}

func TestApplyOptimizationRollsBackInvalidCycleAtomically(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newOptimizationTestStore(t)
	optimizationExec(t, pool,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91021,'Root BP',1,0),(92021,'Root',1,0),
		 (91022,'B BP',1,0),(92022,'B',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91021,92021,1,600,false),(91022,92022,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91021,92022,1),(91022,92021,1)`,
	)
	jobID := optimizationCreateJob(t, s, owner, 92021, 91021)
	opt := loadOptimizationForTest(t, s, owner, jobID)
	current := opt.Current()
	if got, want := current, (map[int64]bool{92021: false, 92022: false}); !reflect.DeepEqual(got, want) {
		t.Fatalf("cycle fixture current = %v, want %v", got, want)
	}
	rev := planEditRevision(t, s, owner)
	if err := s.ApplyOptimization(ctx, owner, rev, jobID, map[int64]bool{92021: true, 92022: true}); err == nil {
		t.Fatal("cyclic optimization was accepted")
	}
	if got := planEditRevision(t, s, owner); got != rev {
		t.Fatalf("failed apply changed revision: %d -> %d", rev, got)
	}
	var count int64
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM pipeline_recipe_choices WHERE job_id=$1`, jobID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed cyclic apply persisted %d choice rows", count)
	}
	// Coverage remains usable for a graph whose all-make combination is cyclic.
	cov := opt.Coverage()
	if !optimizationRowExists(cov, 92021) || !optimizationRowExists(cov, 92022) {
		t.Fatalf("cyclic coverage missing products: %+v", cov.Rows)
	}
	if _, err := opt.AllMakeLayout(); err == nil {
		t.Fatal("cyclic all-make layout unexpectedly succeeded")
	}

	if err := s.ApplyOptimization(ctx, owner, rev, jobID, map[int64]bool{92022: true}); err != nil {
		t.Fatalf("acyclic toggle failed: %v", err)
	}
	if got := planEditRevision(t, s, owner); got != rev+1 {
		t.Fatalf("revision after acyclic apply = %d, want %d", got, rev+1)
	}
}

func TestLoadOptimizationPrefetchesHiddenScienceFactsAndCoverage(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newOptimizationTestStore(t)
	optimizationExec(t, pool,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91031,'Root BP',1,0),(92031,'Root',1,0),
		 (91032,'Hidden Science BP',1,0),(92032,'Hidden Science',1,0),
		 (91132,'Origin BP',1,0),(20172,'Invention Material',1,0),(94031,'Raw 31',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91031,92031,1,600,false),(91032,92032,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91031,92032,1),(91032,94031,1)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91132,91032,10,0.5)`,
		`INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91132,20172,1)`,
	)
	jobID := optimizationCreateJob(t, s, owner, 92031, 91031)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
		VALUES($1,92032,'blueprint',91032,false)`, jobID); err != nil {
		t.Fatal(err)
	}
	opt := loadOptimizationForTest(t, s, owner, jobID)
	ctxLayout, err := opt.Layout(map[int64]bool{92032: true})
	if err != nil {
		t.Fatalf("layout hidden science: %v", err)
	}
	if len(ctxLayout.Science) != 1 {
		t.Fatalf("hidden science requirements = %+v, want 1", ctxLayout.Science)
	}
	sci := ctxLayout.Science[0]
	if sci.ProductID != 92032 || sci.RecipeID != 91032 || sci.Attempts <= 0 ||
		len(sci.Materials) != 1 || sci.Materials[0].TypeID != 20172 {
		t.Fatalf("hidden science requirement = %+v", sci)
	}
	cov := opt.Coverage()
	for _, wantID := range []int64{92031, 92032, 94031, 20172} {
		if !optimizationRowExists(cov, wantID) {
			t.Fatalf("coverage missing priceable type %d: %+v", wantID, cov.Rows)
		}
	}
	if len(cov.IntermediateRoutes) != 1 || cov.IntermediateRoutes[0].RecipeID != 91032 {
		t.Fatalf("coverage intermediate routes = %+v", cov.IntermediateRoutes)
	}
	if len(cov.Science) != 1 || len(cov.Science[0].Materials) != 1 || cov.Science[0].Materials[0].TypeID != 20172 {
		t.Fatalf("coverage science = %+v", cov.Science)
	}
	stepKeys := map[int64]string{}
	for _, step := range cov.Steps {
		stepKeys[step.ProductID] = step.Key
		if step.Site.ID != 1 {
			t.Fatalf("coverage step site = %+v, want site 1", step.Site)
		}
	}
	hiddenKey, ok := stepKeys[92032]
	if !ok {
		t.Fatalf("coverage missing hidden step: %+v", cov.Steps)
	}
	rootKey, ok := stepKeys[92031]
	if !ok {
		t.Fatalf("coverage missing root step: %+v", cov.Steps)
	}
	edges := map[string]Edge{}
	for _, edge := range cov.Edges {
		edges[edge.ConsumerKey+":"+strconv.FormatInt(edge.ProductID, 10)] = edge
	}
	if edge, ok := edges[rootKey+":92032"]; !ok || edge.DestinationID != 1 {
		t.Fatalf("coverage root input edge = %+v ok=%v", edge, ok)
	}
	if edge, ok := edges[hiddenKey+":94031"]; !ok || edge.DestinationID != 1 {
		t.Fatalf("coverage hidden input edge = %+v ok=%v", edge, ok)
	}
	if edge, ok := edges[hiddenKey+":20172"]; !ok || !edge.Science || edge.DestinationID != 1 {
		t.Fatalf("coverage science material edge = %+v ok=%v", edge, ok)
	}

	// After saving the hidden intermediate as Make, persisted layout and the
	// preloaded in-memory layout (including science) agree.
	rev := planEditRevision(t, s, owner)
	if err := s.ApplyOptimization(ctx, owner, rev, jobID, map[int64]bool{92032: true}); err != nil {
		t.Fatalf("apply hidden science: %v", err)
	}
	built := planEditLayout(t, s, owner, jobID)
	loaded, err := opt.Layout(map[int64]bool{92032: true})
	if err != nil {
		t.Fatalf("layout after apply: %v", err)
	}
	if !reflect.DeepEqual(loaded, built) {
		t.Fatalf("science layout differs from BuildJobLayout\nopt:   %+v\nbuilt: %+v", loaded, built)
	}
}

func TestApplyOptimizationTxUsesPreloadedGraphAndValidationCallback(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newOptimizationTestStore(t)
	optimizationExec(t, pool,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91051,'Root BP',1,0),(92051,'Root',1,0),
		 (91052,'Hidden BP',1,0),(92052,'Hidden',1,0),
		 (94051,'Raw 51',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91051,92051,1,600,false),(91052,92052,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91051,92052,1),(91052,94051,1)`,
	)
	jobID := optimizationCreateJob(t, s, owner, 92051, 91051)
	rev := planEditRevision(t, s, owner)

	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	opt, err := s.LoadOptimization(ctx, tx, owner, jobID)
	if err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	validated := false
	changes := map[int64]bool{92052: true}
	if err := s.ApplyOptimizationTx(ctx, tx, owner, rev, jobID, opt, changes,
		func(ctx context.Context, tx pgx.Tx, got *Optimization, next map[int64]bool, layout Layout) error {
			validated = true
			if got != opt || !next[92052] {
				t.Fatalf("validation callback received wrong optimization/next: %v", next)
			}
			optimizationStep(t, layout, 92052, false)
			return nil
		}); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("apply optimization tx: %v", err)
	}
	if !validated {
		t.Fatal("validation callback was not called")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := planEditRevision(t, s, owner); got != rev+1 {
		t.Fatalf("revision after tx apply = %d, want %d", got, rev+1)
	}
	var makeProduct bool
	if err := pool.QueryRow(ctx, `SELECT make_product FROM pipeline_recipe_choices
		WHERE job_id=$1 AND product_type_id=92052`, jobID).Scan(&makeProduct); err != nil {
		t.Fatal(err)
	}
	if !makeProduct {
		t.Fatal("tx apply did not persist changed choice")
	}

	// A failing callback rolls back staged rows and revision updates.
	revAfter := planEditRevision(t, s, owner)
	tx, err = s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	opt2, err := s.LoadOptimization(ctx, tx, owner, jobID)
	if err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	rejected := errors.New("extra validation rejected")
	err = s.ApplyOptimizationTx(ctx, tx, owner, revAfter, jobID, opt2, map[int64]bool{92052: false},
		func(ctx context.Context, tx pgx.Tx, got *Optimization, next map[int64]bool, layout Layout) error {
			return rejected
		})
	if !errors.Is(err, rejected) {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("callback rejection = %v, want %v", err, rejected)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := planEditRevision(t, s, owner); got != revAfter {
		t.Fatalf("rejected apply changed revision: %d -> %d", revAfter, got)
	}
	if err := pool.QueryRow(ctx, `SELECT make_product FROM pipeline_recipe_choices
		WHERE job_id=$1 AND product_type_id=92052`, jobID).Scan(&makeProduct); err != nil {
		t.Fatal(err)
	}
	if !makeProduct {
		t.Fatal("rejected tx apply changed persisted choice")
	}
}
