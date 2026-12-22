package pipelines

import (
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

	// Queue ordering is by dragging the card or the keyboard alternative;
	// the old four move buttons are gone everywhere in the sidebar.
	for _, gone := range []string{"pipeline-order", `value="top"`, `value="up"`, `value="down"`, `value="bottom"`} {
		if strings.Contains(sidebar, gone) {
			t.Fatalf("sidebar still renders the old move control %q", gone)
		}
	}
	if !strings.Contains(sidebar, "Alt+↑/↓") || !strings.Contains(sidebar, "Alt+Home/End") {
		t.Fatal("the queue hint must name the keyboard reorder keys")
	}

	// Only queued cards are drag sources and carry a grip.
	queued := sidebar[queueList:plansSection]
	if got := strings.Count(queued, `data-pipeline-queue-item`); got != 2 {
		t.Fatalf("queued list rendered %d draggable cards, want 2", got)
	}
	for _, want := range []string{
		`data-pipeline-job-id="20"`, `data-pipeline-job-name="Queued A"`,
		`data-pipeline-queue-grip`, `aria-label="Reorder Queued A"`,
		`aria-label="Reorder Queued B"`,
	} {
		if !strings.Contains(queued, want) {
			t.Fatalf("queued card is missing %q", want)
		}
	}
	plans := sidebar[plansSection:]
	if strings.Contains(plans, "data-pipeline-queue-item") ||
		strings.Contains(plans, "data-pipeline-queue-grip") ||
		strings.Contains(plans, "draggable") {
		t.Fatal("saved plans stay unordered and must not be draggable")
	}

	if got := strings.Count(sidebar, `value="save_plan"`); got != 2 {
		t.Fatalf("queued rows rendered %d Move to Plans actions, want 2", got)
	}
	if got := strings.Count(sidebar, `value="enqueue"`); got != 2 {
		t.Fatalf("saved rows rendered %d Add to Production Queue actions, want 2", got)
	}

	// Every queued and saved card has a visible Delete action beside its
	// move action, posting the existing delete action with a per-card
	// confirmation naming the job.
	if got := strings.Count(sidebar, `class="pipeline-job-delete"`); got != 4 {
		t.Fatalf("sidebar rendered %d card delete forms, want 4", got)
	}
	if got := strings.Count(sidebar, `btn-danger pipeline-delete-btn`); got != 4 {
		t.Fatalf("sidebar rendered %d danger Delete buttons, want 4", got)
	}
	for _, job := range []string{"Queued A", "Queued B", "Archive A", "Archive B"} {
		if !strings.Contains(sidebar, `data-confirm="Delete `+job+`?`) {
			t.Fatalf("card delete confirmation does not name %s", job)
		}
	}
	for _, id := range []string{"20", "21", "7", "5"} {
		if !strings.Contains(sidebar, `name="job_id" value="`+id+`"`) {
			t.Fatalf("card delete/move form is missing job_id %s", id)
		}
	}
	if strings.Count(sidebar, `name="action" value="delete"`) != 4 {
		t.Fatal("each card delete form must post action=delete")
	}
	if strings.Count(sidebar, `name="selected_id" value="7"`) != 4 {
		t.Fatal("card delete forms must carry the optional selected_id for the current detail job")
	}

	// Move and delete forms preserve the selected view and Plan settings.
	for _, field := range []string{
		`name="revision" value="9"`,
		`name="view" value="plan"`,
		`name="group_mode" value="merged"`,
		`name="plan_sort" value="actionable"`,
	} {
		if !strings.Contains(sidebar, field) {
			t.Fatalf("job forms are missing %s", field)
		}
	}

	// The selected saved plan keeps its active state and reads as saved.
	if !strings.Contains(sidebar, `class="pipeline-job pipeline-job-saved is-active"`) ||
		!strings.Contains(sidebar, `aria-current="page"`) {
		t.Fatal("the selected saved plan is not marked active")
	}
	if !strings.Contains(rendered, `<p class="pipeline-eyebrow">Saved plan</p>`) {
		t.Fatal("the selected saved plan header should say Saved plan")
	}
}

func TestSidebarEmptyStatesAndQueueWithoutPlans(t *testing.T) {
	// Empty queue with saved plans: the queue says so, the saved plan stays
	// selectable and movable back, and can still be deleted.
	saved := pipeline.Job{ID: 7, Name: "Archive A", Saved: true}
	rendered := renderPlanTooltipTemplate(t, sidebarView([]pipeline.Job{saved}, saved))
	sidebar := sidebarSlice(t, rendered, `<aside class="l-panel pipeline-queue"`)
	if !strings.Contains(sidebar, "No jobs in the production queue.") {
		t.Fatal("an empty production queue with saved plans must show the empty queue state")
	}
	if !strings.Contains(sidebar, `value="enqueue"`) || strings.Contains(sidebar, "pipeline-order") ||
		strings.Contains(sidebar, "data-pipeline-queue-item") {
		t.Fatal("an empty queue still lists saved plans without ordering controls")
	}
	if !strings.Contains(sidebar, `data-confirm="Delete Archive A?`) ||
		!strings.Contains(sidebar, `name="action" value="delete"`) {
		t.Fatal("saved plans keep a delete action when the queue is empty")
	}
	if strings.Contains(sidebar, "pipeline-empty-plans\">No saved plans") {
		t.Fatal("saved plans present must not show the empty Plans state")
	}
	if strings.Contains(sidebar, "Drag a card to reorder") {
		t.Fatal("an empty queue has no drag hint")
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
	if !strings.Contains(sidebar, `data-confirm="Delete Queued A?`) ||
		!strings.Contains(sidebar, `name="selected_id" value="20"`) {
		t.Fatal("a queued card delete must name the job and carry the selected detail job")
	}

	// With no job selected the optional selected_id field is omitted.
	rendered = renderPlanTooltipTemplate(t, sidebarView([]pipeline.Job{queued}, pipeline.Job{}))
	sidebar = sidebarSlice(t, rendered, `<aside class="l-panel pipeline-queue"`)
	if strings.Contains(sidebar, `name="selected_id"`) {
		t.Fatal("selected_id must be omitted when no detail job is selected")
	}
}
