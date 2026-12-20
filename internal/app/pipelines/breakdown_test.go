package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
)

func TestRequestedViewPostAndQuery(t *testing.T) {
	get := func(target string) *http.Request {
		return httptest.NewRequest(http.MethodGet, target, nil)
	}
	if got := requestedView(get("/industry/pipelines/?job=1")); got != "plan" {
		t.Fatalf("default view = %q", got)
	}
	if got := requestedView(get("/industry/pipelines/?job=1&view=breakdown")); got != "breakdown" {
		t.Fatalf("query breakdown view = %q", got)
	}
	if got := requestedView(get("/industry/pipelines/?job=1&view=purchase")); got != "purchase" {
		t.Fatalf("query purchase view = %q", got)
	}
	if got := requestedView(get("/industry/pipelines/?job=1&view=bogus")); got != "plan" {
		t.Fatalf("invalid view = %q, want plan", got)
	}
	post := func(target string, form url.Values) *http.Request {
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got := requestedView(post("/industry/pipelines/", url.Values{"view": {"breakdown"}})); got != "breakdown" {
		t.Fatalf("POST breakdown view = %q", got)
	}
	// POST wins over a query value left on the form action.
	if got := requestedView(post("/industry/pipelines/?view=breakdown", url.Values{"view": {"plan"}})); got != "plan" {
		t.Fatalf("POST plan view = %q", got)
	}
	if got := requestedView(post("/industry/pipelines/?view=breakdown", url.Values{})); got != "breakdown" {
		t.Fatalf("query fallback view = %q", got)
	}
	if got := requestedView(post("/industry/pipelines/", url.Values{"view": {"purchase"}})); got != "purchase" {
		t.Fatalf("POST purchase view = %q", got)
	}
}

func TestParseOverrideFormInheritAndExplicitZero(t *testing.T) {
	blank := map[string][]string{
		"target_id": {"0"}, "product_id": {"93001"},
		"me": {""}, "te": {""}, "max_runs": {""},
		"facility": {""}, "decryptor": {""}, "origin": {""},
	}
	o, err := parseOverrideForm(blank)
	if err != nil {
		t.Fatal(err)
	}
	if o.TargetID != 0 || o.ProductID != 93001 || o.MaterialEfficiency != nil || o.TimeEfficiency != nil ||
		o.MaxRunsPerLine != nil || o.FacilityID != nil || o.DecryptorTypeID != nil || o.OriginID != nil {
		t.Fatalf("blank override = %+v", o)
	}
	explicit := map[string][]string{
		"target_id": {"0"}, "product_id": {"93001"},
		"me": {"5"}, "te": {"10"}, "max_runs": {"2"},
		"facility": {"0"}, "decryptor": {"0"}, "origin": {"30752"}, "science_mode": {"copy"},
	}
	o, err = parseOverrideForm(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if o.TargetID != 0 || o.ProductID != 93001 || o.MaterialEfficiency == nil || *o.MaterialEfficiency != 5 ||
		o.TimeEfficiency == nil || *o.TimeEfficiency != 10 || o.MaxRunsPerLine == nil || *o.MaxRunsPerLine != 2 ||
		o.FacilityID == nil || *o.FacilityID != 0 || o.DecryptorTypeID == nil || *o.DecryptorTypeID != 0 ||
		o.OriginID == nil || *o.OriginID != 30752 || o.ScienceMode != "copy" {
		t.Fatalf("explicit override = %+v", o)
	}
	// A missing target_id means the job-wide (zero) override.
	if o, err := parseOverrideForm(map[string][]string{"product_id": {"93001"}}); err != nil || o.TargetID != 0 || o.ProductID != 93001 {
		t.Fatalf("missing target ID override = %+v, %v", o, err)
	}
	for _, bad := range []map[string][]string{
		{"target_id": {"-1"}, "product_id": {"93001"}},
		{"target_id": {"12"}, "product_id": {"93001"}},
		{"target_id": {"0"}, "product_id": {"0"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "me": {"11"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "te": {"21"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "max_runs": {"0"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "facility": {"-1"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "decryptor": {"-1"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "origin": {"0"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "science_mode": {"bogus"}},
		{"target_id": {"0"}, "product_id": {"93001"}, "me": {"abc"}},
	} {
		if o, err := parseOverrideForm(bad); err == nil {
			t.Fatalf("bad override accepted: %+v from %v", o, bad)
		}
	}
}

func TestOverrideViewsForStep(t *testing.T) {
	me := int32(5)
	origin := int64(30752)
	step := pipeline.Step{Key: "intermediate:93010", ProductID: 93010, TargetIDs: []int64{2, 1, 2}, Root: false}
	overrides := []pipeline.Override{
		{TargetID: 0, ProductID: 93010, MaterialEfficiency: &me},
		{TargetID: 2, ProductID: 93010, OriginID: &origin, ScienceMode: "invent"},
		{TargetID: 0, ProductID: 99999, MaterialEfficiency: &me},
	}
	rows := overrideViewsForStep(step, overrides)
	if len(rows) != 1 || rows[0].TargetID != 0 {
		t.Fatalf("override rows = %+v", rows)
	}
	if rows[0].ME != "5" || rows[0].TE != "" || rows[0].OriginID != "" {
		t.Fatalf("job-wide override row = %+v", rows[0])
	}
	if rows := overrideViewsForStep(pipeline.Step{ProductID: 587, Root: true, TargetIDs: []int64{1}}, overrides); rows != nil {
		t.Fatalf("root step has overrides: %+v", rows)
	}
}

func TestBuildStepViewsInputsAndProducerIndex(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", ProductID: 1, Kind: "reaction", Root: true, TargetIDs: []int64{1}},
			{Key: "intermediate:2", ProductID: 2, Kind: "reaction", Root: false, TargetIDs: []int64{1}},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "intermediate:2", ProductID: 2, Quantity: 5, DestinationID: 7},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 3, Quantity: 9},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 2, Quantity: 1, Science: true},
			{ConsumerKey: "missing", ProducerKey: "", ProductID: 4, Quantity: 1},
		},
	}
	names := map[int64]string{1: "One", 2: "Two", 3: "Three"}
	views, err := buildStepViews(context.Background(), nil, layout, nil, names, map[int64][]originOption{})
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 || views[0].Name != "One" || views[1].Name != "Two" {
		t.Fatalf("step views = %+v", views)
	}
	inputs := views[0].Inputs
	if len(inputs) != 2 || inputs[0].Name != "Two" || inputs[0].ProducerIndex != 1 ||
		inputs[0].DestinationID != 7 || inputs[1].Name != "Three" || inputs[1].ProducerIndex != -1 ||
		inputs[1].Quantity != 9 {
		t.Fatalf("input views = %+v", inputs)
	}
}

func TestApplyLineSites(t *testing.T) {
	lines := []lineView{
		{GrossLine: pipeline.GrossLine{StepKey: "target:1"}, Name: "Jaguar"},
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:2"}, Name: "Rifter"},
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:3"}, Name: "Planetary cycle"},
	}
	steps := []pipeline.Step{
		{Key: "target:1", Kind: "blueprint", Site: pipeline.Site{Name: "Site A", Review: true}},
		{Key: "intermediate:2", Kind: "blueprint", Site: pipeline.Site{Name: "Site B"}},
		{Key: "intermediate:3", Kind: "planetary", Site: pipeline.Site{Name: "Should not show", Review: true}},
	}
	applyLineSites(lines, steps)
	if lines[0].Kind != "blueprint" || lines[0].SiteName != "Site A" || !lines[0].SiteReview || lines[0].Site.Name != "Site A" ||
		lines[1].Kind != "blueprint" || lines[1].SiteName != "Site B" || lines[1].SiteReview {
		t.Fatalf("line sites = %+v %+v", lines[0], lines[1])
	}
	if lines[2].Kind != "planetary" || lines[2].SiteName != "" || lines[2].SiteReview || lines[2].Site != (pipeline.Site{}) {
		t.Fatalf("planetary line site was not cleared: %+v", lines[2])
	}
}

func TestPreviewTemplateExecutesWithNilAndNonNilIDs(t *testing.T) {
	facility, decryptor, origin := int64(42), int64(34201), int64(30752)
	preview := previewDefaultsForView(pipeline.DefaultsPreview{
		Token:  "preview-token",
		Before: []pipeline.BlueprintDefault{{RecipeKind: "blueprint", RecipeID: 11401}},
		After: []pipeline.BlueprintDefault{{
			RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true,
			MaterialEfficiency: 4, TimeEfficiency: 10, MaxRunsPerLine: 3,
			FacilityID: &facility, DecryptorTypeID: &decryptor, OriginID: &origin,
		}},
	})
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	v := &view{
		View: "plan", Revision: 1, Preview: preview, Search: "Rifter",
		RecipeNames: map[int64]string{11401: "Jaguar Blueprint", 42: "Rifter Raitaru", 34201: "Accelerant", 30752: "Tengu Relic"},
		Facilities:  []db.UserIndustryFacility{{ID: 42, Name: "Rifter Raitaru"}},
		Decryptors:  []pipeline.Decryptor{{TypeID: 34201, Name: "Accelerant"}},
		Matches: []recipeMatch{{ProductID: 587, Name: "Rifter", Kind: "blueprint", RecipeID: 691,
			Inventable: true, MaxRuns: 5, Origins: []originOption{{ID: 30752, Name: "Tengu Relic"}}}},
		TargetRows: []targetFormRow{{ID: "1", ProductID: "587", Kind: "blueprint", RecipeID: "691",
			Runs: "1", Lines: "1", ProductName: "Rifter", Inventable: true,
			Origins: []originOption{{ID: 30752, Name: "Tengu Relic"}}}},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	htmlOut := out.String()
	for _, want := range []string{"Reapply copied defaults", "Jaguar Blueprint", "No site chosen", "No decryptor", "No origin chosen",
		"Rifter Raitaru", "Accelerant", "Tengu Relic", `data-max-runs="5"`, `data-id="30752"`} {
		if !strings.Contains(htmlOut, want) {
			t.Fatalf("preview page missing %q", want)
		}
	}
	for _, unwanted := range []string{"Site #42", "Decryptor #34201", "Origin #30752", "pipeline-preview-routes", "Scrapmetal reprocessing efficiency"} {
		if strings.Contains(htmlOut, unwanted) {
			t.Fatalf("preview page showed %q", unwanted)
		}
	}
}

// The compact site picker is a control, not a place for prose: it shows the
// choice, what Automatic resolved to and whether it needs review, and never a
// site explanation.
func TestCompactSitePickerRendersChoiceWithoutExplanation(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	picker := &sitePicker{
		ProductID: 587, Revision: 3, JobID: 4, Name: "Rifter", View: "plan",
		Selected: "0", Resolved: "Alpha Raitaru",
		Options: []siteOption{{ID: 1, Name: "Alpha Raitaru"}, {ID: 2, Name: "Beta Raitaru"}},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "pipeline-site-picker", picker); err != nil {
		t.Fatal(err)
	}
	htmlOut := out.String()
	for _, want := range []string{`name="facility"`, "Automatic", "Alpha Raitaru", "Beta Raitaru", "Runs at Alpha Raitaru"} {
		if !strings.Contains(htmlOut, want) {
			t.Fatalf("compact picker missing %q: %s", want, htmlOut)
		}
	}
	for _, unwanted := range []string{"Why this site", "requires review:", "no enabled saved facility"} {
		if strings.Contains(htmlOut, unwanted) {
			t.Fatalf("compact picker explained the site (%q): %s", unwanted, htmlOut)
		}
	}
}

func TestBreakdownTemplateExecutesStepTargetIDs(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	v := &view{
		View: "breakdown", Revision: 1,
		Selected: pipeline.Job{ID: 1, Definition: pipeline.Definition{Name: "Shared", Mode: "build_new"}},
		Steps: []stepView{
			{Step: pipeline.Step{Key: "target:1", ProductID: 587, Root: true, TargetIDs: []int64{1}}, Name: "Rifter"},
			{Step: pipeline.Step{Key: "intermediate:93010", ProductID: 93010, TargetIDs: []int64{1, 2}}, Name: "Shared Module"},
		},
		Progress: map[int64]progressSummary{1: {Total: 1}},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Shared batch") || !strings.Contains(out.String(), "Shared Module") {
		t.Fatalf("breakdown step target IDs not rendered")
	}
}

// An unrefined step's row is the raw item it actually runs: the raw SDE name
// and icon, a terse disclosure, and gross output that still names the logical
// product so the figure is never read as raw units. No badge, no formula ID
// and no "converted" caption.
func TestUnrefinedRowsRenderRawIdentityWithoutFormulaCaption(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))

	steps := []pipeline.Step{{
		Key: "intermediate:16667", ProductID: 16667, RecipeID: 46199, Kind: "reaction",
		Runs: 5, Output: 200, Unrefined: unrefinedTestBatch(),
	}, {Key: "intermediate:34", ProductID: 34, RecipeID: 35, Kind: "reaction"}}
	names := map[int64]string{
		16667: "Neo Mercurite", 29661: "Unrefined Neo Mercurite", 16675: "Mercury", 34: "Tritanium",
	}
	stepViews, err := buildStepViews(context.Background(), nil, pipeline.Layout{Steps: steps}, nil, names, map[int64][]originOption{})
	if err != nil {
		t.Fatal(err)
	}
	lines := []lineView{{GrossLine: pipeline.GrossLine{
		StepKey: "intermediate:16667", ProductID: 16667, Runs: 5, Output: 200, Seconds: 108000,
	}}}
	applyLineNamesAndConversions(lines, steps, names)

	job := pipeline.Job{ID: 1, Definition: pipeline.Definition{Name: "Unrefined", Mode: "build_new"}}
	for _, tc := range []struct {
		name string
		view *view
		want []string
	}{
		{
			name: "plan",
			view: &view{View: "plan", Revision: 1, Selected: job,
				LineGroups: []lineGroup{{Label: "Basic reactions", Lines: lines}},
				Progress:   map[int64]progressSummary{1: {Total: 1}}},
			want: []string{
				"types/29661/icon", "Unrefined Neo Mercurite", "200 Neo Mercurite",
				"Recoveries", "475 × Mercury", "5 × Unrefined Neo Mercurite",
			},
		},
		{
			name: "breakdown",
			view: &view{View: "breakdown", Revision: 1, Selected: job, Steps: stepViews,
				Progress: map[int64]progressSummary{1: {Total: 1}}},
			want: []string{
				"types/29661/icon", "Unrefined Neo Mercurite", "200 Neo Mercurite made",
				"Recoveries", "475 × Mercury",
				"<dt>Recipe</dt><dd>reaction</dd>", "reaction #35",
			},
		},
	} {
		var out strings.Builder
		if err := tmpl.ExecuteTemplate(&out, "content", tc.view); err != nil {
			t.Fatal(err)
		}
		html := out.String()
		for _, want := range tc.want {
			if !strings.Contains(html, want) {
				t.Fatalf("%s row missing %q: %s", tc.name, want, html)
			}
		}
		for _, unwanted := range []string{
			"formula #46199", "converted", "Formula used", "instead of normal",
			`>Unrefined</span>`, "types/16667/icon", "reaction #46199",
		} {
			if strings.Contains(html, unwanted) {
				t.Fatalf("%s row still shows %q: %s", tc.name, unwanted, html)
			}
		}
	}
}

func TestMemoizedStoreCachesOnlyWithinOneRender(t *testing.T) {
	calls := 0
	base := pipeline.Store{ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route pipeline.Route, explicitID, copiedID int64) (pipeline.Site, error) {
		calls++
		return pipeline.Site{ID: route.ProductID, Name: "site", Material: 1, Time: 1, Cost: 1}, nil
	}}
	first := memoizedStore(base)
	ctx := context.Background()
	route := pipeline.Route{ProductID: 587, Kind: "blueprint", RecipeID: 691}
	if _, err := first.ResolveSite(ctx, nil, 7, route, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := first.ResolveSite(ctx, nil, 7, route, 0, 0); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("same resolution calls = %d, want 1", calls)
	}
	if _, err := first.ResolveSite(ctx, nil, 7, route, 42, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := first.ResolveSite(ctx, nil, 7, route, 0, 43); err != nil {
		t.Fatal(err)
	}
	if _, err := first.ResolveSite(ctx, nil, 8, route, 0, 0); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatalf("distinct resolution calls = %d, want 4", calls)
	}
	// A new render gets its own cache and never reuses the previous request.
	second := memoizedStore(base)
	if _, err := second.ResolveSite(ctx, nil, 7, route, 0, 0); err != nil {
		t.Fatal(err)
	}
	if calls != 5 {
		t.Fatalf("second render reused cache: calls = %d, want 5", calls)
	}
}

func TestPreviewPreservedDescriptions(t *testing.T) {
	me, maxRuns := int32(5), int64(3)
	zero, facility, decryptor, origin := int64(0), int64(42), int64(34201), int64(30752)
	job := pipeline.Job{ID: 1, Definition: pipeline.Definition{Targets: []pipeline.Target{{
		ID: 12, ProductID: 587, RecipeKind: "blueprint", RecipeID: 691,
		MaterialEfficiency: &me, FacilityID: &zero, DecryptorOverride: &zero, OriginID: &origin, ScienceMode: "existing",
	}}}}
	layout := &pipeline.Layout{IntermediateRoutes: []pipeline.Route{{ProductID: 93010, Kind: "blueprint", RecipeID: 93103}}}
	overrides := []pipeline.Override{
		{TargetID: 0, ProductID: 93010, MaterialEfficiency: &me, FacilityID: &facility, ScienceMode: "copy"},
		{TargetID: 12, ProductID: 93010, MaxRunsPerLine: &maxRuns, DecryptorTypeID: &decryptor, OriginID: &origin},
	}
	choices := []recipeChoice{
		{ProductID: 587, Kind: "blueprint", RecipeID: 691, Make: false},
		{ProductID: 93010, Kind: "blueprint", RecipeID: 93103, Make: true},
	}
	data := previewNameData{
		types:      map[int64]string{587: "Rifter", 93010: "Shared Module", 30752: "Tengu Relic"},
		recipes:    map[int64]string{691: "Rifter Blueprint", 93103: "Shared Blueprint"},
		facilities: map[int64]string{42: "Rifter Raitaru"},
		decryptors: map[int64]string{34201: "Accelerant"},
	}
	got := previewPreservedDescriptions(job, layout, overrides, choices, data)
	want := []string{
		"target #12 Rifter (blueprint #691 Rifter Blueprint): material efficiency 5",
		"target #12 Rifter (blueprint #691 Rifter Blueprint): facility Automatic",
		"target #12 Rifter (blueprint #691 Rifter Blueprint): decryptor None",
		"target #12 Rifter (blueprint #691 Rifter Blueprint): origin Tengu Relic",
		"target #12 Rifter (blueprint #691 Rifter Blueprint): science mode existing",
		"global Shared Module (blueprint #93103 Shared Blueprint): material efficiency 5",
		"global Shared Module (blueprint #93103 Shared Blueprint): facility Rifter Raitaru",
		"global Shared Module (blueprint #93103 Shared Blueprint): science mode copy",
		"explicit choice: Buy Rifter (blueprint #691 Rifter Blueprint)",
		"explicit choice: Make Shared Module (blueprint #93103 Shared Blueprint)",
	}
	if len(got) != len(want) {
		t.Fatalf("preserved descriptions = %#v\nwant %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("preserved[%d] = %q, want %q; all=%#v", i, got[i], want[i], got)
		}
	}
}

func TestPlanErrorDiagnosticIsSafeAndActionable(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want []string
		none []string
	}{
		{errors.New("recipe cycle: 100 -> 200 -> 100"), []string{"cycle", "100 -> 200 -> 100", "Make/Buy"}, nil},
		{errors.New("recipe cycle at product 92003"), []string{"cycle", "Type #92003", "Make/Buy"}, nil},
		{errors.New("selected recipe for product 93001 is unavailable or mismatched"),
			[]string{"Type #93001", "unavailable", "reapply defaults"}, nil},
		{errors.New("selected recipe for product 93001 has no stored inputs"),
			[]string{"Type #93001", "unavailable", "stored SDE data"}, nil},
		{errors.New("reaction recipe 91002 for product 92002 has no stored duration"),
			[]string{"91002", "92002", "reaction", "duration", "SDE"}, nil},
		{errors.New("planetary recipe 74 for product 93840 has no stored cycle time"),
			[]string{"74", "93840", "planetary", "cycle time", "SDE"}, nil},
		{errors.New("material demand overflow for 93001"), []string{"overflowed", "Type #93001", "runs or line counts"}, []string{"recipe nodes"}},
		{errors.New("root output overflow"), []string{"overflowed", "runs or line counts"}, nil},
		{errors.New("too many plan nodes (limit 2000)"), []string{strconv.Itoa(pipeline.MaxGrossNodes), "recipe nodes"}, []string{"overflow"}},
		{errors.New("too many plan edges (limit 20000)"), []string{strconv.Itoa(pipeline.MaxGrossEdges), "material dependencies"}, []string{"overflow"}},
		{errors.New("too many plan lines (limit 2000)"), []string{strconv.Itoa(pipeline.MaxGrossLines), "production lines"}, []string{"overflow"}},
		{errors.New("invalid copied blueprint defaults"), []string{"copied blueprint defaults", "Reapply defaults"}, nil},
		{errors.New("facility is unavailable"), []string{"facility", "Check"}, nil},
		{errors.New("İ selected recipe for product 42 is unavailable"), []string{"Type #42", "unavailable"}, nil},
	} {
		got := planErrorDiagnostic(tc.err)
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Fatalf("diagnostic for %q = %q, missing %q", tc.err, got, want)
			}
		}
		for _, none := range tc.none {
			if strings.Contains(got, none) {
				t.Fatalf("diagnostic for %q = %q, unexpected %q", tc.err, got, none)
			}
		}
	}
	if id := errorProductID("İ product 42 failed"); id != 42 {
		t.Fatalf("unicode product extraction = %d, want 42", id)
	}
	leaky := errors.New(`ERROR: relation "pipeline_jobs" does not exist (SQLSTATE 42P01) SELECT password FROM users`)
	got := planErrorDiagnostic(leaky)
	for _, leak := range []string{"SELECT", "relation", "42P01", "users", "pipeline_jobs", "ERROR"} {
		if strings.Contains(got, leak) {
			t.Fatalf("diagnostic leaked %q: %q", leak, got)
		}
	}
	if got == "" {
		t.Fatal("empty generic diagnostic")
	}
	if diag, ok := planFailureDiagnostic(errors.New("recipe cycle: 100 -> 200 -> 100")); !ok || !strings.Contains(diag, "100 -> 200 -> 100") {
		t.Fatalf("cycle POST diagnostic = %q ok=%v", diag, ok)
	}
	if _, ok := planFailureDiagnostic(leaky); ok {
		t.Fatal("storage error classified as plan failure")
	}
	for _, missing := range []error{
		errors.New("reaction recipe 91002 for product 92002 has no stored duration"),
		errors.New("planetary recipe 74 for product 93840 has no stored cycle time"),
	} {
		if diag, ok := planFailureDiagnostic(missing); !ok || !strings.Contains(diag, "SDE") {
			t.Fatalf("SDE diagnostic = %q ok=%v", diag, ok)
		}
	}
}

func TestPlanRowChoiceIgnoresStaleChoiceAndDuplicates(t *testing.T) {
	stale := map[int64]bool{93010: true}
	if made, hasChoice, source := planRowChoice(pipeline.Requirement{TypeID: 93010, Final: 10}, false, 0, stale); made || hasChoice || source != "" {
		t.Fatalf("stale choice on final-only row = %v %v %q", made, hasChoice, source)
	}
	if made, hasChoice, source := planRowChoice(pipeline.Requirement{TypeID: 93010, Intermediate: 5}, true, 1, map[int64]bool{93010: false}); !made || !hasChoice || source != "explicit" {
		t.Fatalf("explicit choice = %v %v %q", made, hasChoice, source)
	}
	if made, hasChoice, source := planRowChoice(pipeline.Requirement{TypeID: 93010, Intermediate: 5}, true, 1, nil); !made || hasChoice || source != "copied default" {
		t.Fatalf("copied default = %v %v %q", made, hasChoice, source)
	}
	if made, hasChoice, source := planRowChoice(pipeline.Requirement{TypeID: 93010, Intermediate: 5}, false, 1, nil); made || hasChoice || source != "Buy fallback" {
		t.Fatalf("fallback = %v %v %q", made, hasChoice, source)
	}
	if made, hasChoice, source := planRowChoice(pipeline.Requirement{TypeID: 93010, Intermediate: 5}, false, 0, nil); made || hasChoice || source != "no recipe" {
		t.Fatalf("no recipe = %v %v %q", made, hasChoice, source)
	}
	if _, _, source := planRowChoice(pipeline.Requirement{TypeID: 93010, Final: 10}, false, 0, nil); source != "" {
		t.Fatalf("final-only choice source = %q, want empty", source)
	}
}

func TestScienceOnlyProductsPreserveOverlap(t *testing.T) {
	edges := []pipeline.Edge{
		{ProductID: 10, Science: true},
		{ProductID: 10},
		{ProductID: 11, Science: true},
		{ProductID: 12, Science: true},
		{ProductID: 14, Science: true},
	}
	gross := []pipeline.Requirement{
		{TypeID: 10, Intermediate: 2},
		{TypeID: 11, Intermediate: 3},
		{TypeID: 12, Final: 1, Intermediate: 1},
		{TypeID: 13, Intermediate: 5},
		{TypeID: 14, Intermediate: 1},
	}
	only := scienceOnlyProducts(edges, gross)
	if only[10] {
		t.Fatal("overlapping normal edge was marked science-only")
	}
	if !only[11] || only[12] || only[13] || !only[14] {
		t.Fatalf("science-only products = %v", only)
	}
}

func TestScienceSummaryFromRequirement(t *testing.T) {
	if got := scienceSummaryText(pipeline.ScienceRequirement{Warning: "Select an invention origin"}); got != "Select an invention origin" {
		t.Fatalf("warning summary = %q", got)
	}
	if got := scienceSummaryText(pipeline.ScienceRequirement{Mode: "existing", RequiredCopies: 2, RunsPerCopy: 10}); !strings.Contains(got, "Existing blueprint copies: 2 copies for 10 runs each") || !strings.Contains(got, "no invention") {
		t.Fatalf("existing summary = %q", got)
	}
	req := pipeline.ScienceRequirement{Mode: "", Attempts: 3, RequiredCopies: 1, RunsPerCopy: 2, Probability: .36}
	got := scienceSummaryText(req)
	for _, want := range []string{"Estimated invention: 3 attempts", "1 copies", "2 runs each", "36%"} {
		if !strings.Contains(got, want) {
			t.Fatalf("automatic summary = %q, missing %q", got, want)
		}
	}
	if strings.Contains(got, "not yet included") {
		t.Fatalf("outdated aggregate wording remains: %q", got)
	}
	if got := scienceSummaryText(pipeline.ScienceRequirement{Mode: "copy", Attempts: 4, RequiredCopies: 2, RunsPerCopy: 1, Probability: .5}); !strings.Contains(got, "copied first") {
		t.Fatalf("copy summary = %q", got)
	}
	if got := scienceSummaryText(pipeline.ScienceRequirement{Mode: "invent", Attempts: 4, RequiredCopies: 2, RunsPerCopy: 1, Probability: .5}); !strings.Contains(got, "relic are consumed") {
		t.Fatalf("invent summary = %q", got)
	}
	if got := scienceSummaryText(pipeline.ScienceRequirement{}); got != "" {
		t.Fatalf("empty science summary = %q", got)
	}
	got = scienceSummaryText(pipeline.ScienceRequirement{Warning: "Invention time is unavailable.", Attempts: 3,
		RequiredCopies: 1, RunsPerCopy: 2, Probability: .36})
	if !strings.Contains(got, "Estimated invention: 3 attempts") || !strings.Contains(got, "Invention time is unavailable.") {
		t.Fatalf("warning + estimate summary = %q", got)
	}
}

func TestApplyTargetScienceSummariesMapsByTargetID(t *testing.T) {
	v := &view{
		Notice:   "",
		Selected: pipeline.Job{Definition: pipeline.Definition{Targets: []pipeline.Target{{ID: 10}, {ID: 20}}}},
		TargetRows: []targetFormRow{
			{ID: "10"}, {ID: "20"},
			{ID: ""}, {ID: "99"},
		},
	}
	applyTargetScienceSummaries(v, []pipeline.ScienceRequirement{
		{StepKey: "target:10", Mode: "", Attempts: 3, RequiredCopies: 1, RunsPerCopy: 2, Probability: .36},
		{StepKey: "intermediate:5", Warning: "ignored intermediate"},
	})
	if !strings.Contains(v.TargetRows[0].InventionSummary, "Estimated invention: 3 attempts") {
		t.Fatalf("target 10 summary = %q", v.TargetRows[0].InventionSummary)
	}
	if v.TargetRows[1].InventionSummary != "" || v.TargetRows[2].InventionSummary != "" || v.TargetRows[3].InventionSummary != "" {
		t.Fatalf("unexpected summaries = %+v", v.TargetRows)
	}
}

func TestOriginOptionsCanCopyAndSearchJSON(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineBlueprintSDE(t, pool)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		(91004,'Copy Target Blueprint',1,0),(92004,'Copy Target Product',1,0),
		(91111,'Copyable Source',1,1),(91112,'Relic Source',1,997),(91113,'Activity Copy Source',1,1);
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		(91111,91004,1,0.5),(91112,91004,1,0.5),(91113,91004,1,0.5);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,copying_time_seconds,is_reaction) VALUES
		(91111,92004,1,120,false),(91112,92004,1,0,false),(91113,92004,1,0,false);
		INSERT INTO sde_blueprint_activities(blueprint_type_id,activity,time) VALUES
		(91112,'copying',99),(91113,'copying',45)`); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	options, err := loadOriginOptions(ctx, tx, 91004)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, option := range options {
		got[option.ID] = option.CanCopy
	}
	if len(options) != 3 || !got[91111] || got[91112] || !got[91113] {
		t.Fatalf("origin CanCopy options = %+v", options)
	}
	raw, err := json.Marshal(recipeMatch{ProductID: 92004, Name: "Copy Target Product", Kind: "blueprint", RecipeID: 91004, Origins: options})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"CanCopy":true`, `"CanCopy":false`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("search JSON missing %s: %s", want, raw)
		}
	}
}

func TestParseStepLineActionRequiresStepKey(t *testing.T) {
	valid := map[string][]string{
		"step_key": {"target:1"}, "signature": {"sig"}, "line_key": {"step"}, "line_action": {"start"},
	}
	if stepKey, signature, action, err := parseStepLineAction(valid); err != nil || stepKey != "target:1" || signature != "sig" || action != "start" {
		t.Fatalf("valid step action = %q %q %q %v", stepKey, signature, action, err)
	}
	for _, action := range []string{"finish", "reset"} {
		values := map[string][]string{"step_key": {"target:1"}, "signature": {"sig"}, "line_key": {"step"}, "line_action": {action}}
		if _, _, got, err := parseStepLineAction(values); err != nil || got != action {
			t.Fatalf("action %q rejected: %v", action, err)
		}
	}
	for _, bad := range []map[string][]string{
		{"step_key": {"target:1"}, "signature": {"sig"}, "line_key": {"slot:0"}, "line_action": {"start"}},
		{"step_key": {"target:1"}, "signature": {"sig"}, "line_key": {""}, "line_action": {"start"}},
		{"step_key": {"target:1"}, "signature": {"sig"}, "line_key": {"step"}, "line_action": {"note"}},
		{"step_key": {"target:1"}, "signature": {"sig"}, "line_key": {"step"}, "line_action": {"bogus"}},
		{"step_key": {""}, "signature": {"sig"}, "line_key": {"step"}, "line_action": {"start"}},
		{"step_key": {"target:1"}, "signature": {""}, "line_key": {"step"}, "line_action": {"start"}},
	} {
		if _, _, _, err := parseStepLineAction(bad); err == nil {
			t.Fatalf("invalid step action accepted: %v", bad)
		}
	}
}
