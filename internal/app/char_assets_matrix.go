package app

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The Assets page as a three-pane matrix: a station directory on
// the left (stored per-location values, schema 119), the selected
// place's stacks in the middle under the hangar divisions, and a
// ship inspector on the right when an assembled ship is selected.
//
// State lives in the query string so every view is a link: scope
// (all characters, or a comma-separated set of character IDs),
// loc, tab, can (a drilled-into container), ship (the inspected
// ship), q (account search) and sort. Saved quick filters
// (below) store a q/tab/scope triple under a name the user chose.
// ---------------------------------------------------------------------------

// maxMatrixRows caps one matrix render, the doctrine bound for a
// page: the most valuable stacks show, the rest are counted.
const maxMatrixRows = 100

// assetDirEntry is one row of the station directory: a place the
// account holds things in, with its folded value (schema 119) or,
// for a character whose first fold has not landed yet, counts
// folded from the snapshot at render with no value claimed.
type assetDirEntry struct {
	LocationID int64
	All        bool // the global row: every place in scope summed
	Title      string
	Loc        placeRef
	SecKnown   bool
	SecText    string
	SecTier    int
	Region     string
	Stacks     int64
	Ships      int64
	Items      int64
	Value      float64
	volume     float64 // folded top-level volume; the matrix header reads it
	ValueText  string
	HasValue   bool  // at least one stack here has a house price
	Unpriced   int64 // stacks no house price could value
	ShareClass string
	Selected   bool
	Href       string
}

// assetCharOption is one row of the character scope checklist:
// the character, its custom tags as chips, and the URL that
// toggles it in or out of the scope.
type assetCharOption struct {
	ID         int64
	Name       string
	Image      string
	Tags       []string // the character's custom tags, split for chips
	TagsText   string   // the stored tag string, for the search filter
	Checked    bool
	ToggleHref string
	OnlyHref   string // the URL that scopes the page to this character alone
}

// assetScopeSelector is the character scope control: a button
// naming the current selection over a searchable checklist of
// the account's characters.
type assetScopeSelector struct {
	Label      string // "All characters", selected names, or "N characters"
	All        bool
	AllHref    string // the reset: every character in scope
	Chars      []assetCharOption
	FeeMode    bool
	ActiveOn   bool
	ActiveName string
	ActiveHref string
	BestOn     bool
	BestHref   string
	Info       string
}

// assetTab is one hangar division pill of the matrix.
type assetTab struct {
	ID     string
	Label  string
	Count  int
	Active bool
	Href   string
}

// assetCanCard is one container at the selected place, drawn as a
// folder: what is inside it is one click down.
type assetCanCard struct {
	ItemID    int64
	OwnerName string
	Name      string
	TypeName  string
	Stacks    int // stacks inside, at any depth
	ValueText string
	Href      string
	HueClass  string // the card icon box's accent, by position in the strip
}

// assetMatrixRow is one stack line of the matrix.
type assetMatrixRow struct {
	ItemID    int64
	OwnerID   int64
	OwnerName string // set when the scope spans characters
	Name      string
	TypeName  string // set when Name is the name its owner gave it
	TypeID    int64
	GroupName string
	IconURL   string
	Pip       string // the tech pip on the icon box (T2, FAC, CAP...), empty for none
	PipClass  string
	Assembled bool // an assembled ship: the row opens the inspector
	ShipHref  string
	ItemHref  string // a plain stack: the row selects it for the inspector's summary
	Selected  bool
	Where     string // search hits: the containment chain, outermost first
	Note      string // BPC
	// Loadout chips, for ships holding anything.
	HasLoadout      bool
	Inside          int
	High, Mid, Low  int
	Sub, Rig, Cargo int
	Quantity        string
	VolumeText      string
	ValueText       string // empty when no house price knows the stack
	ValueNote       string // abyssal estimate age or "Rolls requested"
	IsAbyssal       bool
	// Spark is the value's hover card: the unit price's stored
	// 30-day line in The Forge, the house price region.
	Spark template.HTML
}

// assetSlotRow is one grouped line of the inspector: a module type
// and how many of it are fitted (or stacked, in the cargo section).
type assetSlotRow struct {
	ItemID        int64
	TypeID        int64
	Name          string
	Qty           int64
	ValueText     string
	ValueNote     string
	Sub           string // the cargo section's bay label
	Highlighted   bool
	ItemHref      string                   // overrides generic itemLink (e.g. abyssal base module)
	ContractsHref string                   // abyssal family filter link when mutated
	RollScore     string                   // e.g. "Roll 84/100" when scored
	Stats         *itemsheet.ItemStatsView // per-item rolled stats for fitted/cargo abyssals
}

// assetSlotSection is one slot family of the inspector.
type assetSlotSection struct {
	Title string
	Note  string // the ESI flag family, as the design shows it
	Rows  []assetSlotRow
}

// assetInspector is the right pane for one selected row: for an
// assembled ship, its fit by slot family, each module priced, and
// the EFT of the fit built by the fitting tool's own exporter;
// for anything else, the summary panel (Fallback): where the
// stack sits, how much of it there is, and what it is worth.
type assetInspector struct {
	ItemID        int64
	TypeID        int64
	Name          string
	TypeName      string
	GroupName     string
	IconURL       string
	Pip           string
	PipClass      string
	OwnerName     string
	TotalText     string
	PricedNote    string
	Sections      []assetSlotSection
	EFT           string
	CloseHref     string
	VolumeText    string
	MarketHref    string
	ItemHref      string
	ContractsHref string
	Stats         *itemsheet.ItemStatsView
	// Abyssal per-item metadata when a mutated singleton has a stored roll.
	RollScore          string
	AbyssalSource      string
	AbyssalSourceHref  string
	AbyssalMutator     string
	AbyssalMutatorHref string
	BasePriceText      string
	BasePriceNote      string
	// The summary panel for a non-ship selection.
	Fallback     bool
	QuantityText string
	ValueText    string
	ValueNote    string
}

// assetMatrix is the middle pane for one selected place (or for
// every place, when Global).
type assetMatrix struct {
	Global     bool
	Title      string
	CrumbLoc   string   // the selected place's name, for the breadcrumb (Title becomes the can's name inside one)
	ListHref   string   // back to the directory state: no place, container or search picked
	Loc        placeRef // Title classified for the link policy
	SecKnown   bool
	SecText    string
	SecTier    int
	Region     string
	Stacks     int64
	VolumeText string
	ValueText  string
	Unpriced   int64
	Tabs       []assetTab
	Cans       []assetCanCard
	CansStacks int
	InCan      string // the drilled-into container's name, when in one
	CanBack    string // href out of the container
	Rows       []assetMatrixRow
	Pager      *pageNav
	Sort       string
	SortDir    string // "asc" or "desc"
	SortHrefs  map[string]string
	Inspector  *assetInspector
}

// assetSearch is the middle pane in search mode: flat matching
// stacks across the scope, each saying where it is and whose it is.
type assetSearch struct {
	Query       string
	TotalStacks int
	Characters  int // characters with at least one hit
	Only        bool
	Rows        []assetMatrixRow
	Pager       *pageNav
	Sort        string
	SortDir     string
	SortHrefs   map[string]string
}

// assetFilterChip is one saved quick filter on the page.
type assetFilterChip struct {
	Name string
	Href string
}

// assetsPageView is the Assets page body.
type assetsPageView struct {
	Loaded        bool
	Deep          bool // a place, container or search is picked, so a phone shows the main pane instead of the directory
	Warming       bool
	Syncing       []string // characters in scope whose first sync has not landed
	Stacks        int64
	TotalItems    int64
	Places        int
	TotalText     string // the account's total estimated value, from the stored fold
	HasTotal      bool
	ActingName    string
	ScopeAll      bool
	MixedSelector bool
	Selector      assetScopeSelector
	Directory     []assetDirEntry
	Matrix        *assetMatrix
	Search        *assetSearch
	Filters       []assetFilterChip
	// The state the save-filter form carries.
	FormQuery     string
	FormTab       string
	FormScope     string
	BuyBasis      bool
	BasisMarkHref string
	BasisBuyHref  string
}

// assetPageState is the parsed query-string state of the page.
type assetPageState struct {
	scopeAll bool
	scopeIDs []int64 // the selected characters, in account order, when not scopeAll
	corpIDs  []int64 // selected corporations, separate from character IDs
	loc      string  // "", "all", or a location id
	tab      string
	can      int64
	ship     int64
	item     int64 // a plain stack selected for the inspector's summary panel
	query    string
	sort     string
	dir      string // "asc" or "desc"
	page     int    // 1-based page number
	hasPage  bool   // true when ?page= was explicitly passed
	buyBasis bool   // true when ?basis=buy ("Instant cash-out")
}

// defaultAssetSortDir is the natural initial direction for each sort column.
func defaultAssetSortDir(sortKey string) string {
	if sortKey == "name" {
		return "asc"
	}
	return "desc"
}

// inScope reports whether a character is in the page's scope.
func (st assetPageState) inScope(id int64) bool {
	if st.scopeAll {
		return true
	}
	for _, s := range st.scopeIDs {
		if s == id {
			return true
		}
	}
	return false
}

// joinIDList renders a character ID set the way the scope
// parameter carries it: comma-separated.
func joinIDList(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}

// scopeParam is the scope parameter's value for the current
// set. The explicit empty scope (nothing selected) spells
// itself "none", so links built from it keep the state.
func (st assetPageState) scopeParam() string {
	if !st.scopeAll && len(st.scopeIDs) == 0 && len(st.corpIDs) == 0 {
		return "none"
	}
	var parts []string
	for _, id := range st.scopeIDs {
		parts = append(parts, strconv.FormatInt(id, 10))
	}
	for _, id := range st.corpIDs {
		parts = append(parts, "corp:"+strconv.FormatInt(id, 10))
	}
	return strings.Join(parts, ",")
}

func (st assetPageState) scopeParamForSelector() string {
	if st.scopeAll {
		return ""
	}
	return st.scopeParam()
}

var assetTabs = []struct{ id, label string }{
	{"all", "All Assets"},
	{"ships", "Ship Hangar"},
	{"items", "Item Hangar"},
	{"cans", "Station Cans"},
}

func validAssetTab(id string) bool {
	for _, t := range assetTabs {
		if t.id == id {
			return true
		}
	}
	return false
}

// parseAssetPageState reads the page's query-string state,
// defaulting anything unrecognized to the plain view.
func parseAssetPageState(q url.Values, characters []db.Character, active db.Character, corps []assetOwner) assetPageState {
	st := assetPageState{tab: "all", sort: "value", scopeAll: true}
	owners := append(characterAssetOwners(characters), corps...)
	scope := parseOwnerScope(q.Get("scope"), owners)
	if !scope.all {
		st.scopeAll = false
		for _, owner := range owners {
			if scope.has(owner) {
				if owner.Kind == "corp" {
					st.corpIDs = append(st.corpIDs, owner.ID)
				} else {
					st.scopeIDs = append(st.scopeIDs, owner.ID)
				}
			}
		}
		// Preserve the old canonical character-only URLs when no mixed
		// owners are offered; a stale corporate token must not widen.
		raw := q.Get("scope")
		if len(corps) == 0 && raw != "none" && !strings.Contains(raw, "corp:") &&
			(len(st.scopeIDs) == 0 || len(st.scopeIDs) == len(characters)) {
			st.scopeAll, st.scopeIDs = true, nil
		}
	}
	// The search form's Only box, kept from the old page: it
	// narrows the scope to the acting character.
	if q.Get("only") == "1" {
		st.scopeAll, st.scopeIDs = false, []int64{active.CharacterID}
		st.corpIDs = nil
	}
	st.loc = q.Get("loc")
	if tab := q.Get("tab"); validAssetTab(tab) {
		st.tab = tab
	}
	st.can, _ = strconv.ParseInt(q.Get("can"), 10, 64)
	st.ship, _ = strconv.ParseInt(q.Get("ship"), 10, 64)
	st.item, _ = strconv.ParseInt(q.Get("item"), 10, 64)
	st.query = strings.TrimSpace(q.Get("q"))
	st.buyBasis = strings.EqualFold(strings.TrimSpace(q.Get("basis")), "buy")
	switch q.Get("sort") {
	case "name", "volume", "stacks", "qty":
		st.sort = q.Get("sort")
	}
	st.dir = defaultAssetSortDir(st.sort)
	switch q.Get("dir") {
	case "asc", "desc":
		st.dir = q.Get("dir")
	}
	st.page = 1
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p >= 1 {
			st.page = p
			st.hasPage = true
		}
	}
	return st
}

// viewLoc names the place the view is showing the way a
// selection link must carry it: opening a ship or a stack
// swaps the inspector only and never moves the view, so the
// link repeats the current place, with the bare address
// (which shows every location) spelled as the all place.
func (st assetPageState) viewLoc() string {
	if st.loc == "" {
		return "all"
	}
	return st.loc
}

// href builds a page URL from the state's canonical parameters
// with mutations applied (a key set to "" is dropped). Changing
// the location, tab, container, scope, query, sort or direction
// resets pagination to page 1 unless mut specifies "page".
func (st assetPageState) href(mut map[string]string) string {
	v := url.Values{}
	if !st.scopeAll {
		v.Set("scope", st.scopeParam())
	}
	if st.loc != "" {
		v.Set("loc", st.loc)
	}
	if st.tab != "all" {
		v.Set("tab", st.tab)
	}
	sortVal := st.sort
	dirVal := st.dir
	pageVal := st.page
	if st.query != "" {
		v.Set("q", st.query)
	}
	if st.buyBasis {
		v.Set("basis", "buy")
	}
	resetPage := false
	for k, val := range mut {
		switch k {
		case "sort":
			if val == "" {
				sortVal = "value"
			} else {
				sortVal = val
			}
			resetPage = true
		case "dir":
			dirVal = val
			resetPage = true
		case "page":
			if val == "" {
				pageVal = 1
			} else if p, err := strconv.Atoi(val); err == nil && p >= 1 {
				pageVal = p
			}
		default:
			if k == "loc" || k == "tab" || k == "can" || k == "scope" || k == "q" {
				resetPage = true
			}
			if val == "" {
				v.Del(k)
			} else {
				v.Set(k, val)
			}
		}
	}
	if _, hasDir := mut["dir"]; !hasDir {
		if _, hasSort := mut["sort"]; hasSort {
			dirVal = defaultAssetSortDir(sortVal)
		}
	}
	if resetPage {
		if _, hasPage := mut["page"]; !hasPage {
			pageVal = 1
		}
	}
	if sortVal != "value" {
		v.Set("sort", sortVal)
	}
	if dirVal != "" && dirVal != defaultAssetSortDir(sortVal) {
		v.Set("dir", dirVal)
	}
	if pageVal > 1 {
		v.Set("page", strconv.Itoa(pageVal))
	}
	if len(v) == 0 {
		return "/assets/"
	}
	// The scope set's commas stay readable in the address bar;
	// a literal comma is a legal query character and decodes
	// back to the same value.
	return "/assets/?" + strings.ReplaceAll(v.Encode(), "%2C", ",")
}

// assetCharData is one character's prepared snapshot: the flat
// list plus its containment index.
type assetCharData struct {
	ch     db.Character
	items  []esi.Asset
	ix     *assetIndex
	owner  *assetOwner
	labels map[int64]string
}

func (cd *assetCharData) ownerID() int64 {
	if cd.owner != nil {
		return cd.owner.ID
	}
	return cd.ch.CharacterID
}

func (cd *assetCharData) ownerName(itemID int64) string {
	if cd.owner != nil {
		return cd.labels[itemID]
	}
	return cd.ch.Name
}

func (st assetPageState) corpInScope(id int64) bool {
	if st.scopeAll {
		return true
	}
	for _, selected := range st.corpIDs {
		if selected == id {
			return true
		}
	}
	return false
}

// handleAssets renders the Assets page. Asset data comes through
// the snapshot cache and the stored location values; every name
// is resolved from local caches only, so the page never waits on
// ESI.
func (app *Application) handleAssets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)

	userID := app.userID(ctx)
	if userID == 0 {
		app.render(ctx, w, http.StatusOK, "assets.html", data)
		return
	}
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("assets: list characters for user %d: %v", userID, err)
		data.Error = "Could not load asset data; check the server log."
		app.render(ctx, w, http.StatusOK, "assets.html", data)
		return
	}
	if len(characters) == 0 {
		app.render(ctx, w, http.StatusOK, "assets.html", data)
		return
	}

	// The acting character, exactly as the page has always picked
	// it: an explicit ?character= the user owns wins and pins the
	// session (a view pick does not), then the session character,
	// then the first linked character.
	active := characters[0]
	pick := func(id int64) bool {
		for _, ch := range characters {
			if ch.CharacterID == id {
				active = ch
				return true
			}
		}
		return false
	}
	if want, _ := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64); want != 0 && pick(want) {
		if !viewPick(r) {
			app.pinSessionCharacter(ctx, active.CharacterID, active.Name)
		}
	} else if sid := sessionCharID(app.sessions, ctx); sid == 0 || !pick(sid) {
		active = characters[0]
	}
	for _, ch := range characters {
		data.AssetsChars = append(data.AssetsChars, assetCharLink{
			ID:     ch.CharacterID,
			Name:   ch.Name,
			Active: ch.CharacterID == active.CharacterID,
			Image:  portraitURL(ch.CharacterID, 64),
		})
	}

	data.Assets = app.buildAssetsPage(ctx, userID, characters, active, r.URL.Query())
	app.attachAssetSparks(ctx, data.Assets)
	app.render(ctx, w, http.StatusOK, "assets.html", data)
}

// buildAssetsPage assembles the whole page body for one state.
func (app *Application) buildAssetsPage(ctx context.Context, userID int64, characters []db.Character, active db.Character, q url.Values) *assetsPageView {
	corps := app.enabledCorpAssetOwners(ctx, userID)
	st := parseAssetPageState(q, characters, active, corps)
	view := &assetsPageView{
		ActingName: active.Name, ScopeAll: st.scopeAll,
		Deep:          st.loc != "" || st.can != 0 || st.ship != 0 || st.item != 0 || st.query != "",
		BuyBasis:      st.buyBasis,
		BasisMarkHref: st.href(map[string]string{"basis": ""}),
		BasisBuyHref:  st.href(map[string]string{"basis": "buy"}),
	}

	// The characters in scope, in account order.
	var scopeChars []db.Character
	scopeCharIDs := make([]int64, 0, len(characters))
	for _, ch := range characters {
		if st.inScope(ch.CharacterID) {
			scopeChars = append(scopeChars, ch)
			scopeCharIDs = append(scopeCharIDs, ch.CharacterID)
		}
	}

	// Check which characters in scope have an asset snapshot without
	// unmarshaling the payloads yet.
	hasSnap := make(map[int64]bool, len(scopeChars))
	if len(scopeCharIDs) > 0 {
		if stamps, err := app.queries.ListSnapshotStamps(ctx, db.ListSnapshotStampsParams{
			CharacterIds: scopeCharIDs, Kinds: []string{esi.SnapAssets},
		}); err == nil {
			for _, s := range stamps {
				hasSnap[s.CharacterID] = true
			}
		} else {
			logging.Errorf("assets: list snapshot stamps: %v", err)
		}
	}
	var syncedChars []db.Character
	for _, ch := range scopeChars {
		if !hasSnap[ch.CharacterID] {
			view.Syncing = append(view.Syncing, ch.Name)
			continue
		}
		syncedChars = append(syncedChars, ch)
	}
	view.Loaded = len(syncedChars) > 0
	view.Warming = !view.Loaded
	var corpDatas []*assetCharData
	for _, corp := range corps {
		if !st.corpInScope(corp.ID) {
			continue
		}
		if data, ok := app.corpAssetInventory(ctx, userID, corp); ok {
			corpDatas = append(corpDatas, data)
		} else {
			view.Syncing = append(view.Syncing, corp.Name)
		}
	}
	if len(corpDatas) > 0 {
		view.Loaded, view.Warming = true, false
	}

	// The scope selector and saved quick filters work in every mode.
	makeHref := func(scope string) string {
		return st.href(map[string]string{"scope": scope, "can": "", "ship": "", "item": ""})
	}
	if len(corps) == 0 {
		view.Selector = buildScopeSelector(characters, charScope{all: st.scopeAll, ids: st.scopeIDs}, makeHref)
	} else {
		view.MixedSelector = true
		owners := append(characterAssetOwners(characters), corps...)
		view.Selector = buildOwnerScopeSelector(owners, parseOwnerScope(st.scopeParamForSelector(), owners), makeHref)
	}
	for _, f := range app.assetFiltersFor(ctx, userID) {
		view.Filters = append(view.Filters, assetFilterChip{Name: f.Name, Href: f.href()})
	}
	view.FormQuery = st.query
	view.FormTab = st.tab
	if st.scopeAll {
		view.FormScope = "all"
	} else {
		view.FormScope = st.scopeParam()
	}

	// Fast path: when browsing (not searching) and every synced
	// character in scope has stored per-item rows (schema 208),
	// render directory and matrix directly from Postgres without
	// unmarshaling asset snapshots or pricing items on render.
	useStoredRows := false
	if st.query == "" && len(syncedChars) > 0 && len(corpDatas) == 0 {
		syncedIDs := make([]int64, len(syncedChars))
		for i, ch := range syncedChars {
			syncedIDs[i] = ch.CharacterID
		}
		if storedIDs, err := app.queries.ListAssetItemValueCharactersIn(ctx, db.ListAssetItemValueCharactersInParams{
			UserID: userID, CharacterIds: syncedIDs,
		}); err == nil && len(storedIDs) > 0 {
			storedSet := make(map[int64]bool, len(storedIDs))
			for _, id := range storedIDs {
				storedSet[id] = true
			}
			useStoredRows = true
			for _, ch := range syncedChars {
				if !storedSet[ch.CharacterID] {
					useStoredRows = false
					break
				}
			}
		}
	}
	if useStoredRows && st.item != 0 && st.ship == 0 {
		syncedIDs := make([]int64, len(syncedChars))
		for i, ch := range syncedChars {
			syncedIDs[i] = ch.CharacterID
		}
		if _, err := app.queries.GetAssetItemValueByItem(ctx, db.GetAssetItemValueByItemParams{
			UserID: userID, CharacterIds: syncedIDs, ItemID: st.item,
		}); err != nil {
			// Item is not a top-level or container row (for example it sits
			// inside an assembled ship): resolve its enclosing ship below.
			useStoredRows = false
		}
	}

	if useStoredRows {
		view.Directory = app.buildAssetDirectoryFromStore(ctx, userID, syncedChars, st)
		for _, e := range view.Directory {
			if e.All {
				view.Stacks, view.TotalItems = e.Stacks, e.Items
				if e.HasValue {
					view.TotalText, view.HasTotal = e.ValueText, true
				}
			} else {
				view.Places++
			}
		}
		view.Matrix = app.buildAssetMatrixFromStore(ctx, userID, syncedChars, st, view.Directory)
		return view
	}

	// Fallback path: search queries, or characters whose first
	// worker fold has not landed yet.
	datas := make([]*assetCharData, 0, len(syncedChars))
	var allItems []esi.Asset
	for _, ch := range syncedChars {
		items, ok := app.characterAssets(ctx, ch)
		if !ok {
			view.Syncing = append(view.Syncing, ch.Name)
			continue
		}
		allItems = append(allItems, items...)
		datas = append(datas, &assetCharData{ch: ch, items: items, ix: app.newAssetIndex(ctx, items)})
	}
	for _, data := range corpDatas {
		datas = append(datas, data)
		allItems = append(allItems, data.items...)
	}
	view.Loaded = len(datas) > 0
	view.Warming = !view.Loaded

	// A search prices only what it can show: its hits, and what a hit
	// that holds things carries (a ship is worth its contents). Every
	// item still gets its type facts (ship, volume) for the directory.
	// A page view never queues abyssal reads; the worker's fold does.
	priced := allItems
	if st.query != "" {
		priced = assetSearchPricedItems(datas, st.query)
	}
	lk := app.buildAssetLookupsPriced(ctx, allItems, priced, st.buyBasis, 0)

	// The directory, from the stored folds with a counts-only
	// fallback for characters whose first fold has not landed.
	view.Directory = app.buildAssetDirectory(ctx, userID, datas, st, lk)
	for _, e := range view.Directory {
		if e.All {
			view.Stacks, view.TotalItems = e.Stacks, e.Items
			if e.HasValue {
				view.TotalText, view.HasTotal = e.ValueText, true
			}
		} else {
			view.Places++
		}
	}

	if st.query != "" {
		view.Search = app.buildAssetSearch(datas, st, view.Directory, lk)
		return view
	}
	view.Matrix = app.buildAssetMatrix(ctx, datas, st, view.Directory, lk)
	return view
}

// buildAssetLookupsForItems builds bounded type and item-aware
// abyssal lookups for a specific slice of assets (used by search,
// ship inspector, and unfolded character fallback).
func (app *Application) buildAssetLookupsForItems(ctx context.Context, items []esi.Asset, buyBasis bool, queueFor int64) assetLookups {
	return app.buildAssetLookupsPriced(ctx, items, items, buyBasis, queueFor)
}

// buildAssetLookupsPriced is buildAssetLookupsForItems with prices and
// abyssal rolls read for priced alone (a subset of items): the type
// facts (ship, volume, group, meta, category) still cover every item.
func (app *Application) buildAssetLookupsPriced(ctx context.Context, items, priced []esi.Asset, buyBasis bool, queueFor int64) assetLookups {
	typeSet := make(map[int64]bool)
	for _, it := range items {
		typeSet[it.TypeID] = true
	}
	typeIDs := make([]int64, 0, len(typeSet))
	for id := range typeSet {
		typeIDs = append(typeIDs, id)
	}
	pricedSet := make(map[int64]bool)
	for _, it := range priced {
		pricedSet[it.TypeID] = true
	}
	pricedTypes := make([]int64, 0, len(pricedSet))
	for id := range pricedSet {
		pricedTypes = append(pricedTypes, id)
	}
	itemPrices, err := app.GetItemPrices(ctx, defaultMarketRegion, pricedTypes)
	if err != nil {
		logging.Errorf("assets: prices: %v", err)
	}
	abyssals := app.loadAssetAbyssals(ctx, priced, pricedTypes, queueFor)
	now := time.Now().UTC()

	typePrice := func(typeID int64) (float64, bool) {
		ip, ok := itemPrices[typeID]
		if !ok {
			return 0, false
		}
		// Worth is the estimated value; the cash-out basis is what the
		// hub's buy orders pay now (Bid).
		if buyBasis {
			return ip.Bid, ip.Bid > 0
		}
		return ip.Mark, ip.Mark > 0
	}
	lk := assetLookups{
		priceOf: typePrice,
		priceItem: func(it esi.Asset) (float64, bool) {
			return abyssals.priceOf(it, typePrice)
		},
		priceNote: func(it esi.Asset) string {
			tier, asof := abyssals.provenance(it)
			return formatAssetPriceNote(tier, asof, now)
		},
		isAbyssal: func(typeID int64) bool { return abyssals.mutated[typeID] },
		abyssalOf: func(itemID int64) (*db.AbyssalItem, bool) {
			ab, ok := abyssals.items[itemID]
			return ab, ok && ab != nil
		},
		shipTypes: make(map[int64]bool),
	}
	if ids, err := app.queries.ListSDEShipTypeIDs(ctx, typeIDs); err != nil {
		logging.Errorf("assets: ship types: %v", err)
	} else {
		for _, id := range ids {
			lk.shipTypes[id] = true
		}
	}
	volumes := make(map[int64]float64)
	if rows, err := app.queries.ListSDETypePhysicsByIDs(ctx, typeIDs); err != nil {
		logging.Errorf("assets: type volumes: %v", err)
	} else {
		for _, row := range rows {
			volumes[row.TypeID] = row.Volume
		}
	}
	lk.volumeOf = func(typeID int64) float64 { return volumes[typeID] }
	groupIDs := app.esi.CachedTypeGroups(ctx, typeIDs)
	uniqGroups := make([]int64, 0, len(groupIDs))
	seenGroup := make(map[int64]bool)
	for _, gid := range groupIDs {
		if gid > 0 && !seenGroup[gid] {
			seenGroup[gid] = true
			uniqGroups = append(uniqGroups, gid)
		}
	}
	groupNames := app.esi.CachedGroupNames(ctx, uniqGroups)
	lk.groupOf = func(typeID int64) string { return groupNames[groupIDs[typeID]] }
	metaGroups := make(map[int64]int)
	if rows, err := app.queries.ListAssetTypeMetaGroups(ctx, typeIDs); err != nil {
		logging.Errorf("assets: meta groups: %v", err)
	} else {
		for _, row := range rows {
			metaGroups[row.TypeID] = int(row.Value)
		}
	}
	lk.metaOf = func(typeID int64) int { return metaGroups[typeID] }
	categories := make(map[int64]int64)
	if rows, err := app.queries.ListSDETypeCategories(ctx, typeIDs); err != nil {
		logging.Errorf("assets: type categories: %v", err)
	} else {
		for _, row := range rows {
			categories[row.TypeID] = row.CategoryID
		}
	}
	lk.categoryOf = func(typeID int64) int64 { return categories[typeID] }
	return lk
}

// buildAssetDirectoryFromStore builds the station directory purely
// from stored asset_location_values for characters in scope.
func (app *Application) buildAssetDirectoryFromStore(ctx context.Context, userID int64, chars []db.Character, st assetPageState) []assetDirEntry {
	datas := make([]*assetCharData, len(chars))
	for i, ch := range chars {
		datas[i] = &assetCharData{ch: ch}
	}
	return app.buildAssetDirectory(ctx, userID, datas, st, assetLookups{
		volumeOf: func(int64) float64 { return 0 },
	})
}

// buildAssetDirectory folds the stored per-location values of the
// characters in scope into directory entries, sorted by value.
// A character with a snapshot but no stored fold yet contributes
// counts folded on the spot, with no value claimed: its places
// show their stacks and ships, and the value lands at the next
// worker cycle.
func (app *Application) buildAssetDirectory(ctx context.Context, userID int64, datas []*assetCharData, st assetPageState, lk assetLookups) []assetDirEntry {
	type agg struct {
		locType string
		value   float64
		priced  int64
		stacks  int64
		items   int64
		ships   int64
		volume  float64
	}
	byLoc := make(map[int64]*agg)
	var locOrder []int64
	add := func(locID int64, locType string, v assetLocValue) {
		a, ok := byLoc[locID]
		if !ok {
			a = &agg{locType: locType}
			byLoc[locID] = a
			locOrder = append(locOrder, locID)
		}
		a.value += v.EstValue
		a.priced += v.PricedStacks
		a.stacks += v.TotalStacks
		a.items += v.TotalItems
		a.ships += v.Ships
		a.volume += v.Volume
	}

	foldedChars := make(map[int64]bool)
	if rows, err := app.queries.ListAssetLocationValuesByUser(ctx, userID); err != nil {
		logging.Errorf("assets: list location values for user %d: %v", userID, err)
	} else {
		inScope := make(map[int64]bool)
		for _, cd := range datas {
			if cd.owner == nil {
				inScope[cd.ch.CharacterID] = true
			}
		}
		for _, row := range rows {
			if !inScope[row.CharacterID] {
				continue
			}
			foldedChars[row.CharacterID] = true
			estVal := row.EstValue
			if st.buyBasis {
				estVal = row.ValueBuy
			}
			add(row.LocationID, row.LocationType, assetLocValue{
				LocationID: row.LocationID, LocationType: row.LocationType,
				EstValue: estVal, ValueBuy: row.ValueBuy, PricedStacks: row.PricedStacks,
				TotalStacks: row.TotalStacks, TotalItems: row.TotalItems,
				Ships: row.Ships, Volume: row.Volume,
			})
		}
	}
	noPrice := func(esi.Asset) (float64, bool) { return 0, false }
	for _, cd := range datas {
		if cd.owner == nil && foldedChars[cd.ch.CharacterID] {
			continue
		}
		price := noPrice
		if cd.owner != nil {
			price = lk.itemPrice
		}
		for _, v := range foldAssetLocationValues(cd.items, func(id int64) bool { return lk.shipTypes[id] }, price, lk.volumeOf) {
			add(v.LocationID, v.LocationType, v)
		}
	}

	placeMemo := make(map[int64]placeRef)
	entries := make([]assetDirEntry, 0, len(byLoc))
	var maxValue float64
	for _, locID := range locOrder {
		a := byLoc[locID]
		if a.value > maxValue {
			maxValue = a.value
		}
		title := app.assetLocationTitle(ctx, locID, a.locType, nil, func(typeID int64) string {
			return fmt.Sprintf("Type #%d", typeID)
		}, nil)
		// Titles read type names from the same caches the old page
		// used; an item-parented place cannot occur at the top
		// level, so the name lookup above is never the answer.
		e := assetDirEntry{
			LocationID: locID, Title: title,
			Stacks: a.stacks, Ships: a.ships, Items: a.items,
			Value: a.value, volume: a.volume, HasValue: a.priced > 0, Unpriced: a.stacks - a.priced,
		}
		e.Loc = app.linkPlaceMemo(ctx, placeMemo, locID, title)
		if a.priced > 0 {
			e.ValueText = assetISK(a.value)
		}
		if sysID, ok := app.assetLocationSystem(ctx, locID, a.locType); ok {
			if text, tier, known := app.SystemSecurity(ctx, sysID); known {
				e.SecKnown, e.SecText, e.SecTier = true, text, tier
			}
			if region, ok := app.SystemRegion(ctx, sysID); ok {
				e.Region = region
			}
		}
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Value != entries[j].Value {
			return entries[i].Value > entries[j].Value
		}
		if entries[i].Stacks != entries[j].Stacks {
			return entries[i].Stacks > entries[j].Stacks
		}
		return entries[i].Title < entries[j].Title
	})
	for i := range entries {
		if maxValue > 0 && entries[i].Value > 0 {
			entries[i].ShareClass = pctWidthClass(entries[i].Value / maxValue)
		} else {
			entries[i].ShareClass = "pw-0"
		}
		entries[i].Href = st.href(map[string]string{
			"loc": strconv.FormatInt(entries[i].LocationID, 10), "can": "", "ship": "", "item": "", "q": "",
		})
	}

	// The global row leads: every place in scope, summed.
	global := assetDirEntry{All: true, Title: "All Locations", Loc: placeRef{Name: "All Locations"}, Href: st.href(map[string]string{"loc": "all", "can": "", "ship": "", "item": "", "q": ""})}
	for _, e := range entries {
		global.Stacks += e.Stacks
		global.Ships += e.Ships
		global.Items += e.Items
		global.Value += e.Value
		global.volume += e.volume
		global.Unpriced += e.Unpriced
		if e.HasValue {
			global.HasValue = true
		}
	}
	if global.HasValue {
		global.ValueText = assetISK(global.Value)
	}
	return append([]assetDirEntry{global}, entries...)
}

// assetLocationSystem resolves a place to its solar system: a
// system is itself, a station reads its SDE row, a structure
// reads its stored context. Anything else has no known system.
func (app *Application) assetLocationSystem(ctx context.Context, locID int64, locType string) (int64, bool) {
	switch assetPlaceKind(locID, locType) {
	case "solar_system":
		return locID, true
	case "station":
		if st, err := app.queries.GetSDEStation(ctx, locID); err == nil && st.SystemID > 0 {
			return st.SystemID, true
		}
	case "structure":
		if sc, err := app.queries.GetStructureContext(ctx, locID); err == nil && sc.SystemID > 0 {
			return sc.SystemID, true
		}
	}
	return 0, false
}

// assetISK writes an asset value in the house compact form.
func assetISK(v float64) string { return iskCompact(v) }

// assetVolume formats a volume in m3: whole numbers with
// thousands separators at any real size, one decimal below ten.
func assetVolume(v float64) string {
	if v > 0 && v < 10 {
		return fmt.Sprintf("%.1f m³", v)
	}
	return esi.FormatInt(int64(math.Round(v))) + " m³"
}

// attachAssetSparks gives each priced stack on the page its value's
// hover card, from the stored 30-day lines: one read for the rows
// the page shows (the matrix or the search, each capped).
func (app *Application) attachAssetSparks(ctx context.Context, v *assetsPageView) {
	if v == nil {
		return
	}
	var lists [][]assetMatrixRow
	if v.Matrix != nil {
		lists = append(lists, v.Matrix.Rows)
	}
	if v.Search != nil {
		lists = append(lists, v.Search.Rows)
	}
	var keys []sparkKey
	for _, rows := range lists {
		for _, r := range rows {
			if r.ValueText != "" && !r.IsAbyssal {
				keys = append(keys, sparkKey{RegionID: defaultMarketRegion, TypeID: r.TypeID})
			}
		}
	}
	cards := app.PriceSparks(ctx, keys)
	if len(cards) == 0 {
		return
	}
	for _, rows := range lists {
		for i := range rows {
			if rows[i].ValueText != "" && !rows[i].IsAbyssal {
				rows[i].Spark = cards[sparkKey{RegionID: defaultMarketRegion, TypeID: rows[i].TypeID}]
			}
		}
	}
}
