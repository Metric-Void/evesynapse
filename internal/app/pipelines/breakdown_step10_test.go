package pipelines

import (
	"context"
	"html/template"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

func TestBreakdownTreeBuildsPerTargetAndLinksSharedBatchOnce(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "reaction", Runs: 1, Output: 1, TargetIDs: []int64{1}},
			{Key: "target:2", TargetID: 2, ProductID: 200, Root: true, Kind: "reaction", Runs: 1, Output: 1, TargetIDs: []int64{2}},
			{Key: "intermediate:300:blueprint:3", ProductID: 300, Kind: "reaction", Runs: 1, Output: 10, TargetIDs: []int64{1, 2}},
			{Key: "intermediate:400:blueprint:4", ProductID: 400, Kind: "reaction", Runs: 2, Output: 20, TargetIDs: []int64{1, 2}},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "intermediate:300:blueprint:3", ProductID: 300, Quantity: 4},
			{ConsumerKey: "target:2", ProducerKey: "intermediate:300:blueprint:3", ProductID: 300, Quantity: 5},
			{ConsumerKey: "intermediate:300:blueprint:3", ProducerKey: "intermediate:400:blueprint:4", ProductID: 400, Quantity: 10},
		},
	}
	names := map[int64]string{100: "Alpha", 200: "Beta", 300: "Shared Module", 400: "Deep Raw"}
	steps, err := buildStepViews(context.Background(), nil, layout, nil, names, map[int64][]originOption{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range steps {
		steps[i].DisplayProductID = steps[i].ProductID
	}
	if !steps[2].Shared || steps[2].ConsumerCount != 2 {
		t.Fatalf("shared step flags = shared:%v consumers:%d", steps[2].Shared, steps[2].ConsumerCount)
	}
	v := &view{
		View: "breakdown", Revision: 1,
		Selected: pipeline.Job{ID: 9, Definition: pipeline.Definition{
			Targets: []pipeline.Target{{ID: 1, ProductID: 100}, {ID: 2, ProductID: 200}},
		}},
		Steps: steps,
	}
	tree := buildBreakdownTree(v, layout, names)
	v.Breakdown = tree
	if len(tree.Targets) != 2 {
		t.Fatalf("target branches = %d, want 2", len(tree.Targets))
	}
	first, second := tree.Targets[0], tree.Targets[1]
	if first.Index != 1 || first.Name != "Alpha" || second.Index != 2 || second.Name != "Beta" {
		t.Fatalf("branch identities = %+v / %+v", first, second)
	}
	// First target holds the canonical shared batch and its child.
	var firstCanonical, firstLinks, secondLinks int
	for _, row := range first.Rows {
		if row.Node.LinkOnly {
			firstLinks++
		} else if row.Node.Step.Key == "intermediate:300:blueprint:3" {
			firstCanonical++
		}
	}
	for _, row := range second.Rows {
		if row.Node.LinkOnly {
			secondLinks++
			if row.Node.Step.Key != "intermediate:300:blueprint:3" || row.Node.Quantity != 5 || row.Node.StepIndex != 2 {
				t.Fatalf("second target shared link = %+v", row.Node)
			}
		}
	}
	if len(first.Rows) != 3 || firstCanonical != 1 || firstLinks != 0 || len(second.Rows) != 2 || secondLinks != 1 {
		t.Fatalf("rows first=%d second=%d firstCanonical=%d firstLinks=%d secondLinks=%d", len(first.Rows), len(second.Rows), firstCanonical, firstLinks, secondLinks)
	}
	if got := strings.Count(renderBreakdownViewForTest(t, v), `data-step-key="intermediate:300:blueprint:3"`); got != 1 {
		t.Fatalf("canonical shared step rendered %d times, want 1", got)
	}
	if got := strings.Count(renderBreakdownViewForTest(t, v), `href="#pipeline-step-2"`); got < 2 {
		t.Fatalf("shared link count = %d, want input link and repeated consumer link", got)
	}
}

func TestBreakdownTreeHasNoDepthCutoff(t *testing.T) {
	const depth = 14
	var steps []pipeline.Step
	var edges []pipeline.Edge
	for i := 0; i < depth; i++ {
		product := int64(1000 + i)
		key := "intermediate:" + strconv.FormatInt(product, 10) + ":blueprint:" + strconv.FormatInt(product+1, 10)
		if i == 0 {
			key = "target:1"
			steps = append(steps, pipeline.Step{Key: key, TargetID: 1, ProductID: product, Root: true, Kind: "reaction", TargetIDs: []int64{1}})
		} else {
			steps = append(steps, pipeline.Step{Key: key, ProductID: product, Kind: "reaction", TargetIDs: []int64{1}})
		}
		if i+1 < depth {
			next := int64(1000 + i + 1)
			nextKey := "intermediate:" + strconv.FormatInt(next, 10) + ":blueprint:" + strconv.FormatInt(next+1, 10)
			edges = append(edges, pipeline.Edge{ConsumerKey: key, ProducerKey: nextKey, ProductID: next, Quantity: 1})
		}
	}
	layout := pipeline.Layout{Steps: steps, Edges: edges}
	stepsView, err := buildStepViews(context.Background(), nil, layout, nil, nil, map[int64][]originOption{})
	if err != nil {
		t.Fatal(err)
	}
	v := &view{Selected: pipeline.Job{Definition: pipeline.Definition{Targets: []pipeline.Target{{ID: 1, ProductID: 1000}}}}, Steps: stepsView}
	tree := buildBreakdownTree(v, layout, nil)
	if len(tree.Targets) != 1 || len(tree.Targets[0].Rows) != depth {
		t.Fatalf("deep tree targets=%d rows=%d, want %d rows", len(tree.Targets), len(tree.Targets[0].Rows), depth)
	}
	for _, row := range tree.Targets[0].Rows {
		if row.Node.LinkOnly {
			t.Fatalf("unexpected repeated link in a chain at depth %d", row.Node.StepIndex)
		}
	}
}

func TestLoadBreakdownMarketFactsUsesStoredRowsOnly(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_type_physics(type_id,volume) VALUES (93001,2.5),(93002,0)
		ON CONFLICT (type_id) DO UPDATE SET volume=EXCLUDED.volume`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO market_station_stats(location_id,region_id,type_id,best_sell,updated_at)
		VALUES (60003760,10000002,93001,1234.5,now())
		ON CONFLICT (location_id,type_id) DO UPDATE SET best_sell=EXCLUDED.best_sell`); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	facts, err := loadBreakdownMarketFacts(ctx, tx, []int64{93001, 93002, 99999})
	if err != nil {
		t.Fatal(err)
	}
	if f := facts[93001]; !f.priceKnown || f.price != 1234.5 || !f.volumeKnown || f.volume != 2.5 {
		t.Fatalf("stored facts = %+v", f)
	}
	if f := facts[93002]; f.priceKnown || !f.volumeKnown || f.volume != 0 {
		t.Fatalf("volume-only facts = %+v", f)
	}
	if f := facts[99999]; f.priceKnown || f.volumeKnown {
		t.Fatalf("missing facts fabricated: %+v", f)
	}
}

func TestBreakdownMarketFactsExactAndUnavailable(t *testing.T) {
	facts := map[int64]breakdownMarketFact{
		100: {price: 1234.5, priceKnown: true, volume: 2.5, volumeKnown: true},
	}
	steps := []stepView{{
		Step: pipeline.Step{ProductID: 100, Need: 9},
		Inputs: []inputView{
			{ProductID: 100, Quantity: 4},
			{ProductID: 999, Quantity: 3},
		},
	}}
	applyBreakdownMarketFacts(steps, facts)
	step := steps[0]
	if step.Price != "1,234.50 ISK" || step.Value != "11,110.50 ISK" || step.UnitVolume != "2.5 m³" || step.Volume != "22.5 m³" {
		t.Fatalf("step market facts = %+v", step)
	}
	if !step.PriceKnown || !step.VolumeKnown {
		t.Fatalf("step market known flags = %v/%v", step.PriceKnown, step.VolumeKnown)
	}
	if step.Inputs[0].Price != "1,234.50 ISK" || step.Inputs[0].Value != "4,938.00 ISK" || step.Inputs[0].Volume != "10 m³" {
		t.Fatalf("known input facts = %+v", step.Inputs[0])
	}
	for _, field := range []string{step.Inputs[1].Price, step.Inputs[1].Value, step.Inputs[1].Volume} {
		if field != "Unavailable" {
			t.Fatalf("missing input market fact = %q, want Unavailable", field)
		}
	}
}

func TestBreakdownTemplateRendersSourceStepCardsFactsAndStagedControls(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "reaction", RecipeID: 10, Runs: 2, Output: 2, Need: 2, TargetIDs: []int64{1}},
			{Key: "target:2", TargetID: 2, ProductID: 200, Root: true, Kind: "reaction", RecipeID: 20, Runs: 1, Output: 1, Need: 1, TargetIDs: []int64{2}},
			{Key: "intermediate:300:blueprint:3", ProductID: 300, Kind: "reaction", RecipeID: 30, Runs: 1, Output: 10, Need: 4, TargetIDs: []int64{1, 2}},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "intermediate:300:blueprint:3", ProductID: 300, Quantity: 4, DestinationID: 42},
			{ConsumerKey: "target:2", ProducerKey: "intermediate:300:blueprint:3", ProductID: 300, Quantity: 5, DestinationID: 42},
		},
	}
	names := map[int64]string{100: "Alpha", 200: "Beta", 300: "Shared Module"}
	steps, err := buildStepViews(context.Background(), nil, layout, nil, names, map[int64][]originOption{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range steps {
		steps[i].Kind = "blueprint"
		steps[i].DisplayProductID = steps[i].ProductID
		steps[i].SupplyFacts = true
		steps[i].AllocatedHangar = 2
		steps[i].AllocatedIncoming = 1
		steps[i].Remaining = 1
		steps[i].BatchExcess = 3
		steps[i].LiveRuns = 1
		steps[i].LiveOutput = 10
	}
	applyBreakdownMarketFacts(steps, map[int64]breakdownMarketFact{
		100: {price: 50, priceKnown: true, volume: 1.5, volumeKnown: true},
		200: {price: 5, priceKnown: true, volume: 1, volumeKnown: true},
		300: {price: 10, priceKnown: true, volume: 0.5, volumeKnown: true},
	})
	v := &view{
		View: "breakdown", Revision: 4,
		Selected: pipeline.Job{ID: 9, Definition: pipeline.Definition{
			Targets: []pipeline.Target{{ID: 1, ProductID: 100}, {ID: 2, ProductID: 200}},
		}},
		Steps: steps,
		PlanRows: []planRow{{TypeID: 300, Name: "Shared Module", Intermediate: 4, Made: true, Options: []routeOption{{
			Route: pipeline.Route{ProductID: 300, Kind: "blueprint", RecipeID: 30}, Selected: true,
		}}}},
	}
	for i := range v.Steps {
		for j := range v.Steps[i].Inputs {
			in := &v.Steps[i].Inputs[j]
			if in.ProducerIndex >= 0 && in.ProducerIndex < len(v.Steps) {
				in.ProducerShared = v.Steps[in.ProducerIndex].Shared
			}
		}
	}
	tree := buildBreakdownTree(v, layout, names)
	v.Breakdown = tree
	html := renderBreakdownViewForTest(t, v)
	for _, want := range []string{
		`id="pipeline-sources"`, `class="pipeline-source-detail"`, `data-pipeline-source-detail="300"`,
		`data-pipeline-source-toggle`, `data-pipeline-source-label="Shared Module"`,
		`aria-controls="pipeline-source-detail-2"`, `id="pipeline-source-detail-2"`,
		`<span class="pipeline-source-chevron" aria-hidden="true"></span>`,
		`pipeline-step-card`, `data-step-key="target:1"`, `data-step-key="intermediate:300:blueprint:3"`,
		`id="pipeline-step-2"`, `id="pipeline-step-key-target:1"`,
		`<dt>Gross</dt>`, `<dt>Hangar</dt>`, `<dt>Incoming</dt>`, `<dt>Residual</dt>`, `<dt>Batch excess</dt>`,
		`<dt>Price</dt><dd title="Made output market price: stored Jita Sell">50.00 ISK</dd>`,
		`<dt>Value</dt><dd>100.00 ISK</dd>`,
		`<dt>Volume</dt><dd title="Volume from stored SDE">3 m³ <small>(1.5 m³ each)</small></dd>`,
		`Shared batch`, `shared batch`,
		`href="#pipeline-step-2"`,
		`pipeline-overrides`, `pipeline-step-card`,
		`data-pipeline-make`, `name="max_runs"`, `name="facility"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Breakdown template missing %q", want)
		}
	}
	for _, unwanted := range []string{`name="depth"`, `Maximum depth`, `name="line_key"`, `inventory`,
		`pipeline-steps`, `pipeline-branch`, `pipeline-branch-tree`, `pipeline-tree-link`, `Jump to the steps below`} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("Breakdown template unexpectedly contains %q", unwanted)
		}
	}
	// Every step card is a collapsed row directly in the Sources table,
	// including partial views whose steps have no Sources row yet.
	if got := strings.Count(html, `class="pipeline-source-detail"`); got != 3 {
		t.Fatalf("Breakdown step detail rows = %d, want 3", got)
	}
	if got := strings.Count(html, `data-pipeline-disclosure="step:`); got != 3 {
		t.Fatalf("Breakdown step cards = %d, want 3", got)
	}
	// Only the listed Sources row has a disclosure control; its button is
	// hidden in the server markup and its detail row stays visible without JS.
	buttonAt := strings.Index(html, `class="pipeline-source-toggle"`)
	if buttonAt < 0 {
		t.Fatal("Breakdown Sources disclosure button missing")
	}
	buttonTag, _, ok := strings.Cut(html[buttonAt:], ">")
	if !ok || !strings.Contains(buttonTag, ` hidden`) || !strings.Contains(buttonTag, `aria-expanded="false"`) {
		t.Fatalf("Breakdown Sources disclosure button should be hidden with aria-expanded=false: %q", buttonTag)
	}
	if got := strings.Count(html, `data-pipeline-source-toggle`); got != 1 {
		t.Fatalf("Breakdown Sources disclosure buttons = %d, want 1 for the listed row", got)
	}
	detailAt := strings.Index(html, `id="pipeline-source-detail-2"`)
	detailTag, _, ok := strings.Cut(html[detailAt:], ">")
	if detailAt < 0 || !ok || strings.Contains(detailTag, ` hidden`) {
		t.Fatalf("Breakdown detail row should stay available without JavaScript: %q", detailTag)
	}
	if !strings.Contains(html, `id="pipeline-source-detail-0"`) || !strings.Contains(html, `id="pipeline-source-detail-1"`) {
		t.Fatal("unlisted standalone step rows should still render in the table")
	}
}

func TestBreakdownFormatsThousandsAndSplits(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   esi.FormatInt,
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	v := &view{
		View: "breakdown", Revision: 1,
		Selected: pipeline.Job{ID: 1, Definition: pipeline.Definition{Name: "Big Job", Mode: "build_new"}},
		PlanRows: []planRow{{
			TypeID: 100, Name: "Big Product", Final: 1500, Intermediate: 1200000,
			Runs: 12345, Produced: 987654, LiveRuns: 54321, LiveProduced: 100000,
		}},
		Steps: []stepView{{
			Step: pipeline.Step{
				Key: "target:1", ProductID: 100, Root: true, Kind: "blueprint",
				Runs: 12345, Output: 22390675, Need: 22390675, TargetIDs: []int64{1},
			},
			Name: "Big Product", DisplayName: "Big Product", DisplayProductID: 100,
			LiveRuns: 54321, LiveOutput: 100000, ResidualSplit: "2*1000+500",
		}},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`<td>1,500</td>`, `<td>1,200,000</td>`, `<td>12,345</td>`, `<td>987,654</td>`,
		`<small>· 100,000 made</small>`, `22,390,675`, `54,321`, `(2*1,000&#43;500)`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Breakdown formatted quantities missing %q", want)
		}
	}
	for _, unwanted := range []string{
		`<td>1500</td>`, `<td>1200000</td>`, `<td>12345</td>`, `<td>987654</td>`,
		`>22390675<`, `>54321<`, `2*1000`,
	} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("Breakdown rendered unformatted quantity %q", unwanted)
		}
	}
	if got := (breakdownTarget{SharedCount: 1500}).SharedCountText(); got != "1,500" {
		t.Fatalf("shared count text = %q, want 1,500", got)
	}
	if got := (stepView{ResidualSplit: "3*1500+12345"}).ResidualSplitDisplay(); got != "3*1,500+12,345" {
		t.Fatalf("split display = %q, want 3*1,500+12,345", got)
	}
}

func renderBreakdownViewForTest(t *testing.T, v *view) string {
	t.Helper()
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
