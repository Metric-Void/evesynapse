package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/fit"
	"evesynapse/internal/fitview"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// fitBrowseGroup is one market group of a family's Browse tree
// (schema 142): its parent in that tree and how many of the
// family's types sit under it.
type fitBrowseGroup struct {
	family        string
	marketGroupID int64
	parentGroupID int64
	name          string
	typeCount     int
	// iconTypeID is the type whose icon stands for the group in the
	// explorer: the lowest type ID under it (schema 237).
	iconTypeID int64
	// familyCounts is how many types under the group each slot family
	// has (schema 238): Fittable only keeps the groups whose families
	// have a free slot.
	familyCounts map[string]int
}

// fitBrowseType is one type listed in a family's Browse tree.
type fitBrowseType struct {
	family        string
	typeID        int64
	marketGroupID int64
	name          string
}

// fitBrowseFamilies is the order the Browse tree's families are
// built in; each published market type lands in at most one. Hulls
// and implants have trees of their own for the explorer's Hulls and
// Implants filters.
var fitBrowseFamilies = []string{
	fitview.FitFamilyHigh, fitview.FitFamilyMedium, fitview.FitFamilyLow,
	fitview.FitFamilyRig, fitview.FitFamilySubsystem,
	fitview.FitFamilyDrone, fitview.FitFamilyFighter, "charge",
	fitBrowseShip, fitBrowseImplant,
}

// The trees that join families: all is every slot, drone and charge
// family's groups laid out as one tree, module the five slot
// families'. Their types are not stored again; they are read across
// the families by group (ListFitBrowseTypes), as the drone tree
// reads fighters too.
const (
	fitBrowseAll     = "all"
	fitBrowseModule  = "module"
	fitBrowseShip    = "ship"
	fitBrowseImplant = "implant"
	// fitBrowseCargo is the cargo hold's tree: what a combat pilot
	// carries (fitBrowseCargoType), not every item on the market.
	fitBrowseCargo = "cargo"
)

// The cargo tree's reach: whole categories of what a combat ship
// carries, the fuel and filament groups among commodities and
// materials, and a few trade goods kept for the joke.
var (
	fitCargoCategories = map[int64]bool{
		7:  true, // modules, for refits
		8:  true, // charges: ammunition, scripts, cap boosters, nanite paste, probes
		18: true, // drones
		20: true, // implants and boosters
		22: true, // deployables: depots, tractor units, bubbles, cyno beacons
		87: true, // fighters (not the structure fighter groups below)
	}
	fitCargoGroups = map[int64]bool{
		423:  true, // ice products: strontium, liquid ozone, heavy water
		1979: true, // abyssal filaments
		4041: true, // jump filaments
		4087: true, // Triglavian space filaments
		4145: true, // warp matrix filaments
	}
	// Left out of those categories: structure fighters, and mining,
	// survey and hacking gear (no part of a fight).
	fitCargoSkipGroups = map[int64]bool{
		4777: true, 4778: true, 4779: true, // structure fighters
		49: true, 54: true, 464: true, 483: true, 546: true, 737: true, 4138: true, 4174: true, // mining and harvesting modules
		482: true, 663: true, 1771: true, 101: true, // mining crystals, mining burst charges, mining drones
		1226: true, 492: true, 538: true, // survey probes and launchers, data miners
	}
	fitCargoTypes = map[int64]bool{
		4358:  true, // Exotic Dancers, Male
		17765: true, // Exotic Dancers, Female
		3721:  true, // Slaves
		9852:  true, // Tobacco
	}
)

// fitBrowseTrees names the trees a family's types list under: its
// own, and the joined trees it belongs to.
func fitBrowseTrees(fam string) []string {
	switch fam {
	case fitBrowseShip, fitBrowseImplant:
		return []string{fam}
	case fitBrowseCargo:
		return []string{fam}
	case fitview.FitFamilyFighter:
		return []string{fam, fitview.FitFamilyDrone, fitBrowseAll}
	case fitview.FitFamilyDrone, "charge":
		return []string{fam, fitBrowseAll}
	}
	return []string{fam, fitBrowseModule, fitBrowseAll}
}

// fitBrowseVersion marks the tree builder below. When it moves on,
// ensureFitBrowse rebuilds the stored tree from the stored static
// data, so a change here needs no new import.
const fitBrowseVersion = "4"

// The dump's categories of ammunition and other charges, implants
// and boosters, and structure modules and rigs (not for ships, so
// not in the tree); hulls are sdeCategoryShip.
const (
	sdeCategoryCharge          = 8
	sdeCategoryImplant         = 20
	sdeCategoryStructureModule = 66
)

// buildFitBrowse sorts the dump's published market types into the
// workbench's slot families (the same order fitview.FitSlotFamilyOf
// classifies in, plus charges) and lays out, per family, the market
// groups that hold them. The top of a family's tree is the level
// under the market's own roots: a root that lists no types itself
// (Ship Equipment, Ammunition & Charges) gives way to its children,
// and while the top is a single group without types of its own, its
// children stand in for it.
func buildFitBrowse(parsed *parsedSDE) ([]fitBrowseGroup, []fitBrowseType) {
	slotEffects := map[int64]string{
		fit.EffectRigSlot:       fitview.FitFamilyRig,
		fit.EffectSubsystemSlot: fitview.FitFamilySubsystem,
		fit.EffectHiPower:       fitview.FitFamilyHigh,
		fit.EffectMedPower:      fitview.FitFamilyMedium,
		fit.EffectLoPower:       fitview.FitFamilyLow,
	}
	effectFam := map[int64]map[string]bool{}
	for _, te := range parsed.typeEffects {
		if fam, ok := slotEffects[te.effectID]; ok {
			if effectFam[te.typeID] == nil {
				effectFam[te.typeID] = map[string]bool{}
			}
			effectFam[te.typeID][fam] = true
		}
	}
	squadron := map[int64]bool{}
	structureFighter := map[int64]bool{}
	droneBW := map[int64]bool{}
	implantSlot := map[int64]bool{}
	for _, a := range parsed.typeAttrs {
		if a.value <= 0 {
			continue
		}
		switch a.attributeID {
		case fit.AttrFighterSquadronMaxSize:
			squadron[a.typeID] = true
		case 2740, 2741, 2742: // structure fighter slots
			structureFighter[a.typeID] = true
		case fit.AttrDroneBandwidthUsed:
			droneBW[a.typeID] = true
		case fitview.FitAttrImplantness:
			implantSlot[a.typeID] = true
		}
	}
	groupCat := make(map[int64]int64, len(parsed.groups))
	for _, g := range parsed.groups {
		groupCat[g.groupID] = g.categoryID
	}
	familyOf := func(t sdeTypeRow) string {
		switch groupCat[t.groupID] {
		case sdeCategoryStructureModule:
			return ""
		case sdeCategoryShip:
			return fitBrowseShip
		case sdeCategoryImplant:
			// Implants only; boosters go in the cargo hold.
			if implantSlot[t.typeID] {
				return fitBrowseImplant
			}
			return ""
		}
		fams := effectFam[t.typeID]
		switch {
		case fams[fitview.FitFamilyRig]:
			return fitview.FitFamilyRig
		case fams[fitview.FitFamilySubsystem]:
			return fitview.FitFamilySubsystem
		case squadron[t.typeID]:
			if structureFighter[t.typeID] {
				return ""
			}
			return fitview.FitFamilyFighter
		case droneBW[t.typeID]:
			return fitview.FitFamilyDrone
		case fams[fitview.FitFamilyHigh]:
			return fitview.FitFamilyHigh
		case fams[fitview.FitFamilyMedium]:
			return fitview.FitFamilyMedium
		case fams[fitview.FitFamilyLow]:
			return fitview.FitFamilyLow
		case groupCat[t.groupID] == sdeCategoryCharge:
			return "charge"
		}
		return ""
	}

	mg := make(map[int64]sdeMarketGroupRow, len(parsed.marketGroups))
	for _, g := range parsed.marketGroups {
		mg[g.marketGroupID] = g
	}
	var types []fitBrowseType
	counts := map[string]map[int64]int{}  // tree -> group -> types under it
	icons := map[string]map[int64]int64{} // tree -> group -> lowest type ID under it
	for _, t := range parsed.types {
		if t.published == 0 || t.marketGroupID == 0 {
			continue
		}
		if _, ok := mg[t.marketGroupID]; !ok {
			continue
		}
		// A type lists under its slot family, and also in the cargo
		// tree when a combat pilot would carry it.
		var fams []string
		if fam := familyOf(t); fam != "" {
			fams = append(fams, fam)
		}
		if cat := groupCat[t.groupID]; fitCargoTypes[t.typeID] || fitCargoGroups[t.groupID] || fitCargoCategories[cat] && !fitCargoSkipGroups[t.groupID] {
			fams = append(fams, fitBrowseCargo)
		}
		for _, fam := range fams {
			types = append(types, fitBrowseType{family: fam, typeID: t.typeID, marketGroupID: t.marketGroupID, name: t.name})
			// Walk to the top; the guard stops a malformed parent loop.
			// A type also counts toward the joined trees it lists in.
			for _, into := range fitBrowseTrees(fam) {
				if counts[into] == nil {
					counts[into] = map[int64]int{}
					icons[into] = map[int64]int64{}
				}
				for id, hops := t.marketGroupID, 0; id != 0 && hops < 16; hops++ {
					g, ok := mg[id]
					if !ok {
						break
					}
					counts[into][id]++
					if cur := icons[into][id]; cur == 0 || t.typeID < cur {
						icons[into][id] = t.typeID
					}
					id = g.parentGroupID
				}
			}
		}
	}

	var groups []fitBrowseGroup
	trees := append(append([]string{}, fitBrowseFamilies...), fitBrowseModule, fitBrowseAll, fitBrowseCargo)
	for _, fam := range trees {
		c := counts[fam]
		if len(c) == 0 {
			continue
		}
		direct := map[int64]bool{}
		for _, t := range types {
			for _, into := range fitBrowseTrees(t.family) {
				if into == fam {
					direct[t.marketGroupID] = true
				}
			}
		}
		children := map[int64][]int64{}
		for id := range c {
			p := mg[id].parentGroupID
			if _, in := c[p]; !in {
				p = 0
			}
			children[p] = append(children[p], id)
		}
		// Roots without types of their own give way to their
		// children, then single-child tops do the same. The All
		// tree keeps the market's roots: they are what tell its
		// families apart.
		var tops []int64
		for _, id := range children[0] {
			if fam == fitBrowseAll || direct[id] || len(children[id]) == 0 {
				tops = append(tops, id)
				continue
			}
			tops = append(tops, children[id]...)
		}
		for len(tops) == 1 && !direct[tops[0]] && len(children[tops[0]]) > 0 {
			tops = children[tops[0]]
		}
		children[-1] = tops
		var walk func(parent, as int64)
		walk = func(parent, as int64) {
			kids := children[parent]
			sort.Slice(kids, func(i, j int) bool { return mg[kids[i]].name < mg[kids[j]].name })
			for _, id := range kids {
				fc := map[string]int{}
				for _, f := range fitBrowseFamilies {
					if n := counts[f][id]; n > 0 && slices.Contains(fitBrowseTrees(f), fam) {
						fc[f] = n
					}
				}
				groups = append(groups, fitBrowseGroup{family: fam, marketGroupID: id, parentGroupID: as, name: mg[id].name, typeCount: c[id], iconTypeID: icons[fam][id], familyCounts: fc})
				walk(id, id)
			}
		}
		walk(-1, 0)
	}
	return groups, types
}

// writeFitBrowse replaces the stored Browse tree and records the
// builder that made it, inside the caller's transaction (the SDE
// import's, or ensureFitBrowse's).
func writeFitBrowse(ctx context.Context, tx pgx.Tx, groups []fitBrowseGroup, types []fitBrowseType) error {
	for _, table := range []string{"fit_browse_groups", "fit_browse_types"} {
		if _, err := tx.Exec(ctx, "DELETE FROM "+table); err != nil {
			return fmt.Errorf("clear %s: %w", table, err)
		}
	}
	batch := &pgx.Batch{}
	for _, g := range groups {
		fc, err := json.Marshal(g.familyCounts)
		if err != nil {
			return fmt.Errorf("browse group %d counts: %w", g.marketGroupID, err)
		}
		batch.Queue("INSERT INTO fit_browse_groups (family, market_group_id, parent_group_id, name, type_count, icon_type_id, family_counts) VALUES ($1, $2, $3, $4, $5, $6, $7)",
			g.family, g.marketGroupID, g.parentGroupID, g.name, g.typeCount, g.iconTypeID, string(fc))
	}
	for _, t := range types {
		batch.Queue("INSERT INTO fit_browse_types (family, type_id, market_group_id, name) VALUES ($1, $2, $3, $4)",
			t.family, t.typeID, t.marketGroupID, t.name)
	}
	br := tx.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			br.Close()
			return fmt.Errorf("insert Browse row %d: %w", i, err)
		}
	}
	if err := br.Close(); err != nil {
		return fmt.Errorf("insert Browse rows: %w", err)
	}
	return db.New(tx).UpsertSDEMeta(ctx, db.UpsertSDEMetaParams{Key: "fit_browse_version", Value: fitBrowseVersion})
}

// ensureFitBrowse rebuilds the stored Browse tree from the stored
// static data when the builder moved on since it was last built (the
// SDE import builds it too, from the dump). It reads only what
// buildFitBrowse uses: market types, groups, market groups, and the
// slot effects and the few attributes it sorts by.
func (app *Application) ensureFitBrowse(ctx context.Context) {
	if v, _ := app.sdeMeta(ctx, "fit_browse_version"); v == fitBrowseVersion {
		return
	}
	parsed, err := app.loadFitBrowseSource(ctx)
	if err != nil {
		logging.Errorf("sde: Browse tree source: %v", err)
		return
	}
	if len(parsed.types) == 0 || len(parsed.typeEffects) == 0 {
		return // no static data yet: the first import builds the tree
	}
	groups, types := buildFitBrowse(parsed)
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		logging.Errorf("sde: Browse tree rebuild: %v", err)
		return
	}
	defer tx.Rollback(ctx)
	if err := writeFitBrowse(ctx, tx, groups, types); err != nil {
		logging.Errorf("sde: Browse tree rebuild: %v", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("sde: Browse tree rebuild: commit: %v", err)
		return
	}
	logging.Infof("sde: Browse tree rebuilt from stored static data (%d groups, %d types)", len(groups), len(types))
}

// loadFitBrowseSource reads buildFitBrowse's inputs from the stored
// static data into the shape the import parses the dump into.
func (app *Application) loadFitBrowseSource(ctx context.Context) (*parsedSDE, error) {
	p := &parsedSDE{}
	trows, err := app.queries.ListFitBrowseSourceTypes(ctx)
	if err != nil {
		return nil, fmt.Errorf("types: %w", err)
	}
	for _, r := range trows {
		p.types = append(p.types, sdeTypeRow{typeID: r.TypeID, name: r.Name, groupID: r.GroupID, marketGroupID: r.MarketGroupID, published: 1})
	}
	grows, err := app.queries.ListFitBrowseSourceGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("groups: %w", err)
	}
	for _, r := range grows {
		p.groups = append(p.groups, sdeGroupRow{groupID: r.GroupID, categoryID: r.CategoryID})
	}
	mrows, err := app.queries.ListFitBrowseSourceMarketGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("market groups: %w", err)
	}
	for _, r := range mrows {
		p.marketGroups = append(p.marketGroups, sdeMarketGroupRow{marketGroupID: r.MarketGroupID, parentGroupID: r.ParentGroupID, name: r.Name})
	}
	erows, err := app.queries.ListFitBrowseSourceEffects(ctx, []int64{
		fit.EffectRigSlot, fit.EffectSubsystemSlot, fit.EffectHiPower, fit.EffectMedPower, fit.EffectLoPower,
	})
	if err != nil {
		return nil, fmt.Errorf("effects: %w", err)
	}
	for _, r := range erows {
		p.typeEffects = append(p.typeEffects, sdeTypeEffectRow{typeID: r.TypeID, effectID: r.EffectID})
	}
	arows, err := app.queries.ListFitBrowseSourceAttributes(ctx, []int64{
		fit.AttrFighterSquadronMaxSize, 2740, 2741, 2742, fit.AttrDroneBandwidthUsed, fitview.FitAttrImplantness,
	})
	if err != nil {
		return nil, fmt.Errorf("attributes: %w", err)
	}
	for _, r := range arows {
		p.typeAttrs = append(p.typeAttrs, sdeTypeAttributeRow{typeID: r.TypeID, attributeID: r.AttributeID, value: r.Value})
	}
	return p, nil
}
