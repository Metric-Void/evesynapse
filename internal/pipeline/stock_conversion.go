package pipeline

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
)

// ReprocessingCategory is the reprocessing family selected from stored market
// group ancestry. It matches the Reprowatcher families without using names.
type ReprocessingCategory string

const (
	ReprocessingOre   ReprocessingCategory = "ore"
	ReprocessingIce   ReprocessingCategory = "ice"
	ReprocessingMoon  ReprocessingCategory = "moon"
	ReprocessingScrap ReprocessingCategory = "scrap"
	ReprocessingGas   ReprocessingCategory = "gas"
)

// Market group IDs mirror reprowatcher's catalog ancestry. Processed Moon
// Materials contains the unrefined reaction intermediates; other items in
// that group without stored reprocessing rows are not eligible.
const (
	reprocessingGroupOres  int64 = 54
	reprocessingGroupIce   int64 = 1855
	reprocessingGroupMoon  int64 = 2395
	reprocessingGroupGas   int64 = 2814
	reprocessingGroupScrap int64 = 500

	compressedGasYieldNumerator   int64 = 95
	compressedGasYieldDenominator int64 = 100
)

// ReprocessingRule is the stored SDE classification and per-portion output
// recipe for one eligible reprocessing input type. Invalid is non-empty when
// stored rows are present but unusable; callers retain the raw stock then.
type ReprocessingRule struct {
	TypeID      int64
	Category    ReprocessingCategory
	PortionSize int64
	Outputs     []Ingredient
	Invalid     string
}

// ReprocessingCatalog maps input type IDs to their stored SDE rules. Absence
// means the type is not an eligible reprocessing input.
type ReprocessingCatalog map[int64]ReprocessingRule

// StockLot is one authorized holding at a single owner, site and selected
// hangar branch or corporation division. LotID is retained in conversion
// traces; it does not need to be an ESI item ID.
type StockLot struct {
	LotID      int64
	OwnerKind  string
	OwnerID    int64
	SiteID     int64
	HangarID   int64
	DivisionID int64
	TypeID     int64
	Quantity   int64
}

// StockConversionSource attributes converted or retained raw units to one
// source lot.
type StockConversionSource struct {
	LotID    int64
	Quantity int64
}

// StockHolding is one resulting holding after a single non-recursive pass.
// Converted outputs carry the conversion category and consumed raw lots.
// Raw remainders and stock kept because a switch is off or data/yield is
// invalid remain unconverted with their source lot identity.
type StockHolding struct {
	TypeID     int64
	OwnerKind  string
	OwnerID    int64
	SiteID     int64
	HangarID   int64
	DivisionID int64
	Quantity   int64
	Converted  bool
	Category   ReprocessingCategory
	SourceLots []StockConversionSource
}

// StockConversionRecord explains what happened to one owner/site/hangar or
// division/type group. One record is emitted for each group that has a stored
// catalog rule, whether converted, disabled or retained as invalid/zero yield.
type StockConversionRecord struct {
	OwnerKind        string
	OwnerID          int64
	SiteID           int64
	HangarID         int64
	DivisionID       int64
	InputTypeID      int64
	Category         ReprocessingCategory
	PortionSize      int64
	InputQuantity    int64
	Portions         int64
	Remainder        int64
	YieldNumerator   int64
	YieldDenominator int64
	Converted        bool
	Reason           string
	Sources          []StockConversionSource
	Outputs          []Ingredient
}

// StockConversionResult contains the resulting holdings and the per-group
// explanations. Holdings preserve separate source traces and locations.
type StockConversionResult struct {
	Holdings []StockHolding
	Records  []StockConversionRecord
}

// LoadReprocessingCatalog reads stored SDE market-group ancestry, type physics
// and reprocessing output rows for the requested type IDs in fixed batches.
// It performs no live stock or ESI access and chooses no route defaults.
func LoadReprocessingCatalog(ctx context.Context, tx pgx.Tx, typeIDs []int64) (ReprocessingCatalog, error) {
	seen := make(map[int64]bool, len(typeIDs))
	ids := make([]int64, 0, len(typeIDs))
	for _, id := range typeIDs {
		if id <= 0 {
			return nil, fmt.Errorf("invalid reprocessing type ID")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make(ReprocessingCatalog)
	if len(ids) == 0 {
		return out, nil
	}

	parents := make(map[int64]int64)
	rows, err := tx.Query(ctx, `SELECT market_group_id,COALESCE(parent_group_id,0)
		FROM sde_market_groups ORDER BY market_group_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, parent int64
		if err := rows.Scan(&id, &parent); err != nil {
			rows.Close()
			return nil, err
		}
		parents[id] = parent
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	type typeMeta struct {
		published, marketGroupID, portionSize int64
	}
	meta := make(map[int64]typeMeta, len(ids))
	rows, err = tx.Query(ctx, `SELECT t.type_id,COALESCE(t.published,0),COALESCE(t.market_group_id,0),COALESCE(p.portion_size,0)
		FROM sde_types t LEFT JOIN sde_type_physics p ON p.type_id=t.type_id
		WHERE t.type_id=ANY($1::bigint[]) ORDER BY t.type_id`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var m typeMeta
		if err := rows.Scan(&id, &m.published, &m.marketGroupID, &m.portionSize); err != nil {
			rows.Close()
			return nil, err
		}
		meta[id] = m
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	reprocessed := make(map[int64][]Ingredient, len(ids))
	rows, err = tx.Query(ctx, `SELECT type_id,material_type_id,quantity FROM sde_reprocessing
		WHERE type_id=ANY($1::bigint[]) ORDER BY type_id,material_type_id`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var item Ingredient
		if err := rows.Scan(&id, &item.TypeID, &item.Quantity); err != nil {
			rows.Close()
			return nil, err
		}
		reprocessed[id] = append(reprocessed[id], item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for _, id := range ids {
		m, ok := meta[id]
		if !ok || m.published != 1 {
			continue
		}
		category := classifyStockMarketGroup(m.marketGroupID, parents)
		if category == "" {
			continue
		}
		outputs := reprocessed[id]
		if len(outputs) == 0 {
			continue
		}
		rule := ReprocessingRule{
			TypeID:      id,
			Category:    category,
			PortionSize: m.portionSize,
			Outputs:     append([]Ingredient(nil), outputs...),
		}
		if m.portionSize <= 0 {
			rule.Invalid = "missing or invalid portion size"
		} else {
			seenOutput := make(map[int64]bool, len(outputs))
			for _, output := range outputs {
				if output.TypeID <= 0 || output.Quantity <= 0 {
					rule.Invalid = "invalid reprocessing output"
					break
				}
				if seenOutput[output.TypeID] {
					rule.Invalid = "duplicate reprocessing output"
					break
				}
				seenOutput[output.TypeID] = true
			}
		}
		out[id] = rule
	}
	return out, nil
}

func classifyStockMarketGroup(groupID int64, parents map[int64]int64) ReprocessingCategory {
	if groupID <= 0 {
		return ""
	}
	seen := make(map[int64]bool)
	for id := groupID; id != 0; id = parents[id] {
		if seen[id] {
			return ""
		}
		seen[id] = true
		switch id {
		case reprocessingGroupOres:
			return ReprocessingOre
		case reprocessingGroupIce:
			return ReprocessingIce
		case reprocessingGroupMoon:
			return ReprocessingMoon
		case reprocessingGroupGas:
			return ReprocessingGas
		case reprocessingGroupScrap:
			return ReprocessingScrap
		}
	}
	return ""
}

func stockGroupKeyFor(lot StockLot) struct {
	ownerKind                                     string
	ownerID, siteID, hangarID, divisionID, typeID int64
} {
	return struct {
		ownerKind                                     string
		ownerID, siteID, hangarID, divisionID, typeID int64
	}{lot.OwnerKind, lot.OwnerID, lot.SiteID, lot.HangarID, lot.DivisionID, lot.TypeID}
}

func validateStockRule(rule ReprocessingRule) error {
	switch rule.Category {
	case ReprocessingOre, ReprocessingIce, ReprocessingMoon, ReprocessingScrap, ReprocessingGas:
	default:
		return fmt.Errorf("invalid category")
	}
	if rule.PortionSize <= 0 {
		return fmt.Errorf("invalid portion size")
	}
	if len(rule.Outputs) == 0 {
		return fmt.Errorf("missing outputs")
	}
	seen := make(map[int64]bool, len(rule.Outputs))
	for _, output := range rule.Outputs {
		if output.TypeID <= 0 || output.Quantity <= 0 {
			return fmt.Errorf("invalid output %d", output.TypeID)
		}
		if seen[output.TypeID] {
			return fmt.Errorf("duplicate output %d", output.TypeID)
		}
		seen[output.TypeID] = true
	}
	return nil
}

func stockSwitchEnabled(category ReprocessingCategory, settings ReprocessingSettings) bool {
	switch category {
	case ReprocessingOre:
		return settings.Ores
	case ReprocessingIce:
		return settings.Ice
	case ReprocessingMoon:
		return settings.MoonOres
	case ReprocessingScrap:
		return settings.UnrefinedReactions
	case ReprocessingGas:
		return settings.CompressedGas
	}
	return false
}

func stockCategoryYield(category ReprocessingCategory, settings ReprocessingSettings) (int64, int64, error) {
	switch category {
	case ReprocessingOre, ReprocessingIce, ReprocessingMoon:
		return yieldFraction(settings.OreYield)
	case ReprocessingScrap:
		return yieldFraction(settings.ScrapYield)
	case ReprocessingGas:
		return compressedGasYieldNumerator, compressedGasYieldDenominator, nil
	}
	return 0, 0, fmt.Errorf("invalid category")
}

func stockSourcesFor(lots []StockLot) []StockConversionSource {
	out := make([]StockConversionSource, 0, len(lots))
	for _, lot := range lots {
		if lot.Quantity > 0 {
			out = append(out, StockConversionSource{LotID: lot.LotID, Quantity: lot.Quantity})
		}
	}
	return out
}

func retainedStockHoldings(lots []StockLot) []StockHolding {
	out := make([]StockHolding, 0, len(lots))
	for _, lot := range lots {
		if lot.Quantity == 0 {
			continue
		}
		out = append(out, StockHolding{
			TypeID: lot.TypeID, OwnerKind: lot.OwnerKind, OwnerID: lot.OwnerID,
			SiteID: lot.SiteID, HangarID: lot.HangarID, DivisionID: lot.DivisionID,
			Quantity: lot.Quantity, SourceLots: []StockConversionSource{{LotID: lot.LotID, Quantity: lot.Quantity}},
		})
	}
	return out
}

// ConvertStock performs one non-recursive reprocessing pass over hangar lots.
// Lots are grouped by owner, site, selected hangar or division, and type.
// Converted outputs are never fed back into another conversion. Raw
// remainders, disabled switches, invalid rules/yields and zero yields all keep
// the affected raw units intact with traceable source lots.
func ConvertStock(lots []StockLot, catalog ReprocessingCatalog, settings ReprocessingSettings) (StockConversionResult, error) {
	var result StockConversionResult
	for i, lot := range lots {
		if lot.TypeID <= 0 || lot.Quantity < 0 || lot.LotID < 0 || lot.OwnerID <= 0 ||
			lot.SiteID <= 0 || lot.HangarID < 0 || lot.DivisionID < 0 {
			return StockConversionResult{}, fmt.Errorf("invalid stock lot %d", i)
		}
	}

	type group struct {
		lots  []StockLot
		total int64
	}
	groups := make(map[struct {
		ownerKind                                     string
		ownerID, siteID, hangarID, divisionID, typeID int64
	}]*group)
	for _, lot := range lots {
		if lot.Quantity == 0 {
			continue
		}
		key := stockGroupKeyFor(lot)
		g := groups[key]
		if g == nil {
			g = &group{}
			groups[key] = g
		}
		if lot.Quantity > math.MaxInt64-g.total {
			return StockConversionResult{}, fmt.Errorf("stock quantity overflow for type %d", lot.TypeID)
		}
		g.total += lot.Quantity
		g.lots = append(g.lots, lot)
	}
	keys := make([]struct {
		ownerKind                                     string
		ownerID, siteID, hangarID, divisionID, typeID int64
	}, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.ownerKind != b.ownerKind {
			return a.ownerKind < b.ownerKind
		}
		if a.ownerID != b.ownerID {
			return a.ownerID < b.ownerID
		}
		if a.siteID != b.siteID {
			return a.siteID < b.siteID
		}
		if a.hangarID != b.hangarID {
			return a.hangarID < b.hangarID
		}
		if a.divisionID != b.divisionID {
			return a.divisionID < b.divisionID
		}
		return a.typeID < b.typeID
	})

	for _, key := range keys {
		g := groups[key]
		// Group processing, source traces and retained remainders must not
		// depend on the caller's lot slice order. LotID is the stable source
		// trace identity; quantity breaks ties between duplicate LotID rows.
		sort.SliceStable(g.lots, func(i, j int) bool {
			if g.lots[i].LotID != g.lots[j].LotID {
				return g.lots[i].LotID < g.lots[j].LotID
			}
			return g.lots[i].Quantity < g.lots[j].Quantity
		})
		rule, ok := catalog[key.typeID]
		if !ok {
			result.Holdings = append(result.Holdings, retainedStockHoldings(g.lots)...)
			continue
		}
		record := StockConversionRecord{
			OwnerKind: key.ownerKind, OwnerID: key.ownerID, SiteID: key.siteID,
			HangarID: key.hangarID, DivisionID: key.divisionID, InputTypeID: key.typeID,
			Category: rule.Category, PortionSize: rule.PortionSize,
			InputQuantity: g.total, Remainder: g.total, Sources: stockSourcesFor(g.lots),
		}
		invalidReason := rule.Invalid
		if invalidReason == "" && rule.TypeID != 0 && rule.TypeID != key.typeID {
			invalidReason = "mismatched rule type"
		}
		if invalidReason == "" {
			if err := validateStockRule(rule); err != nil {
				invalidReason = err.Error()
			}
		}
		if invalidReason != "" {
			record.Reason = "invalid conversion data: " + invalidReason
			result.Records = append(result.Records, record)
			result.Holdings = append(result.Holdings, retainedStockHoldings(g.lots)...)
			continue
		}
		if !stockSwitchEnabled(rule.Category, settings) {
			record.Reason = "switch disabled"
			result.Records = append(result.Records, record)
			result.Holdings = append(result.Holdings, retainedStockHoldings(g.lots)...)
			continue
		}
		num, den, err := stockCategoryYield(rule.Category, settings)
		if err != nil {
			record.Reason = "invalid yield"
			result.Records = append(result.Records, record)
			result.Holdings = append(result.Holdings, retainedStockHoldings(g.lots)...)
			continue
		}
		record.YieldNumerator, record.YieldDenominator = num, den
		if num == 0 {
			record.Reason = "zero yield"
			result.Records = append(result.Records, record)
			result.Holdings = append(result.Holdings, retainedStockHoldings(g.lots)...)
			continue
		}
		portions := g.total / rule.PortionSize
		if portions == 0 {
			record.Reason = "no complete portions"
			result.Records = append(result.Records, record)
			result.Holdings = append(result.Holdings, retainedStockHoldings(g.lots)...)
			continue
		}
		outputs, remainder, err := Convert(Conversion{
			InputType: key.typeID, PortionSize: rule.PortionSize, Outputs: rule.Outputs,
		}, g.total, num, den)
		if err != nil {
			return StockConversionResult{}, err
		}
		if remainder != g.total%rule.PortionSize {
			return StockConversionResult{}, fmt.Errorf("stock conversion remainder mismatch for type %d", key.typeID)
		}
		hasOutput := false
		for _, output := range outputs {
			if output.Quantity > 0 {
				hasOutput = true
				break
			}
		}
		if !hasOutput {
			record.Reason = "no yielded output"
			result.Records = append(result.Records, record)
			result.Holdings = append(result.Holdings, retainedStockHoldings(g.lots)...)
			continue
		}

		consumedRaw := portions * rule.PortionSize
		remainingConsume := consumedRaw
		consumed := make([]StockConversionSource, 0, len(g.lots))
		var remainderHoldings []StockHolding
		for _, lot := range g.lots {
			used := min(lot.Quantity, remainingConsume)
			if used > 0 {
				consumed = append(consumed, StockConversionSource{LotID: lot.LotID, Quantity: used})
				remainingConsume -= used
			}
			leftover := lot.Quantity - used
			if leftover > 0 {
				remainderHoldings = append(remainderHoldings, StockHolding{
					TypeID: lot.TypeID, OwnerKind: lot.OwnerKind, OwnerID: lot.OwnerID,
					SiteID: lot.SiteID, HangarID: lot.HangarID, DivisionID: lot.DivisionID,
					Quantity: leftover, SourceLots: []StockConversionSource{{LotID: lot.LotID, Quantity: leftover}},
				})
			}
		}
		if remainingConsume != 0 {
			return StockConversionResult{}, fmt.Errorf("stock conversion source mismatch for type %d", key.typeID)
		}
		record.Portions = portions
		record.Remainder = remainder
		record.Converted = true
		record.Sources = consumed
		record.Outputs = outputs
		result.Records = append(result.Records, record)
		result.Holdings = append(result.Holdings, remainderHoldings...)
		for _, output := range outputs {
			if output.Quantity <= 0 {
				continue
			}
			result.Holdings = append(result.Holdings, StockHolding{
				TypeID: output.TypeID, OwnerKind: key.ownerKind, OwnerID: key.ownerID,
				SiteID: key.siteID, HangarID: key.hangarID, DivisionID: key.divisionID,
				Quantity: output.Quantity, Converted: true, Category: rule.Category,
				SourceLots: append([]StockConversionSource(nil), consumed...),
			})
		}
	}
	return result, nil
}
