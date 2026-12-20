package pipeline

import (
	"fmt"
	"sort"
	"time"
)

// ProductionConversionSource attributes converted or retained incoming units
// to one selected ESI industry job.
type ProductionConversionSource struct {
	JobID    int64
	Quantity int64
}

// ProductionHolding is one resulting incoming holding after a single
// non-recursive conversion pass. Converted outputs carry the conversion
// category and the jobs whose predicted output was consumed. Raw remainders
// and lots kept because a switch is off or data/yield is invalid remain
// unconverted with their job identity. OwnerKind/OwnerID are preserved when
// the caller supplied them on the ProductionLot.
type ProductionHolding struct {
	OwnerKind  string
	OwnerID    int64
	TypeID     int64
	LocationID int64
	Quantity   int64
	Converted  bool
	Category   ReprocessingCategory
	SourceJobs []ProductionConversionSource
}

// ProductionConversionRecord explains what happened to one compatible
// owner/site/type incoming pool. One record is emitted for each positive
// incoming pool that has a stored catalog rule, whether converted, disabled
// or retained as invalid/zero yield.
type ProductionConversionRecord struct {
	OwnerKind        string
	OwnerID          int64
	LocationID       int64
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
	Sources          []ProductionConversionSource
	Outputs          []Ingredient
}

// ProductionConversionResult contains the resulting incoming holdings and the
// pooled explanations.
type ProductionConversionResult struct {
	Holdings []ProductionHolding
	Records  []ProductionConversionRecord
}

// Incoming lots without known ownership still pool with other unknown-owner
// lots at the same site and type. Known owners are preserved and never pooled
// together. This sentinel is internal to the ConvertStock adapter and is
// mapped back to unknown ownership on the returned incoming result.
const (
	incomingPoolOwnerKind = "incoming"
	incomingPoolOwnerID   = int64(1)
)

func incomingOwnerFor(lot ProductionLot) (string, int64, error) {
	if lot.OwnerID < 0 || (lot.OwnerKind != "" && lot.OwnerID <= 0) {
		return "", 0, fmt.Errorf("invalid production owner for job %d", lot.JobID)
	}
	if lot.OwnerKind == "" && lot.OwnerID == 0 {
		return incomingPoolOwnerKind, incomingPoolOwnerID, nil
	}
	return lot.OwnerKind, lot.OwnerID, nil
}

func productionOwnerFromPool(ownerKind string, ownerID int64) (string, int64) {
	if ownerKind == incomingPoolOwnerKind && ownerID == incomingPoolOwnerID {
		return "", 0
	}
	return ownerKind, ownerID
}

func productionSourcesFromStock(sources []StockConversionSource) []ProductionConversionSource {
	if len(sources) == 0 {
		return nil
	}
	out := make([]ProductionConversionSource, 0, len(sources))
	for _, source := range sources {
		if source.Quantity > 0 {
			out = append(out, ProductionConversionSource{JobID: source.LotID, Quantity: source.Quantity})
		}
	}
	return out
}

// ConvertProduction performs one non-recursive reprocessing pass over
// incoming production lots. Compatible lots are pooled by owner (when known),
// destination site and type before complete portions and yield rounding, so
// twenty one-unit jobs and one twenty-unit lot produce the same quantities.
// Job IDs provide provenance and duplicate detection only. The adapter reuses
// ConvertStock for the actual conversion, retaining raw remainders, disabled
// switches, invalid rules/yields and zero yields intact and never converting
// outputs recursively.
func ConvertProduction(lots []ProductionLot, catalog ReprocessingCatalog, settings ReprocessingSettings) (ProductionConversionResult, error) {
	if len(lots) == 0 {
		return ProductionConversionResult{}, nil
	}
	seen := make(map[int64]bool, len(lots))
	stockLots := make([]StockLot, 0, len(lots))
	for i, lot := range lots {
		if lot.JobID <= 0 || lot.Lot.TypeID <= 0 || lot.Lot.Quantity < 0 || lot.Lot.LocationID <= 0 ||
			(lot.Lot.Kind != 0 && lot.Lot.Kind != Production) {
			return ProductionConversionResult{}, fmt.Errorf("invalid production lot %d", i)
		}
		if seen[lot.JobID] {
			return ProductionConversionResult{}, fmt.Errorf("duplicate production job %d", lot.JobID)
		}
		seen[lot.JobID] = true
		ownerKind, ownerID, err := incomingOwnerFor(lot)
		if err != nil {
			return ProductionConversionResult{}, err
		}
		if lot.Lot.Quantity == 0 {
			continue
		}
		stockLots = append(stockLots, StockLot{
			LotID: lot.JobID, OwnerKind: ownerKind, OwnerID: ownerID,
			SiteID: lot.Lot.LocationID, TypeID: lot.Lot.TypeID, Quantity: lot.Lot.Quantity,
		})
	}
	// ConvertStock preserves input order inside each pooled group. Sorting by
	// job ID keeps multi-job provenance deterministic and stable.
	sort.SliceStable(stockLots, func(i, j int) bool { return stockLots[i].LotID < stockLots[j].LotID })

	converted, err := ConvertStock(stockLots, catalog, settings)
	if err != nil {
		return ProductionConversionResult{}, err
	}
	var result ProductionConversionResult
	for _, record := range converted.Records {
		ownerKind, ownerID := productionOwnerFromPool(record.OwnerKind, record.OwnerID)
		result.Records = append(result.Records, ProductionConversionRecord{
			OwnerKind: ownerKind, OwnerID: ownerID,
			LocationID: record.SiteID, InputTypeID: record.InputTypeID,
			Category: record.Category, PortionSize: record.PortionSize,
			InputQuantity: record.InputQuantity, Portions: record.Portions,
			Remainder: record.Remainder, YieldNumerator: record.YieldNumerator,
			YieldDenominator: record.YieldDenominator, Converted: record.Converted,
			Reason: record.Reason, Sources: productionSourcesFromStock(record.Sources),
			Outputs: append([]Ingredient(nil), record.Outputs...),
		})
	}
	for _, holding := range converted.Holdings {
		if holding.Quantity <= 0 {
			continue
		}
		ownerKind, ownerID := productionOwnerFromPool(holding.OwnerKind, holding.OwnerID)
		result.Holdings = append(result.Holdings, ProductionHolding{
			OwnerKind: ownerKind, OwnerID: ownerID,
			TypeID: holding.TypeID, LocationID: holding.SiteID,
			Quantity: holding.Quantity, Converted: holding.Converted,
			Category: holding.Category, SourceJobs: productionSourcesFromStock(holding.SourceLots),
		})
	}
	return result, nil
}

// SupplyLot is one physical or incoming quantity available to net
// calculation after optional instant conversion. Kind keeps physical hangar
// stock distinct from incoming production while LocationID preserves the site
// used for local/remote allocation and shipping. Converted outputs and raw
// remainders retain their originating stock lots or ESI job IDs.
type SupplyLot struct {
	TypeID     int64
	LocationID int64
	Kind       SupplyKind
	Quantity   int64
	Converted  bool
	Category   ReprocessingCategory

	// Physical hangar stock grouping/provenance.
	OwnerKind  string
	OwnerID    int64
	SiteID     int64
	HangarID   int64
	DivisionID int64
	SourceLots []StockConversionSource

	// Incoming production provenance.
	SourceJobs []ProductionConversionSource
	// Incoming production job evidence and expected completion time.
	Evidence []SupplyEvidence
	ETA      time.Time
}

// SupplyEvidence describes the ESI industry job that contributed an incoming
// supply lot. It is attached after conversion by AttachSupplyEvidence.
type SupplyEvidence struct {
	JobID       int64
	InstallerID int64
	Status      string
	EndDate     time.Time
}

// SupplyConversionResult contains converted physical and incoming supply as
// two distinct sets of SupplyLots plus the underlying explanation records.
// Stock and incoming quantities are never pooled together.
type SupplyConversionResult struct {
	Lots       []SupplyLot
	Stock      StockConversionResult
	Production ProductionConversionResult
}

// ConvertSupply applies one non-recursive conversion pass to physical stock
// and incoming production independently. It preserves physical owner/site/
// hangar/division grouping for stock and compatible owner/site/type pooling
// with per-job provenance for incoming output. Disabling the relevant global
// switch leaves raw supply untouched.
func ConvertSupply(stock []StockLot, incoming []ProductionLot, catalog ReprocessingCatalog, settings ReprocessingSettings) (SupplyConversionResult, error) {
	stockResult, err := ConvertStock(stock, catalog, settings)
	if err != nil {
		return SupplyConversionResult{}, err
	}
	productionResult, err := ConvertProduction(incoming, catalog, settings)
	if err != nil {
		return SupplyConversionResult{}, err
	}
	var result SupplyConversionResult
	result.Stock = stockResult
	result.Production = productionResult
	for _, holding := range stockResult.Holdings {
		if holding.Quantity <= 0 {
			continue
		}
		result.Lots = append(result.Lots, SupplyLot{
			TypeID: holding.TypeID, LocationID: holding.SiteID, Kind: Hangar, Quantity: holding.Quantity,
			Converted: holding.Converted, Category: holding.Category,
			OwnerKind: holding.OwnerKind, OwnerID: holding.OwnerID, SiteID: holding.SiteID,
			HangarID: holding.HangarID, DivisionID: holding.DivisionID,
			SourceLots: append([]StockConversionSource(nil), holding.SourceLots...),
		})
	}
	for _, holding := range productionResult.Holdings {
		if holding.Quantity <= 0 {
			continue
		}
		result.Lots = append(result.Lots, SupplyLot{
			TypeID: holding.TypeID, LocationID: holding.LocationID, Kind: Production,
			Quantity: holding.Quantity, Converted: holding.Converted, Category: holding.Category,
			OwnerKind: holding.OwnerKind, OwnerID: holding.OwnerID,
			SourceJobs: append([]ProductionConversionSource(nil), holding.SourceJobs...),
		})
	}
	return result, nil
}

// AttachSupplyEvidence attaches job evidence to incoming conversion lots.
// Evidence follows SourceJobs ordered by job ID; jobs in byJob that did not
// contribute to a lot are ignored. ETA is the latest contributing EndDate.
func AttachSupplyEvidence(lots []SupplyLot, byJob map[int64]SupplyEvidence) {
	for i := range lots {
		lot := &lots[i]
		if len(lot.SourceJobs) == 0 {
			continue
		}
		jobIDs := make([]int64, 0, len(lot.SourceJobs))
		seen := make(map[int64]bool, len(lot.SourceJobs))
		for _, source := range lot.SourceJobs {
			if seen[source.JobID] {
				continue
			}
			seen[source.JobID] = true
			jobIDs = append(jobIDs, source.JobID)
		}
		sort.Slice(jobIDs, func(a, b int) bool { return jobIDs[a] < jobIDs[b] })
		lot.Evidence = nil
		lot.ETA = time.Time{}
		for _, jobID := range jobIDs {
			evidence, ok := byJob[jobID]
			if !ok {
				continue
			}
			lot.Evidence = append(lot.Evidence, evidence)
			if evidence.EndDate.After(lot.ETA) {
				lot.ETA = evidence.EndDate
			}
		}
	}
}
