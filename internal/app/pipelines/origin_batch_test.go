package pipelines

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pipeline"
)

func seedOriginBatchSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91010,'Target Blueprint A',1,0),(92010,'Target Product A',1,0),
		 (91011,'Target Blueprint B',1,0),(92011,'Target Product B',1,0),
		 (91012,'Target Blueprint C',1,0),(92012,'Target Product C',1,0),
		 (92090,'Source Output',1,0),
		 (91111,'Copyable Source',1,1),(91112,'Relic Source',1,997),
		 (91113,'Activity Copy Source',1,1),(91114,'Unpublished Source',0,1),
		 (91115,'',1,1),(91116,'Reaction Source',1,1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,copying_time_seconds,is_reaction) VALUES
		 (91010,92010,1,0,false),(91011,92011,1,0,false),(91012,92012,1,0,false),
		 (91111,92090,1,120,false),(91112,92090,1,120,false),
		 (91115,92090,1,0,false),(91116,92090,1,120,true)`,
		`INSERT INTO sde_blueprint_activities(blueprint_type_id,activity,time) VALUES
		 (91113,'copying',45)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91111,91010,1,0.5),(91113,91010,1,0.4),
		 (91112,91011,2,0.3),(91115,91011,1,0.2),(91116,91011,1,0.1),
		 (91114,91012,1,0.5)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed origin batch SDE: %v", err)
		}
	}
}

func wantOriginBatchOptions() map[int64][]originOption {
	return map[int64][]originOption{
		91010: {
			{ID: 91111, Name: "Copyable Source", CanCopy: true},
			{ID: 91113, Name: "Activity Copy Source", CanCopy: true},
		},
		91011: {
			{ID: 91112, Name: "Relic Source", CanCopy: false},
			{ID: 91115, Name: "Blueprint #91115", CanCopy: false},
			{ID: 91116, Name: "Reaction Source", CanCopy: false},
		},
		91012: nil,
	}
}

func TestOriginOptionsBatchMatchesSingleAndQueriesOnce(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedOriginBatchSDE(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	counting := &queryCountingTx{Tx: tx}
	options, err := loadOriginOptionsBatch(ctx, counting,
		[]int64{91010, 91011, 91012, 91010, 91011, 91999})
	if err != nil {
		t.Fatal(err)
	}
	if counting.queries != 3 {
		t.Fatalf("batch origin queries = %d, want 3 (origins, names, copyability)", counting.queries)
	}
	want := wantOriginBatchOptions()
	for recipeID, wanted := range want {
		if !reflect.DeepEqual(options[recipeID], wanted) {
			t.Fatalf("recipe %d batch options = %+v, want %+v", recipeID, options[recipeID], wanted)
		}
		single, err := loadOriginOptions(ctx, tx, recipeID)
		if err != nil {
			t.Fatalf("single origin options for %d: %v", recipeID, err)
		}
		if !reflect.DeepEqual(single, options[recipeID]) {
			t.Fatalf("recipe %d single=%+v batch=%+v", recipeID, single, options[recipeID])
		}
	}
	if len(options[91999]) != 0 {
		t.Fatalf("missing recipe options = %+v, want none", options[91999])
	}
	if _, err := loadOriginOptionsBatch(ctx, tx, []int64{91010, 0}); err == nil {
		t.Fatal("invalid invented blueprint accepted by batch lookup")
	}
}

func TestBuildStepViewsBatchesOriginsAndPreparationSkipsOrigins(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedOriginBatchSDE(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout := pipeline.Layout{Steps: []pipeline.Step{
		{Key: "target:1", ProductID: 92010, RecipeID: 91010, Kind: "blueprint"},
		{Key: "target:2", ProductID: 92011, RecipeID: 91011, Kind: "blueprint"},
		{Key: "intermediate:3", ProductID: 92012, RecipeID: 91010, Kind: "blueprint"},
		{Key: "intermediate:4", ProductID: 92012, RecipeID: 91012, Kind: "blueprint"},
		{Key: "intermediate:5", ProductID: 92012, RecipeID: 10, Kind: "reaction"},
	}}
	names := map[int64]string{92010: "Target Product A", 92011: "Target Product B", 92012: "Target Product C"}

	counting := &queryCountingTx{Tx: tx}
	cache := map[int64][]originOption{}
	views, err := buildStepViews(ctx, counting, layout, nil, names, cache)
	if err != nil {
		t.Fatal(err)
	}
	if counting.queries != 3 {
		t.Fatalf("breakdown origin queries = %d, want 3 for every displayed recipe", counting.queries)
	}
	want := wantOriginBatchOptions()
	for _, tc := range []struct {
		index    int
		recipeID int64
	}{
		{0, 91010}, {1, 91011}, {2, 91010}, {3, 91012},
	} {
		if !reflect.DeepEqual(views[tc.index].Origins, want[tc.recipeID]) {
			t.Fatalf("step %d origins = %+v, want %+v", tc.index, views[tc.index].Origins, want[tc.recipeID])
		}
	}
	if len(views[4].Origins) != 0 {
		t.Fatalf("reaction step origins = %+v, want none", views[4].Origins)
	}

	partial := &queryCountingTx{Tx: tx}
	partialCache := map[int64][]originOption{91011: {{ID: 1, Name: "Cached", CanCopy: true}}}
	partialViews, err := buildStepViews(ctx, partial, layout, nil, names, partialCache)
	if err != nil {
		t.Fatal(err)
	}
	if partial.queries != 3 {
		t.Fatalf("partial cache origin queries = %d, want 3 for remaining recipes", partial.queries)
	}
	if !reflect.DeepEqual(partialViews[1].Origins, partialCache[91011]) ||
		!reflect.DeepEqual(partialViews[0].Origins, want[91010]) {
		t.Fatalf("partial cache views = %+v / %+v", partialViews[0].Origins, partialViews[1].Origins)
	}

	skip := &queryCountingTx{Tx: tx}
	prepViews, err := buildStepViewsWithoutOrigins(ctx, skip, layout, nil, names)
	if err != nil {
		t.Fatal(err)
	}
	if skip.queries != 0 {
		t.Fatalf("preparation step views queried origins %d times, want 0", skip.queries)
	}
	for i := range prepViews {
		if len(prepViews[i].Origins) != 0 {
			t.Fatalf("preparation step %d loaded origins: %+v", i, prepViews[i].Origins)
		}
	}
}

func TestLoadTargetRowOriginsBatchesDisplayedRows(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedOriginBatchSDE(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows := []targetFormRow{
		{Kind: "blueprint", RecipeID: "91010"},
		{Kind: "blueprint", RecipeID: "91011"},
		{Kind: "reaction", RecipeID: "91010"},
		{Kind: "blueprint", RecipeID: "91010"},
		{Kind: "blueprint", RecipeID: "91012"},
		{Kind: "blueprint", RecipeID: ""},
	}
	counting := &queryCountingTx{Tx: tx}
	all, err := loadTargetRowOrigins(ctx, counting, rows)
	if err != nil {
		t.Fatal(err)
	}
	if counting.queries != 3 {
		t.Fatalf("target row origin queries = %d, want 3 across all displayed IDs", counting.queries)
	}
	want := wantOriginBatchOptions()
	for _, tc := range []struct {
		index    int
		recipeID int64
		invent   bool
	}{
		{0, 91010, true}, {1, 91011, true}, {2, 0, false},
		{3, 91010, true}, {4, 91012, false}, {5, 0, false},
	} {
		if rows[tc.index].Inventable != tc.invent {
			t.Fatalf("row %d inventable = %v, want %v", tc.index, rows[tc.index].Inventable, tc.invent)
		}
		if tc.invent {
			if !reflect.DeepEqual(rows[tc.index].Origins, want[tc.recipeID]) {
				t.Fatalf("row %d origins = %+v, want %+v", tc.index, rows[tc.index].Origins, want[tc.recipeID])
			}
		} else if len(rows[tc.index].Origins) != 0 {
			t.Fatalf("row %d origins = %+v, want none", tc.index, rows[tc.index].Origins)
		}
	}
	wantAll := []originOption{
		{ID: 91111, Name: "Copyable Source", CanCopy: true},
		{ID: 91113, Name: "Activity Copy Source", CanCopy: true},
		{ID: 91112, Name: "Relic Source", CanCopy: false},
		{ID: 91115, Name: "Blueprint #91115", CanCopy: false},
		{ID: 91116, Name: "Reaction Source", CanCopy: false},
	}
	if !reflect.DeepEqual(all, wantAll) {
		t.Fatalf("shared target origins = %+v, want %+v", all, wantAll)
	}
}

func TestFindRecipesBatchesOriginOptions(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedOriginBatchSDE(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	counting := &queryCountingTx{Tx: tx}
	matches, err := (page{}).findRecipes(ctx, counting, "Target", nil)
	if err != nil {
		t.Fatal(err)
	}
	if counting.queries != 4 {
		t.Fatalf("recipe search queries = %d, want 4 (one search + three batched origin lookups)", counting.queries)
	}
	if len(matches) != 3 {
		t.Fatalf("recipe matches = %+v, want 3", matches)
	}
	want := wantOriginBatchOptions()
	for i, recipeID := range []int64{91010, 91011, 91012} {
		if matches[i].RecipeID != recipeID {
			t.Fatalf("match %d recipe = %d, want %d", i, matches[i].RecipeID, recipeID)
		}
		if !reflect.DeepEqual(matches[i].Origins, want[recipeID]) {
			t.Fatalf("match %d origins = %+v, want %+v", i, matches[i].Origins, want[recipeID])
		}
		if matches[i].Inventable != (len(want[recipeID]) > 0) {
			t.Fatalf("match %d inventable = %v", i, matches[i].Inventable)
		}
	}
}
