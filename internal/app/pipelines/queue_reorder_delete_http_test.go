package pipelines

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pipeline"
)

func queueReorderQueuedIDs(jobs []pipeline.Job) []int64 {
	var ids []int64
	for _, job := range jobs {
		if !job.Saved {
			ids = append(ids, job.ID)
		}
	}
	return ids
}

func queueReorderSavedIDs(jobs []pipeline.Job) []int64 {
	var ids []int64
	for _, job := range jobs {
		if job.Saved {
			ids = append(ids, job.ID)
		}
	}
	return ids
}

func queueReorderSavePlan(t *testing.T, store pipeline.Store, userID, jobID int64) {
	t.Helper()
	rev, _, err := store.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobQueued(context.Background(), userID, rev, jobID, false); err != nil {
		t.Fatalf("save plan %d: %v", jobID, err)
	}
}

func queueReorderSnapshot(t *testing.T, store pipeline.Store, pool *pgxpool.Pool, userID int64) (int64, []int64, []bool, map[int64]int64) {
	t.Helper()
	rev, jobs := savedPlanListIDs(t, store, userID)
	return rev, savedPlanIDs(jobs), savedPlanFlags(jobs), savedPlanPositions(t, pool, userID)
}

func queueReorderAssertSnapshot(t *testing.T, name string, store pipeline.Store, pool *pgxpool.Pool, userID int64,
	wantRev int64, wantIDs []int64, wantFlags []bool, wantPositions map[int64]int64) {
	t.Helper()
	rev, ids, flags, positions := queueReorderSnapshot(t, store, pool, userID)
	if rev != wantRev || !equalIDs(ids, wantIDs) || !equalIDs(boolInts(flags), boolInts(wantFlags)) {
		t.Fatalf("%s: revision/order/flags = %d %v %v, want %d %v %v", name, rev, ids, flags, wantRev, wantIDs, wantFlags)
	}
	if len(positions) != len(wantPositions) {
		t.Fatalf("%s: positions = %v, want %v", name, positions, wantPositions)
	}
	for id, want := range wantPositions {
		if positions[id] != want {
			t.Fatalf("%s: position of job %d = %d, want %d (all %v)", name, id, positions[id], want, positions)
		}
	}
}

func TestQueueReorderHTTPDragBothDirectionsPreservesSelectionAndView(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	userID := createPipelinesTestUser(t, pool)
	p, _ := savedPlanHTTPPage(pool, userID, store)

	jobA := savedPlanHTTPJob(t, store, userID, "A")
	jobB := savedPlanHTTPJob(t, store, userID, "B")
	jobC := savedPlanHTTPJob(t, store, userID, "C")
	rev, jobs := savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobA, jobB, jobC}) {
		t.Fatalf("initial queue = %v", savedPlanIDs(jobs))
	}

	// Dropping in place must leave the revision valid for the next drag.
	rec := savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"reorder"},
		"job_id":   {strconv.FormatInt(jobA, 10)},
		"position": {"1"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("drop in place status = %d", rec.Code)
	}

	// Drag the first job down to the last one-based position while viewing C.
	rec = savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"reorder"},
		"job_id":      {strconv.FormatInt(jobA, 10)},
		"position":    {"3"},
		"selected_id": {strconv.FormatInt(jobC, 10)},
		"view":        {"breakdown"},
		"group_mode":  {"merged"},
		"plan_sort":   {"blocked"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reorder down status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation := pagePath + "?job=" + strconv.FormatInt(jobC, 10) + "&view=breakdown&group=merged&sort=blocked"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("reorder down redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobB, jobC, jobA}) {
		t.Fatalf("after drag down = %v", savedPlanIDs(jobs))
	}

	// Drag the last job back up to the first position while viewing B.
	rec = savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"reorder"},
		"job_id":      {strconv.FormatInt(jobA, 10)},
		"position":    {"1"},
		"selected_id": {strconv.FormatInt(jobB, 10)},
		"view":        {"plan"},
		"group_mode":  {"grouped"},
		"plan_sort":   {"actionable"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reorder up status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation = pagePath + "?job=" + strconv.FormatInt(jobB, 10) + "&view=plan&group=grouped&sort=actionable"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("reorder up redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobA, jobB, jobC}) {
		t.Fatalf("after drag up = %v", savedPlanIDs(jobs))
	}

	// Without selected_id the dragged job remains the redirect target.
	rec = savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"reorder"},
		"job_id":   {strconv.FormatInt(jobC, 10)},
		"position": {"2"},
		"view":     {"plan"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reorder default selection status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation = pagePath + "?job=" + strconv.FormatInt(jobC, 10) + "&view=plan"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("reorder default selection redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobA, jobC, jobB}) {
		t.Fatalf("after middle drag = %v", savedPlanIDs(jobs))
	}

	// The old button actions stay compatible, including optional selection
	// preservation when selected_id is supplied.
	rec = savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"down"},
		"job_id":      {strconv.FormatInt(jobA, 10)},
		"selected_id": {strconv.FormatInt(jobC, 10)},
		"view":        {"plan"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("old down action status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation = pagePath + "?job=" + strconv.FormatInt(jobC, 10) + "&view=plan"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("old down action redirect = %q, want %q", got, wantLocation)
	}
	_, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobC, jobA, jobB}) {
		t.Fatalf("after old down action = %v", savedPlanIDs(jobs))
	}
}

func TestQueueReorderHTTPMixedSavedPlansAndRejectsSavedStaleAndMalformed(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	userID := createPipelinesTestUser(t, pool)
	p, _ := savedPlanHTTPPage(pool, userID, store)

	queuedA := savedPlanHTTPJob(t, store, userID, "Queued A")
	queuedB := savedPlanHTTPJob(t, store, userID, "Queued B")
	queuedC := savedPlanHTTPJob(t, store, userID, "Queued C")
	savedB := savedPlanHTTPJob(t, store, userID, "Archive B")
	queueReorderSavePlan(t, store, userID, savedB)
	savedA := savedPlanHTTPJob(t, store, userID, "Archive A")
	queueReorderSavePlan(t, store, userID, savedA)

	var otherUser int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&otherUser); err != nil {
		t.Fatal(err)
	}
	foreign := savedPlanHTTPJob(t, store, otherUser, "Foreign")

	rev, jobs := savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{queuedA, queuedB, queuedC}) ||
		!equalIDs(queueReorderSavedIDs(jobs), []int64{savedA, savedB}) {
		t.Fatalf("mixed queue = queued %v saved %v", queueReorderQueuedIDs(jobs), queueReorderSavedIDs(jobs))
	}
	savedPositionsBaseline := savedPlanPositions(t, pool, userID)
	savedBPos := savedPositionsBaseline[savedB]
	savedAPos := savedPositionsBaseline[savedA]

	// Dragging the last queued job to the top and selecting a saved plan
	// preserves that plan's selection and view while leaving saved plans
	// unordered and at their stored positions.
	rec := savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"reorder"},
		"job_id":      {strconv.FormatInt(queuedC, 10)},
		"position":    {"1"},
		"selected_id": {strconv.FormatInt(savedB, 10)},
		"view":        {"plan"},
		"group_mode":  {"merged"},
		"plan_sort":   {"actionable"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("mixed reorder status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation := pagePath + "?job=" + strconv.FormatInt(savedB, 10) + "&view=plan&group=merged&sort=actionable"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("mixed reorder redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{queuedC, queuedA, queuedB}) ||
		!equalIDs(queueReorderSavedIDs(jobs), []int64{savedA, savedB}) {
		t.Fatalf("after mixed reorder = queued %v saved %v", queueReorderQueuedIDs(jobs), queueReorderSavedIDs(jobs))
	}
	positions := savedPlanPositions(t, pool, userID)
	if positions[savedA] != savedAPos || positions[savedB] != savedBPos {
		t.Fatalf("saved plan positions changed: %v, want %d and %d", positions, savedAPos, savedBPos)
	}

	rev, wantIDs, wantFlags, wantPositions := queueReorderSnapshot(t, store, pool, userID)
	assertUnchanged := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body=%s", name, rec.Code, rec.Body.String())
		}
		queueReorderAssertSnapshot(t, name, store, pool, userID, rev, wantIDs, wantFlags, wantPositions)
	}
	assertUnchanged("saved job drag", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"reorder"},
		"job_id":   {strconv.FormatInt(savedA, 10)},
		"position": {"1"},
	}))
	assertUnchanged("foreign job drag", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"reorder"},
		"job_id":   {strconv.FormatInt(foreign, 10)},
		"position": {"1"},
	}))
	assertUnchanged("stale drag", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev-1, 10)},
		"action":   {"reorder"},
		"job_id":   {strconv.FormatInt(queuedA, 10)},
		"position": {"2"},
	}))
	assertUnchanged("foreign selected_id", savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"reorder"},
		"job_id":      {strconv.FormatInt(queuedA, 10)},
		"position":    {"2"},
		"selected_id": {strconv.FormatInt(foreign, 10)},
	}))
	for _, malformed := range []url.Values{
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {""}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"0"}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"-1"}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"abc"}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"02"}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"1", "2"}},
		// Bounded among queued jobs only: 4 is invalid although 5 jobs exist.
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"4"}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"2"}, "selected_id": {"abc"}},
		{"revision": {strconv.FormatInt(rev, 10)}, "action": {"reorder"}, "job_id": {strconv.FormatInt(queuedA, 10)}, "position": {"2"}, "selected_id": {"1", "2"}},
	} {
		assertUnchanged("malformed reorder "+malformed.Encode(), savedPlanPost(t, p, malformed))
	}

	_, foreignJobs := savedPlanListIDs(t, store, otherUser)
	if len(foreignJobs) != 1 || foreignJobs[0].ID != foreign {
		t.Fatalf("foreign account jobs changed: %+v", foreignJobs)
	}
}

func TestQueueDeleteHTTPPreservesDifferentSelectionAndFallsBackForSelected(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	userID := createPipelinesTestUser(t, pool)
	p, _ := savedPlanHTTPPage(pool, userID, store)

	jobA := savedPlanHTTPJob(t, store, userID, "A")
	jobB := savedPlanHTTPJob(t, store, userID, "B")
	jobC := savedPlanHTTPJob(t, store, userID, "C")
	saved := savedPlanHTTPJob(t, store, userID, "Archive Keep")
	queueReorderSavePlan(t, store, userID, saved)

	var otherUser int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&otherUser); err != nil {
		t.Fatal(err)
	}
	foreign := savedPlanHTTPJob(t, store, otherUser, "Foreign")

	rev, jobs := savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobA, jobB, jobC}) ||
		!equalIDs(queueReorderSavedIDs(jobs), []int64{saved}) {
		t.Fatalf("initial delete fixture = queued %v saved %v", queueReorderQueuedIDs(jobs), queueReorderSavedIDs(jobs))
	}

	// Deleting a different queued job keeps the selected job and its view.
	rec := savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(jobA, 10)},
		"selected_id": {strconv.FormatInt(jobB, 10)},
		"view":        {"breakdown"},
		"group_mode":  {"merged"},
		"plan_sort":   {"running"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete different status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation := pagePath + "?job=" + strconv.FormatInt(jobB, 10) + "&view=breakdown&group=merged&sort=running"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("delete different redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobB, jobC}) ||
		!equalIDs(queueReorderSavedIDs(jobs), []int64{saved}) {
		t.Fatalf("after deleting different queued job = queued %v saved %v", queueReorderQueuedIDs(jobs), queueReorderSavedIDs(jobs))
	}
	if _, _, err := store.List(context.Background(), userID); err != nil {
		t.Fatal(err)
	}

	// Deleting a saved plan while another job is selected keeps that selection.
	rec = savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(saved, 10)},
		"selected_id": {strconv.FormatInt(jobB, 10)},
		"view":        {"plan"},
		"group_mode":  {"grouped"},
		"plan_sort":   {"actionable"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete saved plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation = pagePath + "?job=" + strconv.FormatInt(jobB, 10) + "&view=plan&group=grouped&sort=actionable"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("delete saved plan redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobB, jobC}) || len(queueReorderSavedIDs(jobs)) != 0 {
		t.Fatalf("after deleting saved plan = queued %v saved %v", queueReorderQueuedIDs(jobs), queueReorderSavedIDs(jobs))
	}

	// Deleting the selected queued job keeps the existing fallback redirect.
	rec = savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(jobB, 10)},
		"selected_id": {strconv.FormatInt(jobB, 10)},
		"view":        {"breakdown"},
		"group_mode":  {"merged"},
		"plan_sort":   {"blocked"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete selected job status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != pagePath {
		t.Fatalf("delete selected redirect = %q, want %q", got, pagePath)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobC}) {
		t.Fatalf("after deleting selected job = queued %v", queueReorderQueuedIDs(jobs))
	}

	// A selected saved plan keeps the same fallback when it is deleted.
	selectedSaved := savedPlanHTTPJob(t, store, userID, "Archive Selected")
	queueReorderSavePlan(t, store, userID, selectedSaved)
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(queueReorderSavedIDs(jobs), []int64{selectedSaved}) {
		t.Fatalf("saved plan setup = %v", queueReorderSavedIDs(jobs))
	}
	rec = savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(selectedSaved, 10)},
		"selected_id": {strconv.FormatInt(selectedSaved, 10)},
		"view":        {"plan"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete selected saved plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != pagePath {
		t.Fatalf("delete selected saved plan redirect = %q, want %q", got, pagePath)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if len(queueReorderSavedIDs(jobs)) != 0 || !equalIDs(queueReorderQueuedIDs(jobs), []int64{jobC}) {
		t.Fatalf("after deleting selected saved plan = queued %v saved %v", queueReorderQueuedIDs(jobs), queueReorderSavedIDs(jobs))
	}

	// Existing delete protections remain: stale revisions, foreign job IDs
	// and foreign/malformed selections are rejected without mutation or any
	// redirect to another account's job.
	jobD := savedPlanHTTPJob(t, store, userID, "D")
	jobE := savedPlanHTTPJob(t, store, userID, "E")
	rev, wantIDs, wantFlags, wantPositions := queueReorderSnapshot(t, store, pool, userID)
	assertRejected := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body=%s", name, rec.Code, rec.Body.String())
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("%s: rejected delete redirected to %q", name, loc)
		}
		queueReorderAssertSnapshot(t, name, store, pool, userID, rev, wantIDs, wantFlags, wantPositions)
	}
	assertRejected("stale delete", savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev-1, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(jobD, 10)},
		"selected_id": {strconv.FormatInt(jobE, 10)},
	}))
	assertRejected("foreign delete", savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(foreign, 10)},
		"selected_id": {strconv.FormatInt(jobE, 10)},
	}))
	assertRejected("foreign selected_id delete", savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(jobE, 10)},
		"selected_id": {strconv.FormatInt(foreign, 10)},
	}))
	assertRejected("malformed selected_id delete", savedPlanPost(t, p, url.Values{
		"revision":    {strconv.FormatInt(rev, 10)},
		"action":      {"delete"},
		"job_id":      {strconv.FormatInt(jobE, 10)},
		"selected_id": {"abc"},
	}))
	_, foreignJobs := savedPlanListIDs(t, store, otherUser)
	if len(foreignJobs) != 1 || foreignJobs[0].ID != foreign {
		t.Fatalf("foreign account jobs changed: %+v", foreignJobs)
	}
}
