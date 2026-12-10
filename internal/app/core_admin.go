package app

import (
	"errors"
	"evesynapse/internal/app/module"
	"evesynapse/internal/humanize"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// The Admin page is about accounts and the people behind them: how
// many there are, who is new, and one account looked up through the
// search box, with its characters, their sign-in state and what they
// granted. What the worker is doing and how fresh anyone's data is
// belongs to this page's Sync tab, and each character here links there.
//
// ---------------------------------------------------------------------------

// adminTabs is the Admin section's tab strip, fed by every
// admin page's handler to the shared section-tabs band (the
// pagetabs slot in the page frame, the same mechanism every
// other section uses) and to the sidebar's Admin menu
// (fillShell). active is the tab key the page belongs to
// ("overview", "usage", "system", "esi", "sync", "accounts",
// "notices" or "audit"); empty marks none.
func adminTabs(active string) []module.NavLink {
	defs := []struct{ key, href, label string }{
		{"overview", "/admin/", "Overview"},
		{"usage", "/admin/usage/", "Usage"},
		{"system", "/admin/system/", "System"},
		{"esi", "/admin/esi/", "ESI & Worker"},
		{"sync", "/admin/sync/", "Sync"},
		{"accounts", "/admin/accounts/", "Accounts"},
		{"notices", "/admin/notices/", "Notices"},
		{"audit", "/admin/audit/", "Audit"},
	}
	tabs := make([]module.NavLink, len(defs))
	for i, d := range defs {
		tabs[i] = module.NavLink{Href: d.href, Label: d.label, Active: d.key != "" && d.key == active}
	}
	return tabs
}

// adminRangeTabs turns an admin page's range links into the
// shared band's sub-row: the same Last 24 hours / 7 days /
// 30 days choices, carried as section sub-tabs under the tab
// strip instead of a pill row of their own.
func adminRangeTabs(base string, links []analyticsRangeLink) []module.NavLink {
	out := make([]module.NavLink, len(links))
	for i, l := range links {
		out[i] = module.NavLink{Href: base + "?range=" + l.Key, Label: l.Label, Active: l.Active}
	}
	return out
}

// adminNewest is how many of the newest accounts are listed.
const adminNewest = 10

// adminEmptyListed is how many accounts with no characters are listed.
const adminEmptyListed = 25

// adminView is the Admin page body.
type adminView struct {
	Accounts     string // counts, formatted
	SeenToday    string
	SeenThisWeek string
	Characters   string
	Parked       string
	AnyParked    bool
	// Analytics is the first-party analytics section
	// (admin_analytics.go), built on every admin page load.
	Analytics *analyticsView
	// The anonymous-market switch (market_anon.go): its live
	// state, and whether a stored setting (rather than the
	// MARKET_ANON boot default) is what decides it.
	AnonMarketOff bool
	// Switches are the runtime switches (admin_switches.go).
	Switches         []adminSwitchView
	AnonMarketStored bool
	Newest           []adminAccountRow
	Empty            []adminAccountRow // accounts with no character linked
	EmptyMore        bool
	Lookup           characterLookupView
	NoAccount        bool              // ?account= named one that does not exist
	Account          *adminAccountView // nil until one is found
	Sections         []template.HTML   // what the modules add (the shared cache)
}

// adminAccountRow is one line of the newest-accounts list.
type adminAccountRow struct {
	ID         int64
	Created    string
	LastSeen   string
	Characters int64
	// DeleteAfter is when an account emptied by a merge is removed.
	DeleteAfter string
}

// adminAccountView is the one account the page is showing.
type adminAccountView struct {
	ID         int64
	Created    string
	LastSeen   string
	Own        bool // the reader's own account
	Admin      bool // holds an administrator character
	Characters []adminCharacterRow
}

// adminCharacterRow is one of that account's characters.
type adminCharacterRow struct {
	ID          int64
	Name        string
	Found       bool   // the one the search was for
	Tier        string // how often the worker refreshes it; empty when parked
	Parked      string // why it is not synced, when it is not
	TokenExpiry string
	Scopes      []string
}

// handleAdmin renders the Admin Overview tab (/admin/): a concise
// summary of every admin category (Usage, System, ESI & Worker,
// Accounts & Access) with direct links to each dedicated page.
// Account lookup queries (?q= or ?account=) redirect to /admin/accounts/.
func (app *Application) handleAdmin(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("q") != "" || r.URL.Query().Get("account") != "" {
		http.Redirect(w, r, "/admin/accounts/?"+r.URL.RawQuery, http.StatusFound)
		return
	}
	ctx := r.Context()
	rev, done := app.adminLivePoll(w, r)
	if done {
		return
	}
	data := app.page(ctx)
	now := time.Now()
	var anTotals analyticsTotals
	if totals, err := app.queries.AdminTotals(ctx, db.AdminTotalsParams{DayAgo: now.Add(-24 * time.Hour), WeekAgo: now.Add(-7 * 24 * time.Hour)}); err != nil {
		logging.Errorf("admin: totals: %v", err)
		data.Error = "Could not load admin data; check the server log."
	} else {
		anTotals = analyticsTotals{Accounts: totals.Accounts, Characters: totals.Characters, Parked: totals.Parked, SeenToday: totals.SeenToday, OK: true}
	}
	anonOff := app.anonMarketBlocked()
	data.AdminOverview = app.buildAdminOverview(ctx, r.URL.Query().Get("range"), anTotals, anonOff)
	data.AdminOverview.Live = newAdminLive("/admin/", data.AdminOverview.Range, rev)
	if isAdminLivePoll(r) {
		w.Header().Set("Cache-Control", "no-store")
		app.renderFragment(w, "admin.html", "admin-overview-live", data)
		return
	}
	data.SectionTabs = adminTabs("overview")
	data.SectionSubTabs = adminRangeTabs("/admin/", data.AdminOverview.Links)
	app.render(ctx, w, http.StatusOK, "admin.html", data)
}

// handleAdminAccounts renders the Admin Accounts & Access tab
// (/admin/accounts/): account totals, anonymous market switch,
// character/account lookup, empty accounts, and newest accounts.
func (app *Application) handleAdminAccounts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)
	view := &adminView{}
	data.Admin = view
	now := time.Now()

	if totals, err := app.queries.AdminTotals(ctx, db.AdminTotalsParams{DayAgo: now.Add(-24 * time.Hour), WeekAgo: now.Add(-7 * 24 * time.Hour)}); err != nil {
		logging.Errorf("admin: totals: %v", err)
		data.Error = "Could not load admin data; check the server log."
	} else {
		view.Accounts, view.SeenToday, view.SeenThisWeek = esi.FormatInt(totals.Accounts), esi.FormatInt(totals.SeenToday), esi.FormatInt(totals.SeenThisWeek)
		view.Characters, view.Parked, view.AnyParked = esi.FormatInt(totals.Characters), esi.FormatInt(totals.Parked), totals.Parked > 0
	}
	if rows, err := app.queries.ListNewestUsers(ctx, adminNewest); err != nil {
		logging.Errorf("admin: newest accounts: %v", err)
		data.Error = "Could not load admin data; check the server log."
	} else {
		for _, row := range rows {
			view.Newest = append(view.Newest, adminAccountRow{ID: row.ID, Created: rfc3339(row.CreatedAt), LastSeen: rfc3339(row.LastSeenAt), Characters: row.Characters})
		}
	}

	// The account to show: the one the character searched for belongs
	// to, or the one named outright (?account=, which is what the lists
	// on this page and the Sync page link with).
	if rows, err := app.queries.ListEmptyUsers(ctx, adminEmptyListed+1); err != nil {
		logging.Errorf("admin: empty accounts: %v", err)
	} else {
		if len(rows) > adminEmptyListed {
			rows, view.EmptyMore = rows[:adminEmptyListed], true
		}
		for _, row := range rows {
			acct := adminAccountRow{ID: row.ID, Created: rfc3339(row.CreatedAt), LastSeen: rfc3339(row.LastSeenAt)}
			if row.DeleteAfter.Valid {
				acct.DeleteAfter = rfc3339(row.DeleteAfter.Time)
			}
			view.Empty = append(view.Empty, acct)
		}
	}

	view.AnonMarketOff = app.anonMarketBlocked()
	view.Switches = app.adminSwitchViews()
	if _, err := app.queries.GetSiteSetting(ctx, siteSettingMarketAnon); err == nil {
		view.AnonMarketStored = true
	}

	found, lookup := app.lookupCharacter(ctx, r.URL.Query().Get("q"))
	view.Lookup = lookup
	var accountID, foundID int64
	if found != nil {
		accountID, foundID = found.UserID, found.CharacterID
	} else if id, err := strconv.ParseInt(r.URL.Query().Get("account"), 10, 64); err == nil && id > 0 {
		accountID = id
	}
	if accountID != 0 {
		user, uerr := app.queries.GetUser(ctx, accountID)
		characters, cerr := app.queries.ListCharactersByUser(ctx, accountID)
		switch {
		case errors.Is(uerr, pgx.ErrNoRows):
			view.NoAccount = true
		case uerr != nil || cerr != nil:
			logging.Errorf("admin: account %d: %v %v", accountID, uerr, cerr)
			data.Error = "Could not load that account; check the server log."
		default:
			account := &adminAccountView{ID: user.ID, Created: rfc3339(user.CreatedAt), LastSeen: rfc3339(user.LastSeenAt), Own: user.ID == app.userID(ctx), Admin: app.adminAmong(characters)}
			for _, ch := range characters {
				row := adminCharacterRow{
					ID: ch.CharacterID, Name: ch.Name, Found: ch.CharacterID == foundID,
					TokenExpiry: rfc3339Or(ch.TokenExpiry, "—"), Scopes: strings.Fields(ch.Scopes),
				}
				if characterSyncs(ch) {
					row.Tier = app.tierOf(ch, now).String()
				} else {
					row.Parked = linkStateWords(ch.LinkState)
				}
				account.Characters = append(account.Characters, row)
			}
			view.Account = account
		}
	}
	data.SectionTabs = adminTabs("accounts")
	app.render(ctx, w, http.StatusOK, "admin_accounts.html", data)
}

// handleAdminMarketAnon flips the anonymous-market switch
// (POST /admin/market-anon, form field state=on|off). The flip is
// live -- the next anonymous market request reads the new state --
// and persisted in site_settings, so it also survives a restart;
// MARKET_ANON only ever supplied the boot default. Turning it off
// restores the pre-switch behavior for anonymous visitors (stored
// book not served, no market wants queued); signed-in visitors
// are never affected.
func (app *Application) handleAdminMarketAnon(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	back := app.flashBack(w, r, "/admin/accounts/")
	if r.ParseForm() != nil {
		back("That request could not be read.")
		return
	}
	var off bool
	switch r.Form.Get("state") {
	case "off":
		off = true
	case "on":
		off = false
	default:
		back("Nothing changed: the switch needs a state of on or off.")
		return
	}
	if err := app.setAnonMarketOff(ctx, off); err != nil {
		logging.Errorf("admin: flip anonymous market switch: %v", err)
		back("The switch could not be saved; nothing changed.")
		return
	}
	by := app.userID(ctx)
	if off {
		app.recordAdminAudit(ctx, "market_anon.off", "Anonymous market access", "")
		logging.Warnf("admin: account %d turned anonymous market access OFF", by)
		back("Anonymous market access is now off: the stored book is not served to anonymous visitors and their market views queue no wants, until you turn it back on here.")
		return
	}
	app.recordAdminAudit(ctx, "market_anon.on", "Anonymous market access", "")
	logging.Warnf("admin: account %d turned anonymous market access ON", by)
	back("Anonymous market access is now on: anonymous visitors get the stored sweep book and may queue market wants.")
}

// handleAdminAccountRemove deletes one account and everything it owns
// (POST /admin/accounts/remove). An administrator's request only, and
// only for an account named twice: in the form, and typed out by hand.
// Never the administrator's own account, and never one that holds an
// administrator character.
func (app *Application) handleAdminAccountRemove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	back := app.flashBack(w, r, "/admin/accounts/")
	if r.ParseForm() != nil {
		back("That request could not be read.")
		return
	}
	id, err := strconv.ParseInt(r.Form.Get("account"), 10, 64)
	if err != nil || id <= 0 || strings.TrimSpace(r.Form.Get("confirm")) != strconv.FormatInt(id, 10) {
		back("Nothing was removed: type the account's number to confirm.")
		return
	}
	by := app.userID(ctx)
	if id == by {
		back("Nothing was removed: that is your own account.")
		return
	}
	characters, err := app.queries.ListCharactersByUser(ctx, id)
	if err != nil {
		logging.Errorf("admin: remove account %d: %v", id, err)
		back("The account could not be read; nothing was removed.")
		return
	}
	if app.adminAmong(characters) {
		back("Nothing was removed: that account holds an administrator character. Take its id out of EVE_ADMIN_CHARACTER_IDS first.")
		return
	}
	n, err := app.queries.DeleteUser(ctx, id)
	switch {
	case err != nil:
		logging.Errorf("admin: remove account %d: %v", id, err)
		back("The account could not be removed; check the server log.")
	case n == 0:
		back("There is no account with that number.")
	default:
		names := make([]string, 0, len(characters))
		for _, ch := range characters {
			names = append(names, ch.Name)
		}
		app.recordAdminAudit(ctx, "account.remove", "Account "+strconv.FormatInt(id, 10), strings.Join(names, ", "))
		logging.Warnf("admin: account %d removed account %d and its %s", by, id, humanize.Plural(len(characters), "character"))
		back("Account " + strconv.FormatInt(id, 10) + " was removed, with its " + humanize.Plural(len(characters), "character") + " and their stored data.")
	}
}
