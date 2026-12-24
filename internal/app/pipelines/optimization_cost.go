package pipelines

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pipeline"
)

// loadOptimizationCost preloads every fact needed to evaluate the displayed
// gross Cost of candidate layouts in one batch. The returned evaluator is
// purely in-memory and must not touch the database. A layout's cost uses the
// same material pricing rules, destination courier rates, compressed gas
// mapping, expected science consumption, invention facility fee and
// manufacturing/reaction installation fees as the displayed Plan Cost.
//
// layouts should include the current graph and the fully expanded graph so
// facilities, recipes, adjusted prices and names cover every candidate. Any
// makeable item's product is also priced as a bought alternative even when no
// supplied layout buys it, so a candidate that switches an intermediate to Buy
// still has a Jita/Mark/courier quote. The map is type ID to display name for
// every type referenced by the layouts and their alternatives.
func loadOptimizationCost(ctx context.Context, tx pgx.Tx, userID int64, store pipeline.Store, layouts []pipeline.Layout) (func(pipeline.Layout) (float64, string), map[int64]string, error) {
	merged := pipeline.Layout{}
	nameIDs := map[int64]bool{}
	quoteIDs := map[int64]bool{}
	sourceCopies := map[int64]bool{}
	hasInvention := false
	addName := func(id int64) {
		if id > 0 {
			nameIDs[id] = true
		}
	}

	for _, layout := range layouts {
		for _, step := range layout.Steps {
			// Graph coverage can contain zero-quantity placeholders when
			// manufacturing everything would exceed the plan's line cap.
			// Include those facilities and recipes in the fee preload too.
			if step.Runs == 0 {
				step.Runs = 1
			}
			merged.Steps = append(merged.Steps, step)
		}
		merged.Edges = append(merged.Edges, layout.Edges...)
		merged.Science = append(merged.Science, layout.Science...)
		for _, req := range layout.Science {
			if pipeline.InventionOperationEligible(req) {
				hasInvention = true
			}
			addName(req.ProductID)
			addName(req.OriginID)
			addName(req.DecryptorID)
			if !req.Relic && req.OriginID > 0 {
				sourceCopies[req.OriginID] = true
			}
		}
	}
	for _, layout := range layouts {
		for _, step := range layout.Steps {
			addName(step.ProductID)
			addName(step.OriginID)
			addName(step.DecryptorID)
			// Every makeable product is a potential Buy alternative for a
			// candidate graph, even if none of the preloaded layouts buys it.
			if step.ProductID > 0 && !sourceCopies[step.ProductID] {
				quoteIDs[step.ProductID] = true
			}
			if step.Unrefined != nil {
				addName(step.Unrefined.Pair.ProductID)
				addName(step.Unrefined.Pair.RawProductID)
				if step.Unrefined.Pair.ProductID > 0 && !sourceCopies[step.Unrefined.Pair.ProductID] {
					quoteIDs[step.Unrefined.Pair.ProductID] = true
				}
				if step.Unrefined.Pair.RawProductID > 0 && !sourceCopies[step.Unrefined.Pair.RawProductID] {
					quoteIDs[step.Unrefined.Pair.RawProductID] = true
				}
			}
		}
		for _, edge := range layout.Edges {
			addName(edge.ProductID)
			if edge.ProductID <= 0 || sourceCopies[edge.ProductID] {
				continue
			}
			quoteIDs[edge.ProductID] = true
		}
		for _, req := range layout.Science {
			if req.DecryptorID > 0 {
				quoteIDs[req.DecryptorID] = true
			}
			for _, material := range req.Materials {
				addName(material.TypeID)
				if material.TypeID <= 0 || isSourceBlueprintCopy(req, material.TypeID) {
					continue
				}
				quoteIDs[material.TypeID] = true
			}
		}
	}

	var invention *profitInvention
	var inventionID int64
	if hasInvention {
		facility, err := industryfac.SelectInventionFacility(ctx, tx, userID)
		if err != nil {
			return nil, nil, err
		}
		invention = newProfitInvention(facility)
		inventionID = invention.ID
	}
	pricing, err := loadMaterialPricing(ctx, tx, store, userID, inventionID)
	if err != nil {
		return nil, nil, err
	}
	for normal, compressed := range pricing.settings.Compressed {
		if quoteIDs[normal] && compressed > 0 {
			quoteIDs[compressed] = true
			addName(compressed)
		}
	}
	for id := range quoteIDs {
		addName(id)
	}

	typeNames, volumes, err := loadScienceTypeInfo(ctx, tx, sortedScienceIDs(nameIDs))
	if err != nil {
		return nil, nil, err
	}
	sellIDs, buyIDs, estimatedIDs := pricing.quoteNeeds(quoteIDs)
	fetchSet := map[int64]bool{}
	for _, id := range sellIDs {
		fetchSet[id] = true
	}
	for _, id := range buyIDs {
		fetchSet[id] = true
	}
	buys := make(map[int64]scienceQuote)
	quotes, err := loadScienceQuotes(ctx, tx, sortedScienceIDs(fetchSet), buys)
	if err != nil {
		return nil, nil, err
	}
	pricing.names = typeNames
	pricing.volumes = volumes
	pricing.buy = buys
	pricing.sell = quotes
	if len(estimatedIDs) > 0 {
		marks, _, err := loadForgeMarkQuotes(ctx, tx, estimatedIDs, time.Now().UTC())
		if err != nil {
			return nil, nil, err
		}
		pricing.estimated = marks
	}

	data, err := loadProfitDataWithInvention(ctx, tx, userID, merged, invention, pricing)
	if err != nil {
		return nil, nil, err
	}
	data.pricing = pricing
	data.invention = invention
	for id, name := range typeNames {
		if name != "" {
			data.names[id] = name
		}
	}
	evaluate := func(layout pipeline.Layout) (float64, string) {
		return calculateProfitCost(layout, data)
	}
	return evaluate, data.names, nil
}
