package app

import (
	"context"
	"evesynapse/internal/eveimg"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/contracts"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The matrix pane, the ship inspector and the search pane of the
// Assets page (char_assets_matrix.go has the handler, the state
// and the directory).
// ---------------------------------------------------------------------------

// assetLookups bundles the scope-wide lookups the panes share:
// the house price of a type, its stored volume, whether it is a
// ship, and its group name.
type assetLookups struct {
	priceOf    func(int64) (float64, bool)
	priceItem  func(esi.Asset) (float64, bool)
	priceNote  func(esi.Asset) string
	isAbyssal  func(int64) bool
	abyssalOf  func(int64) (*db.AbyssalItem, bool)
	volumeOf   func(int64) float64
	shipTypes  map[int64]bool
	groupOf    func(int64) string
	metaOf     func(int64) int   // the SDE meta group (attribute 1692), 0 when unknown
	categoryOf func(int64) int64 // the SDE category of a type, 0 when unknown
}

func (lk assetLookups) itemPrice(it esi.Asset) (float64, bool) {
	if lk.priceItem != nil {
		return lk.priceItem(it)
	}
	if lk.priceOf != nil {
		return lk.priceOf(it.TypeID)
	}
	return 0, false
}

func (lk assetLookups) itemPriceNote(it esi.Asset) string {
	if lk.priceNote != nil {
		return lk.priceNote(it)
	}
	return ""
}

func (lk assetLookups) isMutated(typeID int64) bool {
	return lk.isAbyssal != nil && lk.isAbyssal(typeID)
}

func assetIconFromMeta(typeID int64, isShip bool, categoryID int64) string {
	if isShip {
		return eveimg.TypeRender(typeID, 64)
	}
	return contracts.TypeCategoryIconURL(typeID, categoryID, 64)
}

// assetRowIconURL is the picture for one asset row: a ship
// leads with its render, and every other type resolves by SDE
// category, which is what decides whether the image server
// serves a picture at all (blueprints serve /bp, SKINs serve
// nothing and get the placeholder).
func assetRowIconURL(lk assetLookups, typeID int64) string {
	var categoryID int64
	if lk.categoryOf != nil {
		categoryID = lk.categoryOf(typeID)
	}
	return assetIconFromMeta(typeID, lk.shipTypes[typeID], categoryID)
}

func assetPipFromMeta(meta int, groupName string) (string, string) {
	switch groupName {
	case "Dreadnought", "Carrier", "Supercarrier", "Titan", "Force Auxiliary", "Capital Industrial Ship":
		return "CAP", "cap"
	}
	switch meta {
	case 2:
		return "T2", "t2"
	case 14:
		return "T3", "t3"
	case 4:
		return "FAC", "fac"
	case 6:
		return "DS", "ds"
	case 5:
		return "OFF", "off"
	case 3:
		return "STORY", "story"
	case 1:
		return "T1", "t1"
	}
	return "", ""
}

// assetPip is the tech pip on a row's icon box, from the type's
// SDE meta group; capital hulls read CAP, as the design draws
// them. An empty label means no pip.
func assetPip(lk assetLookups, typeID int64, groupName string) (string, string) {
	meta := 0
	if lk.metaOf != nil {
		meta = lk.metaOf(typeID)
	}
	return assetPipFromMeta(meta, groupName)
}

// assetFlagFamily sorts an asset location flag into the slot
// family the inspector groups by. ESI spells the families
// HiSlot/MedSlot/LoSlot/RigSlot/SubSystemSlot; anything else on a
// ship is cargo of one bay or another.
func assetFlagFamily(flag string) string {
	switch {
	case strings.HasPrefix(flag, "SubSystem"):
		return "sub"
	case strings.HasPrefix(flag, "HiSlot"):
		return "high"
	case strings.HasPrefix(flag, "MedSlot"), strings.HasPrefix(flag, "MidSlot"):
		return "mid"
	case strings.HasPrefix(flag, "LoSlot"), strings.HasPrefix(flag, "LowSlot"):
		return "low"
	case strings.HasPrefix(flag, "RigSlot"):
		return "rig"
	default:
		return "cargo"
	}
}

// humanAssetFlag renders a cargo-family flag the way a player
// reads it: "DroneBay" becomes "Drone Bay".
func humanAssetFlag(flag string) string {
	switch flag {
	case "Cargo":
		return "Cargo"
	case "DroneBay":
		return "Drone Bay"
	case "FuelBay":
		return "Fuel Bay"
	case "FleetHangar":
		return "Fleet Hangar"
	case "ShipHangar":
		return "Ship Hangar"
	case "FighterBay":
		return "Fighter Bay"
	case "SubSystemBay":
		return "Subsystem Bay"
	default:
		return flag
	}
}

// subtreeValue sums a stack and everything inside it at the
// given prices: the value itself, how many of its stacks a price
// could value, and how many stacks it holds in all.
func (ix *assetIndex) subtreeValue(it esi.Asset, price func(esi.Asset) (float64, bool)) (float64, int, int) {
	type node struct {
		it    esi.Asset
		depth int
	}
	value, priced, total := 0.0, 0, 0
	stack := []node{{it, 0}}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		total++
		if unit, ok := price(n.it); ok {
			priced++
			value += unit * float64(n.it.Quantity)
		}
		if n.depth < assetNestMax {
			for _, child := range ix.children[n.it.ItemID] {
				stack = append(stack, node{child, n.depth + 1})
			}
		}
	}
	return value, priced, total
}

// assetRowCand is a matrix row before sorting and capping, with
// the numbers its sort keys read.
type assetRowCand struct {
	row      assetMatrixRow
	value    float64
	hasValue bool
	volume   float64
	qty      int64
	division string // ships | items | cans
}

// buildAssetSortHrefs builds the header-click URLs for every sortable
// column on the Assets tables. Clicking the active column reverses its
// direction (desc <-> asc); clicking any other column starts at its
// natural default direction and resets to page 1.
func buildAssetSortHrefs(st assetPageState) map[string]string {
	out := make(map[string]string, 5)
	for _, key := range []string{"value", "name", "volume", "stacks", "qty"} {
		nextDir := defaultAssetSortDir(key)
		if st.sort == key {
			if st.dir == "asc" {
				nextDir = "desc"
			} else {
				nextDir = "asc"
			}
		}
		sortParam := key
		if key == "value" {
			sortParam = ""
		}
		out[key] = st.href(map[string]string{"sort": sortParam, "dir": nextDir, "page": ""})
	}
	return out
}

func (app *Application) buildAbyssalBasicStats(ctx context.Context, ab db.AbyssalItem, sheets map[int64]*itemsheet.Sheet) *itemsheet.ItemStatsView {
	baseTypeID := ab.SourceTypeID
	if baseTypeID <= 0 {
		baseTypeID = ab.TypeID
	}
	sh, ok := sheets[baseTypeID]
	if !ok {
		sh = app.loadItemSheet(ctx, baseTypeID)
		if sheets != nil {
			sheets[baseTypeID] = sh
		}
	}
	rolls, _ := itemsheet.ParseRolls(ab.Attributes)
	return app.buildItemBasicStatsFromSheet(ctx, baseTypeID, sh, rolls)
}

// attachAssetInspectorLinks populates the onward links (Market Details,
// Item Details, Contracts) and compact color-coded item stats on an
// asset inspector panel.
func (app *Application) attachAssetInspectorLinks(ctx context.Context, insp *assetInspector, itemID, typeID int64, isBPC bool) {
	if insp == nil || typeID <= 0 {
		return
	}
	insp.TypeID = typeID
	insp.ItemHref = "/items/type/" + strconv.FormatInt(typeID, 10) + "/"
	onMarket := true
	if !isBPC {
		if t, err := app.queries.GetSDEType(ctx, typeID); err == nil {
			onMarket = t.MarketGroupID > 0
		}
		if onMarket {
			insp.MarketHref = "/market/?type=" + strconv.FormatInt(typeID, 10)
		}
	}
	if moduleCompiledIn("contracts") {
		insp.ContractsHref = "/contracts/search/?item_type=" + strconv.FormatInt(typeID, 10)
	}
	// Mutated items carry market_group_id = 0 in the SDE. When one has a
	// stored roll in abyssal_items, overlay its rolled attributes on the
	// base module's sheet, link Item Details to the base module (no
	// per-item page exists yet), and point Contracts at the family filter.
	if itemID > 0 && !isBPC && !onMarket {
		if ab, err := app.queries.GetAbyssalItem(ctx, itemID); err == nil && (ab.TypeID == 0 || ab.TypeID == typeID) {
			now := time.Now().UTC()
			if ab.SourceTypeID > 0 {
				insp.ItemHref = "/items/type/" + strconv.FormatInt(ab.SourceTypeID, 10) + "/"
				insp.AbyssalSource = app.typeNameOrID(ctx, ab.SourceTypeID)
				insp.AbyssalSourceHref = insp.ItemHref
				if prices, err := app.GetItemPrices(ctx, defaultMarketRegion, []int64{ab.SourceTypeID}); err == nil {
					if ip, ok := prices[ab.SourceTypeID]; ok {
						p, side := ip.Mark, module.AppraisalModeMark
						if p > 0 {
							insp.BasePriceText = assetISK(p)
							tier := pricingTierForItemPrice(ip, side)
							insp.BasePriceNote = variationPriceNote(module.AppraisedLine{Tier: tier, AsOf: ip.UpdatedAt}, now)
						}
					}
				}
			}
			if ab.MutatorTypeID > 0 {
				insp.AbyssalMutator = app.typeNameOrID(ctx, ab.MutatorTypeID)
				insp.AbyssalMutatorHref = "/items/type/" + strconv.FormatInt(ab.MutatorTypeID, 10) + "/"
			}
			if moduleCompiledIn("contracts") && ab.Family != "" {
				insp.ContractsHref = "/contracts/search/?family=" + url.QueryEscape(ab.Family)
			}
			if ab.Score.Valid {
				insp.RollScore = itemsheet.ScoreText(ab.Score.Float64)
			}
			if ab.EstValue.Valid && ab.EstValue.Float64 > 0 && insp.ValueText == "" {
				insp.ValueText = assetISK(ab.EstValue.Float64)
				var asof time.Time
				if ab.ScoredAt.Valid {
					asof = ab.ScoredAt.Time
				}
				insp.ValueNote = formatAssetPriceNote(assetPriceTierAbyssal, asof, now)
			}
			insp.Stats = app.buildAbyssalBasicStats(ctx, ab, nil)
			return
		}
	}
	insp.Stats = app.buildItemBasicStats(ctx, typeID)
}

// buildAssetMatrix assembles the middle pane: it resolves the
// selected place (a drilled-into container or an inspected ship
// can move it), collects the rows from every character in scope,
// and attaches the inspector when a ship is open.
func (app *Application) buildAssetMatrix(ctx context.Context, datas []*assetCharData, st assetPageState, directory []assetDirEntry, lk assetLookups) *assetMatrix {
	titles := make(map[int64]string)
	entries := make(map[int64]*assetDirEntry)
	var globalEntry *assetDirEntry
	for i := range directory {
		e := &directory[i]
		if e.All {
			globalEntry = e
			continue
		}
		titles[e.LocationID] = e.Title
		entries[e.LocationID] = e
	}

	find := func(itemID int64) (*assetCharData, esi.Asset, bool) {
		for _, cd := range datas {
			if it, ok := cd.ix.byID[itemID]; ok {
				return cd, it, true
			}
		}
		return nil, esi.Asset{}, false
	}

	// A drilled-into container and an inspected ship both anchor
	// the view to the place they sit in.
	var canCD *assetCharData
	var canItem esi.Asset
	canPlace := int64(0)
	if st.can != 0 {
		if cd, it, ok := find(st.can); ok && !lk.shipTypes[it.TypeID] {
			canCD, canItem = cd, it
			canPlace, _, _ = cd.ix.place(it)
		}
	}
	var shipCD *assetCharData
	var shipItem esi.Asset
	shipPlace := int64(0)
	if st.ship != 0 {
		if cd, it, ok := find(st.ship); ok && lk.shipTypes[it.TypeID] && it.IsSingleton {
			shipCD, shipItem = cd, it
			shipPlace, _, _ = cd.ix.place(it)
		}
	}
	// A selected plain stack anchors the view the same way. If it
	// sits inside an assembled ship, open that ship's inspector
	// with the item highlighted instead of dropping the selection.
	var itemCD *assetCharData
	var itemSel esi.Asset
	itemPlace := int64(0)
	if st.item != 0 && shipCD == nil {
		if cd, it, ok := find(st.item); ok {
			place, _, containers := cd.ix.place(it)
			var outerShip esi.Asset
			insideShip := false
			for _, c := range containers {
				if lk.shipTypes[c.TypeID] {
					insideShip = true
					if outerShip.ItemID == 0 && c.IsSingleton {
						outerShip = c
					}
				}
			}
			if outerShip.ItemID != 0 {
				shipCD, shipItem = cd, outerShip
				shipPlace = place
			} else if !insideShip {
				itemCD, itemSel = cd, it
				itemPlace = place
			}
		}
	}

	global := false
	var sel *assetDirEntry
	switch {
	case canCD != nil:
		sel = entries[canPlace]
	case shipCD != nil && st.loc == "":
		sel = entries[shipPlace]
	case itemCD != nil && st.loc == "":
		sel = entries[itemPlace]
	case st.loc == "all":
		global = true
	case st.loc != "":
		if id, err := strconv.ParseInt(st.loc, 10, 64); err == nil {
			sel = entries[id]
		}
		if sel == nil {
			global = true // an unknown place falls back to the global view
		}
	default:
		for i := range directory {
			if !directory[i].All {
				sel = &directory[i]
				break
			}
		}
		if sel == nil {
			global = true
		}
	}
	for i := range directory {
		directory[i].Selected = (global && directory[i].All) || (sel != nil && directory[i].LocationID == sel.LocationID && !directory[i].All)
	}

	m := &assetMatrix{
		Global:    global,
		Sort:      st.sort,
		SortDir:   st.dir,
		SortHrefs: buildAssetSortHrefs(st),
	}

	m.ListHref = st.href(map[string]string{"loc": "", "can": "", "ship": "", "item": "", "q": ""})

	locFilter := int64(0)
	if sel != nil {
		locFilter = sel.LocationID
		m.Title = sel.Title
		m.CrumbLoc = sel.Title
		m.Loc = sel.Loc
		m.SecKnown, m.SecText, m.SecTier, m.Region = sel.SecKnown, sel.SecText, sel.SecTier, sel.Region
		m.Stacks, m.Unpriced = sel.Stacks, sel.Unpriced
		m.VolumeText = assetVolume(sel.volume)
		if sel.HasValue {
			m.ValueText = assetISK(sel.Value)
		}
	} else if globalEntry != nil {
		m.Title = "All Locations"
		m.CrumbLoc = "All Locations"
		m.Loc = globalEntry.Loc
		m.Stacks, m.Unpriced = globalEntry.Stacks, globalEntry.Unpriced
		m.VolumeText = assetVolume(globalEntry.volume)
		if globalEntry.HasValue {
			m.ValueText = assetISK(globalEntry.Value)
		}
	}

	showOwner := len(datas) > 1
	var cands []assetRowCand
	var cans []assetCanCard
	for _, cd := range datas {
		r, c := collectCharRows(cd, locFilter, st.can, st, lk, showOwner)
		if global {
			for i := range r {
				loc, _, _ := cd.ix.place(cd.ix.byID[r[i].row.ItemID])
				r[i].row.OwnerName = assetOwnerLocation(r[i].row.OwnerName, titles[loc], cd.owner != nil)
			}
			for i := range c {
				loc, _, _ := cd.ix.place(cd.ix.byID[c[i].ItemID])
				c[i].OwnerName = assetOwnerLocation(c[i].OwnerName, titles[loc], cd.owner != nil)
			}
		}
		cands = append(cands, r...)
		cans = append(cans, c...)
	}
	sort.Slice(cans, func(i, j int) bool { return cans[i].Name < cans[j].Name })
	for i := range cans {
		cans[i].HueClass = fmt.Sprintf("can-h%d", i%4)
	}
	m.Cans = cans
	for _, c := range cans {
		m.CansStacks += c.Stacks
	}

	counts := map[string]int{}
	for _, c := range cands {
		counts[c.division]++
	}
	counts["cans"] = len(cans)
	total := len(cands)

	if canCD != nil {
		// Drilled into one container: the header describes the
		// container's contents, not the whole place.
		name, _ := canCD.ix.label(canItem)
		m.InCan = name
		m.CanBack = st.href(map[string]string{"can": "", "ship": "", "item": ""})
		m.Title = name
		m.Loc = placeRef{Name: name}
		m.Stacks = int64(total)
		value, priced, stacks := canCD.ix.subtreeValue(canItem, lk.itemPrice)
		if unit, ok := lk.itemPrice(canItem); ok {
			value -= unit * float64(canItem.Quantity)
			priced--
		}
		stacks--
		m.Unpriced = int64(stacks - priced)
		if priced > 0 {
			m.ValueText = assetISK(value)
		} else {
			m.ValueText = ""
		}
		vol := 0.0
		for _, c := range cands {
			vol += c.volume
		}
		m.VolumeText = assetVolume(vol)
	}
	for _, t := range assetTabs {
		n := total
		if t.id != "all" {
			n = counts[t.id]
		}
		m.Tabs = append(m.Tabs, assetTab{
			ID: t.id, Label: t.label, Count: n, Active: st.tab == t.id,
			Href: st.href(map[string]string{"tab": t.id, "can": "", "ship": "", "item": ""}),
		})
	}

	var filtered []assetRowCand
	for _, c := range cands {
		if st.tab == "all" || c.division == st.tab {
			filtered = append(filtered, c)
		}
	}
	sortAssetRows(filtered, st.sort, st.dir)

	totalRows := len(filtered)
	pages := (totalRows + maxMatrixRows - 1) / maxMatrixRows
	if pages < 1 {
		pages = 1
	}
	page := st.page
	// When opening a specific stack or ship without an explicit ?page=
	// (e.g. clicking through from search), jump to the page holding it.
	if !st.hasPage && pages > 1 && (shipCD != nil || itemCD != nil) {
		targetID := st.item
		if shipCD != nil {
			targetID = shipItem.ItemID
		}
		for i := range filtered {
			if filtered[i].row.ItemID == targetID {
				page = i/maxMatrixRows + 1
				break
			}
		}
	}
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	stPage := st
	stPage.page = page
	start := (page - 1) * maxMatrixRows
	end := min(start+maxMatrixRows, totalRows)
	pageSlice := filtered
	if start < totalRows {
		pageSlice = filtered[start:end]
	} else {
		pageSlice = nil
	}
	for _, c := range pageSlice {
		row := c.row
		if page != st.page {
			if row.ItemHref != "" {
				row.ItemHref = stPage.href(map[string]string{
					"item": strconv.FormatInt(row.ItemID, 10), "ship": "",
					"loc": stPage.viewLoc(), "page": pageParam(page),
				})
			}
			if row.ShipHref != "" {
				row.ShipHref = stPage.href(map[string]string{
					"ship": strconv.FormatInt(row.ItemID, 10),
					"loc":  stPage.viewLoc(), "can": "", "page": pageParam(page),
				})
			}
		}
		m.Rows = append(m.Rows, row)
	}
	m.Pager = buildPageNav(page, pages, totalRows, "assets-list-top", func(p int) string {
		return stPage.href(map[string]string{"page": pageParam(p), "ship": "", "item": ""})
	})

	if shipCD != nil && (global || (sel != nil && shipPlace == sel.LocationID)) {
		m.Inspector = app.buildAssetInspector(ctx, shipCD, shipItem, stPage, lk)
		for i := range m.Rows {
			if m.Rows[i].ItemID == shipItem.ItemID {
				m.Rows[i].Selected = true
			}
		}
	}

	// A selected plain stack gets the summary panel: where it
	// sits, how much of it there is, what it is worth, onward links,
	// and its basic color-coded stats. Search filtered first so an
	// item stays inspectable across pages.
	if itemCD != nil && m.Inspector == nil && (global || (sel != nil && itemPlace == sel.LocationID)) {
		var matched *assetMatrixRow
		for i := range m.Rows {
			if m.Rows[i].ItemID == itemSel.ItemID {
				m.Rows[i].Selected = true
				matched = &m.Rows[i]
				break
			}
		}
		if matched == nil {
			for i := range filtered {
				if filtered[i].row.ItemID == itemSel.ItemID {
					r := filtered[i].row
					matched = &r
					break
				}
			}
		}
		if matched != nil {
			row := *matched
			name, typeName := itemCD.ix.label(itemSel)
			insp := &assetInspector{
				Fallback:  true,
				ItemID:    itemSel.ItemID,
				Name:      name,
				TypeName:  typeName,
				GroupName: row.GroupName,
				IconURL:   row.IconURL,
				CloseHref: stPage.href(map[string]string{"item": "", "page": pageParam(page)}),
				ValueText: row.ValueText,
				ValueNote: row.ValueNote,
			}
			insp.Pip, insp.PipClass = assetPip(lk, itemSel.TypeID, row.GroupName)
			if showOwner {
				insp.OwnerName = itemCD.ch.Name
			}
			insp.QuantityText = esi.FormatInt(itemSel.Quantity)
			insp.VolumeText = row.VolumeText
			app.attachAssetInspectorLinks(ctx, insp, itemSel.ItemID, itemSel.TypeID, itemSel.IsBlueprintCopy)
			m.Inspector = insp
		}
	}
	return m
}

// assetOwnerLocation keeps a corporation's division after the location.
func assetOwnerLocation(owner, location string, corporation bool) string {
	if location == "" {
		return owner
	}
	if corporation {
		if name, division, ok := strings.Cut(owner, " · "); ok {
			return name + " · " + location + " · " + division
		}
	}
	if owner != "" {
		return owner + " · " + location
	}
	return location
}

// sortAssetRows orders matrix candidates by the state's sort and
// direction: value (priced always before unpriced), name, volume,
// quantity, or stacks inside. Names and item IDs break every tie
// so renders and pagination boundaries are stable.
func sortAssetRows(rows []assetRowCand, by, dir string) {
	asc := dir == "asc"
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch by {
		case "name":
			la, lb := strings.ToLower(a.row.Name), strings.ToLower(b.row.Name)
			if la != lb {
				if asc {
					return la < lb
				}
				return la > lb
			}
			if a.row.Name != b.row.Name {
				if asc {
					return a.row.Name < b.row.Name
				}
				return a.row.Name > b.row.Name
			}
		case "qty":
			if a.qty != b.qty {
				if asc {
					return a.qty < b.qty
				}
				return a.qty > b.qty
			}
		case "volume":
			if a.volume != b.volume {
				if asc {
					return a.volume < b.volume
				}
				return a.volume > b.volume
			}
		case "stacks":
			if a.row.Inside != b.row.Inside {
				if asc {
					return a.row.Inside < b.row.Inside
				}
				return a.row.Inside > b.row.Inside
			}
		default: // value
			if a.hasValue != b.hasValue {
				return a.hasValue
			}
			if a.value != b.value {
				if asc {
					return a.value < b.value
				}
				return a.value > b.value
			}
		}
		if a.row.Name != b.row.Name {
			return a.row.Name < b.row.Name
		}
		return a.row.ItemID < b.row.ItemID
	})
}

// collectCharRows turns one character's stacks at one place (or
// at every place, when locFilter is 0) into matrix candidates and
// container cards. Inside a ship is not a row: it rides the
// ship's loadout chips and its inspector. Inside a container is
// a row under the cans division.
func collectCharRows(cd *assetCharData, locFilter, canFilter int64, st assetPageState, lk assetLookups, showOwner bool) ([]assetRowCand, []assetCanCard) {
	var rows []assetRowCand
	var cans []assetCanCard
	base := func(it esi.Asset) assetMatrixRow {
		name, typeName := cd.ix.label(it)
		row := assetMatrixRow{
			ItemID: it.ItemID, OwnerID: cd.ownerID(),
			Name: name, TypeName: typeName, TypeID: it.TypeID,
			GroupName: lk.groupOf(it.TypeID),
			Quantity:  esi.FormatInt(it.Quantity),
			Note:      assetNote(it),
			ItemHref: st.href(map[string]string{
				"item": strconv.FormatInt(it.ItemID, 10), "ship": "",
				"loc": st.viewLoc(),
			}),
		}
		row.Pip, row.PipClass = assetPip(lk, it.TypeID, row.GroupName)
		row.IconURL = assetRowIconURL(lk, it.TypeID)
		if showOwner || cd.owner != nil {
			row.OwnerName = cd.ownerName(it.ItemID)
		}
		return row
	}
	ownValue := func(it esi.Asset) (float64, bool, float64) {
		vol := lk.volumeOf(it.TypeID) * float64(it.Quantity)
		if unit, ok := lk.itemPrice(it); ok {
			return unit * float64(it.Quantity), true, vol
		}
		return 0, false, vol
	}

	for _, it := range cd.items {
		locID, _, containers := cd.ix.place(it)
		if locFilter != 0 && locID != locFilter {
			continue
		}
		inCan := false
		if canFilter != 0 {
			for _, c := range containers {
				if c.ItemID == canFilter {
					inCan = true
				}
			}
		}

		// Container cards: top-level containers, or, drilled in,
		// the containers directly inside the open one.
		if !lk.shipTypes[it.TypeID] && len(cd.ix.children[it.ItemID]) > 0 {
			isCard := false
			if canFilter == 0 && len(containers) == 0 {
				isCard = true
			}
			if canFilter != 0 && len(containers) == 1 && containers[0].ItemID == canFilter {
				isCard = true
			}
			if isCard {
				name, typeName := cd.ix.label(it)
				val, _, _ := cd.ix.subtreeValue(it, lk.itemPrice)
				own, _, _ := ownValue(it)
				card := assetCanCard{
					ItemID: it.ItemID, Name: name, TypeName: typeName,
					Stacks: cd.ix.inside(it, 0),
					Href:   st.href(map[string]string{"can": strconv.FormatInt(it.ItemID, 10), "ship": "", "loc": strconv.FormatInt(locID, 10)}),
				}
				if showOwner || cd.owner != nil {
					card.OwnerName = cd.ownerName(it.ItemID)
				}
				if inside := val - own; inside > 0 {
					card.ValueText = assetISK(inside)
				}
				cans = append(cans, card)
				continue // the card stands for the container in this view
			}
		}
		if canFilter != 0 && !inCan {
			continue
		}

		switch {
		case len(containers) == 0:
			// Top level: a ship, or a plain stack. A container
			// with anything in it became a card above; an empty
			// one is a plain stack like any other.
			if lk.shipTypes[it.TypeID] {
				rows = append(rows, shipRowCand(cd, it, st, lk, base(it)))
			} else {
				rows = append(rows, plainRowCand(it, "items", lk, base(it)))
			}
		default:
			outer := containers[0]
			if lk.shipTypes[outer.TypeID] && canFilter == 0 {
				continue // inside a ship: the ship's row carries it
			}
			rows = append(rows, plainRowCand(it, "cans", lk, base(it)))
		}
	}
	return rows, cans
}

// plainRowCand values a plain stack: its own quantity at the
// house price, its own volume.
func plainRowCand(it esi.Asset, division string, lk assetLookups, row assetMatrixRow) assetRowCand {
	cand := assetRowCand{row: row, qty: it.Quantity, division: division}
	if unit, ok := lk.itemPrice(it); ok {
		cand.value = unit * float64(it.Quantity)
		cand.hasValue = true
		cand.row.ValueText = assetISK(cand.value)
	}
	cand.row.ValueNote = lk.itemPriceNote(it)
	cand.row.IsAbyssal = lk.isMutated(it.TypeID)
	cand.volume = lk.volumeOf(it.TypeID) * float64(it.Quantity)
	cand.row.VolumeText = assetVolume(cand.volume)
	return cand
}

// shipRowCand builds an assembled or packaged ship's row: the
// loadout chips from what sits directly inside it, and the
// hull-plus-contents value.
func shipRowCand(cd *assetCharData, it esi.Asset, st assetPageState, lk assetLookups, row assetMatrixRow) assetRowCand {
	cand := assetRowCand{row: row, qty: it.Quantity, division: "ships"}
	value, priced, _ := cd.ix.subtreeValue(it, lk.itemPrice)
	if priced > 0 {
		cand.value, cand.hasValue = value, true
		cand.row.ValueText = assetISK(value)
	}
	cand.volume = lk.volumeOf(it.TypeID) * float64(it.Quantity)
	cand.row.VolumeText = assetVolume(cand.volume)
	if it.IsSingleton && it.Quantity == 1 {
		cand.row.Assembled = true
		cand.row.ShipHref = st.href(map[string]string{
			"ship": strconv.FormatInt(it.ItemID, 10),
			"loc":  st.viewLoc(), "can": "",
		})
	}
	if kids := cd.ix.children[it.ItemID]; len(kids) > 0 {
		cand.row.HasLoadout = true
		cand.row.Inside = cd.ix.inside(it, 0)
		for _, kid := range kids {
			switch assetFlagFamily(kid.LocationFlag) {
			case "sub":
				cand.row.Sub += int(kid.Quantity)
			case "high":
				cand.row.High += int(kid.Quantity)
			case "mid":
				cand.row.Mid += int(kid.Quantity)
			case "low":
				cand.row.Low += int(kid.Quantity)
			case "rig":
				cand.row.Rig += int(kid.Quantity)
			default:
				cand.row.Cargo++
			}
		}
	}
	return cand
}

// buildAssetInspector assembles the right pane for one assembled
// ship: its fit grouped by slot family with per-type values, the
// hull-plus-fitted total, and the fit's EFT.
func (app *Application) buildAssetInspector(ctx context.Context, cd *assetCharData, ship esi.Asset, st assetPageState, lk assetLookups) *assetInspector {
	name, typeName := cd.ix.label(ship)
	insp := &assetInspector{
		ItemID:    ship.ItemID,
		Name:      name,
		TypeName:  typeName,
		GroupName: lk.groupOf(ship.TypeID),
		IconURL:   eveimg.TypeRender(ship.TypeID, 128),
		OwnerName: cd.ownerName(ship.ItemID),
		CloseHref: st.href(map[string]string{"ship": "", "item": ""}),
	}
	insp.Pip, insp.PipClass = assetPip(lk, ship.TypeID, insp.GroupName)
	insp.VolumeText = assetVolume(lk.volumeOf(ship.TypeID))

	total, priced, stacks := cd.ix.subtreeValue(ship, lk.itemPrice)
	if priced > 0 {
		insp.TotalText = assetISK(total)
	}
	if priced < stacks {
		insp.PricedNote = fmt.Sprintf("Priced from %d of %d stacks; the rest have no house price yet.", priced, stacks)
	}

	// Group the ship's contents by slot family, then by type and
	// sub-location within the family, in first-seen order. Items
	// inside containers in the ship's bays also appear under the
	// cargo section with their container chain so search links can
	// highlight them inside the ship inspector. Mutated singletons
	// stay separate rows because each has its own rolls and per-item
	// estimate.
	type groupKey struct {
		typeID int64
		itemID int64
		sub    string
	}
	type group struct {
		sample      esi.Asset
		typeID      int64
		qty         int64
		sub         string
		highlighted bool
	}
	families := []struct {
		id, title, note string
	}{
		{"sub", "Subsystem Slots", ""},
		{"high", "High Slots", ""},
		{"mid", "Mid Slots", ""},
		{"low", "Low Slots", ""},
		{"rig", "Rig Slots", ""},
		{"cargo", "Cargo, Drone Bay and Fuel", ""},
	}
	byFamily := make(map[string][]*group)
	seen := make(map[string]map[groupKey]*group)
	// Each base module's sheet loads once per render; every mutated
	// row overlays its own rolls on a copy.
	baseSheets := map[int64]*itemsheet.Sheet{}
	addItem := func(fam string, it esi.Asset, sub string) {
		if seen[fam] == nil {
			seen[fam] = make(map[groupKey]*group)
		}
		key := groupKey{typeID: it.TypeID, sub: sub}
		if lk.isMutated(it.TypeID) && it.IsSingleton && it.Quantity == 1 {
			key.itemID = it.ItemID
		}
		g, ok := seen[fam][key]
		if !ok {
			g = &group{sample: it, typeID: it.TypeID, sub: sub}
			seen[fam][key] = g
			byFamily[fam] = append(byFamily[fam], g)
		}
		g.qty += it.Quantity
		if st.item != 0 && it.ItemID == st.item {
			g.highlighted = true
		}
	}
	var walkNested func(parent esi.Asset, bay string, chain []string, depth int)
	walkNested = func(parent esi.Asset, bay string, chain []string, depth int) {
		if depth >= assetNestMax {
			return
		}
		nested := append([]esi.Asset(nil), cd.ix.children[parent.ItemID]...)
		sort.SliceStable(nested, func(i, j int) bool {
			return cd.ix.nameOf(nested[i].TypeID) < cd.ix.nameOf(nested[j].TypeID)
		})
		sub := "in " + strings.Join(chain, " › ")
		if bay != "" {
			sub = bay + " · " + sub
		}
		for _, child := range nested {
			addItem("cargo", child, sub)
			if len(cd.ix.children[child.ItemID]) > 0 {
				cn, _ := cd.ix.label(child)
				walkNested(child, bay, append(append([]string(nil), chain...), cn), depth+1)
			}
		}
	}

	kids := append([]esi.Asset(nil), cd.ix.children[ship.ItemID]...)
	sort.SliceStable(kids, func(i, j int) bool {
		return cd.ix.nameOf(kids[i].TypeID) < cd.ix.nameOf(kids[j].TypeID)
	})
	for _, kid := range kids {
		fam := assetFlagFamily(kid.LocationFlag)
		sub := ""
		if fam == "cargo" {
			sub = humanAssetFlag(kid.LocationFlag)
		}
		addItem(fam, kid, sub)
		if len(cd.ix.children[kid.ItemID]) > 0 {
			kn, _ := cd.ix.label(kid)
			walkNested(kid, humanAssetFlag(kid.LocationFlag), []string{kn}, 1)
		}
	}
	for _, fam := range families {
		groups := byFamily[fam.id]
		if len(groups) == 0 {
			continue
		}
		sec := assetSlotSection{Title: fam.title, Note: fam.note}
		if fam.id == "sub" {
			sec.Title = fmt.Sprintf("Subsystem Slots (%d)", len(groups))
		}
		if fam.id == "cargo" {
			sec.Note = fmt.Sprintf("%d Stacks", len(groups))
		}
		for _, g := range groups {
			row := assetSlotRow{
				ItemID:      g.sample.ItemID,
				TypeID:      g.typeID,
				Name:        cd.ix.nameOf(g.typeID),
				Qty:         g.qty,
				Sub:         g.sub,
				ValueNote:   lk.itemPriceNote(g.sample),
				Highlighted: g.highlighted,
			}
			if unit, ok := lk.itemPrice(g.sample); ok {
				row.ValueText = assetISK(unit * float64(g.qty))
			}
			if lk.isMutated(g.typeID) && g.sample.IsSingleton && g.qty == 1 && lk.abyssalOf != nil {
				if ab, ok := lk.abyssalOf(g.sample.ItemID); ok {
					if ab.SourceTypeID > 0 {
						row.ItemHref = "/items/type/" + strconv.FormatInt(ab.SourceTypeID, 10) + "/"
					}
					if moduleCompiledIn("contracts") && ab.Family != "" {
						row.ContractsHref = "/contracts/search/?family=" + url.QueryEscape(ab.Family)
					}
					if ab.Score.Valid {
						row.RollScore = itemsheet.ScoreTag(ab.Score.Float64)
					}
					row.Stats = app.buildAbyssalBasicStats(ctx, *ab, baseSheets)
				}
			}
			sec.Rows = append(sec.Rows, row)
		}
		insp.Sections = append(insp.Sections, sec)
	}

	insp.EFT = app.assetEFT(ctx, cd, ship)
	app.attachAssetInspectorLinks(ctx, insp, ship.ItemID, ship.TypeID, ship.IsBlueprintCopy)
	return insp
}

// assetEFT renders one docked ship's fit as EFT through the
// fitting tool's own exporter: the fitted modules by slot flag,
// plus the drone bay and cargo stacks. Loaded charges are not
// part of the asset snapshot, so no charge rides a module line.
func (app *Application) assetEFT(ctx context.Context, cd *assetCharData, ship esi.Asset) string {
	name, _ := cd.ix.label(ship)
	doc := &fitview.FitDoc{Name: name, ShipTypeID: ship.TypeID}
	kids := append([]esi.Asset(nil), cd.ix.children[ship.ItemID]...)
	sort.SliceStable(kids, func(i, j int) bool {
		if kids[i].LocationFlag != kids[j].LocationFlag {
			return kids[i].LocationFlag < kids[j].LocationFlag
		}
		return cd.ix.nameOf(kids[i].TypeID) < cd.ix.nameOf(kids[j].TypeID)
	})
	for _, kid := range kids {
		switch assetFlagFamily(kid.LocationFlag) {
		case "sub", "high", "mid", "low", "rig":
			doc.Items = append(doc.Items, fitview.FitDocItem{TypeID: kid.TypeID, Qty: int(kid.Quantity)})
		default:
			if kid.LocationFlag == "Cargo" || kid.LocationFlag == "DroneBay" {
				doc.Items = append(doc.Items, fitview.FitDocItem{TypeID: kid.TypeID, Qty: int(kid.Quantity)})
			}
		}
	}
	return app.fitBuilder().FormatEFT(ctx, doc)
}

// buildAssetSearch assembles the search pane: every stack in
// scope whose type name or given name matches, flat, each saying
// which place it is in, what it is inside, and whose it is. The
// old page grouped these by character and place; the matrix
// carries the same facts on the row.
// assetSearchHit reports whether an asset matches a search: its type
// name or its given name contains needle (lower case).
func assetSearchHit(cd *assetCharData, it esi.Asset, needle string) bool {
	return strings.Contains(strings.ToLower(cd.ix.nameOf(it.TypeID)), needle) ||
		strings.Contains(strings.ToLower(cd.ix.given[it.ItemID]), needle)
}

// assetSearchPricedItems is what a search has to price: its hits, and
// everything a hit holds (a ship is worth its contents), so a search
// prices what it can show, not the whole account.
func assetSearchPricedItems(datas []*assetCharData, query string) []esi.Asset {
	needle := strings.ToLower(query)
	var out []esi.Asset
	var walk func(cd *assetCharData, it esi.Asset, depth int)
	walk = func(cd *assetCharData, it esi.Asset, depth int) {
		if depth >= assetNestMax {
			return
		}
		for _, child := range cd.ix.children[it.ItemID] {
			out = append(out, child)
			walk(cd, child, depth+1)
		}
	}
	for _, cd := range datas {
		for _, it := range cd.items {
			if assetSearchHit(cd, it, needle) {
				out = append(out, it)
				walk(cd, it, 0)
			}
		}
	}
	return out
}

func (app *Application) buildAssetSearch(datas []*assetCharData, st assetPageState, directory []assetDirEntry, lk assetLookups) *assetSearch {
	needle := strings.ToLower(st.query)
	titles := make(map[int64]string)
	for _, e := range directory {
		if !e.All {
			titles[e.LocationID] = e.Title
		}
	}
	view := &assetSearch{
		Query:     st.query,
		Only:      !st.scopeAll,
		Sort:      st.sort,
		SortDir:   st.dir,
		SortHrefs: buildAssetSortHrefs(st),
	}
	hitChars := make(map[int64]bool)
	var cands []assetRowCand
	for _, cd := range datas {
		for _, it := range cd.items {
			if !assetSearchHit(cd, it, needle) {
				continue
			}
			hitChars[cd.ownerID()] = true
			locID, _, containers := cd.ix.place(it)
			var outerShip esi.Asset
			for _, c := range containers {
				if lk.shipTypes[c.TypeID] && c.IsSingleton {
					outerShip = c
					break
				}
			}
			itemHref := st.href(map[string]string{
				"item": strconv.FormatInt(it.ItemID, 10), "ship": "", "q": "",
				"loc": st.viewLoc(), "page": "",
			})
			if outerShip.ItemID != 0 {
				itemHref = st.href(map[string]string{
					"ship": strconv.FormatInt(outerShip.ItemID, 10),
					"item": strconv.FormatInt(it.ItemID, 10),
					"q":    "", "loc": st.viewLoc(), "page": "",
				})
			}
			name, typeName := cd.ix.label(it)
			row := assetMatrixRow{
				ItemID: it.ItemID, OwnerID: cd.ownerID(), OwnerName: assetOwnerLocation(cd.ownerName(it.ItemID), titles[locID], cd.owner != nil),
				Name: name, TypeName: typeName, TypeID: it.TypeID,
				GroupName: lk.groupOf(it.TypeID),
				Quantity:  esi.FormatInt(it.Quantity),
				Note:      assetNote(it),
				ItemHref:  itemHref,
			}
			row.Pip, row.PipClass = assetPip(lk, it.TypeID, row.GroupName)
			row.IconURL = assetRowIconURL(lk, it.TypeID)
			if len(containers) > 0 {
				names := make([]string, 0, len(containers))
				for _, c := range containers {
					n, _ := cd.ix.label(c)
					names = append(names, n)
				}
				row.Where = strings.Join(names, " › ")
			}
			cand := assetRowCand{row: row, qty: it.Quantity}
			if lk.shipTypes[it.TypeID] && len(containers) == 0 {
				value, priced, _ := cd.ix.subtreeValue(it, lk.itemPrice)
				if priced > 0 {
					cand.value, cand.hasValue = value, true
					cand.row.ValueText = assetISK(value)
				}
				if it.IsSingleton && it.Quantity == 1 {
					cand.row.Assembled = true
					cand.row.ShipHref = st.href(map[string]string{
						"ship": strconv.FormatInt(it.ItemID, 10), "q": "",
						"loc": st.viewLoc(), "page": "",
					})
				}
			} else {
				if unit, ok := lk.itemPrice(it); ok {
					cand.value = unit * float64(it.Quantity)
					cand.hasValue = true
					cand.row.ValueText = assetISK(cand.value)
				}
				cand.row.ValueNote = lk.itemPriceNote(it)
				cand.row.IsAbyssal = lk.isMutated(it.TypeID)
			}
			cand.volume = lk.volumeOf(it.TypeID) * float64(it.Quantity)
			cand.row.VolumeText = assetVolume(cand.volume)
			cands = append(cands, cand)
		}
	}
	view.TotalStacks = len(cands)
	view.Characters = len(hitChars)
	sortAssetRows(cands, st.sort, st.dir)
	pages := (len(cands) + maxMatrixRows - 1) / maxMatrixRows
	if pages < 1 {
		pages = 1
	}
	page := st.page
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	start := (page - 1) * maxMatrixRows
	end := min(start+maxMatrixRows, len(cands))
	if start < len(cands) {
		for _, c := range cands[start:end] {
			view.Rows = append(view.Rows, c.row)
		}
	}
	view.Pager = buildPageNav(page, pages, len(cands), "assets-list-top", func(p int) string {
		return st.href(map[string]string{"page": pageParam(p)})
	})
	return view
}

// buildAssetMatrixFromStore builds the Assets matrix pane directly from
// stored asset_item_values rows (schema 208) using SQL ORDER BY and
// LIMIT, without unmarshaling snapshots or pricing items on render.
// Only opening a ship inspector loads that one ship owner's snapshot
// and prices the items inside that ship.
func (app *Application) buildAssetMatrixFromStore(ctx context.Context, userID int64, chars []db.Character, st assetPageState, directory []assetDirEntry) *assetMatrix {
	charIDs := make([]int64, 0, len(chars))
	charByID := make(map[int64]db.Character, len(chars))
	for _, ch := range chars {
		charIDs = append(charIDs, ch.CharacterID)
		charByID[ch.CharacterID] = ch
	}

	entries := make(map[int64]*assetDirEntry)
	var globalEntry *assetDirEntry
	for i := range directory {
		e := &directory[i]
		if e.All {
			globalEntry = e
			continue
		}
		entries[e.LocationID] = e
	}

	var canRow *db.AssetItemValue
	canPlace := int64(0)
	if st.can != 0 {
		if row, err := app.queries.GetAssetItemValueByItem(ctx, db.GetAssetItemValueByItemParams{
			UserID: userID, CharacterIds: charIDs, ItemID: st.can,
		}); err == nil && !row.IsShip {
			canRow = &row
			canPlace = row.LocationID
		}
	}
	var shipRow *db.AssetItemValue
	shipPlace := int64(0)
	if st.ship != 0 {
		if row, err := app.queries.GetAssetItemValueByItem(ctx, db.GetAssetItemValueByItemParams{
			UserID: userID, CharacterIds: charIDs, ItemID: st.ship,
		}); err == nil && row.IsShip && row.IsSingleton {
			shipRow = &row
			shipPlace = row.LocationID
		}
	}
	var itemRow *db.AssetItemValue
	itemPlace := int64(0)
	if st.item != 0 && shipRow == nil {
		if row, err := app.queries.GetAssetItemValueByItem(ctx, db.GetAssetItemValueByItemParams{
			UserID: userID, CharacterIds: charIDs, ItemID: st.item,
		}); err == nil {
			itemRow = &row
			itemPlace = row.LocationID
		}
	}

	global := false
	var sel *assetDirEntry
	switch {
	case canRow != nil:
		sel = entries[canPlace]
	case shipRow != nil && st.loc == "":
		sel = entries[shipPlace]
	case itemRow != nil && st.loc == "":
		sel = entries[itemPlace]
	case st.loc == "all":
		global = true
	case st.loc != "":
		if id, err := strconv.ParseInt(st.loc, 10, 64); err == nil {
			sel = entries[id]
		}
		if sel == nil {
			global = true
		}
	default:
		for i := range directory {
			if !directory[i].All {
				sel = &directory[i]
				break
			}
		}
		if sel == nil {
			global = true
		}
	}
	for i := range directory {
		directory[i].Selected = (global && directory[i].All) || (sel != nil && directory[i].LocationID == sel.LocationID && !directory[i].All)
	}

	m := &assetMatrix{
		Global:    global,
		Sort:      st.sort,
		SortDir:   st.dir,
		SortHrefs: buildAssetSortHrefs(st),
		ListHref:  st.href(map[string]string{"loc": "", "can": "", "ship": "", "item": "", "q": ""}),
	}

	locFilter := int64(0)
	if sel != nil {
		locFilter = sel.LocationID
		m.Title = sel.Title
		m.CrumbLoc = sel.Title
		m.Loc = sel.Loc
		m.SecKnown, m.SecText, m.SecTier, m.Region = sel.SecKnown, sel.SecText, sel.SecTier, sel.Region
		m.Stacks, m.Unpriced = sel.Stacks, sel.Unpriced
		m.VolumeText = assetVolume(sel.volume)
		if sel.HasValue {
			m.ValueText = assetISK(sel.Value)
		}
	} else if globalEntry != nil {
		m.Title = "All Locations"
		m.CrumbLoc = "All Locations"
		m.Loc = globalEntry.Loc
		m.Stacks, m.Unpriced = globalEntry.Stacks, globalEntry.Unpriced
		m.VolumeText = assetVolume(globalEntry.volume)
		if globalEntry.HasValue {
			m.ValueText = assetISK(globalEntry.Value)
		}
	}

	canID := int64(0)
	if canRow != nil {
		canID = canRow.ItemID
	}

	// Container cards for this place or drilled container.
	if canCards, err := app.queries.ListAssetCanCards(ctx, db.ListAssetCanCardsParams{
		UserID: userID, CharacterIds: charIDs, LocationID: locFilter, CanID: canID,
	}); err != nil {
		logging.Errorf("assets: list can cards: %v", err)
	} else {
		cans := make([]assetCanCard, 0, len(canCards))
		for i, c := range canCards {
			card := assetCanCard{
				ItemID:   c.ItemID,
				Name:     c.Name,
				TypeName: c.TypeName,
				Stacks:   int(c.InsideStacks),
				HueClass: fmt.Sprintf("can-h%d", i%4),
				Href:     st.href(map[string]string{"can": strconv.FormatInt(c.ItemID, 10), "ship": "", "loc": strconv.FormatInt(c.LocationID, 10)}),
			}
			if global {
				if entry := entries[c.LocationID]; entry != nil {
					card.OwnerName = entry.Title
				}
			}
			inside := c.InsideEstValue
			if st.buyBasis {
				inside = c.InsideValueBuy
			}
			if inside > 0 {
				card.ValueText = assetISK(inside)
			}
			cans = append(cans, card)
			m.CansStacks += card.Stacks
		}
		m.Cans = cans
	}

	// Division counts for tab badges and total pagination count.
	divCounts := map[string]int{}
	total := 0
	if rows, err := app.queries.CountAssetItemValueDivisions(ctx, db.CountAssetItemValueDivisionsParams{
		UserID: userID, CharacterIds: charIDs, LocationID: locFilter, CanID: canID,
	}); err != nil {
		logging.Errorf("assets: count divisions: %v", err)
	} else {
		for _, r := range rows {
			divCounts[r.Division] = int(r.RowCount)
			total += int(r.RowCount)
		}
	}

	if canRow != nil {
		m.InCan = canRow.Name
		m.CanBack = st.href(map[string]string{"can": "", "ship": "", "item": ""})
		m.Title = canRow.Name
		m.Loc = placeRef{Name: canRow.Name}
		m.Stacks = int64(total)
		m.Unpriced = int64(canRow.InsideUnpriced)
		insideVal := canRow.InsideEstValue
		if st.buyBasis {
			insideVal = canRow.InsideValueBuy
		}
		if insideVal > 0 && canRow.InsideStacks > canRow.InsideUnpriced {
			m.ValueText = assetISK(insideVal)
		} else {
			m.ValueText = ""
		}
		m.VolumeText = assetVolume(canRow.InsideVolume)
	}

	tabCounts := map[string]int{
		"ships": divCounts["ships"],
		"items": divCounts["items"],
		"cans":  len(m.Cans),
	}
	for _, t := range assetTabs {
		n := total
		if t.id != "all" {
			n = tabCounts[t.id]
		}
		m.Tabs = append(m.Tabs, assetTab{
			ID: t.id, Label: t.label, Count: n, Active: st.tab == t.id,
			Href: st.href(map[string]string{"tab": t.id, "can": "", "ship": "", "item": ""}),
		})
	}

	totalRows := total
	if st.tab != "all" {
		totalRows = divCounts[st.tab]
	}
	pages := (totalRows + maxMatrixRows - 1) / maxMatrixRows
	if pages < 1 {
		pages = 1
	}
	page := st.page
	sortAsc := st.dir == "asc"
	if !st.hasPage && pages > 1 && (shipRow != nil || itemRow != nil) {
		targetID := st.ship
		if targetID == 0 {
			targetID = st.item
		}
		if rn, err := app.queries.FindAssetItemValueRank(ctx, db.FindAssetItemValueRankParams{
			UserID: userID, CharacterIds: charIDs, LocationID: locFilter, CanID: canID,
			Tab: st.tab, SortBy: st.sort, BuyBasis: st.buyBasis, SortAsc: sortAsc,
			TargetItemID: targetID,
		}); err == nil && rn >= 1 {
			page = int((rn-1)/maxMatrixRows) + 1
		}
	}
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	stPage := st
	stPage.page = page

	pageRows, err := app.queries.ListAssetItemValuesPage(ctx, db.ListAssetItemValuesPageParams{
		UserID: userID, CharacterIds: charIDs, LocationID: locFilter, CanID: canID,
		Tab: st.tab, SortBy: st.sort, BuyBasis: st.buyBasis, SortAsc: sortAsc,
		RowLimit: maxMatrixRows, RowOffset: int32((page - 1) * maxMatrixRows),
	})
	if err != nil {
		logging.Errorf("assets: list page rows: %v", err)
	}

	// Resolve group names for only the rows on this page.
	seenGroup := make(map[int64]bool, len(pageRows))
	uniqGroups := make([]int64, 0, len(pageRows))
	for _, r := range pageRows {
		if r.GroupID > 0 && !seenGroup[r.GroupID] {
			seenGroup[r.GroupID] = true
			uniqGroups = append(uniqGroups, r.GroupID)
		}
	}
	if itemRow != nil && itemRow.GroupID > 0 && !seenGroup[itemRow.GroupID] {
		uniqGroups = append(uniqGroups, itemRow.GroupID)
	}
	groupNames := app.esi.CachedGroupNames(ctx, uniqGroups)

	showOwner := len(chars) > 1
	now := time.Now().UTC()
	rowHrefParam := func(r db.AssetItemValue) (itemHref, shipHref string) {
		itemHref = stPage.href(map[string]string{
			"item": strconv.FormatInt(r.ItemID, 10), "ship": "",
			"loc": stPage.viewLoc(), "page": pageParam(page),
		})
		if r.Assembled {
			shipHref = stPage.href(map[string]string{
				"ship": strconv.FormatInt(r.ItemID, 10),
				"loc":  stPage.viewLoc(), "can": "", "page": pageParam(page),
			})
		}
		return itemHref, shipHref
	}

	for _, r := range pageRows {
		gname := groupNames[r.GroupID]
		itemHref, shipHref := rowHrefParam(r)
		note := ""
		if r.IsBlueprintCopy {
			note = "BPC"
		}
		val, hasVal := r.EstValue, r.HasValue
		if st.buyBasis {
			val, hasVal = r.ValueBuy, r.HasBuy
		}
		valText := ""
		if hasVal {
			valText = assetISK(val)
		}
		var asof time.Time
		if r.PriceAsof.Valid {
			asof = r.PriceAsof.Time
		}
		row := assetMatrixRow{
			ItemID:     r.ItemID,
			OwnerID:    r.CharacterID,
			Name:       r.Name,
			TypeName:   r.TypeName,
			TypeID:     r.TypeID,
			GroupName:  gname,
			IconURL:    assetIconFromMeta(r.TypeID, r.IsShip, r.CategoryID),
			Assembled:  r.Assembled,
			ShipHref:   shipHref,
			ItemHref:   itemHref,
			Note:       note,
			Quantity:   esi.FormatInt(r.Quantity),
			VolumeText: assetVolume(r.Volume),
			ValueText:  valText,
			ValueNote:  formatAssetPriceNote(r.PriceTier, asof, now),
			IsAbyssal:  r.IsAbyssal,
		}
		row.Pip, row.PipClass = assetPipFromMeta(int(r.MetaGroup), gname)
		if showOwner {
			row.OwnerName = charByID[r.CharacterID].Name
		}
		if global {
			if entry := entries[r.LocationID]; entry != nil {
				row.OwnerName = assetOwnerLocation(row.OwnerName, entry.Title, false)
			}
		}
		if r.IsShip && r.InsideStacks > 0 {
			row.HasLoadout = true
			row.Inside = int(r.InsideStacks)
			row.Sub = int(r.SubSlots)
			row.High = int(r.HighSlots)
			row.Mid = int(r.MidSlots)
			row.Low = int(r.LowSlots)
			row.Rig = int(r.RigSlots)
			row.Cargo = int(r.CargoStacks)
		}
		m.Rows = append(m.Rows, row)
	}
	m.Pager = buildPageNav(page, pages, totalRows, "assets-list-top", func(p int) string {
		return stPage.href(map[string]string{"page": pageParam(p), "ship": "", "item": ""})
	})

	// Ship inspector: load only the one owner's snapshot and price
	// only the items inside this ship's subtree.
	if shipRow != nil && (global || (sel != nil && shipPlace == sel.LocationID)) {
		if ch, ok := charByID[shipRow.CharacterID]; ok {
			if items, ok := app.characterAssets(ctx, ch); ok {
				ix := app.newAssetIndex(ctx, items)
				if shipIt, ok := ix.byID[shipRow.ItemID]; ok {
					subItems := collectSubtreeAssets(ix, shipIt)
					lk := app.buildAssetLookupsForItems(ctx, subItems, st.buyBasis, 0)
					cd := &assetCharData{ch: ch, items: items, ix: ix}
					m.Inspector = app.buildAssetInspector(ctx, cd, shipIt, stPage, lk)
				}
			}
		}
		for i := range m.Rows {
			if m.Rows[i].ItemID == shipRow.ItemID {
				m.Rows[i].Selected = true
			}
		}
	}

	// Plain stack summary inspector directly from the stored row.
	if itemRow != nil && m.Inspector == nil && (global || (sel != nil && itemPlace == sel.LocationID)) {
		for i := range m.Rows {
			if m.Rows[i].ItemID == itemRow.ItemID {
				m.Rows[i].Selected = true
				break
			}
		}
		gname := groupNames[itemRow.GroupID]
		val, hasVal := itemRow.EstValue, itemRow.HasValue
		if st.buyBasis {
			val, hasVal = itemRow.ValueBuy, itemRow.HasBuy
		}
		valText := ""
		if hasVal {
			valText = assetISK(val)
		}
		var asof time.Time
		if itemRow.PriceAsof.Valid {
			asof = itemRow.PriceAsof.Time
		}
		insp := &assetInspector{
			Fallback:     true,
			ItemID:       itemRow.ItemID,
			Name:         itemRow.Name,
			TypeName:     itemRow.TypeName,
			GroupName:    gname,
			IconURL:      assetIconFromMeta(itemRow.TypeID, itemRow.IsShip, itemRow.CategoryID),
			CloseHref:    stPage.href(map[string]string{"item": "", "page": pageParam(page)}),
			QuantityText: esi.FormatInt(itemRow.Quantity),
			VolumeText:   assetVolume(itemRow.Volume),
			ValueText:    valText,
			ValueNote:    formatAssetPriceNote(itemRow.PriceTier, asof, now),
		}
		insp.Pip, insp.PipClass = assetPipFromMeta(int(itemRow.MetaGroup), gname)
		if showOwner {
			insp.OwnerName = charByID[itemRow.CharacterID].Name
		}
		app.attachAssetInspectorLinks(ctx, insp, itemRow.ItemID, itemRow.TypeID, itemRow.IsBlueprintCopy)
		m.Inspector = insp
	}
	return m
}

func collectSubtreeAssets(ix *assetIndex, root esi.Asset) []esi.Asset {
	type node struct {
		it    esi.Asset
		depth int
	}
	var out []esi.Asset
	stack := []node{{root, 0}}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		out = append(out, n.it)
		if n.depth < assetNestMax {
			for _, child := range ix.children[n.it.ItemID] {
				stack = append(stack, node{child, n.depth + 1})
			}
		}
	}
	return out
}
