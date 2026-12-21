package app

// Step 6 batch Plan HTTP regression: one actionable tr.pipeline-line per
// compatible step with one manual mark per step, no expandable slot rows or
// toggles. Suggested splits are advisory count-first text (5*10, 4*80,
// 4*80+10). Uses Step 3/4/5 HTTP/store/parser helpers, isolated embedded
// PostgreSQL and countingTransport (no ESI). Synthetic fixture: Fernite Alloy
// 320 then 330 runs need with copied max_runs 80; a final Jaguar target of
// 5 lines x 10 runs stays separate.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

const pipelineBatchSDE = `
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (92001,'Synthetic Parent',1,1),(91001,'Synthetic Parent Blueprint',1,1),
 (16656,'Fernite Alloy',428,1),(91002,'Fernite Alloy Blueprint',1,1),
 (11400,'Jaguar',324,1),(11401,'Jaguar Blueprint',1,1),
 (94001,'Raw Material',1,1)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
 (91001,92001,1,200,false),
 (91002,16656,1,100,false),
 (11401,11400,1,600,false)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
 (91001,16656,1),(91002,94001,1),(11401,94001,1)
 ON CONFLICT DO NOTHING;
`

func seedPipelineBatchSDE(t *testing.T, app *Application) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), pipelineBatchSDE); err != nil {
		t.Fatalf("seed batch SDE fixture: %v", err)
	}
}

type pipelineBatchStepRow struct {
	Name, Split, Stock, Status string
	Needed, Startable          int64
	Output, Seconds            int64
	Form                       url.Values
}

func pipelineBatchVisibleText(part string) string {
	for {
		idx := strings.Index(part, `<span class="pipeline-plan-tip-content"`)
		if idx < 0 {
			break
		}
		openEnd := strings.Index(part[idx:], ">")
		if openEnd < 0 {
			break
		}
		depth, cursor := 1, idx+openEnd+1
		for depth > 0 {
			nextOpen := strings.Index(part[cursor:], "<span")
			nextClose := strings.Index(part[cursor:], "</span>")
			if nextClose < 0 {
				return step3Text(part)
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				depth++
				cursor += nextOpen + len("<span")
				continue
			}
			depth--
			cursor += nextClose + len("</span>")
		}
		part = part[:idx] + part[cursor:]
	}
	return step3Text(part)
}

func pipelineBatchCells(row string) []string {
	parts := strings.Split(row, "<td")
	cells := make([]string, 0, len(parts)-1)
	for _, part := range parts[1:] {
		if i := strings.Index(part, ">"); i >= 0 {
			part = part[i+1:]
		}
		if i := strings.Index(part, "</td>"); i >= 0 {
			part = part[:i]
		}
		cells = append(cells, strings.TrimSpace(pipelineBatchVisibleText(part)))
	}
	return cells
}

func pipelineBatchStepRows(t *testing.T, body string) []pipelineBatchStepRow {
	t.Helper()
	var out []pipelineBatchStepRow
	rest := body
	for {
		_, after, ok := strings.Cut(rest, `<tr class="pipeline-line"`)
		if !ok {
			return out
		}
		row, tail, ok := strings.Cut(after, "</tr>")
		if !ok {
			t.Fatal("unterminated pipeline step row")
		}
		rest = tail
		name := ""
		if _, span, ok := strings.Cut(row, `<span class="pipeline-line-name">`); ok {
			raw, _, _ := strings.Cut(span, "</span>")
			name = strings.TrimSpace(step3Text(raw))
		}
		cells := pipelineBatchCells(row)
		if name == "" || len(cells) != 7 {
			t.Fatalf("step row name=%q cells=%v", name, cells)
		}
		splitFields := strings.Fields(cells[1])
		stockFields := strings.Fields(cells[2])
		timeFields := strings.Fields(cells[3])
		if len(splitFields) == 0 || len(stockFields) == 0 || len(timeFields) == 0 {
			t.Fatalf("step row %q cells = %v", name, cells)
		}
		var needed, startable int64 = -1, -1
		for i, field := range splitFields {
			if i == 0 {
				continue
			}
			switch strings.Trim(field, "·") {
			case "needed":
				value, err := strconv.ParseInt(splitFields[i-1], 10, 64)
				if err != nil {
					t.Fatalf("step row %q needed value %q: %v", name, splitFields[i-1], err)
				}
				needed = value
			case "startable":
				value, err := strconv.ParseInt(splitFields[i-1], 10, 64)
				if err != nil {
					t.Fatalf("step row %q startable value %q: %v", name, splitFields[i-1], err)
				}
				startable = value
			}
		}
		if needed < 0 || startable < 0 {
			t.Fatalf("step row %q Runs cell lacks needed/startable figures: %q", name, cells[1])
		}
		stock := stockFields[0]
		if stock != "(0/0)" {
			t.Fatalf("step row %q stock = %q, want (0/0) for this unsupplied fixture", name, stock)
		}
		seconds, err := strconv.ParseInt(timeFields[0], 10, 64)
		if err != nil {
			t.Fatalf("step row %q seconds %q: %v", name, timeFields[0], err)
		}
		status := ""
		if _, statusHTML, ok := strings.Cut(row, `pipeline-status is-`); ok {
			raw, _, _ := strings.Cut(statusHTML, `"`)
			if fields := strings.Fields(raw); len(fields) > 0 {
				status = fields[0]
			}
		}
		lineForm := row
		if k := strings.Index(row, `class="pipeline-line-form"`); k >= 0 {
			lineForm = row[k:]
			if start := strings.Index(lineForm, ">"); start >= 0 {
				lineForm = lineForm[start+1:]
			}
			if end := strings.Index(lineForm, "</form>"); end >= 0 {
				lineForm = lineForm[:end]
			}
		}
		form := url.Values{}
		for _, key := range []string{"revision", "job_id", "action", "step_key", "line_key", "signature"} {
			value := step3Hidden(lineForm, key)
			if value == "" {
				t.Fatalf("step row %q missing hidden %s", name, key)
			}
			form.Set(key, value)
		}
		if form.Get("action") != "line" || form.Get("line_key") != "step" {
			t.Fatalf("step row %q form = %v, want action=line line_key=step", name, form)
		}
		form.Set("view", "plan")
		out = append(out, pipelineBatchStepRow{
			Name: name, Split: splitFields[0], Stock: stock, Status: status,
			Needed: needed, Startable: startable, Seconds: seconds, Form: form,
		})
	}
}

func pipelineBatchFindStep(t *testing.T, rows []pipelineBatchStepRow, name string) pipelineBatchStepRow {
	t.Helper()
	for _, row := range rows {
		if row.Name == name {
			return row
		}
	}
	t.Fatalf("step row %q missing from %+v", name, rows)
	return pipelineBatchStepRow{}
}

func pipelineBatchProgress(t *testing.T, body string, finished, total, percent, running int) {
	t.Helper()
	want := fmt.Sprintf("%d / %d steps · %d%% of work", finished, total, percent)
	if running > 0 {
		want += fmt.Sprintf(" · %d running", running)
	}
	if text := step3Text(body); !strings.Contains(text, want) {
		t.Fatalf("progress %q missing in %q", want, text)
	}
}

func pipelineBatchCheckPlanShape(t *testing.T, body string) []pipelineBatchStepRow {
	t.Helper()
	if !strings.Contains(body, "<th>Runs</th>") || strings.Contains(body, "Suggested split") {
		t.Fatal("plan column header is Runs, not Suggested split")
	}
	rows := pipelineBatchStepRows(t, body)
	if len(rows) != 3 {
		t.Fatalf("plan step rows = %d, want 3: %+v", len(rows), rows)
	}
	if strings.Count(body, `class="pipeline-line-form"`) != 3 ||
		strings.Count(body, `<tr class="pipeline-line"`) != 3 {
		t.Fatalf("plan markup has extra line forms/rows: forms=%d rows=%d",
			strings.Count(body, `class="pipeline-line-form"`), strings.Count(body, `<tr class="pipeline-line"`))
	}
	for _, rejected := range []string{
		"data-pipeline-batch", "pipeline-batch-children", "pipeline-batch-toggle",
		"pipeline-batch-lines", "slot:",
	} {
		if strings.Contains(body, rejected) {
			t.Fatalf("plan still contains rejected slot/batch markup %q", rejected)
		}
	}
	stepKeys := map[string]bool{}
	signatures := map[string]bool{}
	for _, row := range rows {
		key, sig := row.Form.Get("step_key"), row.Form.Get("signature")
		if stepKeys[key] || signatures[sig] {
			t.Fatalf("duplicate step/signature in rows: %+v", rows)
		}
		stepKeys[key], signatures[sig] = true, true
	}
	return rows
}

func pipelineBatchCheckStepRows(t *testing.T, body string, layout pipeline.Layout,
	want map[string]struct {
		split           string
		output, seconds int64
		status          string
	}) []pipelineBatchStepRow {
	t.Helper()
	rows := pipelineBatchCheckPlanShape(t, body)
	stepLines := pipeline.StepProgressLines(layout.Lines)
	if len(stepLines) != 3 {
		t.Fatalf("StepProgressLines count = %d, want 3: %+v", len(stepLines), stepLines)
	}
	byStepKey := make(map[string]pipeline.GrossLine, len(stepLines))
	for _, line := range stepLines {
		if line.LineKey != "step" {
			t.Fatalf("StepProgressLines line_key = %q, want step: %+v", line.LineKey, line)
		}
		byStepKey[line.StepKey] = line
	}
	stepNeeds := make(map[string]int64, len(layout.Steps))
	for _, step := range layout.Steps {
		stepNeeds[step.Key] = step.Need
	}
	for _, row := range rows {
		w, ok := want[row.Name]
		if !ok {
			t.Fatalf("unexpected step row %q: %+v", row.Name, row)
		}
		line, ok := byStepKey[row.Form.Get("step_key")]
		if !ok || row.Form.Get("signature") != line.Signature {
			t.Fatalf("row %q does not match StepProgressLines: row=%+v step=%+v", row.Name, row.Form, line)
		}
		if row.Split != w.split || line.Output != w.output || row.Seconds != w.seconds || row.Status != w.status {
			t.Errorf("row %q = {split:%q stock:%q output:%d seconds:%d status:%q}, want %+v",
				row.Name, row.Split, row.Stock, line.Output, row.Seconds, row.Status, w)
		}
		if row.Needed != stepNeeds[row.Form.Get("step_key")] {
			t.Errorf("row %q needed = %d, want %d", row.Name, row.Needed, stepNeeds[row.Form.Get("step_key")])
		}
		if row.Startable != 0 {
			t.Errorf("row %q startable = %d, want 0 for the unsupplied fixture", row.Name, row.Startable)
		}
	}
	return rows
}

func step5FindRootStep(t *testing.T, layout pipeline.Layout, targetID int64) pipeline.Step {
	t.Helper()
	for _, step := range layout.Steps {
		if step.Root && step.TargetID == targetID {
			return step
		}
	}
	t.Fatalf("root step for target %d missing: %+v", targetID, layout.Steps)
	return pipeline.Step{}
}

func step5FindIntermediateStep(t *testing.T, layout pipeline.Layout, productID int64) pipeline.Step {
	t.Helper()
	for _, step := range layout.Steps {
		if !step.Root && step.ProductID == productID {
			return step
		}
	}
	t.Fatalf("intermediate step for product %d missing: %+v", productID, layout.Steps)
	return pipeline.Step{}
}

func step5StepLines(layout pipeline.Layout, stepKey string) []pipeline.GrossLine {
	var lines []pipeline.GrossLine
	for _, line := range layout.Lines {
		if line.StepKey == stepKey {
			lines = append(lines, line)
		}
	}
	return lines
}

func step5CheckGrossLines(t *testing.T, label string, lines []pipeline.GrossLine, runs, seconds []int64) {
	t.Helper()
	if len(lines) != len(runs) || len(lines) != len(seconds) {
		t.Fatalf("%s line count = %d, want %d runs: %+v", label, len(lines), len(runs), lines)
	}
	for i, line := range lines {
		if line.Runs != runs[i] || line.Seconds != seconds[i] || line.Output == 0 {
			t.Errorf("%s line %d = {runs:%d output:%d seconds:%d}, want runs:%d seconds:%d",
				label, i, line.Runs, line.Output, line.Seconds, runs[i], seconds[i])
		}
	}
}

func TestPipelineBatchHTTPPlanSummariesAndMarks(t *testing.T) {
	ctx := context.Background()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPipelineBatchSDE(t, app)
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, owner.ID, 0, "")
	// Copied default max_runs 80 for the synthetic Fernite Alloy recipe.
	step4HTTPSaveDefault(t, app, cookie, 91002, "make", 0, 0, 80)

	targetParent := pipeline.Target{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 320, Lines: 1}
	targetJaguar := pipeline.Target{ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401, RunsPerLine: 10, Lines: 5}
	jobID := step3Create(t, app, cookie, owner.ID, 1, "Batch regression", targetParent, targetJaguar)
	_, jobs := step3State(t, app, owner.ID)
	job := step3Job(t, jobs, jobID)
	if len(job.Targets) != 2 {
		t.Fatalf("job targets = %+v, want two distinct targets", job.Targets)
	}
	parentTarget, jaguarTarget := job.Targets[0], job.Targets[1]
	if parentTarget.ProductID != 92001 || jaguarTarget.ProductID != 11400 || parentTarget.ID == jaguarTarget.ID {
		t.Fatalf("target identities = %+v / %+v", parentTarget, jaguarTarget)
	}
	if d := step4HTTPDefaultFor(t, job, 91002); !d.MakeProduct || d.MaxRunsPerLine != 80 || d.MaterialEfficiency != 0 || d.TimeEfficiency != 0 {
		t.Fatalf("copied Fernite Alloy default = %+v", d)
	}

	planPath := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID)
	initial := step4HTTPGet(t, app, cookie, planPath)
	initialLayout := step5Layout(t, app, owner.ID, jobID)
	initialParent := step5FindRootStep(t, initialLayout, parentTarget.ID)
	initialJaguar := step5FindRootStep(t, initialLayout, jaguarTarget.ID)
	initialAlloy := step5FindIntermediateStep(t, initialLayout, 16656)
	if len(initialLayout.Steps) != 3 || initialParent.Runs != 320 || initialParent.Output != 320 || initialParent.Seconds != 64000 ||
		initialJaguar.Runs != 50 || initialJaguar.Output != 50 || initialJaguar.Seconds != 30000 ||
		initialAlloy.Runs != 320 || initialAlloy.Output != 320 || initialAlloy.Need != 320 || initialAlloy.Surplus != 0 ||
		initialAlloy.MaxRunsPerLine != 80 || initialAlloy.CapSource != "copied" || initialAlloy.Seconds != 32000 {
		t.Fatalf("320-engine steps = parent:%+v jaguar:%+v alloy:%+v", initialParent, initialJaguar, initialAlloy)
	}
	step5CheckGrossLines(t, "320 Jaguar", step5StepLines(initialLayout, initialJaguar.Key),
		[]int64{10, 10, 10, 10, 10}, []int64{6000, 6000, 6000, 6000, 6000})
	step5CheckGrossLines(t, "320 Fernite Alloy", step5StepLines(initialLayout, initialAlloy.Key),
		[]int64{80, 80, 80, 80}, []int64{8000, 8000, 8000, 8000})
	if len(initialLayout.Lines) != 10 {
		t.Fatalf("320 physical line count = %d, want 10", len(initialLayout.Lines))
	}
	pipelineBatchCheckStepRows(t, initial, initialLayout, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"320", 320, 64000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"4*80", 320, 8000, "not_started"},
	})
	initialText := step3Text(initial)
	for _, want := range []string{"Final products 2 steps", "Basic reactions 1 step"} {
		if !strings.Contains(initialText, want) {
			t.Fatalf("320 plan missing group count %q in %q", want, initialText)
		}
	}
	pipelineBatchProgress(t, initial, 0, 3, 0, 0)
	if strings.Contains(initialText, "11 steps") || strings.Contains(initialText, "10 steps") {
		t.Fatalf("320 plan counted physical lines as steps: %q", initialText)
	}

	// Change only the synthetic parent target from 320 to 330 runs; the
	// distinct Jaguar target (5 lines x 10 runs) keeps its identity and row.
	revision, jobs := step3State(t, app, owner.ID)
	job = step3Job(t, jobs, jobID)
	updatedTargets := append([]pipeline.Target(nil), job.Targets...)
	for i := range updatedTargets {
		if updatedTargets[i].ID == parentTarget.ID {
			updatedTargets[i].RunsPerLine = 330
		}
	}
	step3Send(t, app, cookie, step3Form(revision, jobID, "update", job.Name, updatedTargets, true), http.StatusSeeOther)
	_, jobs = step3State(t, app, owner.ID)
	job = step3Job(t, jobs, jobID)
	if len(job.Targets) != 2 || job.Targets[0].ID != parentTarget.ID || job.Targets[1].ID != jaguarTarget.ID ||
		job.Targets[0].RunsPerLine != 330 || job.Targets[1].RunsPerLine != 10 || job.Targets[1].Lines != 5 {
		t.Fatalf("updated targets = %+v", job.Targets)
	}

	plan330 := step4HTTPGet(t, app, cookie, planPath)
	layout330 := step5Layout(t, app, owner.ID, jobID)
	parent330 := step5FindRootStep(t, layout330, parentTarget.ID)
	jaguar330 := step5FindRootStep(t, layout330, jaguarTarget.ID)
	alloy330 := step5FindIntermediateStep(t, layout330, 16656)
	if len(layout330.Steps) != 3 || parent330.Runs != 330 || parent330.Output != 330 || parent330.Seconds != 66000 ||
		jaguar330.Runs != 50 || jaguar330.Output != 50 || jaguar330.Seconds != 30000 ||
		alloy330.Runs != 330 || alloy330.Output != 330 || alloy330.Need != 330 || alloy330.Surplus != 0 ||
		alloy330.MaxRunsPerLine != 80 || alloy330.CapSource != "copied" || alloy330.Seconds != 33000 {
		t.Fatalf("330-engine steps = parent:%+v jaguar:%+v alloy:%+v", parent330, jaguar330, alloy330)
	}
	step5CheckGrossLines(t, "330 Jaguar", step5StepLines(layout330, jaguar330.Key),
		[]int64{10, 10, 10, 10, 10}, []int64{6000, 6000, 6000, 6000, 6000})
	step5CheckGrossLines(t, "330 Fernite Alloy", step5StepLines(layout330, alloy330.Key),
		[]int64{80, 80, 80, 80, 10}, []int64{8000, 8000, 8000, 8000, 1000})
	if len(layout330.Lines) != 11 {
		t.Fatalf("330 physical line count = %d, want 11", len(layout330.Lines))
	}
	rows330 := pipelineBatchCheckStepRows(t, plan330, layout330, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"330", 330, 66000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"4*80+10", 330, 8000, "not_started"},
	})
	text330 := step3Text(plan330)
	for _, want := range []string{"Final products 2 steps", "Basic reactions 1 step"} {
		if !strings.Contains(text330, want) {
			t.Fatalf("330 plan missing group count %q in %q", want, text330)
		}
	}
	pipelineBatchProgress(t, plan330, 0, 3, 0, 0)

	// One mark per step: start, finish, reset, finish again. No other step changes.
	alloyRow := pipelineBatchFindStep(t, rows330, "Fernite Alloy")
	alloyStepKey := alloyRow.Form.Get("step_key")
	alloySignature := alloyRow.Form.Get("signature")
	form := maps.Clone(alloyRow.Form)
	form.Set("line_action", "start")
	step3Send(t, app, cookie, form, http.StatusSeeOther)
	plan := step4HTTPGet(t, app, cookie, planPath)
	rows := pipelineBatchCheckStepRows(t, plan, layout330, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"330", 330, 66000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"4*80+10", 330, 8000, "started"},
	})
	pipelineBatchProgress(t, plan, 0, 3, 0, 1)
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1 AND line_key='step' AND status='started'`, jobID); got != 1 {
		t.Fatalf("started step marks = %d, want 1", got)
	}

	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	form = maps.Clone(alloyRow.Form)
	form.Set("line_action", "finish")
	step3Send(t, app, cookie, form, http.StatusSeeOther)
	plan = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchCheckStepRows(t, plan, layout330, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"330", 330, 66000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"4*80+10", 330, 8000, "finished"},
	})
	// 33000 finished seconds of 129000 total -> 26%.
	pipelineBatchProgress(t, plan, 1, 3, 26, 0)
	if strings.Contains(plan, "Marks needing review") {
		t.Fatal("current step mark was reported as needing review")
	}
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobID); got != 1 {
		t.Fatalf("total progress rows after finish = %d, want 1", got)
	}
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1 AND step_key=$2 AND line_key='step' AND definition_signature=$3 AND status='finished'`,
		jobID, alloyStepKey, alloySignature); got != 1 {
		t.Fatalf("saved Fernite step mark count = %d, want 1", got)
	}
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1 AND step_key<>$2`, jobID, alloyStepKey); got != 0 {
		t.Fatalf("other steps got %d marks, want 0", got)
	}

	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	form = maps.Clone(alloyRow.Form)
	form.Set("line_action", "reset")
	step3Send(t, app, cookie, form, http.StatusSeeOther)
	plan = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchCheckStepRows(t, plan, layout330, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"330", 330, 66000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"4*80+10", 330, 8000, "not_started"},
	})
	pipelineBatchProgress(t, plan, 0, 3, 0, 0)
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobID); got != 0 {
		t.Fatalf("progress rows after reset = %d, want 0", got)
	}

	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	form = maps.Clone(alloyRow.Form)
	form.Set("line_action", "finish")
	step3Send(t, app, cookie, form, http.StatusSeeOther)
	plan = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchCheckStepRows(t, plan, layout330, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"330", 330, 66000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"4*80+10", 330, 8000, "finished"},
	})
	pipelineBatchProgress(t, plan, 1, 3, 26, 0)

	// Legacy per-slot POST (line_key=slot:0, physical line signature) is rejected.
	revision, _ = step3State(t, app, owner.ID)
	var oldSlot pipeline.GrossLine
	for _, line := range layout330.Lines {
		if strings.HasPrefix(line.StepKey, "intermediate:16656:") && line.LineKey == "slot:0" {
			oldSlot = line
			break
		}
	}
	if oldSlot.StepKey == "" || oldSlot.Signature == "" {
		t.Fatal("old physical Fernite line missing from layout")
	}
	slotForm := url.Values{
		"revision": {fmt.Sprint(revision)}, "job_id": {fmt.Sprint(jobID)}, "view": {"plan"},
		"action": {"line"}, "step_key": {oldSlot.StepKey}, "line_key": {oldSlot.LineKey},
		"signature": {oldSlot.Signature}, "line_action": {"start"},
	}
	step3Send(t, app, cookie, slotForm, http.StatusBadRequest)
	plan = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchCheckStepRows(t, plan, layout330, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"330", 330, 66000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"4*80+10", 330, 8000, "finished"},
	})
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobID); got != 1 {
		t.Fatalf("old slot POST changed progress rows: %d", got)
	}
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1 AND line_key='slot:0'`, jobID); got != 0 {
		t.Fatalf("old slot POST created %d slot rows", got)
	}

	// Re-split the marked Fernite step with unchanged totals: max_runs 80 ->
	// 110 makes the suggestion 3*110 while keeping 330 runs/output/seconds.
	// Its aggregate step signature excludes split settings, so the mark stays.
	revision, _ = step3State(t, app, owner.ID)
	s := pipeline.Store{Pool: app.pool}
	overrideMax := int64(110)
	if err := s.SetOverride(ctx, owner.ID, revision, jobID, pipeline.Override{
		ProductID: 16656, MaxRunsPerLine: &overrideMax,
	}); err != nil {
		t.Fatalf("re-split Fernite Alloy: %v", err)
	}
	planResplit := step4HTTPGet(t, app, cookie, planPath)
	layoutResplit := step5Layout(t, app, owner.ID, jobID)
	resplitParent := step5FindRootStep(t, layoutResplit, parentTarget.ID)
	resplitJaguar := step5FindRootStep(t, layoutResplit, jaguarTarget.ID)
	resplitAlloy := step5FindIntermediateStep(t, layoutResplit, 16656)
	if len(layoutResplit.Steps) != 3 || resplitParent.Seconds != 66000 || resplitJaguar.Seconds != 30000 ||
		resplitAlloy.Runs != 330 || resplitAlloy.Output != 330 || resplitAlloy.Seconds != 33000 ||
		resplitAlloy.MaxRunsPerLine != 110 {
		t.Fatalf("re-split totals changed: parent:%+v jaguar:%+v alloy:%+v", resplitParent, resplitJaguar, resplitAlloy)
	}
	step5CheckGrossLines(t, "re-split Fernite Alloy", step5StepLines(layoutResplit, resplitAlloy.Key),
		[]int64{110, 110, 110}, []int64{11000, 11000, 11000})
	pipelineBatchCheckStepRows(t, planResplit, layoutResplit, map[string]struct {
		split           string
		output, seconds int64
		status          string
	}{
		"Synthetic Parent": {"330", 330, 66000, "not_started"},
		"Jaguar":           {"5*10", 50, 6000, "not_started"},
		"Fernite Alloy":    {"3*110", 330, 11000, "finished"},
	})
	pipelineBatchProgress(t, planResplit, 1, 3, 26, 0)
	if strings.Contains(planResplit, "Marks needing review") {
		t.Fatal("re-split moved the stable Fernite step mark to review")
	}
	if got := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobID); got != 1 {
		t.Fatalf("re-split progress rows = %d, want 1", got)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("batch Plan pages made %d outbound ESI calls", calls)
	}
}
