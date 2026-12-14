package app

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"slices"
	"sync"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
)

// pageData is the view model shared by the templates.
type pageData struct {
	module.ShellData
	WebAuthnQR         *webauthnQRDeviceView
	Home               *homeView
	CharChars          []assetCharLink
	CharacterPage      *characterView
	Killmails          *killmailsView
	KillmailChars      []assetCharLink
	Industry           *industryView
	IndustryChars      []assetCharLink
	JobsPage           *jobsView               // My Jobs: every job across the characters in scope
	MiningPage         *miningView             // Mining Ledger: the ledgers of the characters in scope
	IndustryStructures *industryStructuresView // My Structures: engineering complexes and refineries
	ServerStatus       *serverStatusView
	ESIHealth          *esiHealthView // Overview bar: ESI health and Tranquility players (signed-in Home only)
	Corps              []corpView
	CorpOptions        []corpOption // the corporations the Corporation page can show
	CorpChars          []assetCharLink
	Assets             *assetsPageView
	AssetsChars        []assetCharLink
	Planets            *planetsView
	PlanetsChars       []assetCharLink
	Market             *marketView
	MarketTrends       *marketTrendsView
	MarketLP           *marketLPView
	MarketBaskets      *marketBasketView
	Profit             *profitView
	ProfitBlueprint    *profitBlueprintView
	Items              *itemsView
	Search             *searchPageView
	SkillsChars        []assetCharLink
	Sync               *syncView
	Admin              *adminView
	// NoticeAdmin is the Admin page's Notices tab (notices.go).
	NoticeAdmin *noticesAdminView
	// AdminAudit is the Admin page's Audit tab (admin_audit.go).
	AdminAudit *adminAuditView
	// ESIDetails is the Admin page's ESI Details tab
	// (admin_esi.go).
	ESIDetails *esiDetailsView
	// AdminUsage is the Admin page's Usage tab (admin_usage.go).
	AdminUsage *adminUsageView
	// AdminOverview is the Admin page's Overview tab (admin_overview.go).
	AdminOverview *adminOverviewView
	// AdminSystem is the Admin page's System tab (admin_system.go).
	AdminSystem *adminSystemView

	// Legal is the /license/ page (license_page.go).
	Legal *legalView

	// Changelog is the /changelog/ page (changelog_page.go).
	Changelog *changelogView

	// Notifications is the /notifications/ page.
	Notifications *notificationsView

	// Link is the sign-up and character-link chooser (/auth/link).
	Link *linkView
	// Confirm asks where a waiting sign-in goes (/auth/confirm).
	Confirm *confirmView
	// Merge finishes moving one account into another (/auth/merge).
	Merge *mergeView

	// CorpSettings is the /corporations/settings/ page (corp_select.go).
	CorpSettings      *corpSettingsView
	CorpAssetSettings *corpAssetSettingsView

	// Fleets (fleets.go): the board, one fleet's page, the planner,
	// history, and the answer for a fleet the viewer cannot see.
	Fleets    *fleetsView
	Op        *opView
	FleetLive *fleetLiveView
	// FleetExample is the public example of a running fleet.
	FleetExample *fleetExampleView
	OpForm       *opFormView
	PAPs         *papsView
	FleetHidden  *fleetHiddenView
	// FleetPermissions: who else runs an owner's fleets and doctrines.
	FleetPermissions *fleetPermissionsView
	// FleetReport is a fleet's Report tab; FleetLeaders the leaderboards.
	FleetReport  *fleetReportView
	FleetLeaders *fleetLeadersView

	// Public pilot page (/pilot/): a stranger's public record, and
	// their place on the fleet leaderboard.
	PilotFleet *fleetRecordView
	Pilot      *pilotView
	// PilotIntel is the pilot page's intel section (pilot_intel.go).
	PilotIntel *pilotIntelView

	// Public corporation & alliance pages (/corporation/,
	// /alliance/): an organization's public record.
	Corporation *corporationPageView
	Alliance    *alliancePageView
	// AllianceSov is the alliance page's sovereignty block.
	AllianceSov *allianceSovView

	// Solar system & station pages (/system/, /station/): an SDE
	// place record.
	System  *systemPageView
	Station *stationPageView
	Region  *regionPageView

	// The universe map (/map/): the stored payload's URL and the
	// region index.
	Map *mapPageView

	// The killboard (/intel/kills/, /intel/kill/{id}/).
	Killboard *killboardView
	// The killboard's leaderboards (/intel/kills/top/).
	KillLeaders *killLeadersView
	// Sov is the sovereignty tracker (intel_sov_page.go).
	Sov      *sovPageView
	KillPage *killPageView

	// Battle reports (/intel/battles/, /intel/battle/{id}/).
	Battles *battlesView
	Battle  *battleView

	// Scans (/intel/scan/, /intel/scan/{id}/).
	Scan *scanPageView
	// ScanCompare (/intel/scan/compare/).
	ScanCompare *scanCompareView

	// Intel channels (/intel/channels/, /intel/channels/{id}/).
	Channels *channelListView
	Channel  *channelView
	// IntelFeed is the cross-channel feed page (/intel/feed/).
	IntelFeed *intelFeedView
	// IntelDashboard is the intel workbench dashboard (/intel/workbench/).
	IntelDashboard *intelDashboardView
	// Workbench is the intel workbench page (/intel/workbench/{id}/).
	Workbench *workbenchView

	// Player structure page (/structure/): the local structure
	// record.
	Structure *structurePageView

	// Character management page (/characters/).
	CharactersPage *charactersView

	// Factor is the second-factor page (/auth/factor).
	Factor *factorView
	// Enroll is forced 2FA enrollment (/auth/enroll).
	Enroll *enrollView
	// Security is the settings Security section.
	Security *securityView
	APIKeys  *apiKeysView // Settings, API tab (market_api_keys.go)
	// SecurityCodes is the shown-once recovery code page.
	SecurityCodes *securityCodesView
}

func (p *pageData) Shell() *module.ShellData {
	return &p.ShellData
}

// switcherEntry is one linked character in the header switcher.
type switcherEntry = module.SwitcherEntry

// skillRow is one line of the character-page skills table.

// skillRow is one line of the home-page skills table.
type skillRow struct {
	Name    string
	TypeID  int64
	Trained string // trained level, roman
	Active  string // active level, roman
	SP      string // formatted
	// TrainedLvl is the numeric trained level (0-5) driving the
	// in-game 5-box level indicator. NextLvl/NextState mark the
	// level currently training ("training") or sitting in the
	// queue ("queued"); NextState is "" when neither applies.
	TrainedLvl int
	NextLvl    int
	NextState  string
}

// sectionForPage maps a template file to the top-nav branch that
// contains it (see templates/base.html). Handlers whose page lives
// in a different branch than its template suggests, the corp
// killmails view reuses killmails.html, set pageData.Section
// explicitly and render leaves it alone.
// sectionFor is the section a page renders in: its own, unless the
// same address is listed under the section its reader came from too
// (Doctrines under Corporation and Fleets), and then that one. A page
// file that backs different addresses in two sections (the pilot's and
// the corporation's killmails) keeps its own.
func sectionFor(page, last string) string {
	home := sectionForPage(page)
	if last == "" || last == home {
		return home
	}
	hrefs := map[string]bool{}
	for _, e := range sectionNav[home] {
		if slices.Contains(e.Pages, page) {
			hrefs[e.Href] = true
		}
	}
	for _, e := range sectionNav[last] {
		if hrefs[e.Href] && slices.Contains(e.Pages, page) {
			return last
		}
	}
	return home
}

func sectionForPage(page string) string {
	if p, ok := registeredPages[page]; ok && p.Section != "" {
		return p.Section
	}
	switch page {
	case "home.html":
		return "home"
	case "character.html", "characters.html",
		"assets.html",
		"killmails.html", "notifications.html":
		return "pilot"
	case "fleets.html", "fleet.html", "fleet_composition.html", "fleet_form.html", "fleet_history.html", "fleet_hidden.html", "fleet_permissions.html", "fleet_report.html", "fleet_leaders.html", "fleet_srp.html", "srp.html", "fleet_example.html":
		return "fleets"
	case "industry.html", "industry_jobs.html", "industry_mining.html", "industry_structures.html", "planets.html":
		return "industry"
	case "market.html", "market_trends.html", "market_lp.html", "market_baskets.html", "market_basket.html",
		"profit.html", "system.html", "station.html", "structure.html", "region.html":
		return "market"
	case "items.html":
		return "tools"
	case "corporations.html", "corp_settings.html", "corp_asset_settings.html":
		return "corporation"
	case "map.html":
		return "map"
	// The public pilot, corporation and alliance profiles are the
	// killboard's entity pages.
	case "killboard.html", "killboard_top.html", "kill.html", "pilot.html", "corporation.html", "alliance.html", "intel_sov.html", "battles.html", "battle.html", "scans.html", "scan.html", "scan_compare.html", "channels.html", "channel.html", "feed.html", "intel_workbench.html":
		return "intel"
	case "sync.html":
		// The Sync page is a tab of the Admin page now; it
		// reads as part of that section.
		return "admin"
	case "admin.html", "admin_notices.html", "admin_esi.html", "admin_usage.html", "admin_system.html", "admin_accounts.html", "admin_audit.html":
		return "admin"
	}
	return ""
}

// Parsed template sets, one per page file. The templates are embedded
// in the binary and cannot change while it runs, so each set is parsed
// once, on first use, and shared by every request after that (a parsed
// set is safe to execute from many requests at once).
var (
	pageTemplates     sync.Map // page file -> *template.Template: base layout + partials + page
	fragmentTemplates sync.Map // page file -> *template.Template: partials + page (live-region fragments)
)

// pageSharedTemplates are the files every full page is parsed with:
// the layout and the partials any page may use. One list, so that
// nothing else parsing a page into the same cache can leave one out.
var pageSharedTemplates = []string{"templates/base.html", "templates/wordmark.html", "templates/notifybell.html", "templates/balancechart.html", "templates/walletflow.html", "templates/charselector.html", "templates/fitbrowser.html", "templates/fit_workbench.html", "templates/locked.html", "templates/sectiontabs.html", "templates/historysection.html", "templates/abyssalhowto.html", "templates/contractcards.html", "templates/contractlist.html", "templates/reportcard.html", "templates/mapview.html", "templates/themepicker.html", "templates/noticebanners.html", "templates/yourorders.html", "templates/reqicons.html", "templates/itemsheet.html", "templates/item_components.html", "templates/sharecard.html", "templates/fleetboard.html", "templates/fleetparts.html", "templates/pager.html", "templates/sectorheat.html", "templates/reactions_parts.html", "templates/chain_map.html"}

// parsedTemplate returns the cached set for page, parsing it (with
// the shared files first) the first time it is asked for.
func parsedTemplate(cache *sync.Map, name, page string, shared ...string) (*template.Template, error) {
	if ts, ok := cache.Load(page); ok {
		return ts.(*template.Template), nil
	}
	files := append(append([]string{}, shared...), "templates/"+page)
	ts, err := template.New(name).Funcs(linkFuncMap()).ParseFS(templatesFS, files...)
	if err != nil {
		return nil, err
	}
	// Two first requests may both parse; one result is kept.
	kept, _ := cache.LoadOrStore(page, ts)
	return kept.(*template.Template), nil
}

type shellProvider interface {
	Shell() *module.ShellData
}

func (app *Application) fillShell(ctx context.Context, shell *module.ShellData, page string) {
	// A page that sets no head metadata still shares as the site:
	// the global card, the site name and the large twitter card.
	if shell.HeadMeta == "" {
		shell.HeadMeta = module.RenderPageMeta(module.PageMeta{})
	}
	if shell.Version == "" {
		shell.Version = appVersion
	}
	if shell.BuildHash == "" {
		shell.BuildHash = runningBuild.hash
	}
	if shell.BuildHashShort == "" {
		shell.BuildHashShort = buildHashShort(shell.BuildHash)
	}
	if shell.AssetVersion == "" {
		shell.AssetVersion = staticAssetVersion()
	}
	if shell.StatusPage == "" {
		shell.StatusPage = app.cfg.statusPageOrigin
	}
	navAs := shell.NavAs
	if navAs == "" {
		navAs = page
	}
	if shell.Section == "" {
		shell.Section = sectionFor(navAs, navSectionFrom(ctx))
	}
	if shell.NavState == "" {
		shell.NavState = navStateFrom(ctx)
	}
	// Batch theme + notify widget config reads into one ListWidgetConfigs
	// lookup when signed in, preserving notifyPromptFor's first-run write.
	var shellConfigs map[string]string
	userID := app.userID(ctx)
	needTheme := !shell.ThemeAccount && !app.sessionIsDemo(ctx) && userID != 0
	needNotifyPrompt := shell.LoggedIn && shell.NotifyPrompt == nil && userID > 0
	if needTheme || needNotifyPrompt {
		if rows, err := app.queries.ListWidgetConfigs(ctx, userID); err == nil {
			shellConfigs = make(map[string]string, len(rows))
			for _, r := range rows {
				shellConfigs[r.WidgetID] = r.Config
			}
		} else {
			logging.Errorf("shell: widget configs for user %d: %v", userID, err)
		}
	}
	if shellConfigs != nil {
		app.applyAccountThemeWith(ctx, shell, shellConfigs)
	} else {
		app.applyAccountTheme(ctx, shell)
	}
	if shell.Notice == "" {
		shell.Notice = app.sessions.PopString(ctx, sessionFlash)
	}
	if shell.NavPage == "" {
		shell.NavPage = page
	}
	if shell.NavCharacter == 0 {
		shell.NavCharacter = navCharacterFrom(ctx)
	}
	shell.NavLinks = navLinksFor(shell.Section, navAs, shell.NavCharacter)
	if !shell.LoggedIn {
		shell.NavLinks = filterAnonNavLinks(shell.NavLinks, app.cfg.publicTools)
	}
	shell.NavGroups = navGroupsFor(shell.NavLinks)
	// A handler that set its own tab strip (the Admin pages,
	// whose strip is the Admin tabs) keeps it; every other
	// page's strip comes from its nav section.
	if len(shell.SectionTabs) == 0 {
		tabs, sub := sectionTabsGrouped(shell.NavLinks, shell.Section)
		shell.SectionTabs = tabs
		// A detail page may bring its own second row (one fleet's tabs).
		if len(shell.SectionSubTabs) == 0 {
			shell.SectionSubTabs = sub
		}
	}
	shell.BottomNav, shell.BottomSections = bottomNavFor(shell.NavLinks, shell.NavGroups, shell.Section)
	if len(shell.Scripts) == 0 {
		if p, ok := registeredPages[page]; ok {
			shell.Scripts = p.Scripts
		}
	}
	// One read of the account's characters serves both the header
	// switcher and the admin check behind the Admin nav menu.
	if shell.LoggedIn && (shell.Switcher == nil || !shell.IsAdmin) {
		characters := app.sessionCharacters(ctx)
		if shell.Switcher == nil {
			shell.Switcher = app.switcherEntriesFor(ctx, characters)
		}
		if !shell.IsAdmin {
			shell.IsAdmin = app.adminAmong(characters)
		}
	}
	// The sidebar's Admin menu lists the Admin tabs; on an Admin
	// page it is that page's own strip, so its tab is marked.
	if shell.IsAdmin {
		if shell.Section == "admin" && len(shell.SectionTabs) > 0 {
			shell.AdminNav = shell.SectionTabs
		} else {
			shell.AdminNav = adminTabs("")
		}
	}
	for _, entry := range shell.Switcher {
		if entry.Active {
			shell.CharacterName = entry.Name
			break
		}
	}
	if shell.LoggedIn && shell.SheetSwitcher == nil {
		shell.SheetSwitcher, shell.SheetMoreCount = sheetSwitcherCap(shell.Switcher)
	}
	if shell.LoggedIn && shell.Notify == nil {
		shell.Notify = app.notifyBadgeFor(ctx, app.userID(ctx))
	}
	if shell.LoggedIn && !shell.Demo {
		shell.Demo = app.isDemoUser(ctx, app.userID(ctx))
	}
	if shell.LoggedIn && shell.NotifyPrompt == nil {
		if shellConfigs != nil {
			var prefs notifyPrefs
			if blob, ok := shellConfigs[notifyConfigID]; ok {
				prefs = parseNotifyPrefs(blob)
			}
			shell.NotifyPrompt = app.notifyPromptForWith(ctx, userID, prefs)
		} else {
			shell.NotifyPrompt = app.notifyPromptFor(ctx, userID)
		}
	}
	if shell.LoggedIn {
		shell.NotifyPoll = app.cfg.notifyPoll
	}
	if shell.LoggedIn && !shell.AxonPaired {
		if n, err := app.queries.CountIntelTokens(ctx, app.userID(ctx)); err == nil && n > 0 {
			shell.AxonPaired = true
		}
	}
	if shell.Banners == nil {
		if b := app.noticeBannersFor(ctx, shell.LoggedIn); b != nil {
			shell.Banners = b
		}
	}
	if shell.LoggedIn && shell.ViewerChars == nil {
		shell.ViewerChars = make(map[int64]bool, len(shell.Switcher))
		for _, entry := range shell.Switcher {
			shell.ViewerChars[entry.ID] = true
		}
	}
}

func (app *Application) applyAccountThemeWith(ctx context.Context, shell *module.ShellData, configs map[string]string) {
	if !shell.ThemeAccount && !app.sessionIsDemo(ctx) {
		if userID := app.userID(ctx); userID != 0 {
			shell.ThemeAccount = true
			if blob, ok := configs[themeConfigID]; ok {
				prefs := parseThemePrefs(blob)
				shell.ThemeStored = true
				shell.ThemeScheme = prefs.Scheme
				shell.ThemeTier = prefs.Tier
				shell.ThemeBackdrop = prefs.Backdrop
				shell.ThemeVision = prefs.Vision
				shell.ThemeStarsOnly = prefs.StarsOnly
			}
		}
	}
}

func (app *Application) applyAccountTheme(ctx context.Context, shell *module.ShellData) {
	// The demo account is shared by every visitor and cannot save,
	// so it renders like a signed-out load: the theme stays in this
	// browser (boot.js), where a visitor can still try every scheme.
	if !shell.ThemeAccount && !app.sessionIsDemo(ctx) {
		if userID := app.userID(ctx); userID != 0 {
			shell.ThemeAccount = true
			if prefs, stored := app.themePrefsFor(ctx, userID); stored {
				shell.ThemeStored = true
				shell.ThemeScheme = prefs.Scheme
				shell.ThemeTier = prefs.Tier
				shell.ThemeBackdrop = prefs.Backdrop
				shell.ThemeVision = prefs.Vision
				shell.ThemeStarsOnly = prefs.StarsOnly
			}
		}
	}
}

func (app *Application) render(ctx context.Context, w http.ResponseWriter, status int, page string, data any) {
	switch d := data.(type) {
	case pageData:
		app.fillShell(ctx, &d.ShellData, page)
		data = d
	case *pageData:
		app.fillShell(ctx, &d.ShellData, page)
	case shellProvider:
		app.fillShell(ctx, d.Shell(), page)
	}

	ts, err := parsedTemplate(&pageTemplates, "base", page, pageTemplateFiles(page)...)
	if err != nil {
		logging.Errorf("parse template %s: %v", page, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	buf := new(bytes.Buffer)
	if err := ts.ExecuteTemplate(buf, "base", data); err != nil {
		logging.Errorf("execute template %s: %v", page, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	// First-render metric: the data load is done, so a scope with
	// nothing still on its way rendered complete. Fragments and
	// status reads carry no scope and never count.
	if status == http.StatusOK {
		if scope := pageScope(ctx); scope != "" {
			app.noteRender(app.pendingPageWantCount(ctx, scope) == 0)
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// friendlyLoginError maps the ?error= codes produced by the SSO
// callback to safe, human messages. Unknown codes render nothing, the
// raw parameter is never echoed back to the page.
func friendlyLoginError(code string) string {
	switch code {
	case "denied":
		return "EVE login was cancelled or denied. You can try again whenever you're ready."
	case "state":
		return "That login attempt couldn't be verified. It may have expired. Please try logging in again."
	case "exchange", "verify":
		return "EVE login failed while completing sign-in. Please try again."
	case "save":
		return "You signed in at EVE, but saving your character failed here. Please try again."
	case "unconfigured":
		return "EVE SSO is not configured on this server yet."
	case "notallowed":
		return "This EveSynapse is limited to particular characters, corporations or alliances, and that character isn't among them. If you already have an account here, sign in with a character linked to it."
	case "signuppaused":
		return "New sign-ups are paused on this EveSynapse right now. If you already have an account here, sign in with a character linked to it."
	case "busytool":
		return "That tool is open to signed-in visitors only for now, to keep the server responsive. Sign in with EVE to use it."
	case "allowcheck":
		return "EveSynapse couldn't check whether that character may sign up here, because EVE's API didn't answer. Please try again in a minute."
	case "demooff":
		return "The public demo account is turned off on this instance. Sign in with EVE to continue."
	default:
		return ""
	}
}

func (app *Application) handleHome(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	loggedIn := app.sessions.GetBool(ctx, sessionAuthenticated)
	data := pageData{
		LoggedIn:      loggedIn,
		CharacterName: app.sessions.GetString(ctx, sessionCharacterName),
		SSOConfigured: app.cfg.SSOConfigured(),
	}
	// The ?error= banner explains a failed sign-in attempt; it is
	// only meaningful signed out. A stale or duplicate SSO callback
	// can bounce a signed-in user back here with an error code, and
	// showing "that login attempt couldn't be verified" above a
	// working character sheet is just confusing.
	if !loggedIn {
		data.Error = friendlyLoginError(r.URL.Query().Get("error"))
	}
	if data.LoggedIn {
		data.Home = app.buildHome(ctx, r.URL.Query().Get("customize") == "1")
	}
	// Tranquility status line: from the worker-warmed global
	// store only; absent until the first intel pass lands it.
	if status, ok := app.loadServerStatus(ctx); ok {
		data.ServerStatus = status
	}
	if data.LoggedIn {
		data.ESIHealth = app.esiHealth(ctx)
	} else {
		// The anonymous front page is the site's search face: its
		// own descriptive title (the home.html title template
		// branches on the same flag), description, canonical and
		// structured data.
		data.HeadMeta = app.HeadMeta(module.PageMeta{
			Title:          "EVE Online Fleet, Market & Fitting Tools",
			Description:    "Free EVE Online tools for fleet and market play: track pilots and wallets, plan builds and fittings, and read market data refreshed from ESI.",
			CanonicalPath:  "/",
			ImagePath:      module.FallbackImagePath,
			WebApplication: true,
		})
	}
	if !data.LoggedIn {
		// The anonymous front door is the landing page: its own
		// slim shell. Signed-in members skip it entirely and get
		// their overview, as before.
		landing := app.buildLanding()
		landing.Error = data.Error
		landing.HeadMeta = data.HeadMeta
		app.renderLanding(ctx, w, landing)
		return
	}
	// The Customize menu's Theme option opens the theme picker in
	// a modal on this page: the Settings picker's own script
	// drives it (it binds the picker's rows wherever they are).
	data.Scripts = append(data.Scripts, "/static/settings.js")
	app.render(ctx, w, http.StatusOK, "home.html", data)
}

// page is the data every signed-in page starts from.
func (app *Application) page(ctx context.Context) pageData {
	return pageData{
		LoggedIn:      true,
		CharacterName: app.sessions.GetString(ctx, sessionCharacterName),
		SSOConfigured: app.cfg.SSOConfigured(),
	}
}

// userID is the signed-in account's id; 0 when nobody is signed in.
// A context with no session data (a bare context, or one that never
// passed through the session middleware) also reads as 0, not a panic.
func (app *Application) userID(ctx context.Context) (id int64) {
	defer func() {
		if recover() != nil {
			id = 0
		}
	}()
	return int64(app.sessions.GetInt(ctx, sessionUserID))
}
