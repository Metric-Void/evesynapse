package app

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
	"evesynapse/internal/skillplan"
)

// SDE group and category IDs for specialty item page sections.
const (
	sdeGroupMutaplasmid = 1964
	sdeCategoryModule   = 7
	sdeCategoryDrone    = 18

	// Page sizes for in-place paginated item sections.
	itemUnlocksPerPage       = 48
	itemUsedInPerPage        = 48
	itemLPOffersPerPage      = 25
	itemAbyssalCompatPerPage = 24
)

// industryStructureIDs are the Upwell engineering complexes and
// refineries managed on /industry/structures/.
var industryStructureIDs = map[int64]bool{
	35825: true, // Raitaru
	35826: true, // Azbel
	35827: true, // Sotiyo
	35835: true, // Athanor
	35836: true, // Tatara
}

// itemSectionPages holds the optional 1-based page numbers for the
// item page's independently paginated sections.
type itemSectionPages struct {
	Unlocks int
	LP      int
	UsedIn  int
	Compat  int
	Sources int
}

func parseItemSectionPages(q url.Values) itemSectionPages {
	return itemSectionPages{
		Unlocks: parsePositivePage(q.Get("unlocks_page")),
		LP:      parsePositivePage(q.Get("lp_page")),
		UsedIn:  parsePositivePage(q.Get("used_page")),
		Compat:  parsePositivePage(q.Get("compat_page")),
		Sources: parsePositivePage(q.Get("sources_page")),
	}
}

func (p itemSectionPages) anyPaginated() bool {
	return p.Unlocks > 1 || p.LP > 1 || p.UsedIn > 1 || p.Compat > 1 || p.Sources > 1
}

func parsePositivePage(raw string) int {
	if n, err := strconv.Atoi(raw); err == nil && n > 1 {
		return n
	}
	return 1
}

// itemSectionPager builds a shared pageNav wired to both a plain-href
// fallback (for JS off) and an in-place fragment URL (for app.js's
// [data-frag-root] swapper).
func itemSectionPager(typeID int64, section, param, domID string, page, pageSize, total int) *pageNav {
	if total <= pageSize {
		return nil
	}
	pages := (total + pageSize - 1) / pageSize
	base := "/items/type/" + strconv.FormatInt(typeID, 10)
	pageHref := func(p int) string {
		// Page 1 names its parameter too, so the page opens on
		// the tab this section sits in (itemTypeDetail.layoutTabs).
		return base + "/?" + param + "=" + strconv.Itoa(p) + "#" + domID
	}
	fragHref := func(p int) string {
		return base + "/section/" + section + "?page=" + strconv.Itoa(p)
	}
	return buildPageNav(page, pages, total, domID, pageHref).WithFragments(fragHref)
}

func clampSectionPage(page, pageSize, total int) int {
	if total <= 0 {
		return 1
	}
	pages := (total + pageSize - 1) / pageSize
	if page < 1 {
		return 1
	}
	if page > pages {
		return pages
	}
	return page
}

// itemSkillProfileView is the training profile and paginated unlock
// list shown on a skill item page (category 16).
type itemSkillProfileView struct {
	Rank          string
	PrimaryAttr   string
	SecondaryAttr string
	TotalSP       string
	HasPilot      bool
	PilotName     string
	TrainedLevel  int
	TrainedRoman  string
	TrainedSP     string
	PlansURL      string
	Levels        []itemSkillLevelRow
	Unlocks       *itemSkillUnlocksView
}

type itemSkillUnlocksView struct {
	Rows  []itemSkillUnlockRow
	Total int
	Pager *pageNav
}

type itemSkillLevelRow struct {
	Level   int
	Roman   string
	StepSP  string
	TotalSP string
	Trained bool
	Current bool
}

type itemSkillUnlockRow struct {
	Item       itemsheet.ItemRef
	Level      int64
	LevelRoman string
	Category   string
}

// itemAbyssalView is the mutaplasmid roll-range and compatibility
// block: stat multiplier bands and compatible base modules on a
// mutaplasmid page, source modules and mutaplasmids on an abyssal
// item page, or applicable mutaplasmids on a base module page.
type itemAbyssalView struct {
	IsMutator  bool
	IsResult   bool
	IsSource   bool
	Ranges     []itemAbyssalRangeRow
	ResultItem *itemsheet.ItemRef
	Compat     *itemAbyssalCompatView
	Mutators   []itemsheet.ItemRef
	Sources    *itemAbyssalSourcesView
}

type itemAbyssalCompatView struct {
	ResultItem *itemsheet.ItemRef
	Rows       []itemsheet.ItemRef
	Total      int
	Pager      *pageNav
}

type itemAbyssalSourcesView struct {
	Rows  []itemsheet.ItemRef
	Total int
	Pager *pageNav
}

type itemAbyssalRangeRow struct {
	Label     string
	Kind      string
	MultRange string
	WorstText string
	WorstBad  bool
	BestText  string
	BestGood  bool
}

// itemLPOffersView lists NPC loyalty store offers that grant this type,
// with stored regional ISK/LP figures when available.
type itemLPOffersView struct {
	RegionName string
	BrowseURL  string
	HasAK      bool
	HasReqs    bool
	Total      int
	Pager      *pageNav
	Rows       []itemLPOfferRow
}

type itemLPOfferRow struct {
	CorpID       int64
	CorpName     string
	CorpURL      string
	Quantity     string
	LPCost       string
	ISKCost      string
	AKCost       string
	Requirements []itemLPOfferReq
	ISKPerLP     string
	ISKPerLPKind string // "buy" | "sell" | ""
	ISKPerLPDir  string // "up" | "down" | ""
	UnpricedNote string
}

type itemLPOfferReq struct {
	TypeID   int64
	Name     string
	Quantity string
	Href     string
}

// itemUsedInView is the paginated "Used in" panel for materials.
type itemUsedInView struct {
	Rows      []itemUsedInRow
	Total     int
	TotalText string // Total with thousands separators
	Pager     *pageNav
}

// structureManageURL returns the My Structures link for engineering
// complexes and refineries, or "" for other types.
func structureManageURL(typeID int64) string {
	if industryStructureIDs[typeID] {
		return "/industry/structures/"
	}
	return ""
}

// buildItemSkillProfile loads the training profile (rank, attributes,
// SP per level, pilot status) and paginated unlock list for a skill type.
func (app *Application) buildItemSkillProfile(ctx context.Context, t db.SdeType, categoryID int64, unlocksPage int) *itemSkillProfileView {
	if categoryID != itemsheet.CategorySkill {
		return nil
	}
	meta, err := app.queries.GetSDESkillMeta(ctx, t.TypeID)
	if err != nil {
		return nil
	}
	rank := meta.Rank
	if rank <= 0 {
		rank = 1
	}
	v := &itemSkillProfileView{
		Rank:          itemsheet.Number(rank) + "x",
		PrimaryAttr:   skillAttrLabel(meta.PrimaryAttr),
		SecondaryAttr: skillAttrLabel(meta.SecondaryAttr),
		TotalSP:       esi.FormatInt(skillplan.SPForLevel(rank, 5)),
		PlansURL:      "/skills/plans?q=" + url.QueryEscape(t.Name),
	}

	// Acting pilot's current training progress on this skill when signed in.
	if chars := app.sessionCharacters(ctx); len(chars) > 0 {
		pilot := app.actingCharacterID(ctx, chars)
		var skills esi.Skills
		if pilot != 0 && app.loadCorpSnapshot(ctx, pilot, esi.SnapSkills, &skills) {
			v.HasPilot = true
			for _, ch := range chars {
				if ch.CharacterID == pilot {
					v.PilotName = ch.Name
					break
				}
			}
			levels := fitview.ActiveSkillLevels(skills)
			v.TrainedLevel = levels[t.TypeID]
			if v.TrainedLevel > 0 {
				v.TrainedRoman = esi.RomanLevel(v.TrainedLevel)
			}
			for _, sk := range skills.Skills {
				if sk.SkillID == t.TypeID {
					v.TrainedSP = esi.FormatInt(sk.SkillpointsInSkill)
					break
				}
			}
		}
	}

	var prev int64
	for lvl := 1; lvl <= 5; lvl++ {
		cum := skillplan.SPForLevel(rank, lvl)
		v.Levels = append(v.Levels, itemSkillLevelRow{
			Level:   lvl,
			Roman:   esi.RomanLevel(lvl),
			StepSP:  esi.FormatInt(cum - prev),
			TotalSP: esi.FormatInt(cum),
			Trained: v.HasPilot && v.TrainedLevel >= lvl,
			Current: v.HasPilot && v.TrainedLevel == lvl,
		})
		prev = cum
	}

	v.Unlocks = app.buildItemSkillUnlocks(ctx, t.TypeID, unlocksPage)
	return v
}

func (app *Application) buildItemSkillUnlocks(ctx context.Context, typeID int64, page int) *itemSkillUnlocksView {
	if page < 1 {
		page = 1
	}
	var (
		rows  []db.ListSDETypesRequiringSkillRow
		total int
		err   error
	)
	if page == 1 {
		rows, err = app.queries.ListSDETypesRequiringSkill(ctx, db.ListSDETypesRequiringSkillParams{
			SkillTypeID: typeID, RowLimit: itemUnlocksPerPage + 1, RowOffset: 0,
		})
		if err != nil {
			logging.Errorf("items: skill unlocks %d: %v", typeID, err)
			return nil
		}
		if len(rows) == 0 {
			return nil
		}
		total = len(rows)
		if len(rows) > itemUnlocksPerPage {
			rows = rows[:itemUnlocksPerPage]
			if cnt, cerr := app.queries.CountSDETypesRequiringSkill(ctx, typeID); cerr == nil {
				total = int(cnt)
			}
		}
	} else {
		cnt, cerr := app.queries.CountSDETypesRequiringSkill(ctx, typeID)
		if cerr != nil || cnt == 0 {
			if cerr != nil {
				logging.Errorf("items: count skill unlocks %d: %v", typeID, cerr)
			}
			return nil
		}
		total = int(cnt)
		page = clampSectionPage(page, itemUnlocksPerPage, total)
		rows, err = app.queries.ListSDETypesRequiringSkill(ctx, db.ListSDETypesRequiringSkillParams{
			SkillTypeID: typeID, RowLimit: itemUnlocksPerPage, RowOffset: int64((page - 1) * itemUnlocksPerPage),
		})
		if err != nil {
			logging.Errorf("items: skill unlocks page %d for %d: %v", page, typeID, err)
			return nil
		}
	}

	v := &itemSkillUnlocksView{
		Total: total,
		Pager: itemSectionPager(typeID, "unlocks", "unlocks_page", "ib-unlocks", page, itemUnlocksPerPage, total),
	}
	for _, r := range rows {
		ref := itemsheet.NewItemRef(r.TypeID, r.Name).Sized("sm").ItemPage()
		if r.CategoryID == itemsheet.CategoryBlueprint {
			ref = ref.Blueprint()
		}
		v.Rows = append(v.Rows, itemSkillUnlockRow{
			Item:       ref,
			Level:      r.Level,
			LevelRoman: esi.RomanLevel(int(r.Level)),
			Category:   r.CategoryName,
		})
	}
	return v
}

func skillAttrLabel(id int64) string {
	switch id {
	case skillplan.AttrCharisma, skillplan.AttrIntelligence, skillplan.AttrMemory,
		skillplan.AttrPerception, skillplan.AttrWillpower:
		return skillplan.AttributeName(id)
	}
	return "-"
}

// buildItemAbyssal loads mutaplasmid roll bands and compatibility links
// for mutaplasmids, abyssal result items, and mutable base modules.
func (app *Application) buildItemAbyssal(ctx context.Context, t db.SdeType, categoryID int64, compatPage, sourcesPage int) *itemAbyssalView {
	// Case 1: Mutaplasmid (group 1964).
	if t.GroupID == sdeGroupMutaplasmid {
		ranges, rerr := app.queries.ListAbyssalRangesWithAttrForMutator(ctx, t.TypeID)
		if rerr != nil {
			logging.Errorf("items: abyssal ranges %d: %v", t.TypeID, rerr)
		}
		compat := app.buildItemAbyssalCompat(ctx, t.TypeID, compatPage)
		if len(ranges) == 0 && compat == nil {
			return nil
		}
		v := &itemAbyssalView{IsMutator: true, Compat: compat}
		for _, r := range ranges {
			v.Ranges = append(v.Ranges, buildAbyssalRangeRow(r))
		}
		return v
	}

	// Only modules and drones participate in mutaplasmid mappings.
	if categoryID != sdeCategoryModule && categoryID != sdeCategoryDrone {
		return nil
	}

	// Case 2: Abyssal result item (uses abyssal_mappings_resulting_idx).
	if mutators, err := app.queries.ListAbyssalMutatorsForResult(ctx, t.TypeID); err == nil && len(mutators) > 0 {
		v := &itemAbyssalView{
			IsResult: true,
			Sources:  app.buildItemAbyssalSources(ctx, t.TypeID, sourcesPage),
		}
		for _, m := range mutators {
			if m.MutatorTypeID > 0 && m.MutatorName != "" {
				v.Mutators = append(v.Mutators, itemsheet.NewItemRef(m.MutatorTypeID, m.MutatorName).Sized("sm").ItemPage())
			}
		}
		return v
	}

	// Case 3: Mutable base module or drone (uses abyssal_mappings_applicable_idx).
	if mappings, err := app.queries.ListAbyssalMappingsByApplicable(ctx, t.TypeID); err == nil && len(mappings) > 0 {
		v := &itemAbyssalView{IsSource: true}
		for _, m := range mappings {
			if v.ResultItem == nil && m.ResultingTypeID > 0 && m.ResultingName != "" {
				ref := itemsheet.NewItemRef(m.ResultingTypeID, m.ResultingName).Sized("sm").ItemPage().Tier("abyssal")
				v.ResultItem = &ref
			}
			if m.MutatorTypeID > 0 && m.MutatorName != "" {
				v.Mutators = append(v.Mutators, itemsheet.NewItemRef(m.MutatorTypeID, m.MutatorName).Sized("sm").ItemPage())
			}
		}
		return v
	}
	return nil
}

func (app *Application) buildItemAbyssalCompat(ctx context.Context, typeID int64, page int) *itemAbyssalCompatView {
	if page < 1 {
		page = 1
	}
	var (
		rows  []db.ListAbyssalMappingsByMutatorRow
		total int
		err   error
	)
	if page == 1 {
		rows, err = app.queries.ListAbyssalMappingsByMutator(ctx, db.ListAbyssalMappingsByMutatorParams{
			MutatorTypeID: typeID, RowLimit: itemAbyssalCompatPerPage + 1, RowOffset: 0,
		})
		if err != nil {
			logging.Errorf("items: abyssal mappings %d: %v", typeID, err)
			return nil
		}
		if len(rows) == 0 {
			return nil
		}
		total = len(rows)
		if len(rows) > itemAbyssalCompatPerPage {
			rows = rows[:itemAbyssalCompatPerPage]
			if cnt, cerr := app.queries.CountAbyssalMappingsByMutator(ctx, typeID); cerr == nil {
				total = int(cnt)
			}
		}
	} else {
		cnt, cerr := app.queries.CountAbyssalMappingsByMutator(ctx, typeID)
		if cerr != nil || cnt == 0 {
			return nil
		}
		total = int(cnt)
		page = clampSectionPage(page, itemAbyssalCompatPerPage, total)
		rows, err = app.queries.ListAbyssalMappingsByMutator(ctx, db.ListAbyssalMappingsByMutatorParams{
			MutatorTypeID: typeID, RowLimit: itemAbyssalCompatPerPage, RowOffset: int64((page - 1) * itemAbyssalCompatPerPage),
		})
		if err != nil {
			logging.Errorf("items: abyssal mappings page %d for %d: %v", page, typeID, err)
			return nil
		}
	}

	v := &itemAbyssalCompatView{
		Total: total,
		Pager: itemSectionPager(typeID, "abyssal-compat", "compat_page", "ib-abyssal-compat", page, itemAbyssalCompatPerPage, total),
	}
	for _, m := range rows {
		if v.ResultItem == nil && m.ResultingTypeID > 0 && m.ResultingName != "" {
			ref := itemsheet.NewItemRef(m.ResultingTypeID, m.ResultingName).Sized("sm").ItemPage().Tier("abyssal")
			v.ResultItem = &ref
		}
		if m.ApplicableTypeID > 0 && m.ApplicableName != "" {
			v.Rows = append(v.Rows, itemsheet.NewItemRef(m.ApplicableTypeID, m.ApplicableName).Sized("sm").ItemPage())
		}
	}
	return v
}

func (app *Application) buildItemAbyssalSources(ctx context.Context, typeID int64, page int) *itemAbyssalSourcesView {
	if page < 1 {
		page = 1
	}
	var (
		rows  []db.ListAbyssalSourcesForResultRow
		total int
		err   error
	)
	if page == 1 {
		rows, err = app.queries.ListAbyssalSourcesForResult(ctx, db.ListAbyssalSourcesForResultParams{
			ResultingTypeID: typeID, RowLimit: itemAbyssalCompatPerPage + 1, RowOffset: 0,
		})
		if err != nil {
			logging.Errorf("items: abyssal sources %d: %v", typeID, err)
			return nil
		}
		if len(rows) == 0 {
			return nil
		}
		total = len(rows)
		if len(rows) > itemAbyssalCompatPerPage {
			rows = rows[:itemAbyssalCompatPerPage]
			if cnt, cerr := app.queries.CountAbyssalSourcesForResult(ctx, typeID); cerr == nil {
				total = int(cnt)
			}
		}
	} else {
		cnt, cerr := app.queries.CountAbyssalSourcesForResult(ctx, typeID)
		if cerr != nil || cnt == 0 {
			return nil
		}
		total = int(cnt)
		page = clampSectionPage(page, itemAbyssalCompatPerPage, total)
		rows, err = app.queries.ListAbyssalSourcesForResult(ctx, db.ListAbyssalSourcesForResultParams{
			ResultingTypeID: typeID, RowLimit: itemAbyssalCompatPerPage, RowOffset: int64((page - 1) * itemAbyssalCompatPerPage),
		})
		if err != nil {
			logging.Errorf("items: abyssal sources page %d for %d: %v", page, typeID, err)
			return nil
		}
	}

	v := &itemAbyssalSourcesView{
		Total: total,
		Pager: itemSectionPager(typeID, "abyssal-sources", "sources_page", "ib-abyssal-sources", page, itemAbyssalCompatPerPage, total),
	}
	for _, s := range rows {
		if s.ApplicableTypeID > 0 && s.ApplicableName != "" {
			v.Rows = append(v.Rows, itemsheet.NewItemRef(s.ApplicableTypeID, s.ApplicableName).Sized("sm").ItemPage())
		}
	}
	return v
}

func buildAbyssalRangeRow(r db.ListAbyssalRangesWithAttrForMutatorRow) itemAbyssalRangeRow {
	lo, hi := r.MinMult, r.MaxMult
	if lo > hi {
		lo, hi = hi, lo
	}
	kind := itemsheet.KindForAttributeCategory(r.AttrName, r.AttrCategoryID)
	label := r.AttrLabel
	if label == "" {
		label = "Attribute " + strconv.FormatInt(r.AttributeID, 10)
	}
	highIsGood := r.HighIsGood != 0
	worst, best := lo, hi
	if !highIsGood {
		worst, best = hi, lo
	}
	worstBad := (highIsGood && worst < 1) || (!highIsGood && worst > 1)
	bestGood := (highIsGood && best > 1) || (!highIsGood && best < 1)
	return itemAbyssalRangeRow{
		Label:     label,
		Kind:      kind,
		MultRange: fmt.Sprintf("%.2fx to %.2fx", lo, hi),
		WorstText: formatMultDelta(worst),
		WorstBad:  worstBad,
		BestText:  formatMultDelta(best),
		BestGood:  bestGood,
	}
}

func formatMultDelta(mult float64) string {
	pct := math.Round((mult-1)*1000) / 10
	if pct == 0 {
		return "0%"
	}
	sign := "+"
	if pct < 0 {
		sign = "-"
		pct = -pct
	}
	return sign + itemsheet.Number(pct) + "%"
}

// buildItemLPOffers loads paginated NPC loyalty store offers for one
// type (using lp_offers_type_idx) with batch-loaded required items and
// stored per-region ISK/LP figures.
func (app *Application) buildItemLPOffers(ctx context.Context, t db.SdeType, page int) *itemLPOffersView {
	if page < 1 {
		page = 1
	}
	var (
		rows  []db.ListLPOffersForTypeRow
		total int
		err   error
	)
	if page == 1 {
		rows, err = app.queries.ListLPOffersForType(ctx, db.ListLPOffersForTypeParams{
			RegionID: defaultMarketRegion, TypeID: t.TypeID, RowLimit: itemLPOffersPerPage + 1, RowOffset: 0,
		})
		if err != nil {
			logging.Errorf("items: lp offers %d: %v", t.TypeID, err)
			return nil
		}
		if len(rows) == 0 {
			return nil
		}
		total = len(rows)
		if len(rows) > itemLPOffersPerPage {
			rows = rows[:itemLPOffersPerPage]
			if cnt, cerr := app.queries.CountLPOffersForType(ctx, t.TypeID); cerr == nil {
				total = int(cnt)
			}
		}
	} else {
		cnt, cerr := app.queries.CountLPOffersForType(ctx, t.TypeID)
		if cerr != nil || cnt == 0 {
			return nil
		}
		total = int(cnt)
		page = clampSectionPage(page, itemLPOffersPerPage, total)
		rows, err = app.queries.ListLPOffersForType(ctx, db.ListLPOffersForTypeParams{
			RegionID: defaultMarketRegion, TypeID: t.TypeID, RowLimit: itemLPOffersPerPage, RowOffset: int64((page - 1) * itemLPOffersPerPage),
		})
		if err != nil {
			logging.Errorf("items: lp offers page %d for %d: %v", page, t.TypeID, err)
			return nil
		}
	}

	regionName, _ := app.marketRegionName(ctx, defaultMarketRegion)
	if regionName == "" {
		regionName = "The Forge"
	}
	v := &itemLPOffersView{
		RegionName: regionName,
		BrowseURL:  "/market/lp/?item=" + url.QueryEscape(t.Name) + "&minvol=0",
		Total:      total,
		Pager:      itemSectionPager(t.TypeID, "lp", "lp_page", "ib-lp", page, itemLPOffersPerPage, total),
	}

	corpIDs := make([]int64, 0, len(rows))
	offerIDs := make([]int64, 0, len(rows))
	for _, r := range rows {
		corpIDs = append(corpIDs, r.CorporationID)
		offerIDs = append(offerIDs, r.OfferID)
	}

	type offerKey struct{ corp, offer int64 }
	reqsByOffer := map[offerKey][]itemLPOfferReq{}
	if reqRows, rerr := app.queries.ListLPOfferRequirementsFor(ctx, db.ListLPOfferRequirementsForParams{
		CorporationIds: corpIDs,
		OfferIds:       offerIDs,
	}); rerr == nil && len(reqRows) > 0 {
		seen := map[int64]bool{}
		typeIDs := make([]int64, 0, len(reqRows))
		for _, q := range reqRows {
			if !seen[q.TypeID] {
				seen[q.TypeID] = true
				typeIDs = append(typeIDs, q.TypeID)
			}
		}
		names := map[int64]string{}
		if nrows, nerr := app.queries.ListSDETypeNamesByIDs(ctx, typeIDs); nerr == nil {
			for _, n := range nrows {
				names[n.TypeID] = n.Name
			}
		}
		for _, q := range reqRows {
			name := names[q.TypeID]
			if name == "" {
				name = "Type " + strconv.FormatInt(q.TypeID, 10)
			}
			k := offerKey{q.CorporationID, q.OfferID}
			reqsByOffer[k] = append(reqsByOffer[k], itemLPOfferReq{
				TypeID:   q.TypeID,
				Name:     name,
				Quantity: esi.FormatInt(q.Quantity),
				Href:     "/items/type/" + strconv.FormatInt(q.TypeID, 10) + "/",
			})
		}
	} else if rerr != nil {
		logging.Errorf("items: lp offer requirements %d: %v", t.TypeID, rerr)
	}

	itemQuery := url.QueryEscape(t.Name)
	for _, r := range rows {
		corpName := r.CorporationName
		if corpName == "" {
			corpName = "Corporation " + strconv.FormatInt(r.CorporationID, 10)
		}
		reqs := reqsByOffer[offerKey{r.CorporationID, r.OfferID}]
		if len(reqs) > 0 {
			v.HasReqs = true
		}
		row := itemLPOfferRow{
			CorpID:       r.CorporationID,
			CorpName:     corpName,
			CorpURL:      "/market/lp/?corp=" + strconv.FormatInt(r.CorporationID, 10) + "&item=" + itemQuery + "&minvol=0",
			Quantity:     esi.FormatInt(r.Quantity),
			LPCost:       esi.FormatInt(r.LpCost),
			Requirements: reqs,
			UnpricedNote: r.UnpricedReason,
		}
		if r.IskCost > 0 {
			row.ISKCost = esi.FormatISK(r.IskCost)
		}
		if r.AkCost > 0 {
			row.AKCost = esi.FormatInt(r.AkCost)
			v.HasAK = true
		}
		switch {
		case r.IskPerLpBuy.Valid:
			row.ISKPerLP = esi.FormatISK(r.IskPerLpBuy.Float64)
			row.ISKPerLPKind = "buy"
			if r.IskPerLpBuy.Float64 > 0 {
				row.ISKPerLPDir = "up"
			} else {
				row.ISKPerLPDir = "down"
			}
		case r.IskPerLpSell.Valid:
			row.ISKPerLP = esi.FormatISK(r.IskPerLpSell.Float64)
			row.ISKPerLPKind = "sell"
			if r.IskPerLpSell.Float64 > 0 {
				row.ISKPerLPDir = "up"
			} else {
				row.ISKPerLPDir = "down"
			}
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

// buildItemUsedIn loads a paginated slice of products consuming typeID.
func (app *Application) buildItemUsedIn(ctx context.Context, typeID int64, page int) *itemUsedInView {
	if page < 1 {
		page = 1
	}
	var (
		rows  []db.ListSDEBlueprintsUsingMaterialPageRow
		total int
		err   error
	)
	if page == 1 {
		rows, err = app.queries.ListSDEBlueprintsUsingMaterialPage(ctx, db.ListSDEBlueprintsUsingMaterialPageParams{
			MaterialTypeID: typeID, RowLimit: itemUsedInPerPage + 1, RowOffset: 0,
		})
		if err != nil {
			logging.Errorf("items: list blueprints using %d: %v", typeID, err)
			return nil
		}
		if len(rows) == 0 {
			return nil
		}
		total = len(rows)
		if len(rows) > itemUsedInPerPage {
			rows = rows[:itemUsedInPerPage]
			if cnt, cerr := app.queries.CountSDEBlueprintsUsingMaterial(ctx, typeID); cerr == nil {
				total = int(cnt)
			}
		}
	} else {
		cnt, cerr := app.queries.CountSDEBlueprintsUsingMaterial(ctx, typeID)
		if cerr != nil || cnt == 0 {
			return nil
		}
		total = int(cnt)
		page = clampSectionPage(page, itemUsedInPerPage, total)
		rows, err = app.queries.ListSDEBlueprintsUsingMaterialPage(ctx, db.ListSDEBlueprintsUsingMaterialPageParams{
			MaterialTypeID: typeID, RowLimit: itemUsedInPerPage, RowOffset: int64((page - 1) * itemUsedInPerPage),
		})
		if err != nil {
			logging.Errorf("items: list blueprints using %d page %d: %v", typeID, page, err)
			return nil
		}
	}

	v := &itemUsedInView{
		Total:     total,
		TotalText: esi.FormatInt(int64(total)),
		Pager:     itemSectionPager(typeID, "used-in", "used_page", "ib-used-in", page, itemUsedInPerPage, total),
	}
	for _, row := range rows {
		if row.ProductName == "" {
			continue
		}
		v.Rows = append(v.Rows, itemUsedInRow{
			ProductID:   row.ProductTypeID,
			ProductName: row.ProductName,
			PerRun:      esi.FormatInt(row.MaterialQuantity),
		})
	}
	return v
}

// handleItemSectionFragment serves a single paginated item-page panel
// for in-place [data-frag-root] swapping without reloading the page.
// Responses carry X-Robots-Tag: noindex, nofollow so crawlers skip
// fragment endpoints.
func (app *Application) handleItemSectionFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")

	typeID, err := strconv.ParseInt(chi.URLParam(r, "typeID"), 10, 64)
	if err != nil || typeID <= 0 {
		http.Error(w, "invalid type id", http.StatusBadRequest)
		return
	}
	section := chi.URLParam(r, "section")
	page := parsePositivePage(r.URL.Query().Get("page"))

	switch section {
	case "unlocks":
		v := app.buildItemSkillUnlocks(ctx, typeID, page)
		app.renderFragment(w, "items.html", "item-skill-unlocks", v)
	case "lp":
		t, err := app.queries.GetSDEType(ctx, typeID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		v := app.buildItemLPOffers(ctx, t, page)
		app.renderFragment(w, "items.html", "item-lp-offers", v)
	case "used-in":
		v := app.buildItemUsedIn(ctx, typeID, page)
		app.renderFragment(w, "items.html", "item-used-in", v)
	case "abyssal-compat":
		v := app.buildItemAbyssalCompat(ctx, typeID, page)
		app.renderFragment(w, "items.html", "item-abyssal-compat", v)
	case "abyssal-sources":
		v := app.buildItemAbyssalSources(ctx, typeID, page)
		app.renderFragment(w, "items.html", "item-abyssal-sources", v)
	default:
		http.NotFound(w, r)
	}
}
