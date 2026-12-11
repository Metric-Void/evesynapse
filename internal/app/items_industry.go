package app

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/piplan"
)

// itemMaterialRow is one BOM input, reprocessing output or PI input
// line on an item details page.
type itemMaterialRow struct {
	TypeID     int64
	Name       string
	Qty        string
	UnitPrice  string // "" when unpriced
	TotalPrice string // "" when unpriced
}

type itemRecipeSkill struct {
	SkillID int64
	Name    string
	Level   int64
}

type itemActivityTime struct {
	Label string
	Value string
}

type itemInventionRow struct {
	TypeID int64
	Name   string
	Runs   string
}

// itemRecipeView describes a blueprint, reaction formula, reaction
// product or manufacturable product's recipe card on /items/type/.
type itemRecipeView struct {
	Kind               string // "reaction_formula" | "blueprint" | "reaction_product" | "manufacturing_product"
	Heading            string
	IsPrimary          bool // true for formulas, blueprints and reaction products (leads above market/sheet)
	IsReaction         bool
	FormulaID          int64 // linked blueprint/formula when viewing a product
	FormulaName        string
	ProductID          int64 // linked product when viewing a blueprint/formula
	ProductName        string
	ProductQty         string
	CycleTime          string
	MaxRuns            string
	Times              []itemActivityTime
	Materials          []itemMaterialRow
	MaterialsTotal     string // formatted ISK when every material has a price
	OutputValue        string // formatted ISK for one run's output when priced
	Skills             []itemRecipeSkill
	InventsTo          []itemInventionRow
	InventedFrom       []itemInventionRow
	InventionMaterials []itemMaterialRow
	PlanHref           string
	PlanLabel          string
}

// itemReprocessView shows the 100% base reprocessing yield per batch.
type itemReprocessView struct {
	BatchSize  string
	BatchUnit  string // "unit" or "units"
	IsPrimary  bool
	Outputs    []itemMaterialRow
	TotalValue string
}

type itemPIUseRow struct {
	TypeID   int64
	Name     string
	Tier     string
	PerCycle string
}

// itemPIView describes a Planetary Industry commodity (R0 to P4).
type itemPIView struct {
	Tier        string
	TierLabel   string
	TaxValue    string
	Planets     []string
	HasRecipe   bool
	Facility    string
	CycleTime   string
	OutputQty   string
	Inputs      []itemMaterialRow
	InputsTotal string
	UsedIn      []itemPIUseRow
	PlanHref    string
}

// attachItemIndustry populates physical metadata, recipe/blueprint/
// reaction details, reprocessing yields, PI schematic data, and the
// split UsedIn lists for /items/type/{typeID}/.
func (app *Application) attachItemIndustry(ctx context.Context, detail *itemTypeDetail, t db.SdeType) {
	typeID := t.TypeID
	var catID int64
	if detail.Category != nil {
		catID = detail.Category.ID
	}

	// 1. Physical properties (volume, mass, capacity, batch size).
	var portionSize int64 = 1
	if physRows, err := app.queries.ListSDETypePhysicsByIDs(ctx, []int64{typeID}); err == nil && len(physRows) > 0 {
		ph := physRows[0]
		if ph.PortionSize > 1 {
			portionSize = ph.PortionSize
		}
		for _, f := range itemPhysFacts(ph, catID, detail.IsShip) {
			detail.PhysTags = append(detail.PhysTags, f.Tag)
		}
	}

	// 2. Collect raw industry facts before batch-fetching names and prices.
	var (
		selfBP     *db.SdeBlueprint
		prodBP     *db.SdeBlueprint
		prodRx     *db.GetSDEReactionsForProductsRow
		recipeBPID int64
		mats       []db.ListSDEBlueprintMaterialsRow
		skills     []db.ListSDEBlueprintSkillsRow
		invTo      []db.ListSDEInventionFromBlueprintRow
		invFrom    []db.ListSDEInventionToBlueprintRow
		invMats    []db.ListSDEInventionMaterialsRow
		reprocRows []db.SdeReprocessing
	)

	if bp, err := app.queries.GetSDEBlueprint(ctx, typeID); err == nil {
		selfBP = &bp
		recipeBPID = bp.BlueprintTypeID
	} else {
		if rxRows, err := app.queries.GetSDEReactionsForProducts(ctx, []int64{typeID}); err == nil && len(rxRows) > 0 {
			prodRx = &rxRows[0]
			recipeBPID = prodRx.BlueprintTypeID
		} else if bp, err := app.queries.GetSDEBlueprintForProduct(ctx, typeID); err == nil {
			prodBP = &bp
			detail.BlueprintID = bp.BlueprintTypeID
			recipeBPID = bp.BlueprintTypeID
		}
	}

	if recipeBPID > 0 {
		if rows, err := app.queries.ListSDEBlueprintMaterials(ctx, recipeBPID); err == nil {
			mats = rows
		}
		if rows, err := app.queries.ListSDEBlueprintSkills(ctx, recipeBPID); err == nil {
			skills = rows
		}
		if selfBP != nil && !selfBP.IsReaction {
			if rows, err := app.queries.ListSDEInventionFromBlueprint(ctx, recipeBPID); err == nil {
				invTo = rows
			}
			if rows, err := app.queries.ListSDEInventionToBlueprint(ctx, recipeBPID); err == nil {
				invFrom = rows
			}
			if len(invTo) > 0 || selfBP.InventionTimeSeconds > 0 {
				if rows, err := app.queries.ListSDEInventionMaterials(ctx, recipeBPID); err == nil {
					invMats = rows
				}
			}
		} else if prodBP != nil {
			if rows, err := app.queries.ListSDEInventionToBlueprint(ctx, recipeBPID); err == nil {
				invFrom = rows
			}
		}
	}

	if rows, err := app.queries.ListReprocessingOutputsForTypes(ctx, []int64{typeID}); err == nil && len(rows) > 0 {
		reprocRows = rows
	}

	// Planetary Industry lookup (pure in-memory, zero DB reads).
	piName, isPI := piplan.CommodityByTypeID[typeID]
	if !isPI {
		if _, ok := piplan.AllCommodities[t.Name]; ok {
			piName, isPI = t.Name, true
		}
	}

	// Gather all referenced type IDs for one name batch and one price batch.
	nameIDs := map[int64]bool{}
	priceIDs := map[int64]bool{}
	addName := func(id int64) {
		if id > 0 {
			nameIDs[id] = true
		}
	}
	addPrice := func(id int64) {
		if id > 0 {
			priceIDs[id] = true
		}
	}

	if selfBP != nil {
		addName(selfBP.ProductTypeID)
		addPrice(selfBP.ProductTypeID)
	}
	if prodRx != nil {
		addName(prodRx.BlueprintTypeID)
		addPrice(typeID)
	}
	if prodBP != nil {
		addName(prodBP.BlueprintTypeID)
		addPrice(typeID)
	}
	for _, m := range mats {
		addName(m.MaterialTypeID)
		addPrice(m.MaterialTypeID)
	}
	for _, sk := range skills {
		addName(sk.SkillTypeID)
	}
	for _, r := range invTo {
		addName(r.ProductTypeID)
	}
	for _, r := range invFrom {
		addName(r.BlueprintTypeID)
	}
	for _, m := range invMats {
		addName(m.MaterialTypeID)
		addPrice(m.MaterialTypeID)
	}
	for _, r := range reprocRows {
		addName(r.MaterialTypeID)
		addPrice(r.MaterialTypeID)
	}
	if isPI {
		if sc, ok := piplan.Schematics[piName]; ok {
			for inName := range sc.Inputs {
				if id := piplan.CommodityTypeIDs[inName]; id > 0 {
					addPrice(id)
				}
			}
		}
	}

	names := map[int64]string{}
	if len(nameIDs) > 0 {
		ids := make([]int64, 0, len(nameIDs))
		for id := range nameIDs {
			ids = append(ids, id)
		}
		if nrows, err := app.queries.ListSDETypeNamesByIDs(ctx, ids); err == nil {
			for _, n := range nrows {
				names[n.TypeID] = n.Name
			}
		}
	}

	prices := map[int64]module.AppraisedLine{}
	if len(priceIDs) > 0 {
		lines := make([]module.AppraisalLine, 0, len(priceIDs))
		for id := range priceIDs {
			lines = append(lines, module.AppraisalLine{TypeID: id, Quantity: 1})
		}
		if res, err := app.AppraiseLines(ctx, lines); err == nil {
			for _, l := range res.Lines {
				prices[l.TypeID] = l
			}
		}
	}

	buildMatRows := func(items []struct {
		id  int64
		qty int64
	}) ([]itemMaterialRow, string) {
		rows := make([]itemMaterialRow, 0, len(items))
		total := 0.0
		allPriced := len(items) > 0
		for _, it := range items {
			name := names[it.id]
			if name == "" {
				name = "Type " + strconv.FormatInt(it.id, 10)
			}
			r := itemMaterialRow{
				TypeID: it.id,
				Name:   name,
				Qty:    esi.FormatInt(it.qty),
			}
			if p, ok := prices[it.id]; ok && p.Priced && p.UnitPrice > 0 {
				lineVal := p.UnitPrice * float64(it.qty)
				r.UnitPrice = esi.FormatISK(p.UnitPrice)
				r.TotalPrice = esi.FormatISK(lineVal)
				total += lineVal
			} else {
				allPriced = false
			}
			rows = append(rows, r)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
		totalStr := ""
		if allPriced && total > 0 {
			totalStr = esi.FormatISK(total)
		}
		return rows, totalStr
	}

	// 3. Build Recipe view (Formula / Blueprint / Reaction Product / Manufacturing Product).
	if selfBP != nil || prodRx != nil || prodBP != nil {
		rv := &itemRecipeView{}
		matInputs := make([]struct {
			id  int64
			qty int64
		}, 0, len(mats))
		for _, m := range mats {
			matInputs = append(matInputs, struct {
				id  int64
				qty int64
			}{m.MaterialTypeID, m.Quantity})
		}
		rv.Materials, rv.MaterialsTotal = buildMatRows(matInputs)
		for _, sk := range skills {
			name := names[sk.SkillTypeID]
			if name == "" {
				name = "Skill " + strconv.FormatInt(sk.SkillTypeID, 10)
			}
			rv.Skills = append(rv.Skills, itemRecipeSkill{SkillID: sk.SkillTypeID, Name: name, Level: sk.Level})
		}
		for _, r := range invTo {
			if name := names[r.ProductTypeID]; name != "" {
				rv.InventsTo = append(rv.InventsTo, itemInventionRow{TypeID: r.ProductTypeID, Name: name, Runs: esi.FormatInt(r.Runs)})
			}
		}
		for _, r := range invFrom {
			if name := names[r.BlueprintTypeID]; name != "" {
				rv.InventedFrom = append(rv.InventedFrom, itemInventionRow{TypeID: r.BlueprintTypeID, Name: name, Runs: esi.FormatInt(r.Runs)})
			}
		}
		if len(invMats) > 0 {
			im := make([]struct {
				id  int64
				qty int64
			}, 0, len(invMats))
			for _, m := range invMats {
				im = append(im, struct {
					id  int64
					qty int64
				}{m.MaterialTypeID, m.Quantity})
			}
			rv.InventionMaterials, _ = buildMatRows(im)
		}

		switch {
		case selfBP != nil && selfBP.IsReaction:
			rv.Kind = "reaction_formula"
			rv.Heading = "Reaction formula"
			rv.IsPrimary = true
			rv.IsReaction = true
			rv.ProductID = selfBP.ProductTypeID
			rv.ProductName = names[selfBP.ProductTypeID]
			rv.ProductQty = esi.FormatInt(max(1, selfBP.ProductQuantity))
			if selfBP.ManufacturingTimeSeconds > 0 {
				rv.CycleTime = humanize.Duration(time.Duration(selfBP.ManufacturingTimeSeconds) * time.Second)
			}
			if selfBP.MaxProductionLimit > 0 {
				rv.MaxRuns = esi.FormatInt(selfBP.MaxProductionLimit)
			}
			if p, ok := prices[selfBP.ProductTypeID]; ok && p.Priced && p.UnitPrice > 0 {
				rv.OutputValue = esi.FormatISK(p.UnitPrice * float64(max(1, selfBP.ProductQuantity)))
			}
			if moduleCompiledIn("reactions") && selfBP.ProductTypeID > 0 {
				href := "/industry/reactions/plan/?target=" + idString(selfBP.ProductTypeID)
				rv.PlanHref, rv.PlanLabel = href, "Plan reaction"
				detail.ReactionPlanURL = href
			}

		case selfBP != nil:
			rv.Kind = "blueprint"
			rv.Heading = "Blueprint"
			rv.IsPrimary = true
			rv.ProductID = selfBP.ProductTypeID
			rv.ProductName = names[selfBP.ProductTypeID]
			rv.ProductQty = esi.FormatInt(max(1, selfBP.ProductQuantity))
			if selfBP.ManufacturingTimeSeconds > 0 {
				rv.CycleTime = humanize.Duration(time.Duration(selfBP.ManufacturingTimeSeconds) * time.Second)
				rv.Times = append(rv.Times, itemActivityTime{"Manufacture", rv.CycleTime})
			}
			if selfBP.ResearchMeTimeSeconds > 0 {
				rv.Times = append(rv.Times, itemActivityTime{"ME research", humanize.Duration(time.Duration(selfBP.ResearchMeTimeSeconds) * time.Second)})
			}
			if selfBP.ResearchTeTimeSeconds > 0 {
				rv.Times = append(rv.Times, itemActivityTime{"TE research", humanize.Duration(time.Duration(selfBP.ResearchTeTimeSeconds) * time.Second)})
			}
			if selfBP.CopyingTimeSeconds > 0 {
				rv.Times = append(rv.Times, itemActivityTime{"Copy", humanize.Duration(time.Duration(selfBP.CopyingTimeSeconds) * time.Second)})
			}
			if selfBP.InventionTimeSeconds > 0 {
				rv.Times = append(rv.Times, itemActivityTime{"Invention", humanize.Duration(time.Duration(selfBP.InventionTimeSeconds) * time.Second)})
			}
			if selfBP.MaxProductionLimit > 0 {
				rv.MaxRuns = esi.FormatInt(selfBP.MaxProductionLimit)
			}
			if p, ok := prices[selfBP.ProductTypeID]; ok && p.Priced && p.UnitPrice > 0 {
				rv.OutputValue = esi.FormatISK(p.UnitPrice * float64(max(1, selfBP.ProductQuantity)))
			}
			if moduleCompiledIn("buildplanner") && selfBP.ProductTypeID > 0 {
				href := "/planner/?product=" + idString(selfBP.ProductTypeID)
				rv.PlanHref, rv.PlanLabel = href, "Plan manufacturing"
				detail.BuildPlanURL = href
			}

		case prodRx != nil:
			rv.Kind = "reaction_product"
			rv.Heading = "Produced by reaction"
			rv.IsPrimary = true
			rv.IsReaction = true
			rv.FormulaID = prodRx.BlueprintTypeID
			rv.FormulaName = names[prodRx.BlueprintTypeID]
			rv.ProductQty = esi.FormatInt(max(1, prodRx.ProductQuantity))
			if prodRx.ManufacturingTimeSeconds > 0 {
				rv.CycleTime = humanize.Duration(time.Duration(prodRx.ManufacturingTimeSeconds) * time.Second)
			}
			if p, ok := prices[typeID]; ok && p.Priced && p.UnitPrice > 0 {
				rv.OutputValue = esi.FormatISK(p.UnitPrice * float64(max(1, prodRx.ProductQuantity)))
			}
			if moduleCompiledIn("reactions") {
				href := "/industry/reactions/plan/?target=" + idString(typeID)
				rv.PlanHref, rv.PlanLabel = href, "Plan reaction"
				detail.ReactionPlanURL = href
			}

		case prodBP != nil:
			rv.Kind = "manufacturing_product"
			rv.Heading = "Manufacturing"
			rv.IsPrimary = detail.Sheet == nil
			rv.FormulaID = prodBP.BlueprintTypeID
			rv.FormulaName = names[prodBP.BlueprintTypeID]
			rv.ProductQty = esi.FormatInt(max(1, prodBP.ProductQuantity))
			if prodBP.ManufacturingTimeSeconds > 0 {
				rv.CycleTime = humanize.Duration(time.Duration(prodBP.ManufacturingTimeSeconds) * time.Second)
			}
			if p, ok := prices[typeID]; ok && p.Priced && p.UnitPrice > 0 {
				rv.OutputValue = esi.FormatISK(p.UnitPrice * float64(max(1, prodBP.ProductQuantity)))
			}
			if moduleCompiledIn("buildplanner") {
				href := "/planner/?product=" + idString(typeID)
				rv.PlanHref, rv.PlanLabel = href, "Open in Build Planner"
				detail.BuildPlanURL = href
			}
		}
		detail.Recipe = rv
	}

	// 4. Reprocessing yields.
	if len(reprocRows) > 0 {
		items := make([]struct {
			id  int64
			qty int64
		}, 0, len(reprocRows))
		for _, r := range reprocRows {
			if r.Quantity > 0 {
				items = append(items, struct {
					id  int64
					qty int64
				}{r.MaterialTypeID, r.Quantity})
			}
		}
		if len(items) > 0 {
			outputs, total := buildMatRows(items)
			unit := "units"
			if portionSize == 1 {
				unit = "unit"
			}
			detail.Reprocess = &itemReprocessView{
				BatchSize:  esi.FormatInt(portionSize),
				BatchUnit:  unit,
				IsPrimary:  detail.Recipe == nil && !detail.IsShip,
				Outputs:    outputs,
				TotalValue: total,
			}
		}
	}

	// 5. Planetary Industry commodity details.
	if isPI {
		c := piplan.AllCommodities[piName]
		pv := &itemPIView{
			Tier:      string(c.Tier),
			TierLabel: piTierLabel(c.Tier),
		}
		if c.TaxValue > 0 {
			pv.TaxValue = esi.FormatISK(c.TaxValue)
		}
		if planets := piplan.RawSources[piName]; len(planets) > 0 {
			pv.Planets = append([]string(nil), planets...)
		}
		if sc, ok := piplan.Schematics[piName]; ok {
			pv.HasRecipe = true
			pv.Facility = string(sc.Facility) + " Industry Facility"
			pv.CycleTime = humanize.Duration(time.Duration(sc.CycleSec) * time.Second)
			pv.OutputQty = esi.FormatInt(sc.OutputQty)
			var inNames []string
			for inName := range sc.Inputs {
				inNames = append(inNames, inName)
			}
			sort.Strings(inNames)
			total := 0.0
			allPriced := len(inNames) > 0
			for _, inName := range inNames {
				id := piplan.CommodityTypeIDs[inName]
				qty := sc.Inputs[inName]
				row := itemMaterialRow{TypeID: id, Name: inName, Qty: esi.FormatInt(qty)}
				if p, ok := prices[id]; ok && p.Priced && p.UnitPrice > 0 {
					lineVal := p.UnitPrice * float64(qty)
					row.UnitPrice = esi.FormatISK(p.UnitPrice)
					row.TotalPrice = esi.FormatISK(lineVal)
					total += lineVal
				} else {
					allPriced = false
				}
				pv.Inputs = append(pv.Inputs, row)
			}
			if allPriced && total > 0 {
				pv.InputsTotal = esi.FormatISK(total)
			}
		}
		for outName, sc := range piplan.Schematics {
			if qty, ok := sc.Inputs[piName]; ok {
				outC := piplan.AllCommodities[outName]
				pv.UsedIn = append(pv.UsedIn, itemPIUseRow{
					TypeID:   piplan.CommodityTypeIDs[outName],
					Name:     outName,
					Tier:     string(outC.Tier),
					PerCycle: esi.FormatInt(qty),
				})
			}
		}
		sort.Slice(pv.UsedIn, func(i, j int) bool { return pv.UsedIn[i].Name < pv.UsedIn[j].Name })
		if c.Tier != piplan.TierRaw && moduleCompiledIn("piplanner") {
			href := "/industry/pi/?product=" + url.QueryEscape(piName)
			pv.PlanHref = href
			detail.PIPlanURL = href
		}
		detail.PI = pv
	}

	// 6. Split UsedIn into Reactions vs Manufacturing.
	if rows, uerr := app.queries.ListSDEBlueprintsUsingMaterial(ctx, typeID); uerr == nil {
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ProductTypeID)
		}
		uNames := map[int64]string{}
		if len(ids) > 0 {
			if nrows, nerr := app.queries.ListSDETypeNamesByIDs(ctx, ids); nerr == nil {
				for _, n := range nrows {
					uNames[n.TypeID] = n.Name
				}
			}
		}
		const maxUsed = 50
		for _, row := range rows {
			name := uNames[row.ProductTypeID]
			if name == "" {
				continue
			}
			entry := itemUsedInRow{
				ProductID:   row.ProductTypeID,
				ProductName: name,
				PerRun:      esi.FormatInt(row.MaterialQuantity),
			}
			if row.IsReaction {
				detail.UsedInReactions = append(detail.UsedInReactions, entry)
			} else if len(detail.UsedIn) < maxUsed {
				detail.UsedIn = append(detail.UsedIn, entry)
			} else {
				detail.UsedInMore = true
			}
		}
		if len(detail.UsedInReactions) > 0 && moduleCompiledIn("reactions") {
			detail.UsedInReactionsURL = "/industry/reactions/?uses=" + idString(typeID)
		}
	} else {
		logging.Errorf("items: list blueprints using %d: %v", typeID, uerr)
	}
}

func piTierLabel(t piplan.Tier) string {
	switch t {
	case piplan.TierRaw:
		return "Raw resource"
	case piplan.TierP1:
		return "Basic commodity"
	case piplan.TierP2:
		return "Refined commodity"
	case piplan.TierP3:
		return "Specialized commodity"
	case piplan.TierP4:
		return "Advanced commodity"
	default:
		return string(t)
	}
}

// itemPhysFact is one physical fact of a type: its label and value
// for a fact list, and Tag, the short form the item page header
// shows.
type itemPhysFact struct {
	Label, Value, Tag string
}

// itemPhysFacts lists a type's physical facts as the item page shows
// them: volume (not for blueprints), batch size, mass for hulls,
// structures, drones, deployables and starbases, and cargo capacity
// for anything but hulls and blueprints.
func itemPhysFacts(ph db.SdeTypePhysic, catID int64, isShip bool) []itemPhysFact {
	var out []itemPhysFact
	if ph.Volume > 0 && catID != 9 {
		v := formatItemVolume(ph.Volume)
		out = append(out, itemPhysFact{"Volume", v, v})
	}
	if ph.PortionSize > 1 {
		v := esi.FormatInt(ph.PortionSize)
		out = append(out, itemPhysFact{"Batch size", v, "Batch " + v})
	}
	if ph.Mass > 0 && (isShip || catID == 65 || catID == 18 || catID == 22 || catID == 23) {
		v := formatItemMass(ph.Mass)
		out = append(out, itemPhysFact{"Mass", v, v})
	}
	if ph.Capacity > 0 && !isShip && catID != 9 {
		v := formatItemVolume(ph.Capacity)
		out = append(out, itemPhysFact{"Cargo capacity", v, "Cargo " + v})
	}
	return out
}

func formatItemVolume(v float64) string {
	switch {
	case v >= 100:
		return esi.FormatInt(int64(math.Round(v))) + " m³"
	case v >= 1:
		return fmt.Sprintf("%s m³", strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64))
	default:
		return fmt.Sprintf("%s m³", strconv.FormatFloat(math.Round(v*10000)/10000, 'f', -1, 64))
	}
}

func formatItemMass(m float64) string {
	if m >= 1_000_000 {
		return fmt.Sprintf("%s t", esi.FormatInt(int64(math.Round(m/1000))))
	}
	return esi.FormatInt(int64(math.Round(m))) + " kg"
}
