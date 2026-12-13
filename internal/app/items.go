package app

import (
	"context"
	"evesynapse/internal/htmlsanitize"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/contracts"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/holo"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Item database explorer: browse the local SDE category → group →
// type tree. Every read is a local SDE query, no ESI, no token.
// Types link into the Market item view.
// ---------------------------------------------------------------------------

// itemsTypesPerPage paginates a group's type list.
const itemsTypesPerPage = 100

// itemCategoryRow is one category with its total type count
// and its published type count: the browse tree renders both,
// so the published-only switch can prune the listing in place.
type itemCategoryRow struct {
	ID    int64
	Name  string
	Types string // formatted count

	Published      int64  // published types under this category
	PublishedTypes string // formatted published count
}

// itemGroupRow is one group with its type count.
type itemGroupRow struct {
	ID    int64
	Name  string
	Types string // formatted count

	Published      int64  // published types in this group
	PublishedTypes string // formatted published count
}

// itemTypeRow is one type in a group listing.
type itemTypeRow struct {
	ID        int64
	Name      string
	OnMarket  bool
	Published bool
	IconURL   string // the type's picture, by its category
	Hidden    bool   // unpublished under the published-only switch
}

// itemSearchRow is one global-search hit: the type plus where
// it sits in the browse tree.
type itemSearchRow struct {
	ID           int64
	Name         string
	GroupID      int64
	GroupName    string
	CategoryID   int64
	CategoryName string
	OnMarket     bool
	Published    bool
	IconURL      string // the type's picture, by its category
	Hidden       bool   // never: the search filters on the server
}

// itemSearchSection is one Category › Group heading with the matching
// items under it, so search and filter results keep the browse tree's
// organisation instead of reading as one flat list.
type itemSearchSection struct {
	CategoryID   int64
	CategoryName string
	GroupID      int64
	GroupName    string
	Rows         []itemSearchRow
}

// groupSearchRows folds rows that arrive ordered by category and group
// (SearchSDETypesFiltered) into sections: a new section starts whenever
// the group changes. Rows with no group share one section.
func groupSearchRows(rows []itemSearchRow) []itemSearchSection {
	var sections []itemSearchSection
	for _, row := range rows {
		if n := len(sections); n == 0 || sections[n-1].GroupID != row.GroupID || sections[n-1].CategoryID != row.CategoryID {
			sections = append(sections, itemSearchSection{
				CategoryID: row.CategoryID, CategoryName: row.CategoryName,
				GroupID: row.GroupID, GroupName: row.GroupName,
			})
		}
		n := len(sections) - 1
		sections[n].Rows = append(sections[n].Rows, row)
	}
	return sections
}

// itemsView is the Item Database page body: exactly one of the
// levels (or the global search) is populated per render.
type itemsView struct {
	Mode string // "categories" | "category" | "group" | "type" | "search"

	// Categories is the browse tree's top level, with counts: the
	// console's directory on every browse and search view.
	// AllTypes and AllPublished total it for the page head.
	Categories   []itemCategoryRow
	AllTypes     string
	AllPublished string

	// Featured is the top level's shortcut row on a wide page:
	// the categories players open most, in that order, those the
	// static data has.
	Featured []itemCategoryRow

	Category *itemCategoryRow
	Groups   []itemGroupRow

	Group      *itemGroupRow
	Types      []itemTypeRow
	Query      string // within-group name filter
	TotalTypes int64
	Page       int
	TotalPages int
	HasPrev    bool
	HasNext    bool
	PrevPage   int
	NextPage   int

	// Global search state (Mode "search", also the browse
	// tree's published-only toggle): shareable through GET
	// parameters, exactly like the planner's plan URLs.
	SearchQuery    string
	SearchFix      string // the corrected query the results answer when SearchQuery as typed found nothing
	PublishedOnly  bool
	CategoryID     int64
	GroupID        int64
	SearchResults  []itemSearchRow
	SearchSections []itemSearchSection // SearchResults folded under their Category › Group headings

	// TypeDetail is the Mode "type" body: one item's details
	// page, the target of every item link in the app.
	TypeDetail *itemTypeDetail
}

// DirCategoryID is the category the console's directory marks:
// the open category, the open group's category, or the search's
// category filter (0 for none).
func (v *itemsView) DirCategoryID() int64 {
	if v.Category != nil {
		return v.Category.ID
	}
	return v.CategoryID
}

// Depth is the console depth the page renders: the category list
// alone is the top level (0); a category, a group or a search is
// one level in (1).
func (v *itemsView) Depth() int {
	if v.Mode == "categories" {
		return 0
	}
	return 1
}

// itemTypeDetail is one item's details page: identity, guide
// prices, its (worker-warmed) description, and where it fits,
// what it builds into and what builds it.
type itemTypeDetail struct {
	ID       int64
	Name     string
	Category *itemCategoryRow
	Group    *itemGroupRow
	OnMarket bool

	// The page's art: the type's render, with its icon as the
	// fallback the template wires through data-fallback-src.
	// Blueprint-category types have neither on the image
	// server, their art is the /bp image and there is no
	// fallback (ArtFallback "").
	ArtURL      string
	ArtFallback string

	// IsShip marks a hull: the page adds its Insurance figures and
	// its public fits.
	IsShip bool

	// Holo is the ship's base-hull 3D hologram (base T3 hull only, no
	// subsystems), used lazily when the viewer opens the 3D Simulation
	// modal on a ship item page.
	Holo       *holo.View
	HoloScript string

	// CCP's published prices, shown for ships only, under
	// Insurance: the rates insurance is paid against. Never a
	// price anywhere.
	AveragePrice  string // "" when unknown
	AdjustedPrice string

	// ShipFits are the hull's most-viewed public fits and
	// ShipFitsURL the fit browser filtered to the hull; both empty
	// unless the public fits module is compiled in.
	ShipFits    []publicFitCard
	ShipFitsURL string

	// The worker's true value (truevalue.go), present only
	// for types the market cannot price: the build cost and
	// the estimated sell with its basis in plain words. When
	// an estimated sell exists and the guide has no average,
	// it replaces the adjusted price as the page's price --
	// CCP's number for such a type is a fossil.
	BuildCost string // "" when no true value is stored
	Value     string // the house-order value (houseValue); "" when nothing prices it
	ValueNote string // where Value came from

	HasDescription     bool
	Description        template.HTML // sanitized like mail bodies
	DescriptionPending bool          // asked for; fills in on a coming sync cycle
	DescState          string        // "ready" | "empty" | "pending", drives the live-region fragment

	PhysTags []string // compact physical metadata: volume, batch size, mass, cargo

	BlueprintID        int64           // != 0: manufacturable product, link the planner
	BuildPlanURL       string          // /planner/?product=... (for blueprints and manufacturable products)
	ReactionPlanURL    string          // /industry/reactions/plan/?target=... (for formulas and reaction products)
	PIPlanURL          string          // /industry/pi/?product=... (for P1-P4 commodities)
	Recipe             *itemRecipeView // blueprint, reaction formula, reaction product or manufacturing BOM
	Reprocess          *itemReprocessView
	PI                 *itemPIView
	UsedIn             []itemUsedInRow // manufacturing blueprints consuming this type (first slice)
	UsedInMore         bool            // more manufacturing blueprints use it than are listed
	UsedInSection      *itemUsedInView // paginated "Used in manufacturing" panel
	UsedInReactions    []itemUsedInRow // reaction formulas consuming this type
	UsedInReactionsURL string          // /industry/reactions/?uses=... when reactions module is compiled in

	// ContractSearchURL is the onward link to Contract Search
	// filtered to exactly this type: the trade path for
	// contract-only items, and a companion to the market link
	// for the rest. Empty for unpublished types and non-item
	// world entities (itemCanHaveContracts).
	ContractSearchURL string

	// Market sections, filled by the type-page handler for
	// market-traded types only: swept hub prices and the price
	// history section, the same marketItem view the Market page
	// renders its history from, so both pages chart identically
	// and warm the same way.
	Hubs        []publicHubPrice
	HistoryView *marketItem

	// BuyAt and SellAt are the hubs with the lowest best sell (where
	// to buy) and the highest best buy (where to sell), nil when no
	// hub quotes that side.
	BuyAt  *publicHubPrice
	SellAt *publicHubPrice

	// Sheet is the type's stats from its stored item sheet: bonuses,
	// slots, resistances, attributes, fitting rules, required
	// skills and, for modules, the variation table. Nil when the
	// static data has no sheet for it.
	Sheet *itemSheetView

	// Specialty item sections (items_specialty.go): industry structure
	// onward link, skill training profile and unlocks, mutaplasmid roll
	// ranges and compatibility, and NPC LP store availability.
	StructuresURL string
	SkillProfile  *itemSkillProfileView
	Abyssal       *itemAbyssalView
	LPOffers      *itemLPOffersView

	// Kind and Tabs lay the page out (items_tabs.go): Kind says
	// which sections Overview leads with, Tabs which tabs exist and
	// which one shows.
	Kind string
	Tabs *pageTabs
}

type itemUsedInRow struct {
	ProductID   int64
	ProductName string
	PerRun      string // formatted material quantity per production run
}

// itemsHeadMeta is the Item Database's head metadata: one
// hand-written description for the explorer, the pattern (with
// breadcrumbs from the trail the page itself draws) for a type.
func (app *Application) itemsHeadMeta(view *itemsView) template.HTML {
	title := "Item Database"
	desc := "Browse EVE Online items by category and group, with market prices, history and trade data for every item, refreshed from ESI."
	path := "/items/"
	var crumbs []module.Breadcrumb
	switch view.Mode {
	case "category":
		if view.Category != nil {
			path = "/items/category/" + idString(view.Category.ID) + "/"
		}
	case "group":
		if view.Group != nil {
			path = "/items/group/" + idString(view.Group.ID) + "/"
		}
	case "type":
		if d := view.TypeDetail; d != nil {
			title = d.Name
			desc = "Market orders, price history and trade data for " + d.Name + ", refreshed from ESI. Part of EveSynapse's EVE Online market tools."
			if d.IsShip {
				desc = d.Name + " stats, bonuses, market prices and community fittings in EveSynapse's EVE Online fitting and market tools."
			}
			path = "/items/type/" + idString(d.ID) + "/"
			crumbs = []module.Breadcrumb{{Name: "Item Database", Path: "/items/"}}
			if d.Category != nil {
				crumbs = append(crumbs, module.Breadcrumb{Name: d.Category.Name, Path: "/items/category/" + idString(d.Category.ID) + "/"})
			}
			if d.Group != nil {
				crumbs = append(crumbs, module.Breadcrumb{Name: d.Group.Name, Path: "/items/group/" + idString(d.Group.ID) + "/"})
			}
			crumbs = append(crumbs, module.Breadcrumb{Name: d.Name, Path: path})
		}
	}
	meta := module.PageMeta{Title: title, Description: desc, CanonicalPath: path, Breadcrumbs: crumbs}
	if view.Mode == "type" && view.TypeDetail != nil {
		meta.ImagePath = path + "card.png"
	}
	return app.HeadMeta(meta)
}

func (app *Application) itemsPageData(r *http.Request) pageData {
	// The browser is public: start from the session's login
	// state, never assumed. Personalized bits render only
	// when signed in; signed-in renders are unchanged.
	return app.publicPage(r.Context())
}

// handleItems renders the explorer's top level: every SDE
// category with the number of types under it. With any search
// parameter present it renders the global search instead, the
// two share the URL the way the planner shares its plan URLs.
// publishedOnlyParam reads the published-only switch from a
// request: published=1 today; market=1 is still accepted from
// links shared before the rename (it filtered on marketability
// then; the switch means published-only now).
func publishedOnlyParam(q url.Values) bool {
	return q.Get("published") == "1" || q.Get("market") == "1"
}

func (app *Application) handleItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// A bare published=1 is the browse tree's own switch state
	// (the tree prunes itself in place; the parameter only
	// records the state for links). It joins a flat search
	// only alongside a non-empty query or an explicit
	// category/group pick.
	if q.Get("q") != "" || q.Get("category") != "" || q.Get("group") != "" {
		app.handleItemsSearch(w, r)
		return
	}
	ctx := r.Context()
	data := app.itemsPageData(r)
	view := &itemsView{Mode: "categories"}
	view.PublishedOnly = publishedOnlyParam(q)
	if err := app.loadItemCategories(ctx, view); err != nil {
		data.Error = "Item database unavailable right now. Check the server log."
	}
	data.Items = view
	data.HeadMeta = app.itemsHeadMeta(view)
	app.render(ctx, w, http.StatusOK, "items.html", data)
}

// loadItemCategories fills the browse tree's top level, with its
// counts and their totals, into the view: the console directory
// every browse and search view shows.
func (app *Application) loadItemCategories(ctx context.Context, view *itemsView) error {
	rows, err := app.queries.ListSDECategoriesWithCounts(ctx)
	if err != nil {
		logging.Errorf("items: list categories: %v", err)
		return err
	}
	var all, pub int64
	for _, row := range rows {
		view.Categories = append(view.Categories, itemCategoryRow{
			ID: row.CategoryID, Name: row.Name, Types: esi.FormatInt(row.TypeCount),
			Published: row.PublishedCount, PublishedTypes: esi.FormatInt(row.PublishedCount),
		})
		all += row.TypeCount
		pub += row.PublishedCount
	}
	view.AllTypes = esi.FormatInt(all)
	view.AllPublished = esi.FormatInt(pub)
	if view.Mode == "categories" {
		byName := make(map[string]itemCategoryRow, len(view.Categories))
		for _, c := range view.Categories {
			byName[c.Name] = c
		}
		for _, name := range featuredItemCategories {
			if c, ok := byName[name]; ok {
				view.Featured = append(view.Featured, c)
			}
		}
	}
	return nil
}

// featuredItemCategories are the categories the browser's top
// level offers first, by SDE name.
var featuredItemCategories = []string{"Ship", "Module", "Charge", "Drone", "Implant", "Skill", "Blueprint", "Material", "Commodity", "Planetary Commodities", "Structure", "Deployable"}

// handleItemsSearch renders the global item search: a name
// substring over the whole local type table, narrowable to
// published items only (the SDE published flag, unpublished
// types drop out, marketable or not) and to one category or
// group of the browse tree. Every control is a plain GET
// parameter, so a search is a shareable link and the form
// works untouched without JavaScript.
func (app *Application) handleItemsSearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.itemsPageData(r)
	view := &itemsView{Mode: "search", Page: 1}
	q := r.URL.Query()

	view.SearchQuery = q.Get("q")
	view.PublishedOnly = publishedOnlyParam(q)
	if id, err := strconv.ParseInt(q.Get("category"), 10, 64); err == nil && id > 0 {
		if _, err := app.queries.GetSDECategory(ctx, id); err == nil {
			view.CategoryID = id
		}
	}
	if id, err := strconv.ParseInt(q.Get("group"), 10, 64); err == nil && id > 0 {
		if grp, err := app.queries.GetSDEGroup(ctx, id); err == nil {
			view.GroupID = id
			// The group decides its category when the two
			// disagree (a hand-built link can pair anything).
			view.CategoryID = grp.CategoryID
		}
	}
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 1 {
		view.Page = p
	}

	// Filter options and the console directory: every category
	// (with its counts), and the chosen category's groups.
	_ = app.loadItemCategories(ctx, view)
	if view.CategoryID > 0 {
		if rows, err := app.queries.ListSDEGroupsInCategory(ctx, view.CategoryID); err == nil {
			for _, row := range rows {
				view.Groups = append(view.Groups, itemGroupRow{ID: row.GroupID, Name: row.Name})
			}
		} else {
			logging.Errorf("items: search groups of category %d: %v", view.CategoryID, err)
		}
	}

	publishedOnly := int64(0)
	if view.PublishedOnly {
		publishedOnly = 1
	}
	search := view.SearchQuery
	total, err := app.queries.CountSDETypesFiltered(ctx, db.CountSDETypesFilteredParams{
		Q: search, PublishedOnly: publishedOnly, CategoryID: view.CategoryID, GroupID: view.GroupID,
	})
	if err == nil && total == 0 && search != "" {
		// Nothing as typed: read it with its misspellings fixed.
		if fix, ok := app.correctSearch(search); ok {
			if n, ferr := app.queries.CountSDETypesFiltered(ctx, db.CountSDETypesFilteredParams{
				Q: fix, PublishedOnly: publishedOnly, CategoryID: view.CategoryID, GroupID: view.GroupID,
			}); ferr == nil && n > 0 {
				search, total, view.SearchFix = fix, n, fix
			}
		}
	}
	if err != nil {
		logging.Errorf("items: count search %q: %v", view.SearchQuery, err)
		data.Error = "Item database unavailable right now. Check the server log."
		data.Items = view
		app.render(ctx, w, http.StatusOK, "items.html", data)
		return
	}
	view.TotalTypes = total
	view.TotalPages = int((total + itemsTypesPerPage - 1) / itemsTypesPerPage)
	if view.TotalPages < 1 {
		view.TotalPages = 1
	}
	if view.Page > view.TotalPages {
		view.Page = view.TotalPages
	}
	view.HasPrev = view.Page > 1
	view.HasNext = view.Page < view.TotalPages
	view.PrevPage = view.Page - 1
	view.NextPage = view.Page + 1

	rows, err := app.queries.SearchSDETypesFiltered(ctx, db.SearchSDETypesFilteredParams{
		Q: search, PublishedOnly: publishedOnly, CategoryID: view.CategoryID, GroupID: view.GroupID,
		Lim: itemsTypesPerPage, Off: int64((view.Page - 1) * itemsTypesPerPage),
	})
	if err != nil {
		logging.Errorf("items: search %q: %v", view.SearchQuery, err)
		data.Error = "Item database unavailable right now. Check the server log."
	} else {
		for _, row := range rows {
			view.SearchResults = append(view.SearchResults, itemSearchRow{
				ID: row.TypeID, Name: row.Name,
				GroupID: row.GroupID, GroupName: row.GroupName,
				CategoryID: row.CategoryID, CategoryName: row.CategoryName,
				OnMarket: row.MarketGroupID > 0, Published: row.Published > 0,
				IconURL: contracts.TypeCategoryIconURL(row.TypeID, row.CategoryID, 64),
			})
		}
		view.SearchSections = groupSearchRows(view.SearchResults)
	}
	data.Items = view
	data.HeadMeta = app.itemsHeadMeta(view)
	app.render(ctx, w, http.StatusOK, "items.html", data)
}

// handleItemsCategory renders one category's groups.
func (app *Application) handleItemsCategory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.itemsPageData(r)
	view := &itemsView{Mode: "category"}

	categoryID, err := strconv.ParseInt(chi.URLParam(r, "categoryID"), 10, 64)
	if err != nil || categoryID <= 0 {
		http.Redirect(w, r, "/items/", http.StatusSeeOther)
		return
	}
	cat, err := app.queries.GetSDECategory(ctx, categoryID)
	if err != nil {
		http.Redirect(w, r, "/items/", http.StatusSeeOther)
		return
	}
	view.Category = &itemCategoryRow{ID: cat.CategoryID, Name: cat.Name}
	view.PublishedOnly = publishedOnlyParam(r.URL.Query())
	_ = app.loadItemCategories(ctx, view)

	grows, gerr := app.queries.ListSDEGroupsInCategory(ctx, categoryID)
	if gerr != nil {
		logging.Errorf("items: list groups of category %d: %v", categoryID, gerr)
		data.Error = "Item database unavailable right now. Check the server log."
	} else {
		for _, row := range grows {
			view.Groups = append(view.Groups, itemGroupRow{
				ID: row.GroupID, Name: row.Name, Types: esi.FormatInt(row.TypeCount),
				Published: row.PublishedCount, PublishedTypes: esi.FormatInt(row.PublishedCount),
			})
		}
	}
	data.Items = view
	data.HeadMeta = app.itemsHeadMeta(view)
	app.render(ctx, w, http.StatusOK, "items.html", data)
}

// handleItemsGroup renders one group's types, paginated, with an
// optional within-group name filter.
func (app *Application) handleItemsGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.itemsPageData(r)
	view := &itemsView{Mode: "group", Page: 1}

	groupID, err := strconv.ParseInt(chi.URLParam(r, "groupID"), 10, 64)
	if err != nil || groupID <= 0 {
		http.Redirect(w, r, "/items/", http.StatusSeeOther)
		return
	}
	grp, err := app.queries.GetSDEGroup(ctx, groupID)
	if err != nil {
		http.Redirect(w, r, "/items/", http.StatusSeeOther)
		return
	}
	view.Group = &itemGroupRow{ID: grp.GroupID, Name: grp.Name}
	if cat, err := app.queries.GetSDECategory(ctx, grp.CategoryID); err == nil {
		view.Category = &itemCategoryRow{ID: cat.CategoryID, Name: cat.Name}
	}
	_ = app.loadItemCategories(ctx, view)

	q := r.URL.Query()
	view.Query = q.Get("q")
	view.PublishedOnly = publishedOnlyParam(q)
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 1 {
		view.Page = p
	}

	total, err := app.queries.CountSDETypesInGroup(ctx,
		db.CountSDETypesInGroupParams{GroupID: groupID, Lower: view.Query})
	if err != nil {
		logging.Errorf("items: count types of group %d: %v", groupID, err)
		data.Error = "Item database unavailable right now. Check the server log."
		data.Items = view
		app.render(ctx, w, http.StatusOK, "items.html", data)
		return
	}
	view.TotalTypes = total
	view.TotalPages = int((total + itemsTypesPerPage - 1) / itemsTypesPerPage)
	if view.TotalPages < 1 {
		view.TotalPages = 1
	}
	if view.Page > view.TotalPages {
		view.Page = view.TotalPages
	}
	view.HasPrev = view.Page > 1
	view.HasNext = view.Page < view.TotalPages
	view.PrevPage = view.Page - 1
	view.NextPage = view.Page + 1

	rows, err := app.queries.ListSDETypesInGroup(ctx,
		db.ListSDETypesInGroupParams{
			GroupID:   groupID,
			Lower:     view.Query,
			RowLimit:  int64(itemsTypesPerPage),
			RowOffset: int64((view.Page - 1) * itemsTypesPerPage),
		})
	if err != nil {
		logging.Errorf("items: list types of group %d: %v", groupID, err)
		data.Error = "Item database unavailable right now. Check the server log."
	} else {
		for _, row := range rows {
			view.Types = append(view.Types, itemTypeRow{
				ID: row.TypeID, Name: row.Name, OnMarket: row.MarketGroupID > 0, Published: row.Published > 0,
				IconURL: contracts.TypeCategoryIconURL(row.TypeID, grp.CategoryID, 64),
				Hidden:  view.PublishedOnly && row.Published == 0,
			})
		}
	}
	data.Items = view
	data.HeadMeta = app.itemsHeadMeta(view)
	app.render(ctx, w, http.StatusOK, "items.html", data)
}

// sdeTypeDescription is the bulk-cached invTypes flavor text
// for one type ("" when the dump carries none for it).
func (app *Application) sdeTypeDescription(ctx context.Context, typeID int64) string {
	t, err := app.queries.GetSDEType(ctx, typeID)
	if err != nil {
		return ""
	}
	return t.Description
}

// descriptionState reports one type's description state without
// noting any want: SDE-bulk text first, then the worker-stored
// ESI answer. settled=false means a fetch is still owed.
func (app *Application) descriptionState(ctx context.Context, typeID int64) (state string, settled bool) {
	if app.sdeTypeDescription(ctx, typeID) != "" {
		return "ready", true
	}
	td, err := app.queries.GetTypeDetail(ctx, typeID)
	if err == nil && td.FetchedAt.Valid {
		if td.Description != "" {
			return "ready", true
		}
		return "empty", true
	}
	return "pending", false
}

// itemDescription resolves one type's description state: the
// local SDE dump first (bulk-cached for every type by the weekly
// import), then the type_details queue, "ready" with sanitized
// HTML when text exists, "empty" once ESI settled with none, and
// "pending" while the description is still on its way (noting the
// want so the worker fills it). Shared by the item page and its
// live-region fragment.
func (app *Application) itemDescription(ctx context.Context, typeID int64) (string, template.HTML) {
	if desc := app.sdeTypeDescription(ctx, typeID); desc != "" {
		return "ready", htmlsanitize.Sanitize(desc)
	}
	td, err := app.queries.GetTypeDetail(ctx, typeID)
	switch {
	case err == nil && td.FetchedAt.Valid && td.Description != "":
		return "ready", htmlsanitize.Sanitize(td.Description)
	case err == nil && td.FetchedAt.Valid:
		return "empty", ""
	case app.userID(ctx) == 0:
		// Anonymous renders queue no work: what isn't stored yet
		// reads as no description, and nothing polls for it.
		return "empty", ""
	default:
		if qerr := app.queries.UpsertTypeDetailWant(ctx, db.UpsertTypeDetailWantParams{
			TypeID: typeID, Priority: viewedPriority(ctx), NotedAt: timeSet(time.Now().UTC()),
		}); qerr != nil {
			logging.Errorf("items: note type detail want for %d: %v", typeID, qerr)
		}
		return "pending", ""
	}
}

// handleItemType renders one item's details page, the target of
// every item link in EveSynapse (planner rows, wallet entries,
// market watchlists, skill names…). Identity and "used in" facts
// are local SDE reads; the description comes from the type_details
// warm queue (public ESI type payloads), so a first visit notes
// the want and shows a filling-in state. Onward links:
// orders & price history on the Market page, the Industry
// planner when the item can be built, and Contract Search
// filtered to this type when itemCanHaveContracts holds.
func (app *Application) handleItemType(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.itemsPageData(r)
	view := &itemsView{Mode: "type"}

	typeID, err := strconv.ParseInt(chi.URLParam(r, "typeID"), 10, 64)
	if err != nil || typeID <= 0 {
		http.Redirect(w, r, "/items/", http.StatusSeeOther)
		return
	}
	t, err := app.queries.GetSDEType(ctx, typeID)
	if err != nil {
		http.Redirect(w, r, "/items/", http.StatusSeeOther)
		return
	}
	// Anonymous renders never queue work: the description
	// warms on signed-in visits, crawlers get stored rows.
	if data.LoggedIn {
		app.markGuessHit(ctx, pageWantTypeDescription, typeID, 0)
	}

	pages := parseItemSectionPages(r.URL.Query())
	if pages.anyPaginated() {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	}
	detail := app.buildItemTypeDetail(ctx, t, pages)
	if data.LoggedIn && detail.DescState == "pending" {
		app.notePageWant(ctx, pageWantTypeDescription, typeID, 0)
	}

	if detail.OnMarket {
		hubs, forge := app.publicTypeMarket(ctx, typeID)
		detail.Hubs = hubs
		for i := range hubs {
			h := &hubs[i]
			if h.sell > 0 && (detail.BuyAt == nil || h.sell < detail.BuyAt.sell) {
				detail.BuyAt = h
			}
			if h.buy > 0 && (detail.SellAt == nil || h.buy > detail.SellAt.buy) {
				detail.SellAt = h
			}
		}
		if forge <= 0 {
			// No swept stats anywhere yet: chart the default
			// region like the Market page does, so the section
			// can ask for its history and fill in when it lands.
			forge = marketRegionForType(typeID, defaultMarketRegion)
		}
		regionName, _ := app.marketRegionName(ctx, forge)
		history := &marketItem{
			TypeID: typeID, RegionID: forge, RegionName: regionName,
			HistoryPage: "item",
			Anonymous:   !data.LoggedIn,
		}
		app.vizSetup(ctx, history, r.URL.Query().Get("range"))
		// The details page carries no scope control, so its
		// margin reads the account-wide best skills and
		// standings.
		viewer, _, _ := app.tradeViewerForRequest(ctx, nil)
		app.attachHistory(ctx, history, typeID, forge, app.userID(ctx), viewer)
		detail.HistoryView = history
		// The same warming contract as the Market item view:
		// a visit whose history is still pending leaves a page
		// want, and the section's live region polls the shared
		// fragment until the chart swaps in. This is a market
		// want, so anonymous visits leave it too while the
		// anonymous-market switch is on (market_anon.go); the
		// type-description want above stays signed-in only.
		if data.LoggedIn {
			app.markGuessHit(ctx, pageWantHistory, typeID, forge)
		}
		if (data.LoggedIn || !app.anonMarketBlocked()) && history.HistoryPending {
			app.notePageWant(ctx, pageWantHistory, typeID, forge)
		}
	}

	if detail.IsShip && moduleCompiledIn("publicfits") {
		detail.ShipFitsURL = publicFitsPath + "?hullq=" + url.QueryEscape(detail.Name)
		rows, err := app.queries.ListPublicFitsForShip(ctx, db.ListPublicFitsForShipParams{ShipTypeID: typeID, Limit: 12})
		if err != nil {
			logging.Errorf("items: public fits for %d: %v", typeID, err)
		}
		userID := app.userID(ctx)
		for _, row := range rows {
			detail.ShipFits = append(detail.ShipFits, publicFitCardOf(db.ListPublicFitsRow(row), userID))
		}
	}

	detail.layoutTabs(r.URL.Query())
	view.TypeDetail = detail
	data.Items = view
	data.HeadMeta = app.itemsHeadMeta(view)
	app.render(ctx, w, http.StatusOK, "items.html", data)
}

// isNonItemCategory reports whether an SDE category holds world
// entities or metadata (NPC ships/structures, celestials, NPC
// stations, owners, abstract records) rather than player-ownable
// inventory items.
func isNonItemCategory(categoryID int64) bool {
	switch categoryID {
	case 0, // #System
		1,      // Owner (characters, corps, factions)
		2,      // Celestial (planets, gates, wrecks; containers carry MarketGroupID > 0)
		3,      // Station (NPC stations)
		10,     // Trading / old sovereignty
		11,     // Entity (NPC ships, pirate FOBs/strongholds, mission structures)
		14,     // Bonus
		26,     // WorldSpace
		29,     // Abstract
		49,     // Placeables
		53,     // Effects (wormhole/abyssal/incursion environment effects)
		54,     // Lights
		59,     // Cells (dungeon cells)
		2143,   // Colony Resources
		350001: // Infantry
		return true
	}
	return false
}

// itemCanHaveContracts reports whether an SDE type can appear on
// player contracts. Published market-traded types are always
// contractable (covering station/cargo containers under Celestial);
// Biomass (group 14, frozen corpses) is also contractable despite
// sitting under Celestial. Unpublished types and non-item world
// entities are excluded.
func itemCanHaveContracts(t db.SdeType, categoryID int64) bool {
	if t.Published <= 0 {
		return false
	}
	if t.MarketGroupID > 0 {
		return true
	}
	if categoryID == 2 && t.GroupID == 14 {
		return true
	}
	return !isNonItemCategory(categoryID)
}

// buildItemTypeDetail assembles one type's SDE identity,
// description (local dump first, worker-stored details second),
// guide prices and manufacturing links. UsedIn caps at 50 rows:
// bulk materials feed thousands of blueprints. Shared by the
// signed-in item page and the public one; callers own want
// queueing (the public page queues nothing itself).
func (app *Application) buildItemTypeDetail(ctx context.Context, t db.SdeType, pages ...itemSectionPages) *itemTypeDetail {
	var pg itemSectionPages
	if len(pages) > 0 {
		pg = pages[0]
	}
	typeID := t.TypeID
	detail := &itemTypeDetail{
		ID:       typeID,
		Name:     t.Name,
		OnMarket: t.MarketGroupID > 0,
	}
	catID := int64(-1)
	if grp, gerr := app.queries.GetSDEGroup(ctx, t.GroupID); gerr == nil {
		detail.Group = &itemGroupRow{ID: grp.GroupID, Name: grp.Name}
		catID = grp.CategoryID
		if cat, cerr := app.queries.GetSDECategory(ctx, grp.CategoryID); cerr == nil {
			detail.Category = &itemCategoryRow{ID: cat.CategoryID, Name: cat.Name}
		}
	}
	if itemCanHaveContracts(t, catID) {
		detail.ContractSearchURL = "/contracts/search/?item_type=" + idString(typeID)
	}

	// Art: the render for a type with a model, its category's
	// icon otherwise (contracts.TypeArtURLs). The item page shows
	// the type itself, never a copy, so a blueprint is its /bp.
	var artCategory int64
	if detail.Category != nil {
		artCategory = detail.Category.ID
	}
	detail.ArtURL, detail.ArtFallback = contracts.TypeArtURLs(typeID, artCategory, 128)

	// Description: the local SDE dump first; the worker's
	// type-details drain is only the fallback for types the dump
	// has no text for.
	detail.DescState, detail.Description = app.itemDescription(ctx, typeID)
	detail.HasDescription = detail.DescState == "ready"
	detail.DescriptionPending = detail.DescState == "pending"

	// CCP's adjusted price is kept strictly as the industry EIV fee base;
	// CCP's guide average is never used or displayed as a price.
	isShip := detail.Category != nil && detail.Category.ID == itemsheet.CategoryShip
	if p, ok := app.valuationPrices(ctx)[typeID]; ok && isShip {
		if p.AdjustedPrice > 0 {
			detail.AdjustedPrice = esi.FormatISK(p.AdjustedPrice)
		}
	}

	// True value: the stored bottom-up price, stored only where
	// the market cannot price the type. Its build cost gets a
	// tile; its estimated sell reaches the page as the value tile
	// (houseValue). Without a guide average it is the price of
	// record, so the adjusted row steps aside rather than posing
	// as one.
	if tv, ok := app.storedTrueValues(ctx)[typeID]; ok {
		if _, ok := storedEstimate(tv); ok {
			if tv.BuildCost > 0 {
				detail.BuildCost = esi.FormatISK(tv.BuildCost)
			}
			if detail.AveragePrice == "" {
				detail.AdjustedPrice = ""
			}
		}
	}

	// The item's house value and its source note.
	detail.Value, detail.ValueNote = app.houseValue(ctx, typeID, 0, 0)

	detail.IsShip = isShip
	if isShip {
		if h := holo.For(typeID, nil); h != nil {
			detail.Holo = h
			detail.HoloScript = "/static/fitholo.js?v=" + staticAssetVersion()
		}
	}
	detail.Sheet = app.buildItemSheetView(ctx, typeID)
	detail.StructuresURL = structureManageURL(typeID)
	detail.SkillProfile = app.buildItemSkillProfile(ctx, t, artCategory, pg.Unlocks)
	detail.Abyssal = app.buildItemAbyssal(ctx, t, artCategory, pg.Compat, pg.Sources)
	detail.LPOffers = app.buildItemLPOffers(ctx, t, pg.LP)

	app.attachItemIndustry(ctx, detail, t)
	if used := app.buildItemUsedIn(ctx, typeID, pg.UsedIn); used != nil {
		detail.UsedInSection = used
		detail.UsedIn = used.Rows
		detail.UsedInMore = used.Pager != nil
	}
	return detail
}
