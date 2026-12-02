package pricing

import (
	"math"
	"testing"
	"time"
)

// TestBlueprintPricingEngine pins EstimateCopyRuns (evidence ranking,
// same-ME/TE preference over pooled, linear 1.0 for drop_margin vs concave
// 0.65 for T1/T2 copies, <=2x upward cap, bracketed interpolation) and
// EstimateBlueprintFormula (researched BPO, T1 copy cap, T2 invention,
// liquid vs illiquid drop margin gate, unknown runs honest gap).
func TestBlueprintPricingEngine(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	oldAt := now.Add(-2 * time.Hour)
	midAt := now.Add(-1 * time.Hour)

	near := func(t *testing.T, label string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-4*math.Max(1, math.Abs(want)) {
			t.Errorf("%s = %.4f, want %.4f", label, got, want)
		}
	}

	t.Run("EstimateCopyRuns_SameMETEAndPooledFallback", func(t *testing.T) {
		rows := []BlueprintPriceRow{
			{Key: BlueprintKey{TypeID: 1001, IsCopy: true, Runs: 10, ME: 10, TE: 20}, Price: 2_000_000, Samples: 12, Evidence: EvidenceLikelySale, ComputedAt: midAt},
			{Key: BlueprintKey{TypeID: 1001, IsCopy: true, Runs: 10, ME: 0, TE: 0}, Price: 1_000_000, Samples: 9, Evidence: EvidenceLikelySale, ComputedAt: midAt},
			{Key: BlueprintKey{TypeID: 1001, IsCopy: true, Runs: 10, ME: -1, TE: -1}, Price: 1_500_000, Samples: 21, Evidence: EvidenceLikelySale, ComputedAt: midAt},
		}
		// ME 10/TE 20 matches same-ME/TE row (2M) with concave gamma=0.65.
		ip10, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1001, IsCopy: true, Runs: 5, ME: 10, TE: 20}, rows, BPClassT1BPO)
		if !ok {
			t.Fatal("expected ME 10/TE 20 estimate")
		}
		near(t, "ME10 scale down", ip10.Mark, 2_000_000*math.Pow(0.5, 0.65))
		if ip10.Evidence != EvidenceEstimate || ip10.Source != SourceBlueprintRunsEstimate || ip10.Note != "estimated from 10-run copies" {
			t.Errorf("unexpected metadata: %+v", ip10)
		}

		// ME 0/TE 0 matches same-ME/TE row (1M) rather than pooled (1.5M).
		ip0, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1001, IsCopy: true, Runs: 5, ME: 0, TE: 0}, rows, BPClassT1BPO)
		if !ok {
			t.Fatal("expected ME 0/TE 0 estimate")
		}
		near(t, "ME0 scale down", ip0.Mark, 1_000_000*math.Pow(0.5, 0.65))

		// Unseen ME 5/TE 10 falls back to pooled row (1.5M).
		ipPool, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1001, IsCopy: true, Runs: 5, ME: 5, TE: 10}, rows, BPClassT1BPO)
		if !ok {
			t.Fatal("expected pooled fallback estimate")
		}
		near(t, "pooled scale down", ipPool.Mark, 1_500_000*math.Pow(0.5, 0.65))
	})

	t.Run("EstimateCopyRuns_EvidenceRankAndGammaAndCaps", func(t *testing.T) {
		rows := []BlueprintPriceRow{
			// Strong likely_sale at 4 runs, weaker ask_only at 4 runs (different price) and 1 run.
			{Key: BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 1, ME: -1, TE: -1}, Price: 4_000_000, Samples: 10, Evidence: EvidenceLikelySale, ComputedAt: oldAt},
			{Key: BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 4, ME: -1, TE: -1}, Price: 8_500_000, Samples: 14, Evidence: EvidenceLikelySale, ComputedAt: midAt},
			{Key: BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 4, ME: -1, TE: -1}, Price: 12_000_000, Samples: 40, Evidence: EvidenceAskOnly, ComputedAt: now},
		}

		// Bracketed 3-run stays linear and uses older timestamp.
		br, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 3, ME: 2, TE: 4}, rows, BPClassT2Invented)
		if !ok {
			t.Fatal("expected bracketed interpolation")
		}
		near(t, "bracketed 3-run", br.Mark, 7_000_000)
		if !br.UpdatedAt.Equal(oldAt) || br.Note != "estimated from 1-run and 4-run copies" {
			t.Errorf("bracketed stamp/note = (%v, %q), want (%v, estimated from 1-run and 4-run copies)", br.UpdatedAt, br.Note, oldAt)
		}

		// Scale up 5 runs from 4-run likely_sale (8.5M, not 12M ask_only): concave 0.65 for T2, linear 1.0 for drop_margin.
		t2Up, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 5, ME: -1, TE: -1}, rows, BPClassT2Invented)
		if !ok {
			t.Fatal("expected T2 scale-up")
		}
		near(t, "T2 concave scale-up", t2Up.Mark, 8_500_000*math.Pow(5.0/4.0, 0.65))

		dropUp, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 5, ME: -1, TE: -1}, rows, BPClassDropMargin)
		if !ok {
			t.Fatal("expected drop linear scale-up")
		}
		near(t, "drop linear scale-up", dropUp.Mark, 8_500_000*5.0/4.0)

		// Exact 2x upward cap (8 runs from 4) allowed; >2x (9 runs) rejected.
		if _, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 8, ME: -1, TE: -1}, rows, BPClassT2Invented); !ok {
			t.Error("expected 8 runs (2x) to pass cap")
		}
		if _, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 9, ME: -1, TE: -1}, rows, BPClassT2Invented); ok {
			t.Error("expected 9 runs (>2x) to be rejected")
		}
		// Unknown runs (<= 0) rejected.
		if _, ok := EstimateCopyRuns(BlueprintKey{TypeID: 1002, IsCopy: true, Runs: 0, ME: 10, TE: 20}, rows, BPClassT1BPO); ok {
			t.Error("expected 0 runs to stay unpriced")
		}
	})

	t.Run("EstimateBlueprintFormula_AllClasses", func(t *testing.T) {
		// 1. Researched BPO (ME 10 / TE 20 -> rf = 1.0).
		bpoInp := BlueprintFormulaInput{
			TypeID:       2001,
			BPClass:      BPClassT1BPO,
			BPOPrice:     100_000_000,
			MaxRuns:      10,
			CopyTimeSec:  86400,
			ResMETimeSec: 21000,
			ResTETimeSec: 21000,
			EIV:          50_000_000,
			UpdatedAt:    now,
		}
		resBPO, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: false, ME: 10, TE: 20}, bpoInp)
		if !ok {
			t.Fatal("expected researched BPO formula price")
		}
		resDays := (256000.0 / 105.0 * 21000.0 * 2.0) / 86400.0 * 0.50
		wantRes := 1.15*100_000_000 + 10_000_000 + 400_000*resDays + 0.02*50_000_000
		near(t, "researched BPO ME10/TE20", resBPO.Mark, wantRes)
		if resBPO.Note != "estimated from BPO + research time" || resBPO.Evidence != EvidenceEstimate {
			t.Errorf("researched BPO metadata = %+v", resBPO)
		}
		// Unresearched (0/0) and non-market BPO (BPOPrice=0) must stay unpriced.
		if _, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: false, ME: 0, TE: 0}, bpoInp); ok {
			t.Error("unresearched BPO should not price through formula")
		}
		noMarketBPO := bpoInp
		noMarketBPO.BPOPrice = 0
		if _, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: false, ME: 10, TE: 20}, noMarketBPO); ok {
			t.Error("non-market researched BPO should stay unpriced")
		}

		// 2. T1 BPO-backed copy: ME 10 > ME 0; 0.75 cap applies only when BPO >= 50M.
		c10, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: true, Runs: 10, ME: 10, TE: 20}, bpoInp)
		c0, ok0 := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: true, Runs: 10, ME: 0, TE: 0}, bpoInp)
		if !ok || !ok0 {
			t.Fatal("expected T1 copy formula prices")
		}
		near(t, "ME0/ME10 ratio", c0.Mark/c10.Mark, 0.55)
		if c10.Note != "estimated from BPO + copy time" {
			t.Errorf("T1 copy note = %q", c10.Note)
		}
		// Cheap 100k NPC BPO is NOT capped at 0.75 * 100k.
		cheapInp := bpoInp
		cheapInp.BPOPrice = 100_000
		cheapCopy, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: true, Runs: 10, ME: 10, TE: 20}, cheapInp)
		if !ok || cheapCopy.Mark <= 0.75*cheapInp.BPOPrice {
			t.Errorf("cheap BPO copy = %v (ok=%v), should not cap below 50M BPO", cheapCopy.Mark, ok)
		}
		// Expensive 60M BPO with extreme copy time IS capped at 0.75 * 60M = 45M.
		capInp := bpoInp
		capInp.BPOPrice = 60_000_000
		capInp.CopyTimeSec = 86400 * 300
		capCopy, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: true, Runs: 10, ME: 10, TE: 20}, capInp)
		if !ok {
			t.Fatal("expected capped T1 copy")
		}
		near(t, "capped T1 copy", capCopy.Mark, 0.75*60_000_000)

		// 3. T2 invented BPC.
		t2Inp := BlueprintFormulaInput{
			TypeID:          2002,
			BPClass:         BPClassT2Invented,
			EIV:             20_000_000,
			InvExpectedCost: 1_500_000,
			InvBaseRuns:     1,
			UpdatedAt:       now,
		}
		t2Price, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2002, IsCopy: true, Runs: 4, ME: 2, TE: 4}, t2Inp)
		if !ok {
			t.Fatal("expected T2 invented BPC price")
		}
		near(t, "T2 invented 4-run", t2Price.Mark, (1_500_000+0.01*20_000_000)*math.Pow(4.0, 0.65))
		if t2Price.Note != "estimated from invention cost" {
			t.Errorf("T2 note = %q", t2Price.Note)
		}

		// 4. Drop / Faction BPC: liquid positive margin prices; illiquid or negative margin stays honest gap.
		dropLiq := BlueprintFormulaInput{
			TypeID:           2003,
			BPClass:          BPClassDropMargin,
			ProductNetMargin: 100_000_000,
			ProductLiquid:    true,
			UpdatedAt:        now,
		}
		dp, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2003, IsCopy: true, Runs: 3, ME: 0, TE: 0}, dropLiq)
		if !ok {
			t.Fatal("expected liquid drop BPC price")
		}
		near(t, "liquid drop 3-run", dp.Mark, 0.70*3*100_000_000)
		if dp.Note != "estimated from product build margin" {
			t.Errorf("drop note = %q", dp.Note)
		}
		dropIlliq := dropLiq
		dropIlliq.ProductLiquid = false
		if _, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2003, IsCopy: true, Runs: 3}, dropIlliq); ok {
			t.Error("illiquid drop BPC must stay unpriced")
		}
		dropNeg := dropLiq
		dropNeg.ProductNetMargin = -5_000_000
		if _, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2003, IsCopy: true, Runs: 3}, dropNeg); ok {
			t.Error("negative-margin drop BPC must stay unpriced")
		}

		// 5. Unknown runs copy stays honest gap even when formula inputs exist.
		if _, ok := EstimateBlueprintFormula(BlueprintKey{TypeID: 2001, IsCopy: true, Runs: 0, ME: 10, TE: 20}, bpoInp); ok {
			t.Error("unknown runs copy must stay unpriced")
		}
	})
}
