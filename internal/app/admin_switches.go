package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// The Admin page's runtime switches (Accounts tab): three reversible
// controls an admin flips during an incident without a restart, each
// stored in site_settings like the anonymous market switch
// (market_anon.go) and held live in an atomic, so a flip lands on the
// next request and survives restarts.
//
//   - Pause sign-ups: no new account is created through EVE sign-in
//     (mayCreateAccount). Existing accounts sign in and link
//     characters as usual; named admins may still sign up.
//   - Heavy tools: Appraisal, Contract Search and the Fitting
//     simulator close to visitors who are not signed in
//     (shedHeavyTools).
//   - Pause warming: the work done ahead of demand stops: the
//     history lane's walk of every pair, the warm-ahead pass and the
//     pilot and corporation killboard backfills. User syncs, region
//     sweeps and history a visitor is waiting on keep running.
// ---------------------------------------------------------------------------

// adminSwitch is one switch: its site_settings key and its words.
type adminSwitch struct {
	Key      string // form name and site_settings key
	Title    string
	OnText   string // what holds while the switch is on
	OffText  string // what holds while it is off
	OnLabel  string // the button that turns it on
	OffLabel string // the button that turns it off
	state    func(*Application) *atomic.Bool
}

var adminSwitches = []adminSwitch{
	{
		Key: "signups_paused", Title: "New sign-ups",
		OnText:  "Paused: EVE sign-in creates no new accounts. Existing accounts sign in and link characters as usual.",
		OffText: "Open: a new character signing in may create an account, within any sign-up lists.",
		OnLabel: "Pause new sign-ups", OffLabel: "Resume new sign-ups",
		state: func(app *Application) *atomic.Bool { return &app.signUpsPausedState },
	},
	{
		Key: "heavy_tools_off", Title: "Heavy tools for visitors",
		OnText:  "Closed: Appraisal, Contract Search and the Fitting simulator need a signed-in account.",
		OffText: "Open: visitors who are not signed in may use Appraisal, Contract Search and the Fitting simulator.",
		OnLabel: "Close heavy tools to visitors", OffLabel: "Reopen heavy tools to visitors",
		state: func(app *Application) *atomic.Bool { return &app.heavyToolsOffState },
	},
	{
		Key: "warming_paused", Title: "Background warming",
		OnText:  "Paused: no history backfill, warm-ahead or killboard backfill. User syncs, region sweeps and history a visitor is waiting on still run.",
		OffText: "Running: the worker fetches history, likely next pages and killboard backfill ahead of demand.",
		OnLabel: "Pause background warming", OffLabel: "Resume background warming",
		state: func(app *Application) *atomic.Bool { return &app.warmingPausedState },
	},
}

// signUpsPaused, heavyToolsOff and warmingPaused read the live state.
func (app *Application) signUpsPaused() bool { return app.signUpsPausedState.Load() }
func (app *Application) heavyToolsOff() bool { return app.heavyToolsOffState.Load() }
func (app *Application) warmingPaused() bool { return app.warmingPausedState.Load() }

// loadAdminSwitches settles every switch at startup from its stored
// setting; a switch never flipped, or a database that cannot be read,
// starts off.
func (app *Application) loadAdminSwitches(ctx context.Context) {
	for _, sw := range adminSwitches {
		row, err := app.queries.GetSiteSetting(ctx, sw.Key)
		switch {
		case err == nil:
			on := row.Value == "on"
			sw.state(app).Store(on)
			if on {
				logging.Infof("admin switch: %s is on", sw.Key)
			}
		case !errors.Is(err, pgx.ErrNoRows):
			logging.Errorf("admin switch: read %s: %v (starting off)", sw.Key, err)
		}
	}
}

// adminSwitchView is one switch as the Accounts tab shows it.
type adminSwitchView struct {
	adminSwitch
	On bool
}

// adminSwitchViews is every switch with its live state.
func (app *Application) adminSwitchViews() []adminSwitchView {
	out := make([]adminSwitchView, len(adminSwitches))
	for i, sw := range adminSwitches {
		out[i] = adminSwitchView{adminSwitch: sw, On: sw.state(app).Load()}
	}
	return out
}

// handleAdminSwitch flips one switch (POST /admin/switch, fields
// switch and state=on|off): stored first, then held live, then
// written to the audit log.
func (app *Application) handleAdminSwitch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	back := app.flashBack(w, r, "/admin/accounts/#switches")
	if r.ParseForm() != nil {
		back("That request could not be read.")
		return
	}
	var sw *adminSwitch
	for i := range adminSwitches {
		if adminSwitches[i].Key == r.Form.Get("switch") {
			sw = &adminSwitches[i]
		}
	}
	state := r.Form.Get("state")
	if sw == nil || (state != "on" && state != "off") {
		back("Nothing changed: that switch or state is not known.")
		return
	}
	if err := app.queries.UpsertSiteSetting(ctx, db.UpsertSiteSettingParams{
		Key: sw.Key, Value: state, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		logging.Errorf("admin switch: save %s=%s: %v", sw.Key, state, err)
		back("The switch could not be saved; nothing changed.")
		return
	}
	on := state == "on"
	sw.state(app).Store(on)
	app.recordAdminAudit(ctx, "switch."+sw.Key+"."+state, sw.Title, "")
	logging.Warnf("admin: account %d turned %s %s", app.userID(ctx), sw.Key, strings.ToUpper(state))
	if on {
		back(sw.Title + ": " + sw.OnText)
		return
	}
	back(sw.Title + ": " + sw.OffText)
}

// heavyToolPrefixes are the anonymous tools the heavy-tools switch
// closes: each runs real work per request.
var heavyToolPrefixes = []string{"/market/appraise/", "/contracts/search/", "/fittings/"}

// shedHeavyTools refuses visitors who are not signed in at the heavy
// tools while the heavy-tools switch is on. A page load goes to the
// front page with a note, keeping the address to return to after
// sign-in; anything else gets 503 with a short reason.
func (app *Application) shedHeavyTools(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !app.heavyToolsOff() || app.sessions.GetBool(r.Context(), sessionAuthenticated) {
			next.ServeHTTP(w, r)
			return
		}
		heavy := false
		for _, p := range heavyToolPrefixes {
			if strings.HasPrefix(r.URL.Path, p) {
				heavy = true
				break
			}
		}
		if !heavy {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && (r.Header.Get("Accept") == "" || strings.Contains(r.Header.Get("Accept"), "text/html")) {
			app.rememberReturnTo(r)
			http.Redirect(w, r, "/?error=busytool", http.StatusSeeOther)
			return
		}
		http.Error(w, "This tool is open to signed-in visitors only for now. Sign in with EVE to use it.", http.StatusServiceUnavailable)
	})
}

// waitWhileWarmingPaused holds a backfill worker while background
// warming is paused, checking again every 30 seconds until resumed or
// ctx ends.
func (app *Application) waitWhileWarmingPaused(ctx context.Context) {
	for app.warmingPaused() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}
