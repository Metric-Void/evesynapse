package app

// Hermetic HTTP tests for Epic 1's template edits: every POST is
// one transaction that COMMITs — the rows must be visible from a
// separate connection (an uncommitted edit used to leave the
// template's row lock held by a dangling transaction and hang the
// next edit) — and the row model is one row per skill LEVEL: adding
// a level III row spells out I, II and III; the chain blocks
// removals from the bottom up; the no-JS arrows move one level row.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func postTemplateForm(t *testing.T, app *Application, cookie *http.Cookie, path string, form url.Values) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://localhost"+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec.Code
}

// tmplRevision reads the template's current optimistic-lock revision.
func tmplRevision(t *testing.T, conn *sql.DB, tmplID int64) string {
	t.Helper()
	var rev int64
	if err := conn.QueryRowContext(context.Background(),
		`SELECT revision FROM skill_templates WHERE id = $1`, tmplID).Scan(&rev); err != nil {
		t.Fatalf("read revision: %v", err)
	}
	return strconv.FormatInt(rev, 10)
}

func TestSkillTemplateEditsCommitAndLockByRevision(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedNext1SDE(t, conn) // publishes "Tritanium Skill" (1001) with skill meta

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")

	if code := postTemplateForm(t, app, cookie, "/skills/templates/create",
		url.Values{"name": {"Fixture List"}}); code != http.StatusSeeOther {
		t.Fatalf("create: status %d", code)
	}
	var tmplID int64
	if err := conn.QueryRowContext(ctx,
		`SELECT id FROM skill_templates WHERE user_id = $1`, user.ID).Scan(&tmplID); err != nil {
		t.Fatalf("read template: %v", err)
	}
	id := strconv.FormatInt(tmplID, 10)

	// Adding level III spells out I, II and III, and the rows must be
	// readable from this (other) connection: only a committed edit
	// counts.
	if code := postTemplateForm(t, app, cookie, "/skills/templates/add", url.Values{
		"template": {id}, "revision": {tmplRevision(t, conn, tmplID)}, "skill": {"1001"}, "level": {"3"},
	}); code != http.StatusSeeOther {
		t.Fatalf("add: status %d", code)
	}
	var levels []int
	rows, err := conn.QueryContext(ctx,
		`SELECT target_level FROM skill_template_items WHERE template_id = $1 ORDER BY "position"`, tmplID)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	for rows.Next() {
		var l int
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		levels = append(levels, l)
	}
	rows.Close()
	if fmt.Sprint(levels) != "[1 2 3]" {
		t.Fatalf("levels after add = %v, want [1 2 3]", levels)
	}

	// A stale revision refuses, changes nothing, and releases its
	// lock: the next edit on the current revision still goes through.
	if code := postTemplateForm(t, app, cookie, "/skills/templates/add", url.Values{
		"template": {id}, "revision": {"1"}, "skill": {"1001"}, "level": {"5"},
	}); code != http.StatusSeeOther {
		t.Fatalf("stale add: status %d", code)
	}
	var n int
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM skill_template_items WHERE template_id = $1`, tmplID).Scan(&n); err != nil || n != 3 {
		t.Fatalf("stale revision edit changed the list (%d rows, err %v)", n, err)
	}
	if code := postTemplateForm(t, app, cookie, "/skills/templates/add", url.Values{
		"template": {id}, "revision": {tmplRevision(t, conn, tmplID)}, "skill": {"1001"}, "level": {"5"},
	}); code != http.StatusSeeOther {
		t.Fatalf("second add: status %d", code)
	}
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM skill_template_items WHERE template_id = $1`, tmplID).Scan(&n); err != nil || n != 5 {
		t.Fatalf("current-revision add did not extend the chain (%d rows, err %v)", n, err)
	}

	// Removal walks down the chain: the bottom row is blocked while
	// the level above it stands, and the top rows leave one by one.
	if code := postTemplateForm(t, app, cookie, "/skills/templates/remove", url.Values{
		"template": {id}, "revision": {tmplRevision(t, conn, tmplID)}, "skill": {"1001"}, "level": {"1"},
	}); code != http.StatusSeeOther {
		t.Fatalf("blocked remove: status %d", code)
	}
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM skill_template_items WHERE template_id = $1`, tmplID).Scan(&n); err != nil || n != 5 {
		t.Fatalf("blocked remove changed the list (%d rows, err %v)", n, err)
	}
	for level := 5; level >= 1; level-- {
		if code := postTemplateForm(t, app, cookie, "/skills/templates/remove", url.Values{
			"template": {id}, "revision": {tmplRevision(t, conn, tmplID)}, "skill": {"1001"}, "level": {strconv.Itoa(level)},
		}); code != http.StatusSeeOther {
			t.Fatalf("remove level %d: status %d", level, code)
		}
	}
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM skill_template_items WHERE template_id = $1`, tmplID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("removals did not commit: %d rows (err %v)", n, err)
	}

	// The no-JS arrows name a (skill, level) row and swap it with
	// its neighbour: up is a swap, not a no-op — the old gap
	// computed to the same index.
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO skill_template_items (template_id, skill_type_id, target_level, "position") VALUES
		 ($1, 1001, 1, 0), ($1, 1002, 1, 1)`, tmplID); err != nil {
		t.Fatalf("seed two rows: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE skill_templates SET revision = revision + 1 WHERE id = $1`, tmplID); err != nil {
		t.Fatalf("bump fixture revision: %v", err)
	}
	if code := postTemplateForm(t, app, cookie, "/skills/templates/reorder", url.Values{
		"template": {id}, "revision": {tmplRevision(t, conn, tmplID)},
		"skill": {"1002"}, "level": {"1"}, "dir": {"up"},
	}); code != http.StatusSeeOther {
		t.Fatalf("arrow up: status %d", code)
	}
	var first int64
	if err := conn.QueryRowContext(ctx,
		`SELECT skill_type_id FROM skill_template_items WHERE template_id = $1 ORDER BY "position" LIMIT 1`, tmplID).
		Scan(&first); err != nil || first != 1002 {
		t.Fatalf("arrow up did not swap (first = %d, err %v, want 1002)", first, err)
	}

	// And the template still locks cleanly afterwards.
	var one sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT id FROM skill_templates WHERE id = $1 FOR UPDATE`, tmplID).Scan(&one); err != nil {
		t.Fatalf("lock after edits: %v", err)
	}
}
