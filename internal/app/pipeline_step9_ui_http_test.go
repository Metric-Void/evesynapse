package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The stock-only group Finish action must redirect back to the selected job's
// Plan with its one-time notice shown once, never to a new-job editor, and a
// GET-supplied notice must not be trusted as UI content.
func TestPipelineFinishRedirectKeepsSelectedJobAndUsesFlashNotice(t *testing.T) {
	app, transport, ownerID, _ := step3Setup(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	revision, _ := step3State(t, app, ownerID)
	jobID := step3Create(t, app, cookie, ownerID, revision, "Finish notice job", step3Rifter(1, 1))
	revision, _ = step3State(t, app, ownerID)
	form := url.Values{
		"action": {"finish_covered"}, "revision": {fmt.Sprint(revision)},
		"job_id": {fmt.Sprint(jobID)}, "view": {"plan"}, "group": {"final"},
		"group_mode": {"grouped"}, "plan_sort": {""},
	}
	req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("finish POST status = %d, body %s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	wantLocation := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan&group=grouped", jobID)
	if location != wantLocation {
		t.Fatalf("finish redirect = %q, want %q", location, wantLocation)
	}
	if strings.Contains(location, "notice=") {
		t.Fatalf("finish notice leaked into redirect URL: %q", location)
	}
	followCookie := cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookie.Name && c.Value != "" {
			followCookie = c
		}
	}
	code, body := getPage(t, app, followCookie, location)
	if code != http.StatusOK {
		t.Fatalf("follow finish redirect: status %d body %s", code, body)
	}
	if !strings.Contains(body, "Finish notice job") || !strings.Contains(body, "<h3>Plan</h3>") {
		t.Fatal("finish redirect did not land on the selected job's Plan")
	}
	if strings.Contains(body, "<h2>New job</h2>") || strings.Contains(body, "<h2>Final products</h2>") ||
		strings.Contains(body, `Save changes`) || !strings.Contains(body, "<h2>Finish notice job</h2>") ||
		!strings.Contains(body, "data-pipeline-cards-panel") || !strings.Contains(body, `data-pipeline-card-product="587"`) {
		t.Fatal("finish redirect landed on the new-job editor instead of the selected job's target cards")
	}
	for _, field := range []string{`name="runs"`, `name="lines"`, `name="target_me"`, `name="target_te"`, `name="target_facility"`, `name="target_decryptor"`} {
		if count := strings.Count(body, field); count != 1 {
			t.Fatalf("selected job renders %s %d times, want one target card editor only", field, count)
		}
	}
	if got := step3Hidden(body, "target_me"); got != "10" {
		t.Fatalf("selected target card material efficiency = %q, want 10", got)
	}
	const noticeText = "No steps changed"
	if count := strings.Count(body, noticeText); count != 1 {
		t.Fatalf("finish notice rendered %d times, want exactly once", count)
	}
	// The one-time flash is gone on the next read of the same page.
	_, second := getPage(t, app, followCookie, location)
	if strings.Contains(second, noticeText) {
		t.Fatal("finish notice was not one-time")
	}
	// A crafted URL notice is ignored, never rendered or echoed.
	injected := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan&notice=Injected+notice", jobID)
	code, injectedBody := getPage(t, app, followCookie, injected)
	if code != http.StatusOK || strings.Contains(injectedBody, "Injected notice") {
		t.Fatalf("untrusted notice injection rendered: status %d body %s", code, injectedBody)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("finish UI flow made %d outbound ESI calls", calls)
	}
}
