package app

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"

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

// itemSkillProfileView is the training profile and bounded unlock list
// shown on a skill item page (category 16).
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
	Unlocks       []itemSkillUnlockRow
	UnlocksMore   bool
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
	IsMutator      bool
	IsResult       bool
	IsSource       bool
	Ranges         []itemAbyssalRangeRow
	ResultItem     *itemsheet.ItemRef
	Compatible     []itemsheet.ItemRef
	CompatibleMore bool
	Mutators       []itemsheet.ItemRef
	Sources        []itemsheet.ItemRef
	SourcesMore    bool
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
	More       bool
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

// structureManageURL returns the My Structures link for engineering
// complexes and refineries, or "" for other types.
func structureManageURL(typeID int64) string {
	if industryStructureIDs[typeID] {
		return "/industry/structures/"
	}
	return ""
}

// buildItemSkillProfile loads the training profile (rank, attributes,
// SP per level, pilot status) and bounded unlock list for a skill type.
func (app *Application) buildItemSkillProfile(ctx context.Context, t db.SdeType, categoryID int64) *itemSkillProfileView {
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

	if rows, uerr := app.queries.ListSDETypesRequiringSkill(ctx, t.TypeID); uerr == nil {
		if len(rows) > 50 {
			rows, v.UnlocksMore = rows[:50], true
		}
		for _, r := range rows {
			ref := itemsheet.NewItemRef(r.TypeID, r.Name).Sized("sm").ItemPage()
			if r.CategoryID == itemsheet.CategoryBlueprint {
				ref = ref.Blueprint()
			}
			v.Unlocks = append(v.Unlocks, itemSkillUnlockRow{
				Item:       ref,
				Level:      r.Level,
				LevelRoman: esi.RomanLevel(int(r.Level)),
				Category:   r.CategoryName,
			})
		}
	} else {
		logging.Errorf("items: skill unlocks %d: %v", t.TypeID, uerr)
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
func (app *Application) buildItemAbyssal(ctx context.Context, t db.SdeType, categoryID int64) *itemAbyssalView {
	// Case 1: Mutaplasmid (group 1964).
	if t.GroupID == sdeGroupMutaplasmid {
		ranges, rerr := app.queries.ListAbyssalRangesWithAttrForMutator(ctx, t.TypeID)
		if rerr != nil {
			logging.Errorf("items: abyssal ranges %d: %v", t.TypeID, rerr)
		}
		mappings, merr := app.queries.ListAbyssalMappingsByMutator(ctx, t.TypeID)
		if merr != nil {
			logging.Errorf("items: abyssal mappings %d: %v", t.TypeID, merr)
		}
		if len(ranges) == 0 && len(mappings) == 0 {
			return nil
		}
		v := &itemAbyssalView{IsMutator: true}
		for _, r := range ranges {
			v.Ranges = append(v.Ranges, buildAbyssalRangeRow(r))
		}
		if len(mappings) > 50 {
			mappings, v.CompatibleMore = mappings[:50], true
		}
		for _, m := range mappings {
			if v.ResultItem == nil && m.ResultingTypeID > 0 && m.ResultingName != "" {
				ref := itemsheet.NewItemRef(m.ResultingTypeID, m.ResultingName).Sized("sm").ItemPage().Tier("abyssal")
				v.ResultItem = &ref
			}
			if m.ApplicableTypeID > 0 && m.ApplicableName != "" {
				v.Compatible = append(v.Compatible, itemsheet.NewItemRef(m.ApplicableTypeID, m.ApplicableName).Sized("sm").ItemPage())
			}
		}
		return v
	}

	// Only modules and drones participate in mutaplasmid mappings.
	if categoryID != sdeCategoryModule && categoryID != sdeCategoryDrone {
		return nil
	}

	// Case 2: Abyssal result item (uses abyssal_mappings_resulting_idx).
	if mutators, err := app.queries.ListAbyssalMutatorsForResult(ctx, t.TypeID); err == nil && len(mutators) > 0 {
		v := &itemAbyssalView{IsResult: true}
		for _, m := range mutators {
			if m.MutatorTypeID > 0 && m.MutatorName != "" {
				v.Mutators = append(v.Mutators, itemsheet.NewItemRef(m.MutatorTypeID, m.MutatorName).Sized("sm").ItemPage())
			}
		}
		if sources, serr := app.queries.ListAbyssalSourcesForResult(ctx, t.TypeID); serr == nil {
			if len(sources) > 50 {
				sources, v.SourcesMore = sources[:50], true
			}
			for _, s := range sources {
				if s.ApplicableTypeID > 0 && s.ApplicableName != "" {
					v.Sources = append(v.Sources, itemsheet.NewItemRef(s.ApplicableTypeID, s.ApplicableName).Sized("sm").ItemPage())
				}
			}
		} else {
			logging.Errorf("items: abyssal sources %d: %v", t.TypeID, serr)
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

// buildItemLPOffers loads bounded NPC loyalty store offers for one type
// (using lp_offers_type_idx) with batch-loaded required items and stored
// per-region ISK/LP figures.
func (app *Application) buildItemLPOffers(ctx context.Context, t db.SdeType) *itemLPOffersView {
	rows, err := app.queries.ListLPOffersForType(ctx, db.ListLPOffersForTypeParams{
		RegionID: defaultMarketRegion,
		TypeID:   t.TypeID,
	})
	if err != nil {
		logging.Errorf("items: lp offers %d: %v", t.TypeID, err)
		return nil
	}
	if len(rows) == 0 {
		return nil
	}
	regionName, _ := app.marketRegionName(ctx, defaultMarketRegion)
	if regionName == "" {
		regionName = "The Forge"
	}
	v := &itemLPOffersView{
		RegionName: regionName,
		BrowseURL:  "/market/lp/?item=" + url.QueryEscape(t.Name) + "&minvol=0",
	}
	if len(rows) > 25 {
		rows, v.More = rows[:25], true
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
