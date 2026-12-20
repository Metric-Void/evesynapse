package app

// Step 5 integration acceptance through the real pipeline.Store layout and
// authenticated router on isolated embedded PostgreSQL. SDE fixture values
// were independently extracted in a READ ONLY transaction from local SDE
// release 20261217T111834Z, build 3857798, sde_import_version 29. Synthetic
// parent 91001/92001 is test-only; raw bought-leaf type rows, groups, filters
// and dogma are intentionally omitted. No live stack, user database, browser
// or ESI/network calls are used; countingTransport fails any outbound ESI.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

const step5SDE = `
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (91001,'Synthetic parent blueprint',1,1),(92001,'Synthetic parent product',1,1),
 (46212,'Hypersynaptic Fibers Reaction Formula',1888,1),(16682,'Hypersynaptic Fibers',429,1),
 (46170,'Dysporite Reaction Formula',1888,1),(16668,'Dysporite',428,1),
 (46180,'Solerium Reaction Formula',1888,1),(16664,'Solerium',428,1),
 (46183,'Vanadium Hafnite Reaction Formula',1888,1),(17959,'Vanadium Hafnite',428,1),
 (4313,'Oxygen Fuel Block Blueprint',1137,1),(4312,'Oxygen Fuel Block',1136,1),
 (4315,'Helium Fuel Block Blueprint',1137,1),(4247,'Helium Fuel Block',1136,1),
 (4316,'Hydrogen Fuel Block Blueprint',1137,1),(4246,'Hydrogen Fuel Block',1136,1),
 (3828,'Construction Blocks',1034,1),(2398,'Reactive Metals',1042,1),(2400,'Toxic Metals',1042,1),
 (23758,'Archon Blueprint',643,1),(23757,'Archon',547,1),
 (36971,'Raitaru Blueprint',1462,1),(35825,'Raitaru',1404,1)
 ON CONFLICT DO NOTHING;

INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
 (91001,92001,1,600,false),
 (46212,16682,750,10800,true),
 (46170,16668,200,10800,true),
 (46180,16664,200,10800,true),
 (46183,17959,200,10800,true),
 (4313,4312,40,900,false),
 (4315,4247,40,900,false),
 (4316,4246,40,900,false),
 (23758,23757,1,1800000,false),
 (36971,35825,1,400000,false)
 ON CONFLICT DO NOTHING;

INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
 (91001,16682,751),(91001,3828,38),
 (46212,4312,5),(46212,16664,100),(46212,16668,100),(46212,17959,100),
 (46170,4247,5),(46170,16646,100),(46170,16650,100),
 (46180,4312,5),(46180,16641,100),(46180,16647,100),
 (46183,4246,5),(46183,16642,100),(46183,16648,100),
 (4313,44,4),(4313,3683,22),(4313,3689,4),(4313,9832,9),(4313,9848,1),
 (4313,16272,170),(4313,16273,350),(4313,16275,20),(4313,17887,450),
 (4315,44,4),(4315,3683,22),(4315,3689,4),(4315,9832,9),(4315,9848,1),
 (4315,16272,170),(4315,16273,350),(4315,16275,20),(4315,16274,450),
 (4316,44,4),(4316,3683,22),(4316,3689,4),(4316,9832,9),(4316,9848,1),
 (4316,16272,170),(4316,16273,350),(4316,16275,20),(4316,17889,450),
 (23758,21009,4),(23758,21013,4),(23758,21017,6),(23758,21019,3),
 (23758,21021,3),(23758,21023,3),(23758,21025,4),(23758,21029,12),
 (23758,21035,3),(23758,21037,4),(23758,24558,6),(23758,24560,3),
 (23758,57470,12),(23758,57474,1),(23758,57478,400),(23758,57486,200),
 (23758,57487,1),(23758,57488,1),
 (36971,21947,1),(36971,21949,1),(36971,21951,1),(36971,21953,1),
 (36971,21955,1),(36971,21957,1),(36971,21959,1),(36971,21961,1),(36971,21967,1)
 ON CONFLICT DO NOTHING;

INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES
 (74,'Construction Blocks',3600),(126,'Reactive Metals',1800),(128,'Toxic Metals',1800)
 ON CONFLICT DO NOTHING;

INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity) VALUES
 (74,2398,true,40),(74,2400,true,40),(74,3828,false,5),
 (126,2267,true,3000),(126,2398,false,20),
 (128,2272,true,3000),(128,2400,false,20)
 ON CONFLICT DO NOTHING;
`

func seedStep5SDE(t *testing.T, app *Application) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), step5SDE); err != nil {
		t.Fatalf("seed Step 5 SDE fixture: %v", err)
	}
}

func step5NewApp(t *testing.T) (*Application, *countingTransport, int64, int64) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedStep5SDE(t, app)
	owner, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return app, transport, owner.ID, other.ID
}

func step5Layout(t *testing.T, app *Application, userID, jobID int64) pipeline.Layout {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin read-only layout transaction: %v", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	s := pipeline.Store{Pool: app.pool}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatalf("BuildJobLayout(job %d): %v", jobID, err)
	}
	return layout
}

func step5SetRoute(t *testing.T, app *Application, userID, jobID, productID, recipeID int64, kind string) {
	t.Helper()
	revision, _ := step3State(t, app, userID)
	s := pipeline.Store{Pool: app.pool}
	var route *pipeline.Route
	action := "buy"
	if recipeID > 0 {
		action = "make"
		route = &pipeline.Route{ProductID: productID, Kind: kind, RecipeID: recipeID}
	}
	if err := s.SetIntermediateRoute(context.Background(), userID, revision, jobID, productID, route); err != nil {
		t.Fatalf("%s product %d via %s:%d: %v", action, productID, kind, recipeID, err)
	}
}

func step5ConfigureBranches(t *testing.T, app *Application, userID, jobID int64) {
	t.Helper()
	// Make top-down so each selected product is already an ingredient row.
	step5SetRoute(t, app, userID, jobID, 16682, 46212, "reaction")
	step5SetRoute(t, app, userID, jobID, 3828, 74, "planetary")
	step5SetRoute(t, app, userID, jobID, 16664, 46180, "reaction")
	step5SetRoute(t, app, userID, jobID, 16668, 46170, "reaction")
	step5SetRoute(t, app, userID, jobID, 17959, 46183, "reaction")
	step5SetRoute(t, app, userID, jobID, 4312, 4313, "blueprint")
	step5SetRoute(t, app, userID, jobID, 4247, 4315, "blueprint")
	step5SetRoute(t, app, userID, jobID, 4246, 4316, "blueprint")
	step5SetRoute(t, app, userID, jobID, 2398, 126, "planetary")
	step5SetRoute(t, app, userID, jobID, 2400, 128, "planetary")
}

type step5WantStep struct {
	recipeID, runs, output, need, surplus, seconds int64
	kind                                           string
	root                                           bool
}

func step5CheckSteps(t *testing.T, layout pipeline.Layout, want map[int64]step5WantStep) {
	t.Helper()
	if len(layout.Steps) != len(want) {
		t.Fatalf("step count = %d, want %d: %+v", len(layout.Steps), len(want), layout.Steps)
	}
	seen := map[int64]int{}
	for _, step := range layout.Steps {
		seen[step.ProductID]++
		w, ok := want[step.ProductID]
		if !ok {
			t.Fatalf("unexpected step product %d: %+v", step.ProductID, step)
		}
		if step.RecipeID != w.recipeID || step.Runs != w.runs || step.Output != w.output ||
			step.Need != w.need || step.Surplus != w.surplus || step.Seconds != w.seconds ||
			step.Kind != w.kind || step.Root != w.root {
			t.Errorf("step product %d = {recipe:%d runs:%d output:%d need:%d surplus:%d seconds:%d kind:%s root:%v}, want %+v",
				step.ProductID, step.RecipeID, step.Runs, step.Output, step.Need, step.Surplus, step.Seconds, step.Kind, step.Root, w)
		}
		if step.Site.ID != 0 || step.Site.Material != 1 || step.Site.Time != 1 || step.Site.Cost != 1 {
			t.Errorf("step product %d did not use neutral no-site factors: %+v", step.ProductID, step.Site)
		}
	}
	for productID, w := range want {
		if seen[productID] != 1 {
			t.Errorf("product %d has %d steps, want 1 (%+v)", productID, seen[productID], w)
		}
	}
}

type step5WantRow struct {
	intermediate, runs, produced, final int64
}

func step5CheckRows(t *testing.T, layout pipeline.Layout, want map[int64]step5WantRow) {
	t.Helper()
	if len(layout.Rows) != len(want) {
		t.Fatalf("row count = %d, want %d: %+v", len(layout.Rows), len(want), layout.Rows)
	}
	seen := map[int64]bool{}
	for _, row := range layout.Rows {
		if seen[row.TypeID] {
			t.Fatalf("duplicate row type %d", row.TypeID)
		}
		seen[row.TypeID] = true
		w, ok := want[row.TypeID]
		if !ok {
			t.Fatalf("unexpected requirement row %d: %+v", row.TypeID, row)
		}
		if row.Intermediate != w.intermediate || row.Runs != w.runs || row.Produced != w.produced || row.Final != w.final {
			t.Errorf("row %d = {int:%d runs:%d produced:%d final:%d}, want %+v",
				row.TypeID, row.Intermediate, row.Runs, row.Produced, row.Final, w)
		}
	}
	for typeID := range want {
		if !seen[typeID] {
			t.Errorf("missing requirement row for type %d", typeID)
		}
	}
}

func step5CheckLineTotal(t *testing.T, layout pipeline.Layout, wantLines int, wantSeconds int64) {
	t.Helper()
	if len(layout.Lines) != wantLines {
		t.Errorf("line count = %d, want %d: %+v", len(layout.Lines), wantLines, layout.Lines)
	}
	var seconds int64
	for _, line := range layout.Lines {
		seconds += line.Seconds
	}
	if seconds != wantSeconds {
		t.Errorf("total line work seconds = %d, want %d", seconds, wantSeconds)
	}
}

func TestPipelineStep5SyntheticBranchesAndPILeafBuy(t *testing.T) {
	ctx := context.Background()
	app, transport, ownerID, _ := step5NewApp(t)
	s := pipeline.Store{Pool: app.pool}
	jobID, err := s.CreateValidated(ctx, ownerID, 1, pipeline.Definition{
		Name: "Step 5 synthetic parent", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatalf("create synthetic parent job: %v", err)
	}
	step5ConfigureBranches(t, app, ownerID, jobID)

	wantSteps := map[int64]step5WantStep{
		92001: {91001, 1, 1, 1, 0, 600, "blueprint", true},
		16682: {46212, 2, 1500, 751, 749, 21600, "reaction", false},
		16664: {46180, 1, 200, 200, 0, 10800, "reaction", false},
		16668: {46170, 1, 200, 200, 0, 10800, "reaction", false},
		17959: {46183, 1, 200, 200, 0, 10800, "reaction", false},
		4312:  {4313, 1, 40, 15, 25, 900, "blueprint", false},
		4247:  {4315, 1, 40, 5, 35, 900, "blueprint", false},
		4246:  {4316, 1, 40, 5, 35, 900, "blueprint", false},
		3828:  {74, 8, 40, 38, 2, 28800, "planetary", false},
		2398:  {126, 16, 320, 320, 0, 28800, "planetary", false},
		2400:  {128, 16, 320, 320, 0, 28800, "planetary", false},
	}
	wantRows := map[int64]step5WantRow{
		92001: {0, 1, 1, 1},
		16682: {751, 2, 1500, 0},
		3828:  {38, 8, 40, 0},
		16664: {200, 1, 200, 0},
		16668: {200, 1, 200, 0},
		17959: {200, 1, 200, 0},
		4312:  {15, 1, 40, 0},
		4247:  {5, 1, 40, 0},
		4246:  {5, 1, 40, 0},
		16641: {100, 0, 0, 0},
		16647: {100, 0, 0, 0},
		16646: {100, 0, 0, 0},
		16650: {100, 0, 0, 0},
		16642: {100, 0, 0, 0},
		16648: {100, 0, 0, 0},
		44:    {12, 0, 0, 0},
		3683:  {66, 0, 0, 0},
		3689:  {12, 0, 0, 0},
		9832:  {27, 0, 0, 0},
		9848:  {3, 0, 0, 0},
		16272: {510, 0, 0, 0},
		16273: {1050, 0, 0, 0},
		16275: {60, 0, 0, 0},
		17887: {450, 0, 0, 0},
		16274: {450, 0, 0, 0},
		17889: {450, 0, 0, 0},
		2398:  {320, 16, 320, 0},
		2400:  {320, 16, 320, 0},
		2267:  {48000, 0, 0, 0},
		2272:  {48000, 0, 0, 0},
	}
	layout := step5Layout(t, app, ownerID, jobID)
	step5CheckSteps(t, layout, wantSteps)
	step5CheckRows(t, layout, wantRows)

	// One gross line per step at neutral factors; total work seconds are
	// 600 + 21600 + 3*10800 + 3*900 + 3*28800 = 143700.
	step5CheckLineTotal(t, layout, 11, 143700)
	lineProducts := map[int64]int{}
	for _, line := range layout.Lines {
		lineProducts[line.ProductID]++
		if line.ProductID == 92001 && (line.TargetID == 0 || line.Runs != 1 || line.Seconds != 600) {
			t.Errorf("root line = %+v", line)
		}
		if line.ProductID != 92001 && line.TargetID != 0 {
			t.Errorf("intermediate line unexpectedly has target ID: %+v", line)
		}
	}
	if len(lineProducts) != 11 {
		t.Errorf("line products = %v, want 11 distinct products", lineProducts)
	}
	for productID, count := range lineProducts {
		if count != 1 {
			t.Errorf("product %d has %d gross lines, want 1", productID, count)
		}
	}
	sumSeconds := int64(0)
	for _, step := range layout.Steps {
		sumSeconds += step.Seconds
	}
	if sumSeconds != 143700 {
		t.Errorf("total step seconds = %d, want 143700", sumSeconds)
	}

	// Shared Oxygen Fuel Block demand (10 from Hypersynaptic + 5 from Solerium)
	// must be aggregated before its 40-per-run batch is rounded.
	stepKey := func(layout pipeline.Layout, productID int64) string {
		for _, step := range layout.Steps {
			if step.ProductID == productID {
				return step.Key
			}
		}
		return ""
	}
	fuelKey := stepKey(layout, 4312)
	if fuelKey == "" {
		t.Fatal("missing Oxygen Fuel Block producer key")
	}
	fuelEdges := 0
	fuelQty := int64(0)
	for _, edge := range layout.Edges {
		if edge.ProductID == 4312 {
			fuelEdges++
			fuelQty += edge.Quantity
			if edge.ProducerKey != fuelKey {
				t.Errorf("4312 edge producer = %q, want %q", edge.ProducerKey, fuelKey)
			}
		}
	}
	if fuelEdges != 2 || fuelQty != 15 {
		t.Errorf("4312 edges = %d qty = %d, want 2 edges totaling 15", fuelEdges, fuelQty)
	}
	for _, edge := range layout.Edges {
		if edge.ProductID == 2267 && (edge.ProducerKey != "" || edge.Quantity != 48000) {
			t.Errorf("Base Metals edge = %+v, want bought 48000", edge)
		}
	}

	// Buy the Oxygen Fuel Block branch: its blueprint step and Oxygen Isotopes
	// subtree disappear; the other fuel/feedstock/PI branches stay.
	step5SetRoute(t, app, ownerID, jobID, 4312, 0, "")
	boughtFuel := step5Layout(t, app, ownerID, jobID)
	fuelSteps := maps.Clone(wantSteps)
	delete(fuelSteps, 4312)
	step5CheckSteps(t, boughtFuel, fuelSteps)
	fuelRows := maps.Clone(wantRows)
	fuelRows[4312] = step5WantRow{15, 0, 0, 0}
	fuelRows[44] = step5WantRow{8, 0, 0, 0}
	fuelRows[3683] = step5WantRow{44, 0, 0, 0}
	fuelRows[3689] = step5WantRow{8, 0, 0, 0}
	fuelRows[9832] = step5WantRow{18, 0, 0, 0}
	fuelRows[9848] = step5WantRow{2, 0, 0, 0}
	fuelRows[16272] = step5WantRow{340, 0, 0, 0}
	fuelRows[16273] = step5WantRow{700, 0, 0, 0}
	fuelRows[16275] = step5WantRow{40, 0, 0, 0}
	delete(fuelRows, 17887)
	step5CheckRows(t, boughtFuel, fuelRows)
	step5CheckLineTotal(t, boughtFuel, 10, 142800)
	for _, edge := range boughtFuel.Edges {
		if edge.ProductID == 4312 && edge.ProducerKey != "" {
			t.Errorf("bought 4312 edge still has producer: %+v", edge)
		}
		if edge.ProductID == 17887 {
			t.Errorf("Oxygen Isotopes subtree remained after buying 4312: %+v", edge)
		}
	}

	// Restore fuel, then buy only the Reactive Metals PI branch. Its 126 step
	// and 48000 Base Metals disappear; Toxic Metals 128 and 48000 Heavy Metals
	// plus every other branch remain.
	step5SetRoute(t, app, ownerID, jobID, 4312, 4313, "blueprint")
	if restored := step5Layout(t, app, ownerID, jobID); len(restored.Steps) != 11 || len(restored.Lines) != 11 {
		t.Fatalf("restoring Oxygen Fuel Block changed full plan: %d steps %d lines", len(restored.Steps), len(restored.Lines))
	}
	step5SetRoute(t, app, ownerID, jobID, 2398, 0, "")
	boughtPI := step5Layout(t, app, ownerID, jobID)
	piSteps := maps.Clone(wantSteps)
	delete(piSteps, 2398)
	step5CheckSteps(t, boughtPI, piSteps)
	piRows := maps.Clone(wantRows)
	piRows[2398] = step5WantRow{320, 0, 0, 0}
	delete(piRows, 2267)
	step5CheckRows(t, boughtPI, piRows)
	step5CheckLineTotal(t, boughtPI, 10, 114900)
	for _, edge := range boughtPI.Edges {
		if edge.ProductID == 2398 && edge.ProducerKey != "" {
			t.Errorf("bought 2398 edge still has producer: %+v", edge)
		}
		if edge.ProductID == 2267 {
			t.Errorf("Base Metals subtree remained after buying 2398: %+v", edge)
		}
		if edge.ProductID == 2272 && (edge.ProducerKey != "" || edge.Quantity != 48000) {
			t.Errorf("Heavy Metals branch changed after buying 2398: %+v", edge)
		}
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("store layout tests made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep5DirectArchonAndRaitaru(t *testing.T) {
	ctx := context.Background()
	app, transport, ownerID, _ := step5NewApp(t)
	s := pipeline.Store{Pool: app.pool}
	revision, _ := step3State(t, app, ownerID)
	archonJob, err := s.CreateValidated(ctx, ownerID, revision, pipeline.Definition{
		Name: "Step 5 direct Archon", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 23757, RecipeKind: "blueprint", RecipeID: 23758, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatalf("create Archon job: %v", err)
	}
	archon := step5Layout(t, app, ownerID, archonJob)
	step5CheckSteps(t, archon, map[int64]step5WantStep{
		23757: {23758, 1, 1, 1, 0, 1800000, "blueprint", true},
	})
	step5CheckRows(t, archon, map[int64]step5WantRow{
		23757: {0, 1, 1, 1},
		21009: {4, 0, 0, 0}, 21013: {4, 0, 0, 0}, 21017: {6, 0, 0, 0}, 21019: {3, 0, 0, 0},
		21021: {3, 0, 0, 0}, 21023: {3, 0, 0, 0}, 21025: {4, 0, 0, 0}, 21029: {12, 0, 0, 0},
		21035: {3, 0, 0, 0}, 21037: {4, 0, 0, 0}, 24558: {6, 0, 0, 0}, 24560: {3, 0, 0, 0},
		57470: {12, 0, 0, 0}, 57474: {1, 0, 0, 0}, 57478: {400, 0, 0, 0}, 57486: {200, 0, 0, 0},
		57487: {1, 0, 0, 0}, 57488: {1, 0, 0, 0},
	})
	step5CheckLineTotal(t, archon, 1, 1800000)

	revision, _ = step3State(t, app, ownerID)
	raitaruJob, err := s.CreateValidated(ctx, ownerID, revision, pipeline.Definition{
		Name: "Step 5 direct Raitaru", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 35825, RecipeKind: "blueprint", RecipeID: 36971, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatalf("create Raitaru job: %v", err)
	}
	raitaru := step5Layout(t, app, ownerID, raitaruJob)
	step5CheckSteps(t, raitaru, map[int64]step5WantStep{
		35825: {36971, 1, 1, 1, 0, 400000, "blueprint", true},
	})
	step5CheckRows(t, raitaru, map[int64]step5WantRow{
		35825: {0, 1, 1, 1},
		21947: {1, 0, 0, 0}, 21949: {1, 0, 0, 0}, 21951: {1, 0, 0, 0},
		21953: {1, 0, 0, 0}, 21955: {1, 0, 0, 0}, 21957: {1, 0, 0, 0},
		21959: {1, 0, 0, 0}, 21961: {1, 0, 0, 0}, 21967: {1, 0, 0, 0},
	})
	step5CheckLineTotal(t, raitaru, 1, 400000)
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("direct material tests made %d outbound ESI calls", calls)
	}
}

type step5PlanGroup struct {
	Label string
	Lines int
}

func step5PlanGroups(t *testing.T, body string) []step5PlanGroup {
	t.Helper()
	var groups []step5PlanGroup
	rest := body
	for {
		_, after, ok := strings.Cut(rest, `<tbody class="pipeline-group"`)
		if !ok {
			return groups
		}
		block, tail, ok := strings.Cut(after, "</tbody>")
		if !ok {
			t.Fatal("unterminated pipeline group")
		}
		rest = tail
		label := ""
		if _, group, ok := strings.Cut(block, `<span class="pipeline-group-name">`); ok {
			raw, _, _ := strings.Cut(group, "</span>")
			label = strings.TrimSpace(step3Text(raw))
		}
		if label == "" {
			t.Fatalf("pipeline group missing label: %s", block)
		}
		groups = append(groups, step5PlanGroup{Label: label, Lines: strings.Count(block, `<tr class="pipeline-line"`)})
	}
}

func step5FindLine(t *testing.T, body string, productID int64) step3Line {
	t.Helper()
	needle := fmt.Sprintf("intermediate:%d:", productID)
	for _, line := range step3Lines(t, body) {
		if strings.HasPrefix(line.Values.Get("step_key"), needle) {
			return line
		}
	}
	t.Fatalf("plan line for product %d missing", productID)
	return step3Line{}
}

func TestPipelineStep5HTTPPlanGroupsStableMark(t *testing.T) {
	app, transport, ownerID, otherID := step5NewApp(t)
	ownerCookie := sessionCookie(t, app, ownerID, 0, "")
	otherCookie := sessionCookie(t, app, otherID, 0, "")
	const jobName = "Step5 scoped synthetic job"
	jobID := step3Create(t, app, ownerCookie, ownerID, 1, jobName, pipeline.Target{
		ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1,
	})
	step5ConfigureBranches(t, app, ownerID, jobID)
	path := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID)
	wantLabels := []string{"Planetary", "Fuel blocks", "Basic reactions", "Advanced reactions", "Final products"}
	wantCounts := []int{3, 3, 3, 1, 1}

	plan := step4HTTPGet(t, app, ownerCookie, path)
	groups := step5PlanGroups(t, plan)
	if len(groups) != len(wantLabels) {
		t.Fatalf("initial plan groups = %+v, want %v", groups, wantLabels)
	}
	for i, group := range groups {
		if group.Label != wantLabels[i] || group.Lines != wantCounts[i] {
			t.Fatalf("initial plan group %d = %+v, want %q with %d lines", i, group, wantLabels[i], wantCounts[i])
		}
	}

	// Scoped access: signed-out and foreign sessions cannot read the Plan.
	if code, body, _ := doReq(t, app, http.MethodGet, path, nil); code != http.StatusSeeOther ||
		strings.Contains(body, jobName) || strings.Contains(body, "Advanced reactions") {
		t.Fatalf("signed-out Plan read: status %d", code)
	}
	if code, body := getPage(t, app, otherCookie, path); code != http.StatusNotFound ||
		strings.Contains(body, jobName) || strings.Contains(body, "Advanced reactions") {
		t.Fatalf("foreign Plan read: status %d", code)
	}

	// Manual mark on the Hypersynaptic line survives a PI branch regroup.
	line := step5FindLine(t, plan, 16682)
	if line.Status != "not_started" {
		t.Fatalf("initial Hypersynaptic status = %q", line.Status)
	}
	oldStepKey, oldLineKey, oldSignature := line.Values.Get("step_key"), line.Values.Get("line_key"), line.Values.Get("signature")
	form := maps.Clone(line.Values)
	form.Set("line_action", "finish")
	step3Send(t, app, ownerCookie, form, http.StatusSeeOther)
	plan = step4HTTPGet(t, app, ownerCookie, path)
	marked := step5FindLine(t, plan, 16682)
	if marked.Status != "finished" || marked.Values.Get("signature") != oldSignature ||
		marked.Values.Get("step_key") != oldStepKey || marked.Values.Get("line_key") != oldLineKey {
		t.Fatalf("manual mark did not persist stably: %+v (was %s %s %s)", marked, oldStepKey, oldLineKey, oldSignature)
	}
	step3Progress(t, plan, 1, 11, 15, 0)

	breakdown := step4HTTPGet(t, app, ownerCookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID))
	buyForm := step4HTTPSourceForm(t, breakdown, 2398)
	buyForm.Set("action", "buy")
	if code, body := postForm(t, app, ownerCookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID), buyForm); code != http.StatusSeeOther {
		t.Fatalf("buy PI branch: status %d body %s", code, body)
	}

	plan = step4HTTPGet(t, app, ownerCookie, path)
	groups = step5PlanGroups(t, plan)
	wantCounts = []int{2, 3, 3, 1, 1}
	if len(groups) != len(wantLabels) {
		t.Fatalf("regrouped plan groups = %+v, want %v", groups, wantLabels)
	}
	for i, group := range groups {
		if group.Label != wantLabels[i] || group.Lines != wantCounts[i] {
			t.Fatalf("regrouped plan group %d = %+v, want %q with %d lines", i, group, wantLabels[i], wantCounts[i])
		}
	}
	after := step5FindLine(t, plan, 16682)
	if after.Status != "finished" || after.Values.Get("signature") != oldSignature ||
		after.Values.Get("step_key") != oldStepKey || after.Values.Get("line_key") != oldLineKey {
		t.Fatalf("manual mark changed after regroup: %+v", after)
	}
	if strings.Contains(plan, "Marks needing review") {
		t.Fatal("stable manual mark was reported as needing review after regroup")
	}
	step3Progress(t, plan, 1, 10, 19, 0)
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("Plan pages made %d outbound ESI calls", calls)
	}
}
