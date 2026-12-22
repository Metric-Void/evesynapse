package pipelines

import (
	"regexp"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func sidebarView(jobs []pipeline.Job, selected pipeline.Job) *view {
	return &view{
		Revision:  9,
		Jobs:      jobs,
		Selected:  selected,
		View:      "plan",
		PlanGroup: "merged",
		PlanSort:  "actionable",
		Name:      "Fleet hulls",
		Mode:      "build_new",
		Progress:  map[int64]progressSummary{},
	}
}

func sidebarSlice(t *testing.T, rendered, marker string) string {
	t.Helper()
	start := strings.Index(rendered, marker)
	if start < 0 {
		t.Fatalf("rendered sidebar missing %q", marker)
	}
	end := strings.Index(rendered[start:], "</aside>")
	if end < 0 {
		t.Fatalf("rendered sidebar missing closing aside after %q", marker)
	}
	return rendered[start : start+end]
}

func orderedFormJobIDs(t *testing.T, sidebar string) []string {
	t.Helper()
	const formStart = `<form method="post" class="pipeline-order">`
	var ids []string
	rest := sidebar
	for {
		at := strings.Index(rest, formStart)
		if at < 0 {
			break
		}
		rest = rest[at+len(formStart):]
		end := strings.Index(rest, "</form>")
		if end < 0 {
			t.Fatal("order form is not closed")
		}
		form := rest[:end]
		match := regexp.MustCompile(`name="job_id" value="(\d+)"`).FindStringSubmatch(form)
		if len(match) != 2 {
			t.Fatalf("order form has no job_id: %s", form)
		}
		ids = append(ids, match[1])
		rest = rest[end:]
	}
	return ids
}

func TestSidebarSeparatesQueueAndSavedPlans(t *testing.T) {
	queuedA := pipeline.Job{ID: 20, Name: "Queued A"}
	queuedB := pipeline.Job{ID: 21, Name: "Queued B"}
	savedA := pipeline.Job{ID: 7, Name: "Archive A", Saved: true}
	savedB := pipeline.Job{ID: 5, Name: "Archive B", Saved: true}
	jobs := []pipeline.Job{queuedA, queuedB, savedA, savedB}
	selected := savedA
	selected.Mode = "build_new"
	rendered := renderPlanTooltipTemplate(t, sidebarView(jobs, selected))
	sidebar := sidebarSlice(t, rendered, `<aside class="l-panel pipeline-queue"`)

	queueList := strings.Index(sidebar, `<ol class="pipeline-jobs pipeline-queue-jobs"`)
	plansSection := strings.Index(sidebar, `<section class="pipeline-plans"`)
	if queueList < 0 || plansSection < 0 || queueList >= plansSection {
		t.Fatal("Plans must render as a separate section below the production queue")
	}
	if !strings.Contains(sidebar, "Saved plans share the remaining stock and reserve nothing.") {
		t.Fatal("the Plans section must explain that saved plans reserve nothing")
	}

	// Only queued rows get ordering controls, and every reorder form names
	// a queued job rather than any saved plan.
	ids := orderedFormJobIDs(t, sidebar)
	if strings.Join(ids, ",") != "20,21" {
		t.Fatalf("reorder forms submitted queue ids %v, want [20 21]", ids)
	}
	if strings.Count(sidebar, `<form method="post" class="pipeline-order">`) != 2 {
		t.Fatal("saved plans must not render reorder forms")
	}
	if got := strings.Count(sidebar, `value="save_plan"`); got != 2 {
		t.Fatalf("queued rows rendered %d Move to Plans actions, want 2", got)
	}
	if got := strings.Count(sidebar, `value="enqueue"`); got != 2 {
		t.Fatalf("saved rows rendered %d Add to Production Queue actions, want 2", got)
	}

	// Boundaries are computed over queued jobs only: the first queued row
	// cannot move further up and the last cannot move further down even
	// though saved plans follow it in the combined list.
	firstQueued := sidebar[queueList : strings.Index(sidebar[queueList:], "Queued B")+queueList]
	secondQueued := sidebar[strings.Index(sidebar, "Queued B"):plansSection]
	for _, action := range []string{`value="top" disabled`, `value="up" disabled`} {
		if !strings.Contains(firstQueued, action) {
			t.Fatalf("first queued row is missing disabled %s boundary", action)
		}
	}
	for _, action := range []string{`value="down" disabled`, `value="bottom" disabled`} {
		if !strings.Contains(secondQueued, action) {
			t.Fatalf("last queued row is missing disabled %s boundary", action)
		}
	}
	if strings.Contains(firstQueued, `value="down" disabled`) ||
		strings.Contains(secondQueued, `value="up" disabled`) {
		t.Fatal("queued boundaries were computed over the combined queue and plans list")
	}

	// Move actions preserve the selected view and Plan settings.
	for _, field := range []string{
		`name="view" value="plan"`,
		`name="group_mode" value="merged"`,
		`name="plan_sort" value="actionable"`,
	} {
		if !strings.Contains(sidebar, field) {
			t.Fatalf("job move forms are missing %s", field)
		}
	}

	// The selected saved plan keeps its active state and reads as saved.
	if !strings.Contains(sidebar, `class="pipeline-job pipeline-job-saved is-active"`) ||
		!strings.Contains(sidebar, `aria-current="page"`) {
		t.Fatal("the selected saved plan is not marked active")
	}
	plans := sidebar[plansSection:]
	if strings.Contains(plans, "pipeline-order") {
		t.Fatal("saved plans must not offer ordering controls")
	}
	if !strings.Contains(rendered, `<p class="pipeline-eyebrow">Saved plan</p>`) {
		t.Fatal("the selected saved plan header should say Saved plan")
	}
}

func TestSidebarEmptyStatesAndQueueWithoutPlans(t *testing.T) {
	// Empty queue with saved plans: the queue says so, the saved plan stays
	// selectable and movable back.
	saved := pipeline.Job{ID: 7, Name: "Archive A", Saved: true}
	rendered := renderPlanTooltipTemplate(t, sidebarView([]pipeline.Job{saved}, saved))
	sidebar := sidebarSlice(t, rendered, `<aside class="l-panel pipeline-queue"`)
	if !strings.Contains(sidebar, "No jobs in the production queue.") {
		t.Fatal("an empty production queue with saved plans must show the empty queue state")
	}
	if !strings.Contains(sidebar, `value="enqueue"`) || strings.Contains(sidebar, "pipeline-order") {
		t.Fatal("an empty queue still lists saved plans without ordering controls")
	}
	if strings.Contains(sidebar, "pipeline-empty-plans\">No saved plans") {
		t.Fatal("saved plans present must not show the empty Plans state")
	}

	// No jobs at all: both sections explain their empty state.
	rendered = renderPlanTooltipTemplate(t, sidebarView(nil, pipeline.Job{}))
	sidebar = sidebarSlice(t, rendered, `<aside class="l-panel pipeline-queue"`)
	for _, want := range []string{"No jobs yet. Create a job to start your queue.", "pipeline-empty-plans", "No saved plans yet."} {
		if !strings.Contains(sidebar, want) {
			t.Fatalf("empty sidebar is missing %q", want)
		}
	}

	// Queue only: Plans says how to save one.
	queued := pipeline.Job{ID: 20, Name: "Queued A"}
	rendered = renderPlanTooltipTemplate(t, sidebarView([]pipeline.Job{queued}, queued))
	sidebar = sidebarSlice(t, rendered, `<aside class="l-panel pipeline-queue"`)
	if !strings.Contains(sidebar, "pipeline-empty-plans") || !strings.Contains(sidebar, "Move a job to Plans") {
		t.Fatal("an empty Plans section must explain how to move a job there")
	}
	if !strings.Contains(rendered, `<p class="pipeline-eyebrow">Production job</p>`) {
		t.Fatal("a selected queued job header should say Production job")
	}
}
