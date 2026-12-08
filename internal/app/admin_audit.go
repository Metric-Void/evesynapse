package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// The Admin Audit tab (/admin/audit/): every write an admin made from
// the Admin pages, newest first, with filters for the action, the
// admin and a date range. Admin writes land in admin_audit through
// recordAdminAudit; notices keep their own trail (global_notice_audit)
// and ListAdminAudit reads both as one list.

// adminAuditPageSize is how many entries one page shows.
const adminAuditPageSize = 100

// adminAuditActions names every action key the log holds, in the
// order the filter offers them. Notice keys are the notice trail's
// own actions with a "notice." prefix (ListAdminAudit).
var adminAuditActions = []struct{ Key, Label string }{
	{"account.remove", "Account removed"},
	{"market_anon.off", "Anonymous market turned off"},
	{"market_anon.on", "Anonymous market turned on"},
	{"notice.publish", "Notice published"},
	{"notice.edit", "Notice edited"},
	{"notice.retire", "Notice retired"},
	{"notice.urgent", "Urgent notice sent"},
	{"switch.signups_paused.on", "New sign-ups paused"},
	{"switch.signups_paused.off", "New sign-ups resumed"},
	{"switch.heavy_tools_off.on", "Heavy tools closed to visitors"},
	{"switch.heavy_tools_off.off", "Heavy tools reopened to visitors"},
	{"switch.warming_paused.on", "Background warming paused"},
	{"switch.warming_paused.off", "Background warming resumed"},
	{"sync.warm", "Sync warmed"},
	{"sde.check", "SDE update check"},
	{"sde.upload", "SDE dump uploaded"},
	{"sde.clear", "SDE upload removed"},
}

// adminAuditLabel is an action key's label, or the key itself for a
// key this build does not know.
func adminAuditLabel(key string) string {
	for _, a := range adminAuditActions {
		if a.Key == key {
			return a.Label
		}
	}
	return key
}

// recordAdminAudit writes one admin action to the audit log, as the
// signed-in admin and the character they act as. A failed write is
// logged; the action itself already happened and stands.
func (app *Application) recordAdminAudit(ctx context.Context, action, target, detail string) {
	userID, charID, charName := app.noticeActor(ctx)
	if err := app.queries.InsertAdminAudit(ctx, db.InsertAdminAuditParams{
		At: time.Now().UTC(), Action: action, UserID: userID, CharacterID: charID,
		CharacterName: charName, Target: target, Detail: detail,
	}); err != nil {
		logging.Errorf("admin: audit %s by account %d: %v", action, userID, err)
	}
}

type adminAuditView struct {
	Actions []adminAuditOption
	Admins  []adminAuditOption
	From    string // YYYY-MM-DD, as filtered
	To      string
	Rows    []adminAuditRow
	// Filtered is set when any filter is on; Older links the next
	// page and Newest the first one once paged.
	Filtered bool
	Older    string
	Newest   string
}

type adminAuditOption struct {
	Value    string
	Label    string
	Selected bool
}

type adminAuditRow struct {
	At        string
	Action    string
	Account   int64
	Character string
	Target    string
	Detail    string
}

// adminAuditDate is the filter's date layout (input type=date).
const adminAuditDate = "2006-01-02"

// handleAdminAudit renders the Audit tab (GET /admin/audit/).
// ?action=, ?admin= (account id), ?from= and ?to= (dates, UTC, both
// inclusive) filter; ?before= continues after a previous page.
func (app *Application) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)
	data.SectionTabs = adminTabs("audit")
	q := r.URL.Query()
	view := &adminAuditView{}
	data.AdminAudit = view

	params := db.ListAdminAuditParams{RowLimit: adminAuditPageSize + 1}
	action := q.Get("action")
	view.Actions = append(view.Actions, adminAuditOption{Value: "", Label: "All actions"})
	for _, a := range adminAuditActions {
		sel := a.Key == action
		if sel {
			params.Action = a.Key
		}
		view.Actions = append(view.Actions, adminAuditOption{Value: a.Key, Label: a.Label, Selected: sel})
	}
	if id, err := strconv.ParseInt(q.Get("admin"), 10, 64); err == nil && id > 0 {
		params.UserID = id
	}
	if t, err := time.Parse(adminAuditDate, q.Get("from")); err == nil {
		params.Since = sql.NullTime{Time: t, Valid: true}
		view.From = t.Format(adminAuditDate)
	}
	if t, err := time.Parse(adminAuditDate, q.Get("to")); err == nil {
		params.Until = sql.NullTime{Time: t.AddDate(0, 0, 1), Valid: true}
		view.To = t.Format(adminAuditDate)
	}
	view.Filtered = params.Action != "" || params.UserID != 0 || params.Since.Valid || params.Until.Valid
	if at, src, id, ok := parseAdminAuditCursor(q.Get("before")); ok {
		params.BeforeAt = sql.NullTime{Time: at, Valid: true}
		params.BeforeSrc, params.BeforeID = src, id
		next := url.Values{}
		for _, k := range []string{"action", "admin", "from", "to"} {
			if v := q.Get(k); v != "" {
				next.Set(k, v)
			}
		}
		view.Newest = adminAuditHref(next)
	}

	view.Admins = append(view.Admins, adminAuditOption{Value: "", Label: "All admins"})
	if actors, err := app.queries.ListAdminAuditActors(ctx); err != nil {
		logging.Errorf("admin: list audit admins: %v", err)
	} else {
		for _, a := range actors {
			label := "Account " + strconv.FormatInt(a.UserID, 10)
			if a.CharacterName != "" {
				label = a.CharacterName + " (account " + strconv.FormatInt(a.UserID, 10) + ")"
			}
			view.Admins = append(view.Admins, adminAuditOption{Value: strconv.FormatInt(a.UserID, 10), Label: label, Selected: a.UserID == params.UserID})
		}
	}

	rows, err := app.queries.ListAdminAudit(ctx, params)
	if err != nil {
		logging.Errorf("admin: list audit: %v", err)
		data.Error = "The audit log could not be read; check the server log."
	}
	if len(rows) > adminAuditPageSize {
		last := rows[adminAuditPageSize-1]
		rows = rows[:adminAuditPageSize]
		next := url.Values{}
		for _, k := range []string{"action", "admin", "from", "to"} {
			if v := q.Get(k); v != "" {
				next.Set(k, v)
			}
		}
		next.Set("before", fmt.Sprintf("%d.%d.%d", last.At.UnixNano(), last.Src, last.ID))
		view.Older = adminAuditHref(next)
	}
	for _, row := range rows {
		view.Rows = append(view.Rows, adminAuditRow{
			At:        row.At.UTC().Format("Jan 2 2006, 15:04") + " UTC",
			Action:    adminAuditLabel(row.Action),
			Account:   row.UserID,
			Character: row.CharacterName,
			Target:    row.Target,
			Detail:    row.Detail,
		})
	}
	app.render(ctx, w, http.StatusOK, "admin_audit.html", data)
}

// adminAuditHref is the Audit tab's address with the given query.
func adminAuditHref(v url.Values) string {
	if len(v) == 0 {
		return "/admin/audit/"
	}
	return "/admin/audit/?" + v.Encode()
}

// parseAdminAuditCursor reads a ?before= cursor: the last row's time
// in Unix nanoseconds, its source table (1 admin_audit, 2 notices)
// and its id, dot separated.
func parseAdminAuditCursor(raw string) (time.Time, int32, int64, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return time.Time{}, 0, 0, false
	}
	ns, err1 := strconv.ParseInt(parts[0], 10, 64)
	src, err2 := strconv.ParseInt(parts[1], 10, 32)
	id, err3 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || ns <= 0 || id <= 0 {
		return time.Time{}, 0, 0, false
	}
	return time.Unix(0, ns).UTC(), int32(src), id, true
}
