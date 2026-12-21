package pipelines

import (
	"html/template"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

func renderRunTooltipTemplate(t *testing.T, v *view) string {
	t.Helper()
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   esi.FormatInt,
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func runTooltipPlanHTML(t *testing.T, lines []lineView) string {
	t.Helper()
	job := pipeline.Job{ID: 6, Definition: pipeline.Definition{Name: "T2s", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 66, Selected: job, PlanGroup: "grouped",
		Progress:   map[int64]progressSummary{6: {Total: len(lines)}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: lines}},
	}
	return renderRunTooltipTemplate(t, v)
}

func runTooltipRowCell(t *testing.T, html, stepKey string) string {
	t.Helper()
	anchor := `id="pipeline-plan-key-` + stepKey + `"`
	index := strings.Index(html, anchor)
	if index < 0 {
		t.Fatalf("plan row %q missing", stepKey)
	}
	start := strings.LastIndex(html[:index], "<tr")
	if start < 0 {
		t.Fatal("row start missing")
	}
	end := strings.Index(html[start:], "</tr>")
	if end < 0 {
		t.Fatal("row end missing")
	}
	row := html[start : start+end]
	cellStart := strings.Index(row, `<td class="pipeline-line-runs"`)
	if cellStart < 0 {
		t.Fatal("Runs cell missing")
	}
	cellEnd := strings.Index(row[cellStart:], "</td>")
	if cellEnd < 0 {
		t.Fatal("Runs cell end missing")
	}
	return row[cellStart : cellStart+cellEnd+len("</td>")]
}

func TestRunTooltipListsGrossDownstreamConsumersOnce(t *testing.T) {
	micro := pipeline.Step{
		Key: "intermediate:11539", ProductID: 11539, Kind: "blueprint",
		Runs: 200, Output: 22552, Need: 22552,
	}
	type consumer struct {
		key, name string
		id        int64
		quantity  int64
		lines     []int64
	}
	consumers := []consumer{
		{"target:1", "Heavy Mutadaptive Remote Armor Repairer II", 93001, 59, nil},
		{"target:2", "Malediction", 93002, 5645, []int64{2823, 2822}},
		{"target:3", "Curse", 93003, 13132, []int64{3283, 3283, 3283, 3283}},
		{"target:4", "Deacon", 93004, 1176, nil},
		{"target:5", "Retribution", 93005, 2540, []int64{1270, 1270}},
	}
	steps := []pipeline.Step{micro}
	names := map[int64]string{11539: "Nanoelectrical Microprocessor"}
	edges := make([]pipeline.Edge, 0, len(consumers))
	projectionConsumers := make([]pipeline.StepDemandQuantities, 0, len(consumers))
	for _, c := range consumers {
		steps = append(steps, pipeline.Step{
			Key: c.key, TargetID: c.id, ProductID: c.id, Kind: "blueprint", Root: true,
			TargetIDs: []int64{c.id}, Need: 100,
		})
		names[c.id] = c.name
		edges = append(edges, pipeline.Edge{
			ConsumerKey: c.key, ProducerKey: micro.Key, ProductID: micro.ProductID,
			Quantity: c.quantity, LineQuantities: append([]int64(nil), c.lines...),
		})
		projectionConsumers = append(projectionConsumers, pipeline.StepDemandQuantities{
			ConsumerKey: c.key, Requested: c.quantity,
		})
	}
	// The gross projection's per-consumer records echo the same consumers.
	// They must not be added on top of the edge quantities.
	projection := &pipeline.JobProjection{
		Gross: pipeline.Layout{Steps: steps, Edges: edges},
		Steps: map[string]pipeline.StepProjection{
			micro.Key: {
				StepKey: micro.Key, ProductID: micro.ProductID,
				Gross: pipeline.StepSupplyQuantities{
					StepKey: micro.Key, Requested: 22552, Runs: 200, Output: 22552,
					Consumers: projectionConsumers,
				},
				Live: pipeline.StepSupplyQuantities{StepKey: micro.Key, Runs: 2},
			},
		},
	}
	line := lineView{
		GrossLine: pipeline.GrossLine{StepKey: micro.Key, LineKey: "step", Signature: "sig", ProductID: 11539, Runs: 200, Output: 22552},
		Name:      "Nanoelectrical Microprocessor", DisplayName: "Nanoelectrical Microprocessor",
		Kind: "blueprint", Split: "2", Status: "not_started", State: "startable-split",
		ResidualSplit: "2", ResidualRuns: 2, Need: 22552, SupplyFacts: true, StartableRuns: 450,
	}
	lines := []lineView{line}
	applyRunTooltips(lines, projection.Gross, projection, names)
	if lines[0].RunTooltip == nil {
		t.Fatal("intermediate step did not get a Runs tooltip")
	}
	if lines[0].RunTooltip.Final || len(lines[0].RunTooltip.Consumers) != len(consumers) {
		t.Fatalf("tooltip model = %+v", lines[0].RunTooltip)
	}
	var total int64
	for _, c := range lines[0].RunTooltip.Consumers {
		total += c.Quantity
	}
	if total != 22552 {
		t.Fatalf("consumer total = %d, want 22552 without duplication", total)
	}
	html := runTooltipPlanHTML(t, lines)
	cell := runTooltipRowCell(t, html, micro.Key)
	trigger := `<button type="button" class="pipeline-plan-runs" data-pipeline-plan-tip-trigger aria-describedby="pipeline-plan-runs-tip-intermediate:11539">`
	if strings.Count(cell, "data-pipeline-plan-tip-trigger") != 1 || !strings.Contains(cell, trigger) {
		t.Fatalf("Runs cell should have one accessible trigger: %s", cell)
	}
	if !strings.Contains(cell, `data-sort="2"`) {
		t.Fatalf("Runs cell keeps its visible quantity in data-sort: %s", cell)
	}
	if !strings.Contains(cell, `<span class="pipeline-plan-runs-main">2</span>`) ||
		!strings.Contains(cell, `<span class="pipeline-line-run-sub"><small>22,552 needed</small> <small>450 startable</small></span>`) {
		t.Fatalf("Runs cell lost its main split, needed or startable text: %s", cell)
	}
	tooltip := planHiddenTooltip(t, cell, "pipeline-plan-runs-tip-intermediate:11539")
	tooltipText := planPlainText(tooltip)
	for _, want := range []string{
		"Nanoelectrical Microprocessor",
		"Gross needed downstream · 22,552",
		"Heavy Mutadaptive Remote Armor Repairer II 59",
		"Malediction 5,645 material per line 2,823 + 2,822",
		"Curse 13,132 material per line 4 × 3,283",
		"Deacon 1,176",
		"Retribution 2,540 material per line 2 × 1,270",
	} {
		if !strings.Contains(tooltipText, want) {
			t.Fatalf("Runs tooltip missing %q in %q", want, tooltipText)
		}
	}
	for _, gone := range []string{"Type #", "intermediate:", "target:", "11539", "93001"} {
		if strings.Contains(tooltipText, gone) {
			t.Fatalf("Runs tooltip leaked identifier %q in %q", gone, tooltipText)
		}
	}
	// The consumer order follows the gross edge order (saved target order here).
	order := []string{"Heavy Mutadaptive Remote Armor Repairer II", "Malediction", "Curse", "Deacon", "Retribution"}
	last := -1
	for _, name := range order {
		at := strings.Index(tooltipText, name)
		if at <= last {
			t.Fatalf("consumer %q out of order in %q", name, tooltipText)
		}
		last = at
	}
}

func TestRunTooltipCoveredAndPartialRowsKeepGrossConsumers(t *testing.T) {
	product := pipeline.Step{Key: "intermediate:93001", ProductID: 93001, Kind: "blueprint", Runs: 10, Output: 200, Need: 200}
	root := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 93002, Kind: "blueprint", Root: true, TargetIDs: []int64{1}, Need: 200}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{product, root},
		Lines: []pipeline.GrossLine{
			{StepKey: root.Key, LineKey: "slot:0", Runs: 10},
			{StepKey: root.Key, LineKey: "slot:1", Runs: 10},
		},
		Edges: []pipeline.Edge{{
			ConsumerKey: root.Key, ProducerKey: product.Key, ProductID: product.ProductID,
			Quantity: 200, LineQuantities: []int64{100, 100},
		}},
	}
	names := map[int64]string{93001: "Module", 93002: "Final Hull"}
	for _, tc := range []struct {
		name, split        string
		covered, shortened bool
	}{
		{name: "covered zero", split: "0", covered: true},
		{name: "partial shortened", split: "1", shortened: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line := lineView{
				GrossLine: pipeline.GrossLine{StepKey: product.Key, LineKey: "step", Signature: "sig", ProductID: 93001, Runs: 10, Output: 200},
				Name:      "Module", DisplayName: "Module", Kind: "blueprint", Split: "10",
				Status: "not_started", State: "covered", ResidualSplit: tc.split, ResidualRuns: 1,
				Need: 200, SupplyFacts: true, StartableRuns: 0, Covered: tc.covered, Shortened: tc.shortened,
			}
			lines := []lineView{line}
			applyRunTooltips(lines, layout, nil, names)
			if lines[0].RunTooltip == nil || lines[0].RunTooltip.Need != 200 || len(lines[0].RunTooltip.Consumers) != 1 {
				t.Fatalf("tooltip = %+v", lines[0].RunTooltip)
			}
			if lines[0].RunTooltip.Consumers[0].Quantity != 200 || len(lines[0].RunTooltip.Consumers[0].LineParts) != 1 ||
				lines[0].RunTooltip.Consumers[0].LineParts[0].Count != 2 {
				t.Fatalf("consumer = %+v", lines[0].RunTooltip.Consumers[0])
			}
			if parts := lines[0].RunTooltip.Consumers[0].RunParts; len(parts) != 1 || parts[0].Count != 2 || parts[0].Quantity != 10 {
				t.Fatalf("consumer gross runs per line = %+v, want 2*10", parts)
			}
			html := runTooltipPlanHTML(t, lines)
			cell := runTooltipRowCell(t, html, product.Key)
			if !strings.Contains(cell, `<span class="pipeline-plan-runs-main">`+tc.split+`</span>`) {
				t.Fatalf("main Runs should show %q: %s", tc.split, cell)
			}
			tooltip := planHiddenTooltip(t, cell, "pipeline-plan-runs-tip-intermediate:93001")
			text := planPlainText(tooltip)
			for _, want := range []string{
				"Module", "Gross needed downstream · 200",
				"Final Hull 200 material per line 2 × 100 gross runs per line 2*10",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("tooltip missing %q in %q", want, text)
				}
			}
			if tc.covered && !strings.Contains(text, "own live split · 0 runs remaining") {
				t.Fatalf("covered row must explain zero remaining in %q", text)
			}
			if !tc.covered && lines[0].RunTooltip.OwnLive != nil {
				t.Fatalf("plain single-line shortened split should not add an own line: %+v", lines[0].RunTooltip.OwnLive)
			}
		})
	}
}

func TestRunTooltipAggregatesSharedDemandAndSkipsScience(t *testing.T) {
	shared := pipeline.Step{Key: "intermediate:93010", ProductID: 93010, Kind: "blueprint", Runs: 10, Output: 380, Need: 380}
	rootA := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 93011, Kind: "blueprint", Root: true, TargetIDs: []int64{1}, Need: 150}
	rootB := pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 93012, Kind: "blueprint", Root: true, TargetIDs: []int64{2}, Need: 200}
	// A downstream unrefined step still uses its logical normal-product name.
	child := pipeline.Step{
		Key: "intermediate:93013", ProductID: 93013, Kind: "reaction", Runs: 1, Output: 30, Need: 30,
		TargetIDs: []int64{1}, Unrefined: &pipeline.UnrefinedBatch{Pair: pipeline.ReactionPair{RawProductID: 99999}},
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{shared, rootA, rootB, child},
		Edges: []pipeline.Edge{
			// Duplicate edges for the same consumer must aggregate once.
			{ConsumerKey: rootA.Key, ProducerKey: shared.Key, ProductID: shared.ProductID, Quantity: 100, LineQuantities: []int64{50, 50}},
			{ConsumerKey: rootA.Key, ProducerKey: shared.Key, ProductID: shared.ProductID, Quantity: 50, LineQuantities: []int64{25, 25}},
			{ConsumerKey: rootB.Key, ProducerKey: shared.Key, ProductID: shared.ProductID, Quantity: 200},
			{ConsumerKey: child.Key, ProducerKey: shared.Key, ProductID: shared.ProductID, Quantity: 30},
			// Science estimates are not normal gross plan demand.
			{ConsumerKey: "target:science", ProducerKey: shared.Key, ProductID: shared.ProductID, Quantity: 77, Science: true},
		},
	}
	names := map[int64]string{93010: "Shared Component", 93011: "Alpha", 93012: "Beta", 93013: "Normal Product", 99999: "Unrefined Raw Item"}
	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			shared.Key: {
				StepKey: shared.Key, ProductID: shared.ProductID,
				Gross: pipeline.StepSupplyQuantities{
					StepKey: shared.Key, Requested: 380, Consumers: []pipeline.StepDemandQuantities{
						{ConsumerKey: rootA.Key, Requested: 150},
						{ConsumerKey: rootB.Key, Requested: 200},
						{ConsumerKey: child.Key, Requested: 30},
					},
				},
				Live: pipeline.StepSupplyQuantities{StepKey: shared.Key, Runs: 10},
			},
		},
	}
	line := lineView{
		GrossLine: pipeline.GrossLine{StepKey: shared.Key, LineKey: "step", Signature: "sig", ProductID: 93010, Runs: 10, Output: 380},
		Name:      "Shared Component", DisplayName: "Shared Component", Kind: "blueprint", Split: "10",
		Status: "not_started", State: "actionable", ResidualSplit: "10", Need: 380, SupplyFacts: true, StartableRuns: 10,
	}
	lines := []lineView{line}
	applyRunTooltips(lines, layout, projection, names)
	tip := lines[0].RunTooltip
	if tip == nil || len(tip.Consumers) != 3 {
		t.Fatalf("aggregated consumers = %+v", tip)
	}
	want := []struct {
		name string
		qty  int64
	}{
		{"Alpha", 150}, {"Beta", 200}, {"Normal Product", 30},
	}
	for i, w := range want {
		if tip.Consumers[i].Name != w.name || tip.Consumers[i].Quantity != w.qty {
			t.Fatalf("consumer %d = %+v, want %s %d", i, tip.Consumers[i], w.name, w.qty)
		}
	}
	var total int64
	for _, c := range tip.Consumers {
		total += c.Quantity
	}
	if total != 380 {
		t.Fatalf("aggregated total = %d, want 380", total)
	}
	if parts := tip.Consumers[0].LineParts; len(parts) != 1 || parts[0].Count != 2 || parts[0].Quantity != 75 {
		t.Fatalf("duplicate edge line arithmetic = %+v", parts)
	}
	html := runTooltipPlanHTML(t, lines)
	cell := runTooltipRowCell(t, html, shared.Key)
	tooltip := planHiddenTooltip(t, cell, "pipeline-plan-runs-tip-intermediate:93010")
	tooltipText := planPlainText(tooltip)
	for _, wantText := range []string{
		"Shared Component", "Gross needed downstream · 380",
		"Alpha 150 material per line 2 × 75", "Beta 200", "Normal Product 30",
	} {
		if !strings.Contains(tooltipText, wantText) {
			t.Fatalf("shared tooltip missing %q in %q", wantText, tooltipText)
		}
	}
	for _, gone := range []string{"Unrefined Raw Item", "target:science", "77"} {
		if strings.Contains(tooltipText, gone) {
			t.Fatalf("shared tooltip leaked %q in %q", gone, tooltipText)
		}
	}
}

func TestRunTooltipFinalRootIdentifiesTargetDemand(t *testing.T) {
	root := pipeline.Step{
		Key: "target:7", TargetID: 7, ProductID: 17769, Kind: "reaction", Root: true,
		TargetIDs: []int64{7}, Runs: 5, Output: 500, Need: 5645,
	}
	layout := pipeline.Layout{Steps: []pipeline.Step{root}}
	names := map[int64]string{17769: "Malediction"}
	// Root gross consumers contain the root's own target commitment; it must
	// be identified as final target demand, never listed as its own consumer.
	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			root.Key: {
				StepKey: root.Key, ProductID: root.ProductID, Root: true,
				Gross: pipeline.StepSupplyQuantities{
					StepKey: root.Key, Requested: 5645,
					Consumers: []pipeline.StepDemandQuantities{{ConsumerKey: root.Key, TargetIDs: []int64{7}, Requested: 5645}},
				},
				Live: pipeline.StepSupplyQuantities{StepKey: root.Key, Runs: 5, LineRuns: []int64{5}},
			},
		},
	}
	line := lineView{
		GrossLine: pipeline.GrossLine{StepKey: root.Key, LineKey: "step", Signature: "sig", ProductID: 17769, TargetID: 7, Runs: 5, Output: 500},
		Name:      "Malediction", DisplayName: "Unrefined Raw Hull Name",
		Kind: "reaction", Split: "5", Status: "not_started", State: "actionable",
		Need: 5645, SupplyFacts: true, StartableRuns: 5,
	}
	lines := []lineView{line}
	applyRunTooltips(lines, layout, projection, names)
	if lines[0].RunTooltip == nil || !lines[0].RunTooltip.Final || lines[0].RunTooltip.Need != 5645 || len(lines[0].RunTooltip.Consumers) != 0 {
		t.Fatalf("final root tooltip = %+v", lines[0].RunTooltip)
	}
	html := runTooltipPlanHTML(t, lines)
	cell := runTooltipRowCell(t, html, root.Key)
	tooltip := planHiddenTooltip(t, cell, "pipeline-plan-runs-tip-target:7")
	text := planPlainText(tooltip)
	if !strings.Contains(text, "Malediction") || !strings.Contains(text, "Final target demand · 5,645 needed") ||
		!strings.Contains(text, "own live split · 1 line × 5 runs per line") {
		t.Fatalf("final tooltip missing logical name, final demand or own runs per line: %q", text)
	}
	if strings.Contains(text, "Downstream consumers") || strings.Contains(text, "Unrefined Raw Hull Name") ||
		strings.Contains(text, "Gross needed downstream") {
		t.Fatalf("final tooltip treated the root as a downstream consumer: %q", text)
	}
}

func TestRunTooltipFallsBackToProjectionGrossConsumers(t *testing.T) {
	product := pipeline.Step{Key: "intermediate:93020", ProductID: 93020, Kind: "blueprint", Runs: 1, Output: 40, Need: 40}
	root := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 93021, Kind: "blueprint", Root: true, TargetIDs: []int64{1}, Need: 40}
	layout := pipeline.Layout{Steps: []pipeline.Step{product, root}}
	names := map[int64]string{93020: "Fallback Part", 93021: "Fallback Hull"}
	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			product.Key: {
				StepKey: product.Key, ProductID: product.ProductID,
				Gross: pipeline.StepSupplyQuantities{
					StepKey: product.Key, Requested: 40,
					Consumers: []pipeline.StepDemandQuantities{{ConsumerKey: root.Key, Requested: 40}},
				},
				Live: pipeline.StepSupplyQuantities{StepKey: product.Key, Runs: 1},
			},
		},
	}
	line := lineView{
		GrossLine: pipeline.GrossLine{StepKey: product.Key, LineKey: "step", Signature: "sig", ProductID: 93020, Runs: 1, Output: 40},
		Name:      "Fallback Part", DisplayName: "Fallback Part", Kind: "blueprint", Split: "1",
		Status: "not_started", State: "actionable", ResidualSplit: "1", Need: 40, SupplyFacts: true, StartableRuns: 1,
	}
	lines := []lineView{line}
	applyRunTooltips(lines, layout, projection, names)
	tip := lines[0].RunTooltip
	if tip == nil || len(tip.Consumers) != 1 || tip.Consumers[0].Name != "Fallback Hull" || tip.Consumers[0].Quantity != 40 {
		t.Fatalf("projection fallback tooltip = %+v", tip)
	}
	if len(tip.Consumers[0].LineParts) != 0 {
		t.Fatalf("projection-only consumer invented line arithmetic: %+v", tip.Consumers[0])
	}
}

func TestRunTooltipConcatenatesSeparateTargetLinesByProductID(t *testing.T) {
	product := pipeline.Step{Key: "intermediate:11539", ProductID: 11539, Kind: "blueprint", Runs: 200, Output: 200, Need: 200}
	// Two separate targets of the same product each have their own five
	// physical lines (5*10). They must present ten actual lines, not five
	// lines with their quantities doubled.
	targetA := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 93002, Kind: "blueprint", Root: true, TargetIDs: []int64{1}, Need: 100}
	targetB := pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 93002, Kind: "blueprint", Root: true, TargetIDs: []int64{2}, Need: 100}
	fiveLines := []int64{20, 20, 20, 20, 20}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{product, targetA, targetB},
		Lines: []pipeline.GrossLine{
			{StepKey: targetA.Key, LineKey: "slot:0", Runs: 10},
			{StepKey: targetA.Key, LineKey: "slot:1", Runs: 10},
			{StepKey: targetA.Key, LineKey: "slot:2", Runs: 10},
			{StepKey: targetA.Key, LineKey: "slot:3", Runs: 10},
			{StepKey: targetA.Key, LineKey: "slot:4", Runs: 10},
			{StepKey: targetB.Key, LineKey: "slot:0", Runs: 10},
			{StepKey: targetB.Key, LineKey: "slot:1", Runs: 10},
			{StepKey: targetB.Key, LineKey: "slot:2", Runs: 10},
			{StepKey: targetB.Key, LineKey: "slot:3", Runs: 10},
			{StepKey: targetB.Key, LineKey: "slot:4", Runs: 10},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: targetA.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 100, LineQuantities: fiveLines},
			{ConsumerKey: targetB.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 100, LineQuantities: fiveLines},
		},
	}
	names := map[int64]string{11539: "Nanoelectrical Microprocessor", 93002: "Malediction"}
	line := lineView{
		GrossLine: pipeline.GrossLine{StepKey: product.Key, LineKey: "step", Signature: "sig", ProductID: 11539, Runs: 200, Output: 200},
		Name:      "Nanoelectrical Microprocessor", DisplayName: "Nanoelectrical Microprocessor", Kind: "blueprint",
		Split: "20", Status: "not_started", State: "actionable", ResidualSplit: "20", Need: 200, SupplyFacts: true, StartableRuns: 20,
	}
	lines := []lineView{line}
	applyRunTooltips(lines, layout, nil, names)
	tip := lines[0].RunTooltip
	if tip == nil || len(tip.Consumers) != 1 || tip.Consumers[0].Name != "Malediction" || tip.Consumers[0].Quantity != 200 {
		t.Fatalf("grouped tooltip = %+v", tip)
	}
	parts := tip.Consumers[0].LineParts
	if len(parts) != 1 || parts[0].Count != 10 || parts[0].Quantity != 20 {
		t.Fatalf("two separate 5-line targets should concatenate to 10 × 20, got %+v", parts)
	}
	html := runTooltipPlanHTML(t, lines)
	cell := runTooltipRowCell(t, html, product.Key)
	tooltip := planPlainText(planHiddenTooltip(t, cell, "pipeline-plan-runs-tip-intermediate:11539"))
	if !strings.Contains(tooltip, "Malediction 200 material per line 10 × 20 gross runs per line 10*10") ||
		strings.Contains(tooltip, "5 × 40") || strings.Contains(tooltip, "gross runs per line 5*20") {
		t.Fatalf("grouped target arithmetic wrong: %q", tooltip)
	}
}

func TestRunTooltipOmitsIncompletePerLineArithmetic(t *testing.T) {
	product := pipeline.Step{Key: "intermediate:93010", ProductID: 93010, Kind: "blueprint", Runs: 10, Output: 300, Need: 300}
	rootA := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 93011, Kind: "blueprint", Root: true, TargetIDs: []int64{1}, Need: 100}
	rootB := pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 93011, Kind: "blueprint", Root: true, TargetIDs: []int64{2}, Need: 100}
	names := map[int64]string{93010: "Shared Part", 93011: "Final Hull"}
	for _, tc := range []struct {
		name         string
		steps        []pipeline.Step
		edges        []pipeline.Edge
		wantQuantity int64
	}{
		{
			name:  "repeated edge missing lines",
			steps: []pipeline.Step{product, rootA},
			edges: []pipeline.Edge{
				{ConsumerKey: rootA.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 50, LineQuantities: []int64{25, 25}},
				{ConsumerKey: rootA.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 10},
			},
			wantQuantity: 60,
		},
		{
			name:  "edge line sum differs from quantity",
			steps: []pipeline.Step{product, rootA},
			edges: []pipeline.Edge{
				{ConsumerKey: rootA.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 100, LineQuantities: []int64{50, 40}},
			},
			wantQuantity: 100,
		},
		{
			name:  "repeated edge shape differs",
			steps: []pipeline.Step{product, rootA},
			edges: []pipeline.Edge{
				{ConsumerKey: rootA.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 100, LineQuantities: []int64{50, 50}},
				{ConsumerKey: rootA.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 100, LineQuantities: []int64{33, 33, 34}},
			},
			wantQuantity: 200,
		},
		{
			name:  "grouped separate step incomplete",
			steps: []pipeline.Step{product, rootA, rootB},
			edges: []pipeline.Edge{
				{ConsumerKey: rootA.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 100, LineQuantities: []int64{50, 50}},
				{ConsumerKey: rootB.Key, ProducerKey: product.Key, ProductID: product.ProductID, Quantity: 100},
			},
			wantQuantity: 200,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := pipeline.Layout{Steps: tc.steps, Edges: tc.edges}
			line := lineView{
				GrossLine: pipeline.GrossLine{StepKey: product.Key, LineKey: "step", Signature: "sig", ProductID: product.ProductID, Runs: 10, Output: 300},
				Name:      "Shared Part", DisplayName: "Shared Part", Kind: "blueprint", Split: "10",
				Status: "not_started", State: "actionable", ResidualSplit: "10", Need: 300, SupplyFacts: true, StartableRuns: 10,
			}
			lines := []lineView{line}
			applyRunTooltips(lines, layout, nil, names)
			tip := lines[0].RunTooltip
			if tip == nil || len(tip.Consumers) != 1 || tip.Consumers[0].Quantity != tc.wantQuantity {
				t.Fatalf("tooltip = %+v, want one consumer quantity %d", tip, tc.wantQuantity)
			}
			if parts := tip.Consumers[0].LineParts; len(parts) != 0 {
				t.Fatalf("incomplete per-line arithmetic should be omitted, got %+v", parts)
			}
			html := runTooltipPlanHTML(t, lines)
			cell := runTooltipRowCell(t, html, product.Key)
			tooltip := planPlainText(planHiddenTooltip(t, cell, "pipeline-plan-runs-tip-intermediate:93010"))
			if !strings.Contains(tooltip, "Final Hull "+esi.FormatInt(tc.wantQuantity)) || strings.Contains(tooltip, "per line") {
				t.Fatalf("rendered tooltip should omit per-line arithmetic: %q", tooltip)
			}
		})
	}
}

func TestRunTooltipShowsOwnLiveSplitAndConsumerGrossRunsPerLine(t *testing.T) {
	product := pipeline.Step{Key: "intermediate:93040", ProductID: 93040, Kind: "blueprint", Runs: 330, Output: 400, Need: 500}
	type consumer struct {
		key   string
		id    int64
		name  string
		runs  []int64
		qty   int64
		lines []int64
	}
	consumers := []consumer{
		{key: "target:1", id: 93041, name: "Single Line Hull", runs: []int64{5}, qty: 100, lines: []int64{100}},
		{key: "target:2", id: 93042, name: "Parallel Line Hull", runs: []int64{20, 20}, qty: 200, lines: []int64{100, 100}},
		{key: "target:3", id: 93043, name: "Remainder Line Hull", runs: []int64{80, 80, 80, 80, 10}, qty: 250, lines: []int64{50, 50, 50, 50, 50}},
	}
	steps := []pipeline.Step{product}
	names := map[int64]string{93040: "Shared Part"}
	var edges []pipeline.Edge
	var layoutLines []pipeline.GrossLine
	for _, c := range consumers {
		steps = append(steps, pipeline.Step{
			Key: c.key, TargetID: c.id, ProductID: c.id, Kind: "blueprint", Root: true, TargetIDs: []int64{c.id}, Need: c.qty,
		})
		names[c.id] = c.name
		edges = append(edges, pipeline.Edge{
			ConsumerKey: c.key, ProducerKey: product.Key, ProductID: product.ProductID,
			Quantity: c.qty, LineQuantities: c.lines,
		})
		for slot, runs := range c.runs {
			layoutLines = append(layoutLines, pipeline.GrossLine{
				StepKey: c.key, LineKey: "slot:" + strconv.Itoa(slot), Runs: runs,
			})
		}
	}
	layout := pipeline.Layout{Steps: steps, Lines: layoutLines, Edges: edges}
	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			product.Key: {
				StepKey: product.Key, ProductID: product.ProductID,
				Live: pipeline.StepSupplyQuantities{
					StepKey: product.Key, Runs: 330,
					LineRuns: []int64{80, 80, 80, 80, 10},
				},
			},
		},
	}
	line := lineView{
		GrossLine: pipeline.GrossLine{StepKey: product.Key, LineKey: "step", Signature: "sig", ProductID: product.ProductID, Runs: 330, Output: 400},
		Name:      "Shared Part", DisplayName: "Shared Part", Kind: "blueprint", Split: "4*80+10",
		Status: "not_started", State: "actionable", ResidualSplit: "4*80+10", ResidualRuns: 330,
		Need: 500, SupplyFacts: true, StartableRuns: 0,
	}

	lines := []lineView{line}
	applyRunTooltips(lines, layout, projection, names)
	tip := lines[0].RunTooltip
	if tip == nil || tip.OwnLive == nil || len(tip.OwnLive.Parts) != 2 ||
		tip.OwnLive.Parts[0] != (runConsumerLinePartView{Count: 4, Quantity: 80}) ||
		tip.OwnLive.Parts[1] != (runConsumerLinePartView{Count: 1, Quantity: 10}) {
		t.Fatalf("own live split = %+v", tip)
	}
	wantRuns := [][]runConsumerLinePartView{
		{{Count: 1, Quantity: 5}},
		{{Count: 2, Quantity: 20}},
		{{Count: 4, Quantity: 80}, {Count: 1, Quantity: 10}},
	}
	for i, want := range wantRuns {
		if len(tip.Consumers) != len(consumers) || !reflect.DeepEqual(tip.Consumers[i].RunParts, want) {
			t.Fatalf("consumer %d gross runs per line = %+v, want %+v", i, tip.Consumers[i].RunParts, want)
		}
	}
	html := runTooltipPlanHTML(t, lines)
	cell := runTooltipRowCell(t, html, product.Key)
	text := planPlainText(planHiddenTooltip(t, cell, "pipeline-plan-runs-tip-intermediate:93040"))
	for _, want := range []string{
		"own live split · 4 lines × 80 runs per line + 1 line × 10 runs per line",
		"Single Line Hull 100 gross runs per line 5",
		"Parallel Line Hull 200 material per line 2 × 100 gross runs per line 2*20",
		"Remainder Line Hull 250 material per line 5 × 50 gross runs per line 4*80+10",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("tooltip missing %q in %q", want, text)
		}
	}
	if strings.Count(text, "own live split") != 1 || strings.Contains(text, "own runs per line") {
		t.Fatalf("own split must be stated once and distinct from consumer gross runs: %q", text)
	}

	// A 5*10 own live split expands into lines and runs per line, and a
	// covered row states zero remaining explicitly. Final targets keep their
	// own runs per line even for a single line.
	for _, tc := range []struct {
		name         string
		root         bool
		covered      bool
		residual     string
		residualRuns int64
		liveRuns     []int64
		want         string
	}{
		{
			name: "parallel own live split", residual: "5*10", residualRuns: 50,
			want: "own live split · 5 lines × 10 runs per line",
		},
		{
			name: "unequal live layout lines", residual: "4*80+10", residualRuns: 330,
			liveRuns: []int64{80, 80, 80, 80, 10},
			want:     "own live split · 4 lines × 80 runs per line + 1 line × 10 runs per line",
		},
		{
			name: "covered zero remaining", covered: true, residual: "0",
			want: "own live split · 0 runs remaining",
		},
		{
			name: "covered final target zero remaining", root: true, covered: true, residual: "0",
			want: "own live split · 0 runs remaining",
		},
		{
			name: "single line final target own runs", root: true, residual: "5", residualRuns: 5,
			liveRuns: []int64{5},
			want:     "own live split · 1 line × 5 runs per line",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := "intermediate:93050"
			step := pipeline.Step{Key: key, ProductID: 93050, Kind: "blueprint", Runs: 5, Output: 5, Need: 5}
			if tc.root {
				key = "target:9"
				step = pipeline.Step{Key: key, TargetID: 9, ProductID: 93050, Kind: "blueprint", Root: true, TargetIDs: []int64{9}, Runs: 5, Output: 5, Need: 5}
			}
			row := lineView{
				GrossLine: pipeline.GrossLine{StepKey: key, LineKey: "step", Signature: "sig", ProductID: 93050, Runs: 5, Output: 5},
				Name:      "Hovered Product", DisplayName: "Hovered Product", Kind: "blueprint", Split: tc.residual,
				Status: "not_started", State: "actionable",
				ResidualSplit: tc.residual, ResidualRuns: tc.residualRuns,
				Need: 5, SupplyFacts: true, Covered: tc.covered,
			}
			testLayout := pipeline.Layout{Steps: []pipeline.Step{step}}
			if !tc.root {
				consumer := pipeline.Step{Key: "target:10", TargetID: 10, ProductID: 93051, Kind: "blueprint", Root: true, TargetIDs: []int64{10}, Need: 5}
				testLayout.Steps = append(testLayout.Steps, consumer)
				testLayout.Lines = []pipeline.GrossLine{{StepKey: consumer.Key, LineKey: "slot:0", Runs: 5}}
				testLayout.Edges = []pipeline.Edge{{
					ConsumerKey: consumer.Key, ProducerKey: key, ProductID: 93050, Quantity: 5, LineQuantities: []int64{5},
				}}
			}
			var testProjection *pipeline.JobProjection
			if len(tc.liveRuns) > 0 {
				testProjection = &pipeline.JobProjection{
					Steps: map[string]pipeline.StepProjection{
						key: {
							StepKey: key, ProductID: 93050,
							Live: pipeline.StepSupplyQuantities{StepKey: key, Runs: tc.residualRuns, LineRuns: tc.liveRuns},
						},
					},
				}
			}
			rows := []lineView{row}
			applyRunTooltips(rows, testLayout, testProjection, map[int64]string{93050: "Hovered Product", 93051: "Consumer Hull"})
			if rows[0].RunTooltip == nil || rows[0].RunTooltip.OwnLive == nil {
				t.Fatalf("own live split missing: %+v", rows[0].RunTooltip)
			}
			rendered := runTooltipPlanHTML(t, rows)
			rowCell := runTooltipRowCell(t, rendered, key)
			plain := planPlainText(planHiddenTooltip(t, rowCell, "pipeline-plan-runs-tip-"+key))
			if !strings.Contains(plain, tc.want) {
				t.Fatalf("tooltip missing %q in %q", tc.want, plain)
			}
			if !tc.root && !strings.Contains(plain, "Consumer Hull 5 gross runs per line 5") {
				t.Fatalf("downstream gross runs per line missing in %q", plain)
			}
		})
	}
}
