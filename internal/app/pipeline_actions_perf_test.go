package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Run with PIPELINE_PERF_DIAGNOSTICS=1 against disposable embedded Postgres.
// Exercise the actual authenticated router rather than benchmarking the cache
// alone. Report POST and GET separately, as only site edits need a refresh.
func TestPipelinePlanActionDiagnostics(t *testing.T) {
	if os.Getenv("PIPELINE_PERF_DIAGNOSTICS") == "" {
		t.Skip("set PIPELINE_PERF_DIAGNOSTICS=1 to measure Plan actions")
	}
	env := perfNewEnv(t)
	defer env.Close()
	f := env.users["full"]
	if _, err := f.app.pool.Exec(t.Context(), `INSERT INTO sde_meta(key,value) VALUES('imported_at','fixture') ON CONFLICT(key) DO UPDATE SET value='fixture'`); err != nil {
		t.Fatal(err)
	}
	get := func(label string) string {
		f.tracer.Reset()
		start := time.Now()
		req := httptest.NewRequest(http.MethodGet, perfPipelinePath(f, "plan"), nil)
		req.AddCookie(f.cookie)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s failed: %d", label, rec.Code)
		}
		body := rec.Body.String()
		t.Logf("%s: %s, %d queries, %d bytes", label, time.Since(start), f.tracer.Count(), len(body))
		return body
	}
	get("cold plan")
	body := get("repeat plan")
	_, line, ok := strings.Cut(body, `class="pipeline-line-form"`)
	if !ok {
		t.Fatal("no step form")
	}
	rev, err := strconv.Atoi(step3Hidden(line, "revision"))
	if err != nil {
		t.Fatal(err)
	}
	post := func(label string, values url.Values) {
		values.Set("revision", strconv.Itoa(rev))
		values.Set("job_id", fmt.Sprint(f.jobID))
		values.Set("view", "plan")
		f.tracer.Reset()
		start := time.Now()
		req := httptest.NewRequest(http.MethodPost, perfPipelinePath(f, "plan"), strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.AddCookie(f.cookie)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		t.Logf("%s: %s, %d queries, HTTP %d", label, time.Since(start), f.tracer.Count(), rec.Code)
		want := http.StatusOK
		if values.Get("action") == "site" {
			want = http.StatusSeeOther
		}
		if rec.Code != want {
			t.Fatalf("%s returned %d, want %d", label, rec.Code, want)
		}
		// Allow headroom for middleware and future validation, but not
		// per-product reads across hundreds of intermediate products.
		if f.tracer.Count() > 200 {
			t.Errorf("%s exceeded batched query budget: %d", label, f.tracer.Count())
		}
		rev++
	}
	for _, action := range []string{"start", "finish", "reset"} {
		post(action, url.Values{"action": {"line"}, "line_action": {action}, "progress_response": {"1"},
			"step_key": {step3Hidden(line, "step_key")}, "line_key": {"step"}, "signature": {step3Hidden(line, "signature")}})
	}
	get("after progress")
	firstSite := func(html string) quickSiteForm {
		_, site, ok := strings.Cut(html, `class="pipeline-site-picker"`)
		if !ok {
			t.Fatal("no site form")
		}
		site, _, _ = strings.Cut(site, "</form>")
		return quickSiteForms(t, "<form "+site+"</form>")[0]
	}
	site := firstSite(body)
	for _, option := range site.Options {
		if option.Value != "0" && !option.Selected {
			site.Values.Set("facility", option.Value)
			post("site", site.Values)
			if got := firstSite(get("after site")).Selected; got != option.Value {
				t.Fatalf("site selection after reload = %q, want %q", got, option.Value)
			}
			return
		}
	}
	t.Fatal("no alternative facility")
}
