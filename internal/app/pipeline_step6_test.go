package app

// Step 6 integration acceptance through the real pipeline.Store layout and
// authenticated router on isolated embedded PostgreSQL. SDE rows are public
// excerpts verified from release 20261217T111834Z build 3857798 import 29;
// synthetic parent 93001/93002 is test-only. No live stack, user database,
// browser or ESI/network calls; countingTransport fails outbound ESI.

import (
	"context"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

const step6SDE = `
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (34,'Tritanium',18,1),(35,'Pyerite',18,1),(36,'Mexallon',18,1),(37,'Isogen',18,1),(587,'Rifter',25,1),(691,'Rifter Blueprint',105,1),
 (11400,'Jaguar',324,1),(11401,'Jaguar Blueprint',105,1),(29984,'Tengu',963,1),(29985,'Tengu Blueprint',996,1),
 (30752,'Intact Hull Section',997,1),(30753,'Malfunctioning Hull Section',997,1),(30754,'Wrecked Hull Section',997,1),(34201,'Accelerant Decryptor',1304,1),
 (3828,'Construction Blocks',1034,1),(11399,'Morphite',18,1),(11478,'R.A.M.- Starship Tech',332,1),(11530,'Plasma Thruster',334,1),
 (11536,'Ladar Sensor Cluster',334,1),(11538,'Nanomechanical Microprocessor',334,1),(11542,'Fernite Carbide Composite Armor Plate',334,1),(11548,'Nuclear Reactor Unit',334,1),
 (11551,'Electrolytic Capacitor Unit',334,1),(11555,'Deflection Shield Emitter',334,1),(20172,'Datacore - Minmatar Starship Engineering',333,1),
 (20412,'Datacore - Plasma Physics',333,1),(20424,'Datacore - Mechanical Engineering',333,1),(29996,'Emergent Neurovisual Interface',964,1),(30002,'Fullerene Intercalated Sheets',964,1),
 (30464,'Metallofullerene Plating',964,1),(30466,'Electromechanical Interface Nexus',964,1),(30470,'Neurovisual Output Analyzer',964,1),(30474,'Nanowire Composites',964,1),
 (30476,'Fulleroferrocene Power Conduits',964,1),(45653,'Superconducting Gravimetric Amplifier',964,1),(93001,'Synthetic Jaguar Assembly',963,1),(93002,'Synthetic Jaguar Assembly Blueprint',105,1)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,max_production_limit,manufacturing_time_seconds,copying_time_seconds,research_me_time_seconds,research_te_time_seconds,invention_time_seconds,is_reaction) VALUES
 (691,587,1,30,6000,4800,2100,2100,63900,false),(11401,11400,1,1,120000,96000,42000,42000,0,false),(29985,29984,1,1,300000,192000,84000,84000,0,false),(93002,93001,1,0,60,0,0,0,0,false)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprint_activities(blueprint_type_id,activity,time) VALUES
 (691,'copying',4800),(691,'invention',63900),(691,'manufacturing',6000),(11401,'copying',96000),(11401,'manufacturing',120000),
 (29985,'copying',192000),(29985,'manufacturing',300000),(30752,'invention',3600),(30753,'invention',3600),(30754,'invention',3600)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
 (691,34,32000),(691,35,6000),(691,36,2500),(691,37,500),(11401,587,1),(11401,3828,38),(11401,11399,45),(11401,11478,6),
 (11401,11530,30),(11401,11536,30),(11401,11538,135),(11401,11542,750),(11401,11548,8),(11401,11551,90),(11401,11555,30),
 (29985,11478,15),(29985,29996,2),(29985,30002,8),(29985,30464,16),(29985,30466,8),(29985,30470,2),(29985,30474,21),(29985,30476,3),(29985,45653,12),(93002,11400,1)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
 (691,11401,1,0.30),(30752,29985,20,0.26),(30753,29985,10,0.21),(30754,29985,3,0.14)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity) VALUES
 (691,20172,2),(691,20424,2),(30752,20412,3),(30752,20424,3),(30753,20412,3),(30753,20424,3),(30754,20412,3),(30754,20424,3)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
 (1112,'inventionPropabilityMultiplier',0),(1113,'inventionMEModifier',0),(1114,'inventionTEModifier',0),(1124,'inventionMaxRunModifier',0)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
 (34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,1)
 ON CONFLICT DO NOTHING;
`

// seedStep6SDE installs the minimal public SDE fixture for Step 6 QA runs.
func seedStep6SDE(t *testing.T, app *Application) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), step6SDE); err != nil {
		t.Fatalf("seed Step 6 SDE fixture: %v", err)
	}
}

func step6SeedJitaPrices(t *testing.T, app *Application) {
	t.Helper()
	for id, price := range map[int64]float64{
		34: 10, 35: 20, 36: 30, 37: 40, 587: 25000, 3828: 1000, 11399: 10000, 11478: 5000,
		11530: 1000, 11536: 1000, 11538: 1000, 11542: 1000, 11548: 1000, 11551: 1000, 11555: 1000,
		20172: 1000, 20412: 2000, 20424: 3000, 34201: 5000, 29996: 5000, 30002: 5000, 30464: 5000,
		30466: 5000, 30470: 5000, 30474: 5000, 30476: 5000, 45653: 5000, 30752: 10000, 30753: 11000, 30754: 12000,
	} {
		if _, err := app.pool.Exec(context.Background(), `INSERT INTO market_station_stats(location_id,region_id,type_id,best_buy,best_sell,updated_at)
			VALUES(60003760,10000002,$1,$2,$2,now())
			ON CONFLICT(location_id,type_id) DO UPDATE SET region_id=EXCLUDED.region_id,
			best_buy=EXCLUDED.best_buy,best_sell=EXCLUDED.best_sell,updated_at=EXCLUDED.updated_at`, id, price); err != nil {
			t.Fatalf("seed Jita price for %d: %v", id, err)
		}
	}
}
func step6NewAcceptanceApp(t *testing.T) (*Application, *countingTransport, int64, int64) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedStep6SDE(t, app)
	step6SeedJitaPrices(t, app)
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

func step6Ptr(v int64) *int64 { return &v }

func step6JaguarTarget(runs, lines, decryptor, origin int64, mode string) pipeline.Target {
	t := pipeline.Target{ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401, RunsPerLine: runs, Lines: lines, ScienceMode: mode}
	if decryptor > 0 {
		t.DecryptorOverride = step6Ptr(decryptor)
	}
	if origin > 0 {
		t.OriginID = step6Ptr(origin)
	}
	return t
}

func step6TenguTarget(runs, lines, origin int64, mode string) pipeline.Target {
	t := pipeline.Target{ProductID: 29984, RecipeKind: "blueprint", RecipeID: 29985, RunsPerLine: runs, Lines: lines, ScienceMode: mode}
	if origin > 0 {
		t.OriginID = step6Ptr(origin)
	}
	return t
}

func step6Form(revision, jobID int64, action, name string, targets []pipeline.Target) url.Values {
	form := url.Values{"action": {action}, "revision": {fmt.Sprint(revision)}, "name": {name}, "mode": {"build_new"}}
	if jobID > 0 {
		form.Set("job_id", fmt.Sprint(jobID))
	}
	for _, target := range targets {
		id := ""
		if target.ID > 0 {
			id = fmt.Sprint(target.ID)
		}
		value := func(p *int64) string {
			if p == nil {
				return ""
			}
			return fmt.Sprint(*p)
		}
		for _, field := range [][2]string{
			{"target_id", id}, {"product_id", fmt.Sprint(target.ProductID)}, {"recipe_kind", target.RecipeKind},
			{"recipe_id", fmt.Sprint(target.RecipeID)}, {"runs", fmt.Sprint(target.RunsPerLine)},
			{"lines", fmt.Sprint(target.Lines)}, {"target_me", ""}, {"target_te", ""}, {"target_facility", ""},
			{"target_decryptor", value(target.DecryptorOverride)}, {"target_origin", value(target.OriginID)},
			{"target_science_mode", target.ScienceMode},
		} {
			form.Add(field[0], field[1])
		}
	}
	return form
}

func step6CreateJob(t *testing.T, app *Application, cookie *http.Cookie, userID, revision int64, name string, targets ...pipeline.Target) int64 {
	t.Helper()
	step3Send(t, app, cookie, step6Form(revision, 0, "create", name, targets), http.StatusSeeOther)
	_, jobs := step3State(t, app, userID)
	for _, job := range jobs {
		if job.Name == name {
			return job.ID
		}
	}
	t.Fatalf("created Step 6 job %q missing", name)
	return 0
}

func step6UpdateJob(t *testing.T, app *Application, cookie *http.Cookie, userID, jobID int64, name string, targets ...pipeline.Target) {
	t.Helper()
	revision, _ := step3State(t, app, userID)
	step3Send(t, app, cookie, step6Form(revision, jobID, "update", name, targets), http.StatusSeeOther)
}

func step6TargetWithID(t *testing.T, app *Application, userID, jobID int64, target pipeline.Target) pipeline.Target {
	t.Helper()
	_, jobs := step3State(t, app, userID)
	target.ID = step3Job(t, jobs, jobID).Targets[0].ID
	return target
}

func step6ScienceForProduct(t *testing.T, layout pipeline.Layout, productID int64) pipeline.ScienceRequirement {
	t.Helper()
	var found []pipeline.ScienceRequirement
	for _, req := range layout.Science {
		if req.ProductID == productID {
			found = append(found, req)
		}
	}
	if len(found) != 1 {
		t.Fatalf("science requirements for product %d = %+v, want exactly one", productID, found)
	}
	return found[0]
}

type step6WantMat struct {
	perAttempt, quantity int64
	expected             float64
}

type step6WantReq struct {
	mode, warningContains string
	originID, decryptorID int64
	runsPerCopy, copies   int64
	spare, attempts       int64
	sourceRuns            int64
	copySeconds           int64
	inventionSeconds      int64
	me, te                int64
	probability           float64
	expectedAttempts      float64
	expectedSuccesses     float64
	materials             map[int64]step6WantMat
}

func step6AssertScience(t *testing.T, layout pipeline.Layout, productID int64, w step6WantReq) pipeline.ScienceRequirement {
	t.Helper()
	req := step6ScienceForProduct(t, layout, productID)
	if w.mode != "*" && req.Mode != w.mode {
		t.Errorf("science mode = %q, want %q (%+v)", req.Mode, w.mode, req)
	}
	if w.warningContains == "" {
		if req.Warning != "" {
			t.Errorf("unexpected science warning %q", req.Warning)
		}
	} else if !strings.Contains(req.Warning, w.warningContains) {
		t.Errorf("science warning = %q, want it to contain %q", req.Warning, w.warningContains)
	}
	if req.OriginID != w.originID || req.DecryptorID != w.decryptorID ||
		req.RunsPerCopy != w.runsPerCopy || req.RequiredCopies != w.copies ||
		req.SpareRuns != w.spare || req.Attempts != w.attempts ||
		req.SourceRuns != w.sourceRuns || req.CopySeconds != w.copySeconds ||
		req.InventionSeconds != w.inventionSeconds ||
		(w.me >= 0 && req.ME != w.me) || (w.te >= 0 && req.TE != w.te) {
		t.Errorf("science requirement = %+v, want %+v", req, w)
	}
	for label, got := range map[string][2]float64{
		"probability":        {req.Probability, w.probability},
		"expected attempts":  {req.ExpectedAttempts, w.expectedAttempts},
		"expected successes": {req.ExpectedSuccesses, w.expectedSuccesses},
	} {
		if math.IsNaN(got[0]) || math.IsInf(got[0], 0) || math.Abs(got[0]-got[1]) > 1e-6*math.Max(1, math.Abs(got[1])) {
			t.Errorf("science %s = %.9f, want %.9f", label, got[0], got[1])
		}
	}
	if len(req.Materials) != len(w.materials) {
		t.Fatalf("science materials = %+v, want %v", req.Materials, w.materials)
	}
	for typeID, want := range w.materials {
		var got []pipeline.ScienceMaterial
		for _, material := range req.Materials {
			if material.TypeID == typeID {
				got = append(got, material)
			}
		}
		if len(got) != 1 || got[0].PerAttempt != want.perAttempt || got[0].Quantity != want.quantity ||
			math.Abs(got[0].Expected-want.expected) > 1e-6*math.Max(1, math.Abs(want.expected)) {
			t.Errorf("science material %d = %+v, want %+v", typeID, got, want)
		}
	}
	return req
}

func step6ScienceEdges(layout pipeline.Layout) []pipeline.Edge {
	var out []pipeline.Edge
	for _, edge := range layout.Edges {
		if edge.Science {
			out = append(out, edge)
		}
	}
	return out
}

func step6ScienceText(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<section class="pipeline-science"`)
	if i < 0 {
		t.Fatal("science section missing")
	}
	block, _, ok := strings.Cut(body[i:], "</section>")
	if !ok {
		t.Fatal("unterminated science section")
	}
	return step3Text(block)
}

func step6WantText(t *testing.T, label, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("%s missing %q in %q", label, want, text)
		}
	}
}

func step6RejectText(t *testing.T, label, text string, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Fatalf("%s unexpectedly contains %q in %q", label, bad, text)
		}
	}
}

func step6CheckBreakdownScience(t *testing.T, app *Application, cookie *http.Cookie, jobID int64, wants ...string) string {
	t.Helper()
	text := step6ScienceText(t, step3JobView(t, app, cookie, jobID, "breakdown"))
	step6WantText(t, "breakdown science", text, wants...)
	return text
}

func step6PlanInventionTable(t *testing.T, plan string) string {
	t.Helper()
	if strings.Contains(plan, `<section class="pipeline-science"`) ||
		strings.Contains(plan, `class="mk-table pipeline-science-inputs"`) {
		t.Fatal("Plan repeated the Breakdown science estimate list")
	}
	const marker = `<table class="mk-table pipeline-lines pipeline-invention-ops"`
	i := strings.Index(plan, marker)
	if i < 0 {
		t.Fatal("Plan invention operations table missing")
	}
	block, _, ok := strings.Cut(plan[i:], "</table>")
	if !ok {
		t.Fatal("unterminated Plan invention operations table")
	}
	return block
}

func step6CheckPlanInventionOp(t *testing.T, app *Application, cookie *http.Cookie, jobID int64, name, opKey string, wants ...string) string {
	t.Helper()
	plan := step3JobView(t, app, cookie, jobID, "plan")
	table := step6PlanInventionTable(t, plan)
	for _, raw := range []string{
		`name="action" value="invention_status"`,
		`name="operation_key" value="` + opKey + `"`,
		fmt.Sprintf(`action="/industry/pipelines/?job=%d&amp;view=plan"`, jobID),
		`value="started" aria-label="Start ` + name + `"`,
		`value="finished" aria-label="Finish ` + name + `"`,
		fmt.Sprintf(`href="/industry/pipelines/?job=%d&amp;view=breakdown#pipeline-science">Science estimates and copy details in Breakdown</a>`, jobID),
	} {
		if !strings.Contains(plan, raw) {
			t.Fatalf("Plan invention operation %q missing %q", name, raw)
		}
	}
	text := step3Text(table)
	step6WantText(t, "Plan invention operation", text, wants...)
	return table
}

func step6CheckPlanCopyOnly(t *testing.T, app *Application, cookie *http.Cookie, jobID int64, name string, unwanted ...string) string {
	t.Helper()
	plan := step3JobView(t, app, cookie, jobID, "plan")
	table := step6PlanInventionTable(t, plan)
	for _, raw := range []string{
		`class="pipeline-line pipeline-invention-copy"`,
		`data-pipeline-line-state="existing"`,
	} {
		if !strings.Contains(table, raw) {
			t.Fatalf("Plan copy-only row %q missing %q in %s", name, raw, table)
		}
	}
	for _, raw := range []string{`invention_status`, `name="status"`} {
		if strings.Contains(table, raw) {
			t.Fatalf("Plan copy-only row %q carries manual operation %q: %s", name, raw, table)
		}
	}
	if !strings.Contains(plan, fmt.Sprintf(`href="/industry/pipelines/?job=%d&amp;view=breakdown#pipeline-science">Science estimates and copy details in Breakdown</a>`, jobID)) {
		t.Fatalf("Plan copy-only view for %q missing Breakdown science link", name)
	}
	text := step3Text(table)
	step6WantText(t, "Plan copy-only row", text, "Invention", "copies on hand", name, "Nothing is invented", "Copies on hand", "Change this")
	step6RejectText(t, "Plan copy-only row", text, unwanted...)
	return table
}

type step6Purchase struct {
	Name, Quantity, Science, PerAttempt, Average, Unit, Total string
}

var (
	step6PurchaseNum      = regexp.MustCompile(`(?s)<span class="pipeline-purchase-num[^"]*"[^>]*>(.*?)</span>`)
	step6PurchaseEstimate = regexp.MustCompile(`(?s)<p class="pipeline-purchase-estimate">(.*?)</p>`)
)

func step6PurchaseTableRows(t *testing.T, panel string) []step6Purchase {
	t.Helper()
	const marker = `data-pipeline-purchase-type="`
	var rows []step6Purchase
	rest := panel
	for {
		index := strings.Index(rest, marker)
		if index < 0 {
			return rows
		}
		after := rest[index+len(marker):]
		block := after
		if next := strings.Index(after, marker); next >= 0 {
			block = after[:next]
			rest = after[next:]
		} else {
			rest = ""
		}
		name := step10PurchaseLineName(block)
		netText, ok := step10PurchaseCell(block, "net")
		if !ok {
			t.Fatalf("Purchase row %q net cell missing", name)
		}
		unit, ok := step10PurchaseCell(block, "unit")
		if !ok {
			t.Fatalf("Purchase row %q unit cell missing", name)
		}
		total, ok := step10PurchaseCell(block, "total")
		if !ok {
			t.Fatalf("Purchase row %q total cell missing", name)
		}
		quantity := "—"
		if fields := strings.Fields(netText); len(fields) > 0 {
			quantity = fields[0]
		}
		science := "—"
		if _, after, ok := strings.Cut(netText, "of which "); ok {
			if fields := strings.Fields(after); len(fields) > 0 {
				science = fields[0]
			}
		}
		perAttempt, average := "—", "—"
		if match := step6PurchaseEstimate.FindStringSubmatch(block); len(match) == 2 {
			text := strings.TrimSpace(step3Text(match[1]))
			if before, after, ok := strings.Cut(text, " per attempt"); ok {
				if fields := strings.Fields(before); len(fields) > 0 {
					perAttempt = fields[len(fields)-1]
				}
				after = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), "·"))
				if avg, _, ok := strings.Cut(after, " average"); ok {
					average = strings.TrimSpace(avg)
				}
			}
		}
		if name == "" {
			t.Fatalf("Purchase row name missing: %s", block)
		}
		rows = append(rows, step6Purchase{
			Name: html.UnescapeString(name), Quantity: quantity, Science: science,
			PerAttempt: perAttempt, Average: average, Unit: unit, Total: total,
		})
	}
}

func step6PurchaseRows(t *testing.T, body string) []step6Purchase {
	t.Helper()
	_, panel, ok := strings.Cut(body, `id="pipeline-purchase"`)
	if !ok {
		t.Fatal("Purchase view missing")
	}
	if end := strings.Index(panel, "</section>"); end >= 0 {
		panel = panel[:end]
	}
	if strings.Contains(panel, `data-pipeline-purchase-type="`) {
		return step6PurchaseTableRows(t, panel)
	}
	var rows []step6Purchase
	rest := panel
	for {
		marker := strings.Index(rest, `class="pipeline-purchase-item"`)
		if marker < 0 {
			return rows
		}
		start := strings.LastIndex(rest[:marker], "<details")
		if start < 0 {
			t.Fatal("Purchase item has no enclosing details")
		}
		block := rest[start:]
		end := strings.Index(block, "</details>")
		if end < 0 {
			t.Fatal("unterminated Purchase item")
		}
		block = block[:end]
		rest = rest[start+end+len("</details>"):]
		_, summary, ok := strings.Cut(block, `<summary class="pipeline-purchase-row"`)
		if !ok {
			t.Fatal("Purchase summary missing")
		}
		_, summary, ok = strings.Cut(summary, ">")
		if !ok {
			t.Fatal("Purchase summary malformed")
		}
		summary, _, ok = strings.Cut(summary, "</summary>")
		if !ok {
			t.Fatal("Purchase summary unterminated")
		}
		name := ""
		if _, after, ok := strings.Cut(summary, `<span class="pipeline-line-name">`); ok {
			name, _, _ = strings.Cut(after, "</span>")
			name = strings.TrimSpace(step3Text(name))
		}
		spans := step6PurchaseNum.FindAllStringSubmatch(summary, -1)
		if len(spans) < 6 {
			t.Fatalf("Purchase item %q numeric spans = %d, want at least 6", name, len(spans))
		}
		values := make([]string, len(spans))
		for i, match := range spans {
			values[i] = strings.TrimSpace(step3Text(match[1]))
		}
		netText := values[3]
		fields := strings.Fields(netText)
		quantity := "—"
		if len(fields) > 0 {
			quantity = fields[0]
		}
		science := "—"
		if _, after, ok := strings.Cut(netText, "of which "); ok {
			if f := strings.Fields(after); len(f) > 0 {
				science = f[0]
			}
		}
		perAttempt, average := "—", "—"
		if match := step6PurchaseEstimate.FindStringSubmatch(block); len(match) == 2 {
			text := strings.TrimSpace(step3Text(match[1]))
			if before, after, ok := strings.Cut(text, " per attempt"); ok {
				if f := strings.Fields(before); len(f) > 0 {
					perAttempt = f[len(f)-1]
				}
				after = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), "·"))
				if avg, _, ok := strings.Cut(after, " average"); ok {
					average = strings.TrimSpace(avg)
				}
			}
		}
		rows = append(rows, step6Purchase{
			Name: html.UnescapeString(name), Quantity: quantity, Science: science,
			PerAttempt: perAttempt, Average: average, Unit: values[4], Total: values[5],
		})
	}
}

func step6CheckPurchase(t *testing.T, rows []step6Purchase, name, quantity, science, perAttempt, average, unit, total string) {
	t.Helper()
	var found []step6Purchase
	for _, row := range rows {
		if row.Name == name {
			found = append(found, row)
		}
	}
	if len(found) != 1 {
		t.Fatalf("Purchase rows for %q = %+v, want one", name, found)
	}
	got := found[0]
	if got.Quantity != quantity || got.Science != science || got.PerAttempt != perAttempt ||
		got.Average != average || got.Unit != unit || got.Total != total {
		t.Fatalf("Purchase row %q = %+v, want qty=%s science=%s per=%s avg=%s unit=%s total=%s",
			name, got, quantity, science, perAttempt, average, unit, total)
	}
}

func step6RejectPurchase(t *testing.T, rows []step6Purchase, names ...string) {
	t.Helper()
	for _, name := range names {
		for _, row := range rows {
			if row.Name == name {
				t.Fatalf("unexpected Purchase row %q", name)
			}
		}
	}
}

func TestPipelineStep6JaguarAutoAndAccelerantParallel(t *testing.T) {
	app, transport, ownerID, otherID := step6NewAcceptanceApp(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	otherCookie := sessionCookie(t, app, otherID, 0, "")

	// Auto unique origin: 30%, ME 2 / TE 4, one run per copy, four attempts,
	// eight of each datacore and 6.67 expected of each.
	rev, _ := step3State(t, app, ownerID)
	jobID := step6CreateJob(t, app, cookie, ownerID, rev, "Step6 Jaguar", step6JaguarTarget(1, 1, 0, 0, ""))
	layout := step5Layout(t, app, ownerID, jobID)
	step6AssertScience(t, layout, 11400, step6WantReq{
		mode: "invent", originID: 691, runsPerCopy: 1, copies: 1, attempts: 4,
		sourceRuns: 4, inventionSeconds: 4 * 63900, me: 2, te: 4,
		probability: .30, expectedAttempts: 1 / .30, expectedSuccesses: 1.20,
		materials: map[int64]step6WantMat{
			20172: {2, 8, 2 * (1 / .30)},
			20424: {2, 8, 2 * (1 / .30)},
		},
	})
	edges := step6ScienceEdges(layout)
	if len(edges) != 2 {
		t.Fatalf("science edges = %+v, want 2", edges)
	}
	for _, edge := range edges {
		if edge.ProducerKey != "" || edge.DestinationID != 0 || edge.ConsumerKey == "" {
			t.Fatalf("science edge = %+v", edge)
		}
	}
	for _, row := range layout.Rows {
		if row.TypeID == 691 {
			t.Fatalf("source blueprint appeared in Rows: %+v", row)
		}
	}
	step6CheckBreakdownScience(t, app, cookie, jobID, "Jaguar", "Rifter Blueprint",
		"Datacore - Minmatar Starship Engineering", "Datacore - Mechanical Engineering",
		"4 attempts", "1 × 1 runs", "30%", "3.33", "1.20", "6.67", "255600 s inventing", "ME 2 · TE 4")
	step6CheckPlanInventionOp(t, app, cookie, jobID, "Jaguar",
		"invention:v1;product=11400;recipe=11401;origin=691;decryptor=0;mode=invent",
		"Invention", "1 operation", "Jaguar", "4 attempts", "1 copy", "1 run", "2 d 23 h", "Not started",
		"Invent", "Blueprint Jaguar Blueprint", "Source Rifter Blueprint", "Chance 30% per attempt",
		"3.33 expected attempts", "1.20 expected copies", "Invented copy ME 2 · TE 4", "Source copies 4",
		"Inputs: 8 Datacore - Minmatar Starship Engineering, 8 Datacore - Mechanical Engineering")
	breakdown := step3JobView(t, app, cookie, jobID, "breakdown")
	if !strings.Contains(breakdown, `id="pipeline-source-20172"`) || strings.Contains(breakdown, `id="pipeline-source-691"`) {
		t.Fatal("Breakdown source rows are wrong for science consumables/source blueprint")
	}
	purchase := step3JobView(t, app, cookie, jobID, "purchase")
	step6WantText(t, "Purchase", step3Text(purchase), "Jita IV-4 best sell", "Gross total (includes stock)", "Remaining spend")
	rows := step6PurchaseRows(t, purchase)
	step6CheckPurchase(t, rows, "Datacore - Minmatar Starship Engineering", "8", "8", "2", "6.67", "1,000.00 ISK", "8,000.00 ISK")
	step6CheckPurchase(t, rows, "Datacore - Mechanical Engineering", "8", "8", "2", "6.67", "3,000.00 ISK", "24,000.00 ISK")
	step6CheckPurchase(t, rows, "Rifter", "1", "—", "—", "—", "25,000.00 ISK", "25,000.00 ISK")
	step6WantText(t, "Jaguar base purchase total", step3Text(purchase), "Gross total (includes stock)", "Remaining spend", "1,630,000.00 ISK")
	step6RejectPurchase(t, rows, "Rifter Blueprint")

	// Ownership: signed-out, other account and foreign update.
	path := fmt.Sprintf("/industry/pipelines/?job=%d", jobID)
	if code, body, _ := doReq(t, app, http.MethodGet, path, nil); code != http.StatusSeeOther || strings.Contains(body, "Rifter Blueprint") {
		t.Fatalf("signed-out Plan read: status %d", code)
	}
	if code, body := getPage(t, app, otherCookie, path+"&view=purchase"); code != http.StatusNotFound || strings.Contains(body, "Rifter Blueprint") {
		t.Fatalf("foreign Purchase read: status %d", code)
	}
	_, jobs := step3State(t, app, ownerID)
	owned := step3Job(t, jobs, jobID)
	otherRev, _ := step3State(t, app, otherID)
	step3Send(t, app, otherCookie, step6Form(otherRev, jobID, "update", "Hijacked", []pipeline.Target{{
		ID: owned.Targets[0].ID, ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
		RunsPerLine: 1, Lines: 1, ScienceMode: "existing",
	}}), http.StatusBadRequest)
	if _, jobs = step3State(t, app, ownerID); step3Job(t, jobs, jobID).Name != "Step6 Jaguar" {
		t.Fatal("foreign update changed the owner's job")
	}

	// Accelerant 34201: 36%, ME 4 / TE 14, two runs per copy. Two simultaneous
	// one-run lines need two copies and six attempts, not one shared copy.
	target := owned.Targets[0]
	target.RunsPerLine, target.Lines = 1, 2
	target.DecryptorOverride = step6Ptr(34201)
	target.ScienceMode = "invent"
	step6UpdateJob(t, app, cookie, ownerID, jobID, "Step6 Jaguar", target)
	layout = step5Layout(t, app, ownerID, jobID)
	step6AssertScience(t, layout, 11400, step6WantReq{
		mode: "invent", originID: 691, decryptorID: 34201, runsPerCopy: 2, copies: 2,
		spare: 2, attempts: 6, sourceRuns: 6, inventionSeconds: 6 * 63900, me: 4, te: 14,
		probability: .36, expectedAttempts: 2 / .36, expectedSuccesses: 2.16,
		materials: map[int64]step6WantMat{
			20172: {2, 12, 2 * (2 / .36)},
			20424: {2, 12, 2 * (2 / .36)},
			34201: {1, 6, 2 / .36},
		},
	})
	if len(step6ScienceEdges(layout)) != 3 || len(layout.Lines) != 2 {
		t.Fatalf("Accelerant edges/lines = %d/%d, want 3/2", len(step6ScienceEdges(layout)), len(layout.Lines))
	}
	for _, line := range layout.Lines {
		if line.ProductID == 11400 && line.Runs != 1 {
			t.Fatalf("Accelerant line changed: %+v", line)
		}
	}
	step6CheckBreakdownScience(t, app, cookie, jobID, "Jaguar", "Accelerant Decryptor",
		"6 attempts", "2 × 2 runs", "36%", "5.56", "2.16", "12", "6", "383400 s inventing", "ME 4 · TE 14")
	step6CheckPlanInventionOp(t, app, cookie, jobID, "Jaguar",
		"invention:v1;product=11400;recipe=11401;origin=691;decryptor=34201;mode=invent",
		"Invention", "1 operation", "Jaguar", "6 attempts", "2 copies", "2 runs", "4 d 10 h", "Not started",
		"Invent", "Blueprint Jaguar Blueprint", "Source Rifter Blueprint", "Decryptor Accelerant Decryptor",
		"Chance 36% per attempt", "5.56 expected attempts", "2.16 expected copies",
		"Invented copy ME 4 · TE 14", "Source copies 6",
		"Inputs: 12 Datacore - Minmatar Starship Engineering, 12 Datacore - Mechanical Engineering, 6 Accelerant Decryptor")
	purchase = step3JobView(t, app, cookie, jobID, "purchase")
	rows = step6PurchaseRows(t, purchase)
	step6CheckPurchase(t, rows, "Datacore - Minmatar Starship Engineering", "12", "12", "2", "11.11", "1,000.00 ISK", "12,000.00 ISK")
	step6CheckPurchase(t, rows, "Datacore - Mechanical Engineering", "12", "12", "2", "11.11", "3,000.00 ISK", "36,000.00 ISK")
	step6CheckPurchase(t, rows, "Accelerant Decryptor", "6", "6", "1", "5.56", "5,000.00 ISK", "30,000.00 ISK")
	step6RejectPurchase(t, rows, "Rifter Blueprint")

	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("Step 6 Jaguar pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep6TenguOriginsOptOutAndMissingData(t *testing.T) {
	app, transport, ownerID, _ := step6NewAcceptanceApp(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")

	rev, _ := step3State(t, app, ownerID)
	jobID := step6CreateJob(t, app, cookie, ownerID, rev, "Step6 Tengu", step6TenguTarget(1, 1, 0, ""))
	layout := step5Layout(t, app, ownerID, jobID)
	// Multi-origin auto is unresolved: no mode assertion, no estimates or
	// imaginary consumables; only the warning and the normal manufacturing.
	req := step6AssertScience(t, layout, 29984, step6WantReq{mode: "*", warningContains: "Multiple invention origins", materials: map[int64]step6WantMat{}})
	if len(step6ScienceEdges(layout)) != 0 {
		t.Fatalf("unresolved science edges = %+v", step6ScienceEdges(layout))
	}
	for _, row := range layout.Rows {
		switch row.TypeID {
		case 20412, 20424, 30752, 30753, 30754:
			t.Fatalf("unresolved Tengu invented row: %+v", row)
		}
	}
	step6CheckBreakdownScience(t, app, cookie, jobID, "Tengu", req.Warning)
	unresolvedPlan := step6CheckPlanInventionOp(t, app, cookie, jobID, "Tengu",
		"invention:v1;product=29984;recipe=29985;origin=0;decryptor=0;mode=",
		"Invention", "1 operation", "Tengu", "Unavailable", "Not started",
		"Relic not selected", "No decryptor", "Warning: Multiple invention origins require selection.")
	step6RejectText(t, "unresolved Plan invention", step3Text(unresolvedPlan),
		"Datacore - Plasma Physics", "Datacore - Mechanical Engineering", "Inputs:")
	rows := step6PurchaseRows(t, step3JobView(t, app, cookie, jobID, "purchase"))
	step6RejectPurchase(t, rows, "Datacore - Plasma Physics", "Datacore - Mechanical Engineering",
		"Intact Hull Section", "Malfunctioning Hull Section", "Wrecked Hull Section")

	// Intact 30752: 20 runs at .26, one copy, four attempts, four relics.
	step6UpdateJob(t, app, cookie, ownerID, jobID, "Step6 Tengu", step6TargetWithID(t, app, ownerID, jobID, step6TenguTarget(1, 1, 30752, "invent")))
	layout = step5Layout(t, app, ownerID, jobID)
	step6AssertScience(t, layout, 29984, step6WantReq{
		mode: "invent", originID: 30752, runsPerCopy: 20, copies: 1, spare: 19, attempts: 4,
		inventionSeconds: 4 * 3600, me: 2, te: 4,
		probability: .26, expectedAttempts: 1 / .26, expectedSuccesses: 1.04,
		materials: map[int64]step6WantMat{
			20412: {3, 12, 3 * (1 / .26)},
			20424: {3, 12, 3 * (1 / .26)},
			30752: {1, 4, 1 / .26},
		},
	})
	step6CheckBreakdownScience(t, app, cookie, jobID, "Tengu", "Intact Hull Section",
		"4 attempts", "1 × 20 runs", "26%", "3.85", "1.04", "11.54", "14400 s inventing")
	step6CheckPlanInventionOp(t, app, cookie, jobID, "Tengu",
		"invention:v1;product=29984;recipe=29985;origin=30752;decryptor=0;mode=invent",
		"Invention", "1 operation", "Tengu", "4 attempts", "1 copy", "20 runs", "4 h", "Not started",
		"Invent", "Blueprint Tengu Blueprint", "Relic Intact Hull Section", "Chance 26% per attempt",
		"3.85 expected attempts", "1.04 expected copies", "Invented copy ME 2 · TE 4",
		"Inputs: 12 Datacore - Plasma Physics, 12 Datacore - Mechanical Engineering, 4 Intact Hull Section")
	rows = step6PurchaseRows(t, step3JobView(t, app, cookie, jobID, "purchase"))
	step6CheckPurchase(t, rows, "Intact Hull Section", "4", "4", "1", "3.85", "10,000.00 ISK", "40,000.00 ISK")
	step6CheckPurchase(t, rows, "Datacore - Plasma Physics", "12", "12", "3", "11.54", "2,000.00 ISK", "24,000.00 ISK")
	step6CheckPurchase(t, rows, "Datacore - Mechanical Engineering", "12", "12", "3", "11.54", "3,000.00 ISK", "36,000.00 ISK")
	step6RejectPurchase(t, rows, "Malfunctioning Hull Section", "Wrecked Hull Section")

	// Wrecked 30754: 3 runs at .14, eight attempts, eight relics, new purchases.
	step6UpdateJob(t, app, cookie, ownerID, jobID, "Step6 Tengu", step6TargetWithID(t, app, ownerID, jobID, step6TenguTarget(1, 1, 30754, "invent")))
	layout = step5Layout(t, app, ownerID, jobID)
	step6AssertScience(t, layout, 29984, step6WantReq{
		mode: "invent", originID: 30754, runsPerCopy: 3, copies: 1, spare: 2, attempts: 8,
		inventionSeconds: 8 * 3600, me: 2, te: 4,
		probability: .14, expectedAttempts: 1 / .14, expectedSuccesses: 1.12,
		materials: map[int64]step6WantMat{
			20412: {3, 24, 3 * (1 / .14)},
			20424: {3, 24, 3 * (1 / .14)},
			30754: {1, 8, 1 / .14},
		},
	})
	step6CheckBreakdownScience(t, app, cookie, jobID, "Tengu", "Wrecked Hull Section",
		"8 attempts", "1 × 3 runs", "14%", "7.14", "1.12", "21.43", "28800 s inventing")
	wreckedPlan := step6CheckPlanInventionOp(t, app, cookie, jobID, "Tengu",
		"invention:v1;product=29984;recipe=29985;origin=30754;decryptor=0;mode=invent",
		"Invention", "1 operation", "Tengu", "8 attempts", "1 copy", "3 runs", "8 h", "Not started",
		"Invent", "Blueprint Tengu Blueprint", "Relic Wrecked Hull Section", "Chance 14% per attempt",
		"7.14 expected attempts", "1.12 expected copies", "Invented copy ME 2 · TE 4",
		"Inputs: 24 Datacore - Plasma Physics, 24 Datacore - Mechanical Engineering, 8 Wrecked Hull Section")
	step6RejectText(t, "Wrecked Plan invention", step3Text(wreckedPlan), "Intact Hull Section")
	rows = step6PurchaseRows(t, step3JobView(t, app, cookie, jobID, "purchase"))
	step6CheckPurchase(t, rows, "Wrecked Hull Section", "8", "8", "1", "7.14", "12,000.00 ISK", "96,000.00 ISK")
	step6CheckPurchase(t, rows, "Datacore - Plasma Physics", "24", "24", "3", "21.43", "2,000.00 ISK", "48,000.00 ISK")
	step6CheckPurchase(t, rows, "Datacore - Mechanical Engineering", "24", "24", "3", "21.43", "3,000.00 ISK", "72,000.00 ISK")
	step6RejectPurchase(t, rows, "Intact Hull Section", "Malfunctioning Hull Section")

	// Copying a relic source is rejected without changing the saved target.
	rev, _ = step3State(t, app, ownerID)
	target := step6TargetWithID(t, app, ownerID, jobID, step6TenguTarget(1, 1, 30752, "copy"))
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", step6Form(rev, jobID, "update", "Step6 Tengu", []pipeline.Target{target})); code != http.StatusBadRequest {
		t.Fatalf("relic copy mode: status %d body %s", code, body)
	}
	_, jobs := step3State(t, app, ownerID)
	if got := step3Job(t, jobs, jobID).Targets[0]; got.OriginID == nil || *got.OriginID != 30754 || got.ScienceMode != "invent" {
		t.Fatalf("rejected relic copy changed target: %+v", got)
	}

	// Existing output BPC: no attempts, no consumables, one-run line intact.
	step6UpdateJob(t, app, cookie, ownerID, jobID, "Step6 Tengu", step6TargetWithID(t, app, ownerID, jobID, step6TenguTarget(1, 1, 30754, "existing")))
	layout = step5Layout(t, app, ownerID, jobID)
	step6AssertScience(t, layout, 29984, step6WantReq{
		mode: "existing", originID: 30754, me: 0, te: 0,
		materials: map[int64]step6WantMat{},
	})
	if len(step6ScienceEdges(layout)) != 0 {
		t.Fatalf("existing science edges = %+v", step6ScienceEdges(layout))
	}
	var tenguLines int
	for _, line := range layout.Lines {
		if line.ProductID == 29984 {
			tenguLines++
			if line.Runs != 1 || line.Output != 1 {
				t.Fatalf("existing one-run Tengu line changed: %+v", line)
			}
		}
	}
	if tenguLines != 1 {
		t.Fatalf("existing one-run Tengu lines = %d", tenguLines)
	}
	existingScience := step6CheckBreakdownScience(t, app, cookie, jobID, "Tengu", "Copies on hand", "Nothing is invented")
	step6RejectText(t, "Tengu existing Breakdown science", existingScience,
		"Datacore - Plasma Physics", "Datacore - Mechanical Engineering", "Wrecked Hull Section")
	step6CheckPlanCopyOnly(t, app, cookie, jobID, "Tengu",
		"Datacore - Plasma Physics", "Datacore - Mechanical Engineering", "Wrecked Hull Section")
	rows = step6PurchaseRows(t, step3JobView(t, app, cookie, jobID, "purchase"))
	step6RejectPurchase(t, rows, "Datacore - Plasma Physics", "Datacore - Mechanical Engineering", "Wrecked Hull Section", "Intact Hull Section")

	// Missing invention materials warn and suppress imaginary purchases.
	if _, err := app.pool.Exec(context.Background(), `DELETE FROM sde_invention_materials WHERE blueprint_type_id=30754`); err != nil {
		t.Fatal(err)
	}
	step6UpdateJob(t, app, cookie, ownerID, jobID, "Step6 Tengu", step6TargetWithID(t, app, ownerID, jobID, step6TenguTarget(1, 1, 30754, "invent")))
	layout = step5Layout(t, app, ownerID, jobID)
	req = step6AssertScience(t, layout, 29984, step6WantReq{
		mode: "*", originID: 30754, warningContains: "unavailable", me: -1, te: -1,
		materials: map[int64]step6WantMat{},
	})
	if len(step6ScienceEdges(layout)) != 0 {
		t.Fatalf("missing materials created science edges: %+v", step6ScienceEdges(layout))
	}
	for _, row := range layout.Rows {
		switch row.TypeID {
		case 20412, 20424, 30754:
			t.Fatalf("missing materials created imaginary row: %+v", row)
		}
	}
	step6CheckBreakdownScience(t, app, cookie, jobID, "Tengu", req.Warning)
	missingPlan := step6CheckPlanInventionOp(t, app, cookie, jobID, "Tengu",
		"invention:v1;product=29984;recipe=29985;origin=30754;decryptor=0;mode=invent",
		"Invention", "1 operation", "Tengu", "Unavailable", "Not started",
		"Invent", "Blueprint Tengu Blueprint", "Relic Wrecked Hull Section",
		"Warning: Invention materials are unavailable.")
	step6RejectText(t, "missing materials Plan invention", step3Text(missingPlan),
		"Datacore - Plasma Physics", "Datacore - Mechanical Engineering", "Inputs:")
	rows = step6PurchaseRows(t, step3JobView(t, app, cookie, jobID, "purchase"))
	step6RejectPurchase(t, rows, "Datacore - Plasma Physics", "Datacore - Mechanical Engineering", "Wrecked Hull Section", "Type #1")

	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("Step 6 Tengu pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep6CopySourceExistingOverrideAndNoBlueprintDoubleCount(t *testing.T) {
	app, transport, ownerID, _ := step6NewAcceptanceApp(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")

	// Copy source mode: four source copies at 4800 s each, then four attempts;
	// the source blueprint is reported by numeric fields, not bought as a row.
	rev, _ := step3State(t, app, ownerID)
	jobID := step6CreateJob(t, app, cookie, ownerID, rev, "Step6 Jaguar copy", step6JaguarTarget(1, 1, 0, 0, "copy"))
	layout := step5Layout(t, app, ownerID, jobID)
	step6AssertScience(t, layout, 11400, step6WantReq{
		mode: "copy", originID: 691, runsPerCopy: 1, copies: 1, attempts: 4, sourceRuns: 4,
		copySeconds: 4 * 4800, inventionSeconds: 4 * 63900, me: 2, te: 4,
		probability: .30, expectedAttempts: 1 / .30, expectedSuccesses: 1.20,
		materials: map[int64]step6WantMat{
			20172: {2, 8, 2 * (1 / .30)},
			20424: {2, 8, 2 * (1 / .30)},
		},
	})
	for _, row := range layout.Rows {
		if row.TypeID == 691 {
			t.Fatalf("source blueprint appeared in Rows: %+v", row)
		}
	}
	for _, edge := range layout.Edges {
		if edge.ProductID == 691 {
			t.Fatalf("source blueprint appeared in Edges: %+v", edge)
		}
	}
	step6CheckBreakdownScience(t, app, cookie, jobID, "Jaguar", "Rifter Blueprint",
		"4 attempts", "1 × 1 runs", "30%", "6.67", "8", "19200 s copying", "255600 s inventing")
	step6CheckPlanInventionOp(t, app, cookie, jobID, "Jaguar",
		"invention:v1;product=11400;recipe=11401;origin=691;decryptor=0;mode=copy",
		"Invention", "1 operation", "Jaguar", "4 attempts", "1 copy", "1 run",
		"2 d 23 h inventing + 5 h 20 m copying", "Not started",
		"Copy source then invent", "Blueprint Jaguar Blueprint", "Source Rifter Blueprint",
		"Chance 30% per attempt", "3.33 expected attempts", "1.20 expected copies",
		"Invented copy ME 2 · TE 4", "Source copies 4",
		"Inputs: 8 Datacore - Minmatar Starship Engineering, 8 Datacore - Mechanical Engineering")
	breakdown := step3JobView(t, app, cookie, jobID, "breakdown")
	if strings.Contains(breakdown, `id="pipeline-source-691"`) || !strings.Contains(breakdown, `id="pipeline-source-20172"`) {
		t.Fatal("Breakdown double-counted source blueprint 691 or missed datacore row")
	}
	purchase := step3JobView(t, app, cookie, jobID, "purchase")
	rows := step6PurchaseRows(t, purchase)
	step6CheckPurchase(t, rows, "Datacore - Minmatar Starship Engineering", "8", "8", "2", "6.67", "1,000.00 ISK", "8,000.00 ISK")
	step6CheckPurchase(t, rows, "Datacore - Mechanical Engineering", "8", "8", "2", "6.67", "3,000.00 ISK", "24,000.00 ISK")
	step6CheckPurchase(t, rows, "Rifter", "1", "—", "—", "—", "25,000.00 ISK", "25,000.00 ISK")
	step6WantText(t, "Jaguar base purchase total", step3Text(purchase), "Gross total (includes stock)", "Remaining spend", "1,630,000.00 ISK")
	step6RejectPurchase(t, rows, "Rifter Blueprint")

	// Non-inventable Rifter target gets no science section or requirements.
	rev, _ = step3State(t, app, ownerID)
	rifterID := step6CreateJob(t, app, cookie, ownerID, rev, "Step6 Rifter plain", pipeline.Target{
		ProductID: 587, RecipeKind: "blueprint", RecipeID: 691, RunsPerLine: 1, Lines: 1,
	})
	rifterLayout := step5Layout(t, app, ownerID, rifterID)
	if len(rifterLayout.Science) != 0 || len(step6ScienceEdges(rifterLayout)) != 0 {
		t.Fatalf("non-inventable Rifter gained science: %+v", rifterLayout.Science)
	}
	rifterPlan := step3JobView(t, app, cookie, rifterID, "plan")
	if strings.Contains(rifterPlan, `<section class="pipeline-science"`) || strings.Contains(rifterPlan, `pipeline-invention-ops`) || !strings.Contains(rifterPlan, `data-target-inventable="false"`) {
		t.Fatal("non-inventable Rifter rendered science or lost its editor marker")
	}

	// Existing output BPC for the Jaguar target: no invention consumables and
	// the one-run line remains one run with one output.
	step6UpdateJob(t, app, cookie, ownerID, jobID, "Step6 Jaguar copy", step6TargetWithID(t, app, ownerID, jobID, step6JaguarTarget(1, 1, 0, 0, "existing")))
	layout = step5Layout(t, app, ownerID, jobID)
	step6AssertScience(t, layout, 11400, step6WantReq{mode: "existing", originID: 691, me: 0, te: 0, materials: map[int64]step6WantMat{}})
	if len(step6ScienceEdges(layout)) != 0 || len(layout.Lines) != 1 || layout.Lines[0].Runs != 1 || layout.Lines[0].Output != 1 {
		t.Fatalf("existing Jaguar layout changed: lines=%+v edges=%+v", layout.Lines, layout.Edges)
	}
	step6RejectText(t, "Jaguar existing science", step6ScienceText(t, step3JobView(t, app, cookie, jobID, "breakdown")),
		"Datacore - Minmatar Starship Engineering", "Datacore - Mechanical Engineering", "Rifter Blueprint")
	step6CheckPlanCopyOnly(t, app, cookie, jobID, "Jaguar",
		"Datacore - Minmatar Starship Engineering", "Datacore - Mechanical Engineering", "Rifter Blueprint")
	rows = step6PurchaseRows(t, step3JobView(t, app, cookie, jobID, "purchase"))
	step6RejectPurchase(t, rows, "Datacore - Minmatar Starship Engineering", "Datacore - Mechanical Engineering", "Rifter Blueprint")

	// Breakdown override science_mode=existing on a made Jaguar intermediate
	// inside synthetic parent 93001 keeps the 1-run manufacturing step.
	rev, _ = step3State(t, app, ownerID)
	parentID := step6CreateJob(t, app, cookie, ownerID, rev, "Step6 parent", pipeline.Target{
		ProductID: 93001, RecipeKind: "blueprint", RecipeID: 93002, RunsPerLine: 1, Lines: 1,
	})
	breakdown = step3JobView(t, app, cookie, parentID, "breakdown")
	makeForm := step4HTTPSourceForm(t, breakdown, 11400)
	makeForm.Set("action", "make")
	if code, body := postForm(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", parentID), makeForm); code != http.StatusSeeOther {
		t.Fatalf("make Jaguar intermediate: status %d body %s", code, body)
	}
	layout = step5Layout(t, app, ownerID, parentID)
	step6AssertScience(t, layout, 11400, step6WantReq{
		mode: "invent", originID: 691, runsPerCopy: 1, copies: 1, attempts: 4, sourceRuns: 4,
		inventionSeconds: 4 * 63900, me: 2, te: 4,
		probability: .30, expectedAttempts: 1 / .30, expectedSuccesses: 1.20,
		materials: map[int64]step6WantMat{20172: {2, 8, 2 * (1 / .30)}, 20424: {2, 8, 2 * (1 / .30)}},
	})
	rev, _ = step3State(t, app, ownerID)
	overrideForm := url.Values{
		"action": {"override"}, "revision": {fmt.Sprint(rev)}, "job_id": {fmt.Sprint(parentID)},
		"view": {"breakdown"}, "product_id": {"11400"}, "science_mode": {"existing"},
	}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", overrideForm); code != http.StatusSeeOther {
		t.Fatalf("override science_mode existing: status %d body %s", code, body)
	}
	layout = step5Layout(t, app, ownerID, parentID)
	step6AssertScience(t, layout, 11400, step6WantReq{mode: "existing", originID: 691, me: 0, te: 0, materials: map[int64]step6WantMat{}})
	if len(step6ScienceEdges(layout)) != 0 {
		t.Fatalf("override existing left science edges: %+v", step6ScienceEdges(layout))
	}
	var madeJaguar bool
	for _, step := range layout.Steps {
		if step.ProductID == 11400 && !step.Root && step.Runs == 1 && step.Output == 1 {
			madeJaguar = true
		}
	}
	if !madeJaguar {
		t.Fatalf("override changed the made Jaguar step: %+v", layout.Steps)
	}
	step6RejectText(t, "parent override science", step6ScienceText(t, step3JobView(t, app, cookie, parentID, "breakdown")),
		"Datacore - Minmatar Starship Engineering", "Datacore - Mechanical Engineering")
	step6CheckPlanCopyOnly(t, app, cookie, parentID, "Jaguar",
		"Datacore - Minmatar Starship Engineering", "Datacore - Mechanical Engineering", "Rifter Blueprint")
	rows = step6PurchaseRows(t, step3JobView(t, app, cookie, parentID, "purchase"))
	step6RejectPurchase(t, rows, "Datacore - Minmatar Starship Engineering", "Datacore - Mechanical Engineering", "Rifter Blueprint")

	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("Step 6 copy/override pages made %d outbound ESI calls", calls)
	}
}
