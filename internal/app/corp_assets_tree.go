package app

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const corpAssetPageSize = 50

func corpAssetContainer(group int64) bool {
	switch group {
	case 12, 340, 448, 649: // Cargo, secure cargo, audit-log secure, freight.
		return true
	}
	return false
}

func corpAssetOffice(item esi.Asset) bool {
	return item.TypeID == 27 || item.LocationFlag == "OfficeFolder"
}

func corpAssetDivision(flag string, divisions []esi.CorpDivision) (key, title string) {
	// Corp assets use CorpSAG1..7 today; older payloads and the demo seed
	// use CorpHangar1..7 for the same hangars.
	n, ok := strings.CutPrefix(flag, "CorpSAG")
	if !ok {
		n, ok = strings.CutPrefix(flag, "CorpHangar")
	}
	if ok && len(n) == 1 && n[0] >= '1' && n[0] <= '7' {
		title = "Division " + n
		for _, d := range divisions {
			if d.Division == int64(n[0]-'0') && strings.TrimSpace(d.Name) != "" {
				title += " — " + d.Name
				break
			}
		}
		return n, title
	}
	switch flag {
	case "CorpDeliveries", "Deliveries":
		return "delivery", "Delivery"
	case "CorporationGoalDeliveries":
		return "projects", "Projects"
	default:
		return "other", "Other / Unresolved"
	}
}

// corpAssetMatches is the item-name search: a case-insensitive substring
// in plain mode, or a case-sensitive user pattern in regex mode.
func corpAssetMatches(ix *assetIndex, item esi.Asset, needle string, pattern *regexp.Regexp) bool {
	name, typeName := ix.label(item)
	if pattern != nil {
		return pattern.MatchString(name) || (typeName != "" && pattern.MatchString(typeName))
	}
	return strings.Contains(strings.ToLower(name), needle) ||
		strings.Contains(strings.ToLower(typeName), needle)
}

// CorpAssetTree follows item IDs through offices and containers. Location and
// division keys are distinct, so seven hangars can share the same office ID.
// search filters by item name: the tree keeps only branches holding a match,
// and the selected division or container lists only direct matches.
func (app *Application) CorpAssetTree(ctx context.Context, items []esi.Asset, structures map[int64]string, divisions []esi.CorpDivision, characterID int64, pick, search string, useRegex bool, page int) module.CorpAssetBrowser {
	search = strings.TrimSpace(search)
	if r := []rune(search); len(r) > 80 {
		search = string(r[:80])
	}
	needle := strings.ToLower(search)
	var pattern *regexp.Regexp
	var regexErr error
	if useRegex && search != "" {
		// The pattern is the user's own: case sensitivity is theirs to
		// choose with (?i), and anchors mean what they say.
		pattern, regexErr = regexp.Compile(search)
	}
	ix := app.newAssetIndex(ctx, items)
	var typeIDs []int64
	seenTypes := map[int64]bool{}
	officePlaces := map[int64]bool{}
	for _, item := range items {
		if item.IsSingleton && !seenTypes[item.TypeID] {
			typeIDs = append(typeIDs, item.TypeID)
			seenTypes[item.TypeID] = true
		}
		if corpAssetOffice(item) && item.LocationID != item.ItemID {
			officePlaces[item.LocationID] = true
		}
	}
	groups := map[int64]int64{}
	if len(typeIDs) > 0 {
		rows, err := app.queries.ListSDETypeGroupsByIDs(ctx, typeIDs)
		if err != nil {
			logging.Errorf("corp assets: read asset groups: %v", err)
		}
		for _, row := range rows {
			groups[row.TypeID] = row.GroupID
		}
	}

	view := module.CorpAssetBrowser{Search: search, Searching: search != "", Regex: useRegex}
	assetHref := func(key string, withSearch bool) string {
		v := url.Values{}
		v.Set("character", strconv.FormatInt(characterID, 10))
		if key != "" {
			v.Set("loc", key)
		}
		if withSearch && search != "" {
			v.Set("q", search)
		}
		if useRegex {
			v.Set("re", "1")
		}
		return "/corporations/assets/?" + v.Encode()
	}
	view.OverviewHref = assetHref("", true)
	view.ClearHref = assetHref(pick, false)
	if regexErr != nil {
		view.RegexError = regexErr.Error()
		return view
	}
	nodes := map[string]*module.CorpAssetNode{}
	direct := map[*module.CorpAssetNode][]esi.Asset{}
	itemNodes := map[int64]*module.CorpAssetNode{}
	destinations := map[int64]*module.CorpAssetNode{}
	memo := map[int64]placeRef{}
	newNode := func(key, title string, parent *module.CorpAssetNode) *module.CorpAssetNode {
		node := &module.CorpAssetNode{
			Title: title, Parent: parent,
			Href: assetHref(key, true),
		}
		nodes[key] = node
		return node
	}
	location := func(id int64, kind string) *module.CorpAssetNode {
		key := strconv.FormatInt(id, 10)
		if node := nodes[key]; node != nil {
			return node
		}
		title := fmt.Sprintf("Unresolved location #%d", id)
		switch {
		case id <= 0:
			title = "Unknown location"
		case kind == "station", kind == "solar_system", kind == "structure", structures[id] != "":
			title = app.assetLocationTitle(ctx, id, kind, nil, ix.nameOf, structures)
		case officePlaces[id], isStructureID(id):
			// Offices report location_type "item"; their location id is
			// still a station or structure. Name it like one, and keep
			// "Structure #<id>" when the name is not resolved.
			title = app.corpLocationTitle(ctx, id, structures)
		}
		// Queue real player structures the corporation's own structure
		// list does not name (rented offices, allied and public
		// structures): a linked character with docking access can
		// resolve the name through /universe/structures.
		if isStructureID(id) && structures[id] == "" {
			app.noteStructureIDs(ctx, id)
		}
		node := newNode(key, title, nil)
		node.Location = true
		node.Place = app.linkPlaceMemo(ctx, memo, id, title)
		if systemID, ok := app.assetLocationSystem(ctx, id, kind); ok {
			node.SecText, node.SecTier, node.SecKnown = app.SystemSecurity(ctx, systemID)
		}
		view.Locations = append(view.Locations, node)
		return node
	}
	division := func(id int64, kind, flag string) *module.CorpAssetNode {
		root := location(id, kind)
		bucket, title := corpAssetDivision(flag, divisions)
		key := fmt.Sprintf("%d-%s", id, bucket)
		if node := nodes[key]; node != nil {
			return node
		}
		node := newNode(key, title, root)
		root.Children = append(root.Children, node)
		return node
	}

	// Non-container assets with contents (e.g. fitted ships) can be opened
	// from their row on the right, but never become directory entries.
	visible := map[*module.CorpAssetNode]bool{}
	itemNode := func(item esi.Asset, parent *module.CorpAssetNode) *module.CorpAssetNode {
		if node := itemNodes[item.ItemID]; node != nil {
			return node
		}
		key := "item-" + strconv.FormatInt(item.ItemID, 10)
		title, typeName := ix.label(item)
		if typeName == "" {
			title += fmt.Sprintf(" #%d", item.ItemID)
		}
		node := newNode(key, title, parent)
		itemNodes[item.ItemID] = node
		group := groups[item.TypeID]
		if (parent.Parent.Location || visible[parent]) && corpAssetContainer(group) {
			parent.Children = append(parent.Children, node)
			visible[node] = true
		}
		return node
	}

	visiting := map[int64]bool{}
	var destination func(esi.Asset, int) *module.CorpAssetNode
	destination = func(item esi.Asset, depth int) *module.CorpAssetNode {
		if node := destinations[item.ItemID]; node != nil {
			return node
		}
		if depth >= assetNestMax || visiting[item.ItemID] {
			return division(0, "", "")
		}
		visiting[item.ItemID] = true
		defer delete(visiting, item.ItemID)
		id := item.LocationID
		parent, inside := ix.byID[id]
		var node *module.CorpAssetNode
		switch {
		case id == item.ItemID:
			node = division(0, "", "")
		case corpAssetOffice(parent):
			node = division(parent.LocationID, parent.LocationType, item.LocationFlag)
		case structures[id] != "", officePlaces[id], !inside:
			node = division(id, item.LocationType, item.LocationFlag)
		default:
			outer := destination(parent, depth+1)
			// A bounded or cyclic chain goes to an unresolved bucket.
			if already := itemNodes[item.ItemID]; already != nil {
				return already.Parent
			}
			node = itemNode(parent, outer)
		}
		destinations[item.ItemID] = node
		return node
	}
	for _, item := range items {
		if corpAssetOffice(item) {
			continue // The office is a location record, not an inventory stack.
		}
		node := destination(item, 0)
		direct[node] = append(direct[node], item)
		node.Stacks++
		if corpAssetContainer(groups[item.TypeID]) && item.IsSingleton {
			itemNode(item, node) // Keep empty containers navigable too.
		}
	}

	// Mark every matching stack, and every ancestor that then has a match.
	// A container is marked through its own node, so a match on a renamed
	// container keeps it and its parent branch visible.
	if needle != "" {
		mark := func(node *module.CorpAssetNode) {
			for ; node != nil; node = node.Parent {
				node.Hit++
			}
		}
		for _, item := range items {
			if corpAssetOffice(item) || !corpAssetMatches(ix, item, needle, pattern) {
				continue
			}
			view.MatchStacks++
			if node := itemNodes[item.ItemID]; node != nil {
				mark(node)
			} else if node := destinations[item.ItemID]; node != nil {
				mark(node)
			}
		}
		// A search with no matching stack must never fall through to the
		// unfiltered view, whatever the tree turned out to hold.
		if view.MatchStacks == 0 {
			view.Locations = nil
			view.Selected = nil
			return view
		}
	}

	sortNodes := func(nodes []*module.CorpAssetNode) {
		sort.Slice(nodes, func(i, j int) bool {
			a, b := nodes[i], nodes[j]
			if a.Title == b.Title {
				return a.Href < b.Href
			}
			return a.Title < b.Title
		})
	}
	sortNodes(view.Locations)
	for _, node := range nodes {
		sortNodes(node.Children)
	}
	if needle != "" {
		// Keep only branches with a matching stack somewhere beneath.
		var prune func(*module.CorpAssetNode) bool
		prune = func(node *module.CorpAssetNode) bool {
			children := node.Children[:0]
			for _, child := range node.Children {
				if prune(child) {
					children = append(children, child)
				}
			}
			node.Children = children
			return node.Hit > 0
		}
		locations := view.Locations[:0]
		for _, loc := range view.Locations {
			if prune(loc) {
				locations = append(locations, loc)
			}
		}
		view.Locations = locations
	}
	view.Selected = nodes[pick]
	if view.Selected == nil {
		// Old ?loc=<item or office ID> links still lead to their contents.
		if id, err := strconv.ParseInt(pick, 10, 64); err == nil {
			view.Selected = itemNodes[id]
			if item := ix.byID[id]; view.Selected == nil && corpAssetOffice(item) {
				view.Selected = nodes[strconv.FormatInt(item.LocationID, 10)]
			}
		}
	}
	if view.Selected != nil && needle != "" && view.Selected.Hit == 0 {
		// The searched pick has no matching stack of its own; the tree
		// keeps its matching siblings, but this pane has nothing to show.
		view.Selected = nil
	}
	if view.Selected == nil {
		return view
	}
	view.Selected.Selected = true
	for node := view.Selected; node != nil; node = node.Parent {
		node.Open = true
	}
	entries := direct[view.Selected]
	if needle != "" {
		kept := entries[:0]
		for _, item := range entries {
			if corpAssetMatches(ix, item, needle, pattern) {
				kept = append(kept, item)
			}
		}
		entries = kept
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Quantity != entries[j].Quantity {
			return entries[i].Quantity > entries[j].Quantity
		}
		return entries[i].ItemID < entries[j].ItemID
	})
	if len(entries) > 0 {
		view.Pages = (len(entries)-1)/corpAssetPageSize + 1
		view.Page = min(max(1, page), view.Pages)
		start := (view.Page - 1) * corpAssetPageSize
		entries = entries[start:min(len(entries), start+corpAssetPageSize)]
		if view.Page > 1 {
			view.Previous = fmt.Sprintf("%s&page=%d", view.Selected.Href, view.Page-1)
		}
		if view.Page < view.Pages {
			view.Next = fmt.Sprintf("%s&page=%d", view.Selected.Href, view.Page+1)
		}
	}
	for _, item := range entries {
		name, typeName := ix.label(item)
		row := module.CorpAssetRow{Name: name, TypeName: typeName, TypeID: item.TypeID, Quantity: esi.FormatInt(item.Quantity), Note: assetNote(item)}
		if node := itemNodes[item.ItemID]; node != nil {
			row.ContentsHref = node.Href
		}
		view.Contents = append(view.Contents, row)
	}
	return view
}
