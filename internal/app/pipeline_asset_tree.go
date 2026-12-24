package app

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"evesynapse/internal/esi"
)

// pipelineAssetTypeInfo is the small slice of SDE classification needed to
// distinguish ships from containers while resolving asset trees. A type row
// with no group is treated as unknown so fixtures and partial SDE imports keep
// the conservative container fallback for nested assets.
type pipelineAssetTypeInfo struct {
	Known      bool
	GroupID    int64
	CategoryID int64
}

func (i pipelineAssetTypeInfo) classified() bool { return i.Known && i.GroupID > 0 }

func (i pipelineAssetTypeInfo) container() bool {
	if !i.classified() {
		return false
	}
	switch i.GroupID {
	case 12, 340, 448, 649:
		return true
	}
	return false
}

func (i pipelineAssetTypeInfo) ship() bool {
	// EVE's SDE category 6 is Ship.
	return i.classified() && i.CategoryID == 6
}

// pipelineAssetTree validates one owner's flat ESI asset snapshot and indexes
// its containment. Invalid IDs, duplicate item IDs, cycles and nesting beyond
// assetNestMax reject the snapshot rather than silently presenting a partial
// projection.
type pipelineAssetTree struct {
	Items    []esi.Asset
	ByID     map[int64]esi.Asset
	Children map[int64][]esi.Asset
}

func newPipelineAssetTree(items []esi.Asset) (*pipelineAssetTree, error) {
	if items == nil {
		return nil, fmt.Errorf("invalid asset source")
	}
	tree := &pipelineAssetTree{
		Items:    items,
		ByID:     make(map[int64]esi.Asset, len(items)),
		Children: make(map[int64][]esi.Asset),
	}
	for _, item := range items {
		if item.ItemID <= 0 || item.TypeID <= 0 || item.Quantity <= 0 || tree.ByID[item.ItemID].ItemID != 0 {
			return nil, fmt.Errorf("invalid or duplicate asset")
		}
		tree.ByID[item.ItemID] = item
	}
	for _, item := range items {
		if _, ok := tree.ByID[item.LocationID]; ok {
			tree.Children[item.LocationID] = append(tree.Children[item.LocationID], item)
		}
	}
	state := make(map[int64]uint8, len(items))
	depths := make(map[int64]int, len(items))
	var walk func(esi.Asset, int) (int, error)
	walk = func(item esi.Asset, levels int) (int, error) {
		if levels > assetNestMax {
			return 0, fmt.Errorf("asset containment exceeds supported depth")
		}
		if state[item.ItemID] == 1 {
			return 0, fmt.Errorf("invalid asset containment")
		}
		if state[item.ItemID] == 2 {
			return depths[item.ItemID], nil
		}
		state[item.ItemID] = 1
		depth := 1
		if parent, ok := tree.ByID[item.LocationID]; ok {
			n, err := walk(parent, levels+1)
			if err != nil {
				return 0, err
			}
			depth += n
		}
		if depth > assetNestMax {
			return 0, fmt.Errorf("asset containment exceeds supported depth")
		}
		state[item.ItemID], depths[item.ItemID] = 2, depth
		return depth, nil
	}
	for _, item := range items {
		if _, err := walk(item, 1); err != nil {
			return nil, err
		}
	}
	for id := range tree.Children {
		sort.Slice(tree.Children[id], func(i, j int) bool {
			return tree.Children[id][i].ItemID < tree.Children[id][j].ItemID
		})
	}
	return tree, nil
}

// pipelineAssetMeta loads ship/container classification from stored SDE data.
// The authorized readers treat a query failure as unavailable classification
// rather than silently falling back to permissive container nesting.
func (app *Application) pipelineAssetMeta(ctx context.Context, items []esi.Asset) (map[int64]pipelineAssetTypeInfo, error) {
	meta := make(map[int64]pipelineAssetTypeInfo)
	if len(items) == 0 {
		return meta, nil
	}
	if app == nil || app.pool == nil {
		return nil, fmt.Errorf("asset type classification unavailable")
	}
	seen := make(map[int64]bool, len(items))
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		if item.TypeID > 0 && !seen[item.TypeID] {
			seen[item.TypeID] = true
			ids = append(ids, item.TypeID)
		}
	}
	if len(ids) == 0 {
		return meta, nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	rows, err := app.pool.Query(ctx, `SELECT t.type_id, COALESCE(t.group_id,0), COALESCE(g.category_id,0)
		FROM sde_types t LEFT JOIN sde_groups g ON g.group_id=t.group_id
		WHERE t.type_id=ANY($1::bigint[]) ORDER BY t.type_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var typeID, groupID, categoryID int64
		if err := rows.Scan(&typeID, &groupID, &categoryID); err != nil {
			return nil, err
		}
		meta[typeID] = pipelineAssetTypeInfo{Known: true, GroupID: groupID, CategoryID: categoryID}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return meta, nil
}

// pipelineSiteVerifier independently confirms a place ID found behind an
// orphan location_type=item. It returns "station" or "structure" only for
// known stored place data; nil means no verification is available.
type pipelineSiteVerifier func(locationID int64) (string, bool)

// pipelineSiteLocation resolves a top-level location to a station or
// structure. Explicit ESI station/structure types are trusted; a bare "item"
// location type is never accepted from numeric ranges alone and must be
// confirmed through verify.
func pipelineSiteLocation(locationID int64, locationType string, verify pipelineSiteVerifier) (int64, string, bool) {
	if locationID <= 0 {
		return 0, "", false
	}
	switch locationType {
	case "station":
		return locationID, "station", true
	case "structure":
		return locationID, "structure", true
	case "solar_system", "other":
		return 0, "", false
	}
	if verify != nil {
		kind, ok := verify(locationID)
		if ok && (kind == "station" || kind == "structure") {
			return locationID, kind, true
		}
	}
	return 0, "", false
}

// pipelineLegacySiteVerifier preserves the historical numeric heuristic only
// for the legacy pure helper and its synthetic unit fixtures.
func pipelineLegacySiteVerifier(locationID int64) (string, bool) {
	if locationID >= 60_000_000 && locationID < 70_000_000 {
		return "station", true
	}
	if isStructureID(locationID) {
		return "structure", true
	}
	return "", false
}

func pipelineFittedFlag(flag string) bool {
	for _, prefix := range []string{
		"HiSlot", "MedSlot", "MidSlot", "LoSlot", "LowSlot", "RigSlot", "SubSystem", "Subsystem",
	} {
		if strings.HasPrefix(flag, prefix) {
			return true
		}
	}
	return false
}

func pipelineAssetSafetyFlag(flag string) bool { return flag == "AssetSafety" }

// pipelineAssetRules carries the existing site/division selections from
// pipeline_hangar_sources plus personal branch overrides from
// pipeline_asset_branches. Overrides are keyed by location and branch ID.
type pipelineAssetRules struct {
	Hangars   map[pipelineHangarKey]bool
	Overrides map[int64]map[int64]bool
}

func (r pipelineAssetRules) personalExplicit(locationID, branchID int64) (bool, bool) {
	if branches := r.Overrides[locationID]; branches != nil {
		if included, ok := branches[branchID]; ok {
			return included, true
		}
	}
	if branchID == 0 && r.Hangars[pipelineHangarKey{LocationID: locationID}] {
		return true, true
	}
	return false, false
}

type pipelineAssetBranchNode struct {
	LocationID   int64
	LocationType string
	Division     int32
	BranchID     int64
	ParentID     int64
	Container    esi.Asset
	Quantity     int64
}

type pipelineAssetLot struct {
	Asset          esi.Asset
	OwnerID        int64
	Corporate      bool
	SiteID         int64
	Division       int32
	HomeBranch     int64
	SelectedBranch int64
}

type pipelineAssetResolution struct {
	Branches   []pipelineAssetBranchNode
	Lots       []pipelineAssetLot
	Unresolved int
}

func pipelineTrackedType(tracked map[int64]bool, typeID int64) bool {
	// A nil filter explicitly means all eligible types (the supply reader
	// asks for the complete selected stock). An empty non-nil map selects
	// nothing.
	return tracked == nil || tracked[typeID]
}

// pipelineResolveAssets validates one authorized snapshot and resolves it into
// selectable branches and selected stock lots. strict is true for authorized
// app readers: an unclassified parent with children fails closed instead of
// being treated as a container. verify independently confirms orphan
// location_type=item roots. The legacy pure helper passes strict=false and a
// nil verifier for compatibility with historical fixtures.
func pipelineResolveAssets(ownerID int64, corporate bool, items []esi.Asset, meta map[int64]pipelineAssetTypeInfo, rules pipelineAssetRules, tracked map[int64]bool, verify pipelineSiteVerifier, strict bool) (pipelineAssetResolution, error) {
	if ownerID <= 0 {
		return pipelineAssetResolution{}, fmt.Errorf("invalid asset owner")
	}
	tree, err := newPipelineAssetTree(items)
	if err != nil {
		return pipelineAssetResolution{}, err
	}
	return pipelineResolveAssetTree(ownerID, corporate, tree, meta, rules, tracked, verify, strict)
}

// pipelineResolveAssetTree applies source selection rules to an already
// validated containment tree. The tree is treated as immutable, so an
// authorized snapshot's cached structural tree can be reused across requests
// while selection rules, site verification and SDE classification are still
// applied freshly for each caller.
func pipelineResolveAssetTree(ownerID int64, corporate bool, tree *pipelineAssetTree, meta map[int64]pipelineAssetTypeInfo, rules pipelineAssetRules, tracked map[int64]bool, verify pipelineSiteVerifier, strict bool) (pipelineAssetResolution, error) {
	if ownerID <= 0 {
		return pipelineAssetResolution{}, fmt.Errorf("invalid asset owner")
	}
	if tree == nil {
		return pipelineAssetResolution{}, fmt.Errorf("invalid asset source")
	}
	if corporate {
		return resolvePipelineCorporateAssets(ownerID, tree, meta, rules, tracked, verify, strict)
	}
	return resolvePipelinePersonalAssets(ownerID, tree, meta, rules, tracked, verify, strict)
}

type pipelineBranchBuilder struct {
	node      pipelineAssetBranchNode
	parent    *pipelineBranchBuilder
	children  []*pipelineBranchBuilder
	directQty int64
	total     int64
	computed  bool
}

func addPipelineQuantity(total, add int64) (int64, bool) {
	if add < 0 || add > math.MaxInt64-total {
		return 0, false
	}
	return total + add, true
}

func (b *pipelineBranchBuilder) addDirect(quantity int64) bool {
	next, ok := addPipelineQuantity(b.directQty, quantity)
	if !ok {
		return false
	}
	b.directQty = next
	return true
}

func (b *pipelineBranchBuilder) sum() (int64, bool) {
	if b.computed {
		return b.total, true
	}
	total := b.directQty
	for _, child := range b.children {
		childTotal, ok := child.sum()
		if !ok {
			return 0, false
		}
		next, ok := addPipelineQuantity(total, childTotal)
		if !ok {
			return 0, false
		}
		total = next
	}
	b.total, b.computed = total, true
	return total, true
}

type personalAssetSite struct {
	locationID   int64
	locationType string
	root         *pipelineBranchBuilder
	branches     map[int64]*pipelineBranchBuilder
}

type personalAssetAssignment struct {
	site     *personalAssetSite
	branchID int64
}

type personalAssetResolver struct {
	ownerID     int64
	tree        *pipelineAssetTree
	meta        map[int64]pipelineAssetTypeInfo
	rules       pipelineAssetRules
	tracked     map[int64]bool
	verify      pipelineSiteVerifier
	strict      bool
	sites       map[int64]*personalAssetSite
	assignments map[int64]personalAssetAssignment
	unresolved  int
	err         error
}

func resolvePipelinePersonalAssets(ownerID int64, tree *pipelineAssetTree, meta map[int64]pipelineAssetTypeInfo, rules pipelineAssetRules, tracked map[int64]bool, verify pipelineSiteVerifier, strict bool) (pipelineAssetResolution, error) {
	r := &personalAssetResolver{
		ownerID:     ownerID,
		tree:        tree,
		meta:        meta,
		rules:       rules,
		tracked:     tracked,
		verify:      verify,
		strict:      strict,
		sites:       make(map[int64]*personalAssetSite),
		assignments: make(map[int64]personalAssetAssignment, len(tree.Items)),
	}
	for key := range rules.Hangars {
		if key.Division == 0 && key.LocationID > 0 {
			r.site(key.LocationID, "")
		}
	}
	for locationID := range rules.Overrides {
		if locationID > 0 {
			r.site(locationID, "")
		}
	}
	for _, item := range tree.Items {
		if _, hasParent := tree.ByID[item.LocationID]; hasParent {
			continue
		}
		if pipelineAssetSafetyFlag(item.LocationFlag) || pipelineFittedFlag(item.LocationFlag) || item.IsBlueprintCopy {
			continue
		}
		siteID, siteType, ok := pipelineSiteLocation(item.LocationID, item.LocationType, r.verify)
		if !ok {
			r.unresolved += r.subtreeSize(item)
			continue
		}
		if item.LocationFlag != "Hangar" && item.LocationFlag != "HangarAll" {
			r.unresolved += r.subtreeSize(item)
			continue
		}
		site := r.site(siteID, siteType)
		r.visit(item, site, site.root)
		if r.err != nil {
			return pipelineAssetResolution{}, r.err
		}
	}
	return r.result()
}

func (r *personalAssetResolver) site(locationID int64, locationType string) *personalAssetSite {
	if site := r.sites[locationID]; site != nil {
		if site.locationType == "" && locationType != "" {
			site.locationType = locationType
			site.root.node.LocationType = locationType
		}
		return site
	}
	root := &pipelineBranchBuilder{node: pipelineAssetBranchNode{
		LocationID: locationID, LocationType: locationType, Division: 0, BranchID: 0, ParentID: 0,
	}}
	site := &personalAssetSite{
		locationID: locationID, locationType: locationType, root: root,
		branches: map[int64]*pipelineBranchBuilder{0: root},
	}
	r.sites[locationID] = site
	return site
}

func (r *personalAssetResolver) subtreeSize(item esi.Asset) int {
	n := 1
	for _, child := range r.tree.Children[item.ItemID] {
		n += r.subtreeSize(child)
	}
	return n
}

func (r *personalAssetResolver) visit(item esi.Asset, site *personalAssetSite, parent *pipelineBranchBuilder) {
	if pipelineAssetSafetyFlag(item.LocationFlag) || pipelineFittedFlag(item.LocationFlag) || item.IsBlueprintCopy {
		return
	}
	info := r.meta[item.TypeID]
	ship := info.ship()
	hasChildren := len(r.tree.Children[item.ItemID]) > 0

	if ship {
		// Unrelated ship contents are not hangar stock; avoid fitted items,
		// cargo bays and containers nested inside a ship.
		if !parent.addDirect(item.Quantity) {
			r.err = fmt.Errorf("asset quantity overflow")
			return
		}
		r.assignments[item.ItemID] = personalAssetAssignment{site: site, branchID: parent.node.BranchID}
		return
	}
	container := false
	if hasChildren {
		switch {
		case !info.classified():
			if r.strict {
				// Authorized readers fail closed when SDE cannot classify a
				// parent: do not treat unknown ships/containers as eligible
				// containers. Surface the whole unclassified subtree.
				r.unresolved += r.subtreeSize(item)
				return
			}
			container = true
		case info.container():
			container = true
		default:
			// A known non-container with children is an invalid parent chain.
			if !parent.addDirect(item.Quantity) {
				r.err = fmt.Errorf("asset quantity overflow")
				return
			}
			r.assignments[item.ItemID] = personalAssetAssignment{site: site, branchID: parent.node.BranchID}
			for _, child := range r.tree.Children[item.ItemID] {
				r.unresolved += r.subtreeSize(child)
			}
			return
		}
	} else if info.classified() && info.container() {
		container = true
	}
	if !container {
		if !parent.addDirect(item.Quantity) {
			r.err = fmt.Errorf("asset quantity overflow")
			return
		}
		r.assignments[item.ItemID] = personalAssetAssignment{site: site, branchID: parent.node.BranchID}
		return
	}
	branch := &pipelineBranchBuilder{parent: parent, node: pipelineAssetBranchNode{
		LocationID: site.locationID, LocationType: site.locationType, Division: 0,
		BranchID: item.ItemID, ParentID: parent.node.BranchID, Container: item,
	}}
	if !branch.addDirect(item.Quantity) {
		r.err = fmt.Errorf("asset quantity overflow")
		return
	}
	r.assignments[item.ItemID] = personalAssetAssignment{site: site, branchID: item.ItemID}
	parent.children = append(parent.children, branch)
	site.branches[item.ItemID] = branch
	for _, child := range r.tree.Children[item.ItemID] {
		r.visit(child, site, branch)
		if r.err != nil {
			return
		}
	}
}

func (r *personalAssetResolver) siteHasRule(locationID int64) bool {
	if r.rules.Hangars[pipelineHangarKey{LocationID: locationID}] {
		return true
	}
	_, ok := r.rules.Overrides[locationID]
	return ok
}

func (r *personalAssetResolver) result() (pipelineAssetResolution, error) {
	var out pipelineAssetResolution
	out.Unresolved = r.unresolved

	var locations []int64
	for locationID := range r.sites {
		locations = append(locations, locationID)
	}
	sort.Slice(locations, func(i, j int) bool { return locations[i] < locations[j] })
	var emit func(*pipelineBranchBuilder) bool
	emit = func(branch *pipelineBranchBuilder) bool {
		node := branch.node
		quantity, ok := branch.sum()
		if !ok {
			return false
		}
		node.Quantity = quantity
		out.Branches = append(out.Branches, node)
		children := append([]*pipelineBranchBuilder(nil), branch.children...)
		sort.Slice(children, func(i, j int) bool {
			return children[i].node.BranchID < children[j].node.BranchID
		})
		for _, child := range children {
			if !emit(child) {
				return false
			}
		}
		return true
	}
	for _, locationID := range locations {
		site := r.sites[locationID]
		if len(site.root.children) == 0 && site.root.directQty == 0 && !r.siteHasRule(locationID) {
			continue
		}
		if !emit(site.root) {
			return pipelineAssetResolution{}, fmt.Errorf("asset quantity overflow")
		}
	}
	for _, item := range r.tree.Items {
		assignment, ok := r.assignments[item.ItemID]
		if !ok || !pipelineTrackedType(r.tracked, item.TypeID) {
			continue
		}
		if !personalEffective(assignment.site, assignment.branchID, r.rules) {
			continue
		}
		selected := personalSelectedBranch(assignment.site, assignment.branchID, r.rules)
		out.Lots = append(out.Lots, pipelineAssetLot{
			Asset: item, OwnerID: r.ownerID, Corporate: false,
			SiteID: assignment.site.locationID, Division: 0,
			HomeBranch: assignment.branchID, SelectedBranch: selected,
		})
	}
	return out, nil
}

// personalEffective resolves the most specific rule on the branch's path:
// an explicit override on the branch wins, otherwise the nearest ancestor
// rule decides, ending at the root selection from pipeline_hangar_sources.
func personalEffective(site *personalAssetSite, branchID int64, rules pipelineAssetRules) bool {
	if value, ok := rules.personalExplicit(site.locationID, branchID); ok {
		return value
	}
	branch := site.branches[branchID]
	if branch == nil {
		return false
	}
	for branch.parent != nil {
		branch = branch.parent
		if value, ok := rules.personalExplicit(site.locationID, branch.node.BranchID); ok {
			return value
		}
	}
	return false
}

func personalSelectedBranch(site *personalAssetSite, branchID int64, rules pipelineAssetRules) int64 {
	if value, ok := rules.personalExplicit(site.locationID, branchID); ok && value {
		return branchID
	}
	branch := site.branches[branchID]
	for branch != nil && branch.parent != nil {
		branch = branch.parent
		if value, ok := rules.personalExplicit(site.locationID, branch.node.BranchID); ok && value {
			return branch.node.BranchID
		}
	}
	return branchID
}

func pipelineCorporateDivision(flag string) (int32, bool) {
	key, _ := corpAssetDivision(flag, nil)
	if key == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(key, 10, 32)
	if err != nil || n < 1 || n > 7 {
		return 0, false
	}
	return int32(n), true
}

type corpAssetAssignment struct {
	siteID   int64
	siteType string
	division int32
}

type corpAssetResolver struct {
	ownerID     int64
	tree        *pipelineAssetTree
	meta        map[int64]pipelineAssetTypeInfo
	rules       pipelineAssetRules
	tracked     map[int64]bool
	verify      pipelineSiteVerifier
	strict      bool
	locations   map[int64]string
	quantities  map[pipelineHangarKey]int64
	assignments map[int64]corpAssetAssignment
	unresolved  int
	err         error
}

func resolvePipelineCorporateAssets(ownerID int64, tree *pipelineAssetTree, meta map[int64]pipelineAssetTypeInfo, rules pipelineAssetRules, tracked map[int64]bool, verify pipelineSiteVerifier, strict bool) (pipelineAssetResolution, error) {
	r := &corpAssetResolver{
		ownerID:     ownerID,
		tree:        tree,
		meta:        meta,
		rules:       rules,
		tracked:     tracked,
		verify:      verify,
		strict:      strict,
		locations:   make(map[int64]string),
		quantities:  make(map[pipelineHangarKey]int64),
		assignments: make(map[int64]corpAssetAssignment, len(tree.Items)),
	}
	for key := range rules.Hangars {
		if key.LocationID > 0 {
			r.addLocation(key.LocationID, "")
		}
	}
	for _, item := range tree.Items {
		if _, hasParent := tree.ByID[item.LocationID]; hasParent {
			continue
		}
		if corpAssetOffice(item) {
			siteID, siteType, ok := r.officeSite(item)
			if !ok {
				for _, child := range tree.Children[item.ItemID] {
					r.unresolved += r.subtreeSize(child)
				}
				continue
			}
			r.addLocation(siteID, siteType)
			for _, child := range tree.Children[item.ItemID] {
				r.visit(child, siteID, siteType, 0, true)
				if r.err != nil {
					return pipelineAssetResolution{}, r.err
				}
			}
			continue
		}
		siteID, siteType, ok := pipelineSiteLocation(item.LocationID, item.LocationType, r.verify)
		if !ok {
			r.unresolved += r.subtreeSize(item)
			continue
		}
		r.addLocation(siteID, siteType)
		r.visit(item, siteID, siteType, 0, true)
		if r.err != nil {
			return pipelineAssetResolution{}, r.err
		}
	}
	return r.result()
}

func (r *corpAssetResolver) addLocation(locationID int64, locationType string) {
	if locationID <= 0 {
		return
	}
	if existing, ok := r.locations[locationID]; !ok || (existing == "" && locationType != "") {
		r.locations[locationID] = locationType
	}
}

func (r *corpAssetResolver) officeSite(office esi.Asset) (int64, string, bool) {
	current := office
	for depth := 0; depth < assetNestMax; depth++ {
		parent, ok := r.tree.ByID[current.LocationID]
		if !ok || parent.ItemID == current.ItemID {
			break
		}
		current = parent
	}
	return pipelineSiteLocation(current.LocationID, current.LocationType, r.verify)
}

func (r *corpAssetResolver) subtreeSize(item esi.Asset) int {
	n := 1
	for _, child := range r.tree.Children[item.ItemID] {
		n += r.subtreeSize(child)
	}
	return n
}

func (r *corpAssetResolver) visit(item esi.Asset, siteID int64, siteType string, inherited int32, divisionFromSelf bool) {
	if corpAssetOffice(item) {
		return
	}
	if pipelineAssetSafetyFlag(item.LocationFlag) || pipelineFittedFlag(item.LocationFlag) || item.IsBlueprintCopy {
		return
	}
	info := r.meta[item.TypeID]
	ship := info.ship()
	hasChildren := len(r.tree.Children[item.ItemID]) > 0

	division := inherited
	if divisionFromSelf {
		division = 0
		if n, ok := pipelineCorporateDivision(item.LocationFlag); ok {
			division = n
		}
	}
	if division < 1 || division > 7 {
		r.unresolved++
		if ship {
			return
		}
		if hasChildren {
			for _, child := range r.tree.Children[item.ItemID] {
				r.visit(child, siteID, siteType, division, false)
				if r.err != nil {
					return
				}
			}
		}
		return
	}
	if hasChildren && r.strict && !info.classified() {
		// Authorized readers fail closed for an unclassified parent: its
		// whole subtree is unresolved instead of being treated as a container.
		r.unresolved += r.subtreeSize(item)
		return
	}

	key := pipelineHangarKey{LocationID: siteID, Division: division}
	next, ok := addPipelineQuantity(r.quantities[key], item.Quantity)
	if !ok {
		r.err = fmt.Errorf("asset quantity overflow")
		return
	}
	r.assignments[item.ItemID] = corpAssetAssignment{siteID: siteID, siteType: siteType, division: division}
	r.quantities[key] = next
	if ship {
		return
	}
	if hasChildren {
		switch {
		case !info.classified(), info.container():
			for _, child := range r.tree.Children[item.ItemID] {
				r.visit(child, siteID, siteType, division, false)
				if r.err != nil {
					return
				}
			}
		default:
			for _, child := range r.tree.Children[item.ItemID] {
				r.unresolved += r.subtreeSize(child)
			}
		}
	}
}

func (r *corpAssetResolver) result() (pipelineAssetResolution, error) {
	var out pipelineAssetResolution
	out.Unresolved = r.unresolved
	var locations []int64
	for locationID := range r.locations {
		locations = append(locations, locationID)
	}
	sort.Slice(locations, func(i, j int) bool { return locations[i] < locations[j] })
	for _, locationID := range locations {
		for division := int32(1); division <= 7; division++ {
			out.Branches = append(out.Branches, pipelineAssetBranchNode{
				LocationID: locationID, LocationType: r.locations[locationID],
				Division: division, BranchID: 0, ParentID: 0,
				Quantity: r.quantities[pipelineHangarKey{LocationID: locationID, Division: division}],
			})
		}
	}
	for _, item := range r.tree.Items {
		assignment, ok := r.assignments[item.ItemID]
		if !ok || !pipelineTrackedType(r.tracked, item.TypeID) {
			continue
		}
		if !r.rules.Hangars[pipelineHangarKey{LocationID: assignment.siteID, Division: assignment.division}] {
			continue
		}
		out.Lots = append(out.Lots, pipelineAssetLot{
			Asset: item, OwnerID: r.ownerID, Corporate: true,
			SiteID: assignment.siteID, Division: assignment.division,
			HomeBranch: 0, SelectedBranch: 0,
		})
	}
	return out, nil
}
