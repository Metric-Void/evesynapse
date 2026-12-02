package pricing

import (
	"fmt"
	"math"
	"time"
)

// bpCumRes is EVE Online's cumulative research time multiplier table for
// levels 0..10 (ME 0..10, and TE/2 in 0..10).
var bpCumRes = [11]float64{
	0, 105, 250, 595, 1414, 3360, 8000, 19000, 45255, 107700, 256000,
}

// EvidenceRank orders evidence levels from strongest (1) to weakest (5).
// Unknown or empty values rank last (6).
func EvidenceRank(evidence string) int {
	switch evidence {
	case EvidenceOrderBook:
		return 1
	case EvidenceConfirmedSale:
		return 2
	case EvidenceLikelySale:
		return 3
	case EvidenceAskOnly:
		return 4
	case EvidenceEstimate:
		return 5
	default:
		return 6
	}
}

// WeakestEvidence returns the weaker of two evidence levels (or the
// non-empty one when only one is set).
func WeakestEvidence(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if EvidenceRank(b) > EvidenceRank(a) {
		return b
	}
	return a
}

// IsStrongDealEvidence reports whether an evidence rank is strong enough
// for a contract to carry the "Deal" badge and appear in the default
// Deals filter (order book, confirmed sale, likely sale, or abyssal lines
// alone).
func IsStrongDealEvidence(evidence string) bool {
	switch evidence {
	case EvidenceOrderBook, EvidenceConfirmedSale, EvidenceLikelySale, DealEvidenceAbyssal:
		return true
	default:
		return false
	}
}

// BlueprintEvidenceNote formats the plain-English provenance note for a
// stored blueprint median row.
func BlueprintEvidenceNote(evidence string, samples int) string {
	if samples <= 0 {
		return ""
	}
	switch evidence {
	case EvidenceConfirmedSale:
		if samples == 1 {
			return "from 1 recorded sale"
		}
		return fmt.Sprintf("from %d recorded sales", samples)
	case EvidenceLikelySale:
		if samples == 1 {
			return "from 1 likely sale"
		}
		return fmt.Sprintf("from %d likely sales", samples)
	case EvidenceAskOnly:
		if samples == 1 {
			return "from 1 contract ask"
		}
		return fmt.Sprintf("from %d contract asks", samples)
	default:
		return ""
	}
}

// BlueprintRowToItemPrice converts a stored market_blueprint_prices row
// into a canonical ItemPrice.
func BlueprintRowToItemPrice(row BlueprintPriceRow) ItemPrice {
	return ItemPrice{
		TypeID:     row.Key.TypeID,
		Sell:       row.Price,
		Mark:       row.Price,
		FlowAlpha:  0.5,
		Confidence: ConfidenceFallback,
		Source:     SourceBlueprintMedian,
		Evidence:   row.Evidence,
		Samples:    row.Samples,
		Note:       BlueprintEvidenceNote(row.Evidence, row.Samples),
		UpdatedAt:  row.ComputedAt.UTC(),
	}
}

// EstimateCopyRuns prices a blueprint copy whose run count has no exact
// or pooled stored median from other stored run medians of the same type:
//   - Prefers stronger evidence (confirmed_sale / likely_sale) before ask_only.
//   - Matches same (ME, TE) anchors first when key.ME >= 0 && key.TE >= 0,
//     else falls back to pooled (ME == -1, TE == -1) rows (or all rows when
//     no pooled rows exist).
//   - Bracketed (lower and higher runs exist): straight-line interpolation;
//     UpdatedAt is the older stamp.
//   - Single-sided scaling: linear (gamma = 1.0) for drop_margin copies,
//     concave (gamma = 0.65) for T1/T2 copies. Scaling up is capped at
//     runs <= 2 * refRuns; scaling down is always allowed.
//   - Unknown runs (<= 0) never price.
func EstimateCopyRuns(key BlueprintKey, rows []BlueprintPriceRow, bpClass string) (ItemPrice, bool) {
	if !key.IsCopy || key.Runs <= 0 || len(rows) == 0 {
		return ItemPrice{}, false
	}
	gamma := 0.65
	if bpClass == BPClassDropMargin {
		gamma = 1.0
	}

	var strong, all []BlueprintPriceRow
	for _, r := range rows {
		if r.Key.TypeID != key.TypeID || !r.Key.IsCopy || r.Key.Runs <= 0 || r.Price <= 0 {
			continue
		}
		all = append(all, r)
		if r.Evidence == EvidenceConfirmedSale || r.Evidence == EvidenceLikelySale {
			strong = append(strong, r)
		}
	}
	if len(all) == 0 {
		return ItemPrice{}, false
	}

	tryPool := func(pool []BlueprintPriceRow) (ItemPrice, bool) {
		if len(pool) == 0 {
			return ItemPrice{}, false
		}
		if key.ME >= 0 && key.TE >= 0 {
			var exact []BlueprintPriceRow
			for _, r := range pool {
				if r.Key.ME == key.ME && r.Key.TE == key.TE {
					exact = append(exact, r)
				}
			}
			if len(exact) > 0 {
				if ip, ok := estimateCopyRunsSubset(key, exact, gamma); ok {
					return ip, true
				}
			}
		}
		var pooled []BlueprintPriceRow
		for _, r := range pool {
			if r.Key.ME == -1 && r.Key.TE == -1 {
				pooled = append(pooled, r)
			}
		}
		if len(pooled) > 0 {
			return estimateCopyRunsSubset(key, pooled, gamma)
		}
		return estimateCopyRunsSubset(key, pool, gamma)
	}

	if len(strong) > 0 {
		if ip, ok := tryPool(strong); ok {
			return ip, true
		}
	}
	if len(all) != len(strong) {
		return tryPool(all)
	}
	return ItemPrice{}, false
}

func estimateCopyRunsSubset(key BlueprintKey, rows []BlueprintPriceRow, gamma float64) (ItemPrice, bool) {
	// Pick the single strongest row per run count so duplicate ME/TE rows
	// in fallback pools resolve deterministically.
	bestByRun := make(map[int32]BlueprintPriceRow, len(rows))
	for _, r := range rows {
		if r.Key.Runs == key.Runs {
			continue
		}
		cur, exists := bestByRun[r.Key.Runs]
		if !exists || betterBlueprintAnchor(r, cur) {
			bestByRun[r.Key.Runs] = r
		}
	}

	var lower, higher *BlueprintPriceRow
	for _, r := range bestByRun {
		rCopy := r
		if r.Key.Runs < key.Runs && (lower == nil || r.Key.Runs > lower.Key.Runs) {
			lower = &rCopy
		}
		if r.Key.Runs > key.Runs && (higher == nil || r.Key.Runs < higher.Key.Runs) {
			higher = &rCopy
		}
	}

	var price float64
	var asOf time.Time
	var note string
	switch {
	case lower != nil && higher != nil:
		t := float64(key.Runs-lower.Key.Runs) / float64(higher.Key.Runs-lower.Key.Runs)
		price = lower.Price + (higher.Price-lower.Price)*t
		asOf = lower.ComputedAt
		if higher.ComputedAt.Before(asOf) {
			asOf = higher.ComputedAt
		}
		note = fmt.Sprintf("estimated from %d-run and %d-run copies", lower.Key.Runs, higher.Key.Runs)
	case lower != nil:
		if int64(key.Runs) > 2*int64(lower.Key.Runs) {
			return ItemPrice{}, false
		}
		price = lower.Price * math.Pow(float64(key.Runs)/float64(lower.Key.Runs), gamma)
		asOf = lower.ComputedAt
		note = fmt.Sprintf("estimated from %d-run copies", lower.Key.Runs)
	case higher != nil:
		price = higher.Price * math.Pow(float64(key.Runs)/float64(higher.Key.Runs), gamma)
		asOf = higher.ComputedAt
		note = fmt.Sprintf("estimated from %d-run copies", higher.Key.Runs)
	default:
		return ItemPrice{}, false
	}
	if price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return ItemPrice{}, false
	}
	return ItemPrice{
		TypeID:     key.TypeID,
		Sell:       price,
		Mark:       price,
		FlowAlpha:  0.5,
		Confidence: ConfidenceFallback,
		Source:     SourceBlueprintRunsEstimate,
		Evidence:   EvidenceEstimate,
		Note:       note,
		UpdatedAt:  asOf.UTC(),
	}, true
}

func betterBlueprintAnchor(a, b BlueprintPriceRow) bool {
	ra, rb := EvidenceRank(a.Evidence), EvidenceRank(b.Evidence)
	if ra != rb {
		return ra < rb
	}
	if a.Samples != b.Samples {
		return a.Samples > b.Samples
	}
	return a.ComputedAt.After(b.ComputedAt)
}

// EstimateBlueprintFormula evaluates the calibrated formula fallback for
// an unseen blueprint variant using its precomputed blueprint_formula_inputs
// row. It sits strictly below stored contract medians and copy runs scaling,
// carries EvidenceEstimate, and returns false (honest gap) for unknown runs,
// non-market researched BPOs, illiquid or negative-margin drops, and
// ineligible blueprints.
func EstimateBlueprintFormula(key BlueprintKey, inp BlueprintFormulaInput) (ItemPrice, bool) {
	if key.TypeID <= 0 || (inp.TypeID > 0 && inp.TypeID != key.TypeID) {
		return ItemPrice{}, false
	}
	var price float64
	var note string

	if !key.IsCopy {
		// Researched BPO: requires ME > 0 or TE > 0 and an observable market BPO.
		if key.ME <= 0 && key.TE <= 0 {
			return ItemPrice{}, false
		}
		if inp.BPOPrice <= 0 {
			return ItemPrice{}, false
		}
		me := clampInt(int(key.ME), 0, 10)
		teStep := clampInt(int(key.TE), 0, 20) / 2
		rf := (bpCumRes[me] + bpCumRes[teStep]) / 512000.0
		resDays := (bpCumRes[me]/105.0*float64(max(inp.ResMETimeSec, 0)) +
			bpCumRes[teStep]/105.0*float64(max(inp.ResTETimeSec, 0))) / 86400.0 * 0.50
		eiv := max(inp.EIV, 0.0)
		price = 1.15*inp.BPOPrice + 10_000_000.0*math.Sqrt(rf) + 400_000.0*resDays + 0.02*eiv*rf
		note = "estimated from BPO + research time"
	} else {
		// Copy with unknown runs stays an honest gap.
		if key.Runs <= 0 {
			return ItemPrice{}, false
		}
		switch inp.BPClass {
		case BPClassT1BPO:
			if inp.BPOPrice <= 0 {
				return ItemPrice{}, false
			}
			runs := float64(key.Runs)
			maxRuns := float64(max(inp.MaxRuns, int32(1)))
			copyDays := (runs * float64(max(inp.CopyTimeSec, 0))) / 86400.0
			eivTot := runs * max(inp.EIV, 0.0)
			var eivTerm float64
			if eivTot <= 5e8 {
				eivTerm = 0.004 * eivTot
			} else {
				eivTerm = 0.004 * 5e8 * math.Pow(eivTot/5e8, 0.55)
			}
			frac := math.Pow(runs/maxRuns, 0.65)
			me := clampInt(int(key.ME), 0, 10)
			meMult := 0.55 + 0.045*float64(me)
			raw := (150_000.0 + 400_000.0*math.Pow(copyDays, 0.75) + eivTerm + 0.002*inp.BPOPrice*frac) * meMult
			price = raw
			if inp.BPOPrice >= 50_000_000.0 && price > 0.75*inp.BPOPrice {
				price = 0.75 * inp.BPOPrice
			}
			note = "estimated from BPO + copy time"
		case BPClassT2Invented:
			if inp.InvExpectedCost <= 0 {
				return ItemPrice{}, false
			}
			baseRuns := float64(max(inp.InvBaseRuns, int32(1)))
			price = (inp.InvExpectedCost + 0.01*max(inp.EIV, 0.0)) * math.Pow(float64(key.Runs)/baseRuns, 0.65)
			note = "estimated from invention cost"
		case BPClassDropMargin:
			if !inp.ProductLiquid || inp.ProductNetMargin <= 0 {
				return ItemPrice{}, false
			}
			price = 0.70 * float64(key.Runs) * inp.ProductNetMargin
			note = "estimated from product build margin"
		default:
			return ItemPrice{}, false
		}
	}

	if price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return ItemPrice{}, false
	}
	return ItemPrice{
		TypeID:     key.TypeID,
		Sell:       price,
		Mark:       price,
		FlowAlpha:  0.5,
		Confidence: ConfidenceFallback,
		Source:     SourceBlueprintFormula,
		Evidence:   EvidenceEstimate,
		Note:       note,
		UpdatedAt:  inp.UpdatedAt.UTC(),
	}, true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
