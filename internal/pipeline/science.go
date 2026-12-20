package pipeline

import (
	"fmt"
	"math"
	"math/big"
	"strconv"

	"evesynapse/internal/industryrules"
)

// ScienceSourceKind identifies what one invention attempt consumes from its
// selected origin. A blueprint origin consumes one source blueprint copy
// (BPC) per attempt; a relic origin consumes one ancient relic per attempt
// and has no copying path.
type ScienceSourceKind string

const (
	ScienceSourceBlueprint ScienceSourceKind = "blueprint"
	ScienceSourceRelic     ScienceSourceKind = "relic"
)

// ScienceSourceRunsPerAttempt is the number of licensed source blueprint runs
// consumed by one invention attempt. Invention consumes one source blueprint
// copy per attempt; copying that copy only needs one licensed run, not the
// source blueprint's full max_production_limit BPC.
const ScienceSourceRunsPerAttempt int64 = 1

// ScienceCopying describes copying an origin blueprint into the one-run
// source copies consumed by invention. SecondsPerRun is SDE copying time per
// licensed run. MaxRunsPerCopy is the source blueprint's stored
// max_production_limit; it is reported for planning and never multiplied into
// copying work or used to pool spare runs across physical lines.
type ScienceCopying struct {
	SecondsPerRun  int64
	MaxRunsPerCopy int64
}

// ScienceInput is the pure Step 6 calculation input. The adapter supplies SDE
// rows already resolved for the selected origin, decryptor, blueprint and
// materials; this function performs no I/O, clock or price lookups.
//
// SkillMultiplier is an explicit base assumption and is always present in the
// result. A value of 1 means no skill bonus. Materials are per-attempt SDE
// invention inputs and must not contain the decryptor, source copy or relic;
// those consumables are added by this calculation.
//
// LineRuns carries actual variable-sized GrossLine slots (for example a
// remainder split 80,80,80,80,10) and, when non-empty, replaces uniform
// RunsPerLine/Lines. The uniform fields remain unchanged for callers without
// variable slots.
type ScienceInput struct {
	Origin                     InventionOrigin
	Decryptor                  *Decryptor
	Materials                  []Ingredient
	SourceKind                 ScienceSourceKind
	SourceCopying              *ScienceCopying
	RunsPerLine                int64
	Lines                      int64
	LineRuns                   []int64
	SkillMultiplier            float64
	InventionSecondsPerAttempt int64
	// MaterialsUnavailable and TimeUnavailable explicitly mark partial SDE
	// data. They relax only the missing-material or missing-duration error;
	// no synthetic materials or time are invented, and the result is marked
	// Partial so the adapter can warn and suppress incomplete shopping.
	MaterialsUnavailable bool
	TimeUnavailable      bool
}

// ScienceLineBudget is the copy budget for one physical line. A spare run on
// one line's copy never satisfies another simultaneous line.
type ScienceLineBudget struct {
	Line        int64
	Runs        int64
	RunsPerCopy int64
	Copies      int64
	CopyRuns    int64
	SpareRuns   int64
}

// ScienceNeedKind identifies why a type is required by the invention plan.
type ScienceNeedKind string

const (
	ScienceNeedMaterial   ScienceNeedKind = "material"
	ScienceNeedDecryptor  ScienceNeedKind = "decryptor"
	ScienceNeedSourceCopy ScienceNeedKind = "source_copy"
	ScienceNeedRelic      ScienceNeedKind = "relic"
)

// ScienceNeed reports both the fractional expected consumption (for costing)
// and the whole suggested requirement (for purchases and the plan graph).
// Source blueprint copies are kind ScienceNeedSourceCopy and must not be
// treated as market-purchasable materials.
type ScienceNeed struct {
	TypeID           int64
	Kind             ScienceNeedKind
	PerAttempt       int64
	ExpectedQuantity float64
	Quantity         int64
}

// ScienceResult is an estimate, not a promise of copies or successes.
//
// When LineRuns is non-empty the result carries actual slot budgets in
// LineBudgets, and RunsPerLine, CopiesPerLine and SpareRunsPerLine are zero
// because no single uniform value exists. Lines is still the number of slots.
type ScienceResult struct {
	SourceKind         ScienceSourceKind
	OriginBlueprintID  int64
	ProductBlueprintID int64

	LineBudgets       []ScienceLineBudget
	LineRuns          []int64
	Lines             int64
	RunsPerLine       int64
	RunsPerCopy       int64
	CopiesPerLine     int64
	TotalCopies       int64
	TotalRequiredRuns int64
	TotalCopyRuns     int64
	SpareRunsPerLine  int64
	SpareRunsTotal    int64

	BaseProbability                float64
	DecryptorProbabilityMultiplier float64
	SkillMultiplier                float64
	Probability                    float64

	ExpectedAttempts  float64
	SuggestedAttempts int64
	ExpectedSuccesses float64

	MaterialEfficiency int64
	TimeEfficiency     int64

	Materials                    []Ingredient
	Needs                        []ScienceNeed
	DecryptorTypeID              int64
	DecryptorQuantity            int64
	SourceCopyTypeID             int64
	SourceCopyQuantity           int64
	RelicTypeID                  int64
	RelicQuantity                int64
	InventionSecondsPerAttempt   int64
	ExpectedInventionWorkSeconds float64
	InventionWorkSeconds         int64
	CopyingPlanned               bool
	CopyingSecondsPerRun         int64
	CopyingMaxRunsPerCopy        int64
	SourceRunsPerAttempt         int64
	ExpectedCopyingWorkSeconds   float64
	CopyingWorkSeconds           int64
	Partial                      bool
	MaterialsUnavailable         bool
	TimeUnavailable              bool
}

// PlanScience calculates per-physical-line copy budgets, capped probability,
// fractional expected and whole suggested attempts, all consumable needs
// (datacores, decryptor, source blueprint copies or relic), and base
// invention/copying work seconds using checked arithmetic.
//
// Required copies are summed across all slots and attempts are rounded once
// for the whole step; summing rounded attempts per slot would overcount.
// Probability and attempt ceilings use decimal rational arithmetic so exact
// divisions such as base 0.3 x 1.1 do not round up from floating-point error.
func PlanScience(in ScienceInput) (ScienceResult, error) {
	var out ScienceResult
	if in.Origin.BlueprintID <= 0 || in.Origin.ProductBlueprintID <= 0 {
		return ScienceResult{}, fmt.Errorf("invalid invention origin")
	}
	if in.SourceKind != ScienceSourceBlueprint && in.SourceKind != ScienceSourceRelic {
		return ScienceResult{}, fmt.Errorf("missing or invalid invention source kind")
	}
	variable := len(in.LineRuns) > 0
	if variable {
		if len(in.LineRuns) > MaxGrossLines {
			return ScienceResult{}, fmt.Errorf("invalid science line budget")
		}
		for _, runs := range in.LineRuns {
			if runs <= 0 {
				return ScienceResult{}, fmt.Errorf("invalid science line budget")
			}
		}
	} else if in.RunsPerLine <= 0 || in.Lines <= 0 || in.Lines > MaxGrossLines {
		return ScienceResult{}, fmt.Errorf("invalid science line budget")
	}
	if !validPositiveFloat(in.SkillMultiplier) {
		return ScienceResult{}, fmt.Errorf("missing or invalid explicit skill multiplier")
	}
	if in.InventionSecondsPerAttempt < 0 ||
		(in.InventionSecondsPerAttempt == 0 && !in.TimeUnavailable) {
		return ScienceResult{}, fmt.Errorf("missing or invalid invention time")
	}
	if len(in.Materials) == 0 && !in.MaterialsUnavailable {
		return ScienceResult{}, fmt.Errorf("missing invention materials")
	}
	if in.SourceKind == ScienceSourceRelic && in.SourceCopying != nil {
		return ScienceResult{}, fmt.Errorf("relic source cannot be copied")
	}
	if in.SourceKind == ScienceSourceBlueprint && in.SourceCopying != nil &&
		(in.SourceCopying.SecondsPerRun <= 0 || in.SourceCopying.MaxRunsPerCopy <= 0) {
		return ScienceResult{}, fmt.Errorf("invalid source copying assumptions")
	}
	if in.Decryptor != nil && in.Decryptor.TypeID <= 0 {
		return ScienceResult{}, fmt.Errorf("invalid decryptor")
	}

	seen := make(map[int64]bool, len(in.Materials)+1)
	for _, material := range in.Materials {
		if material.TypeID <= 0 || material.Quantity <= 0 || seen[material.TypeID] ||
			(in.Decryptor != nil && material.TypeID == in.Decryptor.TypeID) ||
			material.TypeID == in.Origin.BlueprintID {
			return ScienceResult{}, fmt.Errorf("invalid or duplicate invention material")
		}
		seen[material.TypeID] = true
	}

	decryptor := Decryptor{Probability: 1}
	if in.Decryptor != nil {
		decryptor = *in.Decryptor
	}

	// Reuse the industry rule for runs per copy, capped probability and
	// invented ME/TE. Per-slot copy counts and the whole-step attempt rounding
	// are calculated below.
	perLine, err := industryrules.EstimateInvention(industryrules.InventionInput{
		RequiredRuns:          1,
		RunsPerSuccess:        in.Origin.Runs,
		DecryptorRunDelta:     decryptor.RunsDelta,
		BaseProbability:       in.Origin.Probability,
		DecryptorProbability:  decryptor.Probability,
		ProbabilityMultiplier: in.SkillMultiplier,
		DecryptorMEDelta:      decryptor.MaterialDelta,
		DecryptorTEDelta:      decryptor.TimeDelta,
	})
	if err != nil {
		return ScienceResult{}, err
	}
	if perLine.MaterialEfficiency < 0 || perLine.MaterialEfficiency > 10 ||
		perLine.TimeEfficiency < 0 || perLine.TimeEfficiency > 20 {
		return ScienceResult{}, fmt.Errorf("invention efficiency out of range")
	}
	if !validPositiveFloat(perLine.Probability) || perLine.Probability > 1 {
		return ScienceResult{}, fmt.Errorf("invalid invention probability")
	}

	baseRat, ok := scienceDecimalRat(in.Origin.Probability)
	if !ok {
		return ScienceResult{}, fmt.Errorf("invalid invention probability")
	}
	decryptorRat, ok := scienceDecimalRat(decryptor.Probability)
	if !ok {
		return ScienceResult{}, fmt.Errorf("invalid invention probability")
	}
	skillRat, ok := scienceDecimalRat(in.SkillMultiplier)
	if !ok {
		return ScienceResult{}, fmt.Errorf("invalid invention probability")
	}
	probabilityRat := new(big.Rat).Mul(baseRat, decryptorRat)
	probabilityRat.Mul(probabilityRat, skillRat)
	if probabilityRat.Cmp(big.NewRat(1, 1)) > 0 {
		probabilityRat.SetInt64(1)
	}
	probability, ok := scienceRatFloat(probabilityRat)
	if !ok || !validPositiveFloat(probability) || probability > 1 {
		return ScienceResult{}, fmt.Errorf("invalid invention probability")
	}

	slotCount := len(in.LineRuns)
	if !variable {
		slotCount = int(in.Lines)
	}
	lineBudgets := make([]ScienceLineBudget, 0, slotCount)
	var totalCopies, totalRequiredRuns, totalCopyRuns, spareTotal int64
	for i := 0; i < slotCount; i++ {
		runs := in.RunsPerLine
		if variable {
			runs = in.LineRuns[i]
		}
		copies := runs / perLine.RunsPerCopy
		if runs%perLine.RunsPerCopy != 0 {
			copies++
		}
		copyRuns, ok := checkedMul(copies, perLine.RunsPerCopy)
		if !ok || copyRuns < runs {
			return ScienceResult{}, fmt.Errorf("science copy budget overflow")
		}
		spare := copyRuns - runs
		budget := ScienceLineBudget{
			Line:        int64(i + 1),
			Runs:        runs,
			RunsPerCopy: perLine.RunsPerCopy,
			Copies:      copies,
			CopyRuns:    copyRuns,
			SpareRuns:   spare,
		}
		lineBudgets = append(lineBudgets, budget)
		if totalCopies, err = checkedAdd(totalCopies, copies); err != nil {
			return ScienceResult{}, fmt.Errorf("science copies overflow")
		}
		if totalRequiredRuns, err = checkedAdd(totalRequiredRuns, runs); err != nil {
			return ScienceResult{}, fmt.Errorf("science runs overflow")
		}
		if totalCopyRuns, err = checkedAdd(totalCopyRuns, copyRuns); err != nil {
			return ScienceResult{}, fmt.Errorf("science copy runs overflow")
		}
		if spareTotal, err = checkedAdd(spareTotal, spare); err != nil {
			return ScienceResult{}, fmt.Errorf("science spare runs overflow")
		}
	}

	attemptRat := new(big.Rat).Quo(new(big.Rat).SetInt64(totalCopies), probabilityRat)
	expectedAttempts, ok := scienceRatFloat(attemptRat)
	if !ok || expectedAttempts >= float64(math.MaxInt64) {
		return ScienceResult{}, fmt.Errorf("invention attempts overflow")
	}
	suggested, ok := scienceCeilRat(attemptRat)
	if !ok || suggested <= 0 {
		return ScienceResult{}, fmt.Errorf("invention attempts overflow")
	}
	expectedSuccesses, ok := scienceRatFloat(new(big.Rat).Mul(
		new(big.Rat).SetInt64(suggested), probabilityRat))
	if !ok {
		return ScienceResult{}, fmt.Errorf("expected successes overflow")
	}

	out = ScienceResult{
		SourceKind:                     in.SourceKind,
		OriginBlueprintID:              in.Origin.BlueprintID,
		ProductBlueprintID:             in.Origin.ProductBlueprintID,
		LineBudgets:                    lineBudgets,
		Lines:                          int64(slotCount),
		RunsPerCopy:                    perLine.RunsPerCopy,
		TotalCopies:                    totalCopies,
		TotalRequiredRuns:              totalRequiredRuns,
		TotalCopyRuns:                  totalCopyRuns,
		SpareRunsTotal:                 spareTotal,
		BaseProbability:                in.Origin.Probability,
		DecryptorProbabilityMultiplier: decryptor.Probability,
		SkillMultiplier:                in.SkillMultiplier,
		Probability:                    probability,
		ExpectedAttempts:               expectedAttempts,
		SuggestedAttempts:              suggested,
		ExpectedSuccesses:              expectedSuccesses,
		MaterialEfficiency:             perLine.MaterialEfficiency,
		TimeEfficiency:                 perLine.TimeEfficiency,
		InventionSecondsPerAttempt:     in.InventionSecondsPerAttempt,
		Partial:                        in.MaterialsUnavailable || in.TimeUnavailable,
		MaterialsUnavailable:           in.MaterialsUnavailable,
		TimeUnavailable:                in.TimeUnavailable,
	}
	if variable {
		out.LineRuns = append([]int64(nil), in.LineRuns...)
	} else {
		out.RunsPerLine = in.RunsPerLine
		out.CopiesPerLine = lineBudgets[0].Copies
		out.SpareRunsPerLine = lineBudgets[0].SpareRuns
	}
	if in.Decryptor != nil {
		out.DecryptorTypeID = decryptor.TypeID
		out.DecryptorQuantity = suggested
	}
	if in.SourceKind == ScienceSourceBlueprint {
		out.SourceCopyTypeID = in.Origin.BlueprintID
		out.SourceCopyQuantity = suggested
		out.SourceRunsPerAttempt = ScienceSourceRunsPerAttempt
	} else {
		out.RelicTypeID = in.Origin.BlueprintID
		out.RelicQuantity = suggested
	}

	type scienceEntry struct {
		typeID     int64
		kind       ScienceNeedKind
		perAttempt int64
	}
	entries := make([]scienceEntry, 0, len(in.Materials)+2)
	for _, material := range in.Materials {
		entries = append(entries, scienceEntry{typeID: material.TypeID, kind: ScienceNeedMaterial, perAttempt: material.Quantity})
	}
	if in.Decryptor != nil {
		entries = append(entries, scienceEntry{typeID: decryptor.TypeID, kind: ScienceNeedDecryptor, perAttempt: 1})
	}
	if in.SourceKind == ScienceSourceBlueprint {
		entries = append(entries, scienceEntry{typeID: in.Origin.BlueprintID, kind: ScienceNeedSourceCopy, perAttempt: 1})
	} else {
		entries = append(entries, scienceEntry{typeID: in.Origin.BlueprintID, kind: ScienceNeedRelic, perAttempt: 1})
	}
	needs := make([]ScienceNeed, 0, len(entries))
	for _, entry := range entries {
		whole, ok := checkedMul(entry.perAttempt, suggested)
		if !ok {
			return ScienceResult{}, fmt.Errorf("science requirement overflow")
		}
		expectedRat := new(big.Rat).Mul(new(big.Rat).SetInt64(entry.perAttempt), attemptRat)
		expectedQuantity, ok := scienceRatFloat(expectedRat)
		if !ok {
			return ScienceResult{}, fmt.Errorf("expected requirement overflow")
		}
		needs = append(needs, ScienceNeed{
			TypeID: entry.typeID, Kind: entry.kind, PerAttempt: entry.perAttempt,
			ExpectedQuantity: expectedQuantity, Quantity: whole,
		})
		if entry.kind == ScienceNeedMaterial {
			out.Materials = append(out.Materials, Ingredient{TypeID: entry.typeID, Quantity: whole})
		}
	}
	out.Needs = needs

	expectedInventionSeconds, ok := scienceRatFloat(new(big.Rat).Mul(
		attemptRat, new(big.Rat).SetInt64(in.InventionSecondsPerAttempt)))
	if !ok {
		return ScienceResult{}, fmt.Errorf("invention work seconds overflow")
	}
	out.ExpectedInventionWorkSeconds = expectedInventionSeconds
	inventionSeconds, ok := checkedMul(suggested, in.InventionSecondsPerAttempt)
	if !ok {
		return ScienceResult{}, fmt.Errorf("invention work seconds overflow")
	}
	out.InventionWorkSeconds = inventionSeconds

	if in.SourceKind == ScienceSourceBlueprint && in.SourceCopying != nil {
		out.CopyingPlanned = true
		out.CopyingSecondsPerRun = in.SourceCopying.SecondsPerRun
		out.CopyingMaxRunsPerCopy = in.SourceCopying.MaxRunsPerCopy
		// Copying work follows the licensed source runs actually consumed by
		// each attempt (one-run source BPCs), not the full max-runs BPC.
		expectedSourceRuns := new(big.Rat).Mul(attemptRat, new(big.Rat).SetInt64(out.SourceRunsPerAttempt))
		expectedCopying, ok := scienceRatFloat(new(big.Rat).Mul(
			expectedSourceRuns, new(big.Rat).SetInt64(in.SourceCopying.SecondsPerRun)))
		if !ok {
			return ScienceResult{}, fmt.Errorf("copying work seconds overflow")
		}
		out.ExpectedCopyingWorkSeconds = expectedCopying
		wholeSourceRuns, ok := checkedMul(out.SourceCopyQuantity, out.SourceRunsPerAttempt)
		if !ok {
			return ScienceResult{}, fmt.Errorf("copying work seconds overflow")
		}
		copyingSeconds, ok := checkedMul(wholeSourceRuns, in.SourceCopying.SecondsPerRun)
		if !ok {
			return ScienceResult{}, fmt.Errorf("copying work seconds overflow")
		}
		out.CopyingWorkSeconds = copyingSeconds
	}
	return out, nil
}

func validPositiveFloat(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func scienceDecimalRat(v float64) (*big.Rat, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return nil, false
	}
	text := strconv.FormatFloat(v, 'f', -1, 64)
	rat, ok := new(big.Rat).SetString(text)
	if !ok || rat.Sign() <= 0 {
		return nil, false
	}
	return rat, true
}

func scienceRatFloat(rat *big.Rat) (float64, bool) {
	if rat == nil {
		return 0, false
	}
	v, _ := rat.Float64()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func scienceCeilRat(rat *big.Rat) (int64, bool) {
	if rat == nil || rat.Sign() <= 0 {
		return 0, false
	}
	numerator := new(big.Int).Set(rat.Num())
	denominator := new(big.Int).Set(rat.Denom())
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(numerator, denominator, remainder)
	if remainder.Sign() > 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return 0, false
	}
	return quotient.Int64(), true
}
