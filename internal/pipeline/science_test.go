package pipeline

import (
	"math"
	"testing"
)

var (
	testJaguarOrigin = InventionOrigin{BlueprintID: 691, ProductBlueprintID: 11401, Runs: 1, Probability: .30}
	testTenguIntact  = InventionOrigin{BlueprintID: 30752, ProductBlueprintID: 29985, Runs: 20, Probability: .26}
	testTenguMalf    = InventionOrigin{BlueprintID: 30753, ProductBlueprintID: 29985, Runs: 10, Probability: .21}
	testTenguWrecked = InventionOrigin{BlueprintID: 30754, ProductBlueprintID: 29985, Runs: 3, Probability: .14}
	testAccelerant   = &Decryptor{TypeID: 34201, Name: "Accelerant Decryptor", Probability: 1.2, MaterialDelta: 2, TimeDelta: 10, RunsDelta: 1}
)

func testJaguarMaterials() []Ingredient {
	return []Ingredient{{TypeID: 20172, Quantity: 2}, {TypeID: 20424, Quantity: 2}}
}

func testTenguMaterials() []Ingredient {
	return []Ingredient{{TypeID: 20412, Quantity: 3}, {TypeID: 20424, Quantity: 3}}
}

func approx(t *testing.T, name string, got, want float64) {
	t.Helper()
	tolerance := 1e-6 * math.Max(1, math.Abs(want))
	if math.Abs(got-want) > tolerance {
		t.Fatalf("%s = %.9f, want %.9f", name, got, want)
	}
}

func TestPlanScienceFixtureCases(t *testing.T) {
	type testCase struct {
		name               string
		origin             InventionOrigin
		decryptor          *Decryptor
		materials          []Ingredient
		sourceKind         ScienceSourceKind
		runsPerLine, lines int64
		runsPerCopy        int64
		probability        float64
		copies             int64
		expectedAttempts   float64
		suggested          int64
		expectedSuccesses  float64
		datacoreEach       int64
		decryptorQuantity  int64
		relicQuantity      int64
		sourceCopyQuantity int64
		inventionSeconds   int64
	}
	cases := []testCase{
		{"Jaguar base 1x1", testJaguarOrigin, nil, testJaguarMaterials(), ScienceSourceBlueprint, 1, 1, 1, .30, 1, 3.333333, 4, 1.20, 8, 0, 0, 4, 63900},
		{"Jaguar base 1x2", testJaguarOrigin, nil, testJaguarMaterials(), ScienceSourceBlueprint, 1, 2, 1, .30, 2, 6.666667, 7, 2.10, 14, 0, 0, 7, 63900},
		{"Jaguar base 2x1", testJaguarOrigin, nil, testJaguarMaterials(), ScienceSourceBlueprint, 2, 1, 1, .30, 2, 6.666667, 7, 2.10, 14, 0, 0, 7, 63900},
		{"Jaguar Accelerant 1x1", testJaguarOrigin, testAccelerant, testJaguarMaterials(), ScienceSourceBlueprint, 1, 1, 2, .36, 1, 2.777778, 3, 1.08, 6, 3, 0, 3, 63900},
		{"Jaguar Accelerant 1x2", testJaguarOrigin, testAccelerant, testJaguarMaterials(), ScienceSourceBlueprint, 1, 2, 2, .36, 2, 5.555556, 6, 2.16, 12, 6, 0, 6, 63900},
		{"Jaguar Accelerant 2x1", testJaguarOrigin, testAccelerant, testJaguarMaterials(), ScienceSourceBlueprint, 2, 1, 2, .36, 1, 2.777778, 3, 1.08, 6, 3, 0, 3, 63900},
		{"Jaguar Accelerant 2x2", testJaguarOrigin, testAccelerant, testJaguarMaterials(), ScienceSourceBlueprint, 2, 2, 2, .36, 2, 5.555556, 6, 2.16, 12, 6, 0, 6, 63900},
		{"Jaguar Accelerant 1x4", testJaguarOrigin, testAccelerant, testJaguarMaterials(), ScienceSourceBlueprint, 1, 4, 2, .36, 4, 11.111111, 12, 4.32, 24, 12, 0, 12, 63900},
		{"Tengu Intact 1x1", testTenguIntact, nil, testTenguMaterials(), ScienceSourceRelic, 1, 1, 20, .26, 1, 3.846154, 4, 1.04, 12, 0, 4, 0, 3600},
		{"Tengu Intact 1x2", testTenguIntact, nil, testTenguMaterials(), ScienceSourceRelic, 1, 2, 20, .26, 2, 7.692308, 8, 2.08, 24, 0, 8, 0, 3600},
		{"Tengu Intact 2x2", testTenguIntact, nil, testTenguMaterials(), ScienceSourceRelic, 2, 2, 20, .26, 2, 7.692308, 8, 2.08, 24, 0, 8, 0, 3600},
		{"Tengu Malfunctioning 1x1", testTenguMalf, nil, testTenguMaterials(), ScienceSourceRelic, 1, 1, 10, .21, 1, 4.761905, 5, 1.05, 15, 0, 5, 0, 3600},
		{"Tengu Wrecked 1x1", testTenguWrecked, nil, testTenguMaterials(), ScienceSourceRelic, 1, 1, 3, .14, 1, 7.142857, 8, 1.12, 24, 0, 8, 0, 3600},
		{"Tengu Wrecked 1x2", testTenguWrecked, nil, testTenguMaterials(), ScienceSourceRelic, 1, 2, 3, .14, 2, 14.285714, 15, 2.10, 45, 0, 15, 0, 3600},
		{"Tengu Wrecked Accelerant 1x2", testTenguWrecked, testAccelerant, testTenguMaterials(), ScienceSourceRelic, 1, 2, 4, .168, 2, 11.904762, 12, 2.016, 36, 12, 12, 0, 3600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PlanScience(ScienceInput{
				Origin: tc.origin, Decryptor: tc.decryptor, Materials: tc.materials,
				SourceKind: tc.sourceKind, RunsPerLine: tc.runsPerLine, Lines: tc.lines,
				SkillMultiplier: 1, InventionSecondsPerAttempt: tc.inventionSeconds,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.RunsPerCopy != tc.runsPerCopy || got.TotalCopies != tc.copies ||
				got.SuggestedAttempts != tc.suggested {
				t.Fatalf("copy budget/attempts = runsPerCopy %d copies %d suggested %d, want %d/%d/%d",
					got.RunsPerCopy, got.TotalCopies, got.SuggestedAttempts, tc.runsPerCopy, tc.copies, tc.suggested)
			}
			approx(t, "probability", got.Probability, tc.probability)
			approx(t, "expected attempts", got.ExpectedAttempts, tc.expectedAttempts)
			approx(t, "expected successes", got.ExpectedSuccesses, tc.expectedSuccesses)
			approx(t, "expected successes formula", got.ExpectedSuccesses, float64(got.SuggestedAttempts)*got.Probability)
			if len(got.Materials) != 2 || got.Materials[0].Quantity != tc.datacoreEach || got.Materials[1].Quantity != tc.datacoreEach {
				t.Fatalf("datacore materials = %+v, want %d each", got.Materials, tc.datacoreEach)
			}
			if got.DecryptorQuantity != tc.decryptorQuantity || got.RelicQuantity != tc.relicQuantity ||
				got.SourceCopyQuantity != tc.sourceCopyQuantity {
				t.Fatalf("consumables = decryptor %d relic %d source copy %d, want %d/%d/%d",
					got.DecryptorQuantity, got.RelicQuantity, got.SourceCopyQuantity,
					tc.decryptorQuantity, tc.relicQuantity, tc.sourceCopyQuantity)
			}
			if got.InventionSecondsPerAttempt != tc.inventionSeconds {
				t.Fatalf("invention seconds = %d, want %d", got.InventionSecondsPerAttempt, tc.inventionSeconds)
			}
			expectedWork, _ := checkedMul(tc.suggested, tc.inventionSeconds)
			if got.InventionWorkSeconds != expectedWork {
				t.Fatalf("invention work seconds = %d, want %d", got.InventionWorkSeconds, expectedWork)
			}
			approx(t, "expected invention work seconds", got.ExpectedInventionWorkSeconds, tc.expectedAttempts*float64(tc.inventionSeconds))

			perLineSpare := tc.runsPerCopy - tc.runsPerLine%tc.runsPerCopy
			if tc.runsPerLine%tc.runsPerCopy == 0 {
				perLineSpare = 0
			}
			if got.SpareRunsPerLine != perLineSpare || got.SpareRunsTotal != perLineSpare*tc.lines {
				t.Fatalf("spare runs = %d/%d, want %d/%d", got.SpareRunsPerLine, got.SpareRunsTotal, perLineSpare, perLineSpare*tc.lines)
			}
			if len(got.LineBudgets) != int(tc.lines) {
				t.Fatalf("line budgets = %d, want %d", len(got.LineBudgets), tc.lines)
			}
			for i, line := range got.LineBudgets {
				if line.Line != int64(i+1) || line.Runs != tc.runsPerLine || line.RunsPerCopy != tc.runsPerCopy ||
					line.Copies != (tc.runsPerLine+tc.runsPerCopy-1)/tc.runsPerCopy ||
					line.CopyRuns != line.Copies*tc.runsPerCopy || line.SpareRuns != perLineSpare {
					t.Fatalf("line %d budget = %+v", i+1, line)
				}
			}
			wantNeeds := 2 + 1
			if tc.decryptor != nil {
				wantNeeds++
			}
			if len(got.Needs) != wantNeeds {
				t.Fatalf("needs=%d, want %d", len(got.Needs), wantNeeds)
			}
			for _, need := range got.Needs {
				if need.Kind == ScienceNeedMaterial && need.TypeID == tc.origin.BlueprintID {
					t.Fatalf("source blueprint entered purchasable materials: %+v", got.Needs)
				}
			}
		})
	}
}

func TestPlanSciencePerLineBudgetsDoNotShareSpareRuns(t *testing.T) {
	origin := InventionOrigin{BlueprintID: 50001, ProductBlueprintID: 50002, Runs: 2, Probability: .5}
	got, err := PlanScience(ScienceInput{
		Origin: origin, Materials: []Ingredient{{TypeID: 50003, Quantity: 1}},
		SourceKind: ScienceSourceBlueprint, RunsPerLine: 3, Lines: 2, SkillMultiplier: 1,
		InventionSecondsPerAttempt: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.RunsPerCopy != 2 || got.CopiesPerLine != 2 || got.TotalCopies != 4 ||
		got.TotalRequiredRuns != 6 || got.TotalCopyRuns != 8 || got.SpareRunsPerLine != 1 || got.SpareRunsTotal != 2 {
		t.Fatalf("budget = %+v", got)
	}
	for i, line := range got.LineBudgets {
		if line.Copies != 2 || line.CopyRuns != 4 || line.SpareRuns != 1 {
			t.Fatalf("line %d = %+v", i+1, line)
		}
	}
	if got.SuggestedAttempts != 8 || got.ExpectedAttempts != 8 || got.ExpectedSuccesses != 4 {
		t.Fatalf("attempts/successes = %v/%d/%v", got.ExpectedAttempts, got.SuggestedAttempts, got.ExpectedSuccesses)
	}
	if got.CopyingPlanned || got.CopyingWorkSeconds != 0 || got.SourceCopyQuantity != 8 {
		t.Fatalf("copying/source copy = planned %v seconds %d source %d", got.CopyingPlanned, got.CopyingWorkSeconds, got.SourceCopyQuantity)
	}
}

func TestPlanScienceVariableSlotFiveByTenJaguarRoundsOnce(t *testing.T) {
	got, err := PlanScience(ScienceInput{
		Origin: testJaguarOrigin, Materials: testJaguarMaterials(), SourceKind: ScienceSourceBlueprint,
		LineRuns: []int64{10, 10, 10, 10, 10}, SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
		SourceCopying: &ScienceCopying{SecondsPerRun: 4800, MaxRunsPerCopy: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Lines != 5 || got.RunsPerLine != 0 || got.RunsPerCopy != 1 ||
		got.TotalRequiredRuns != 50 || got.TotalCopies != 50 || got.TotalCopyRuns != 50 || got.SpareRunsTotal != 0 {
		t.Fatalf("5x10 budget = %+v", got)
	}
	if len(got.LineBudgets) != 5 {
		t.Fatalf("line budgets = %d, want 5", len(got.LineBudgets))
	}
	for i, line := range got.LineBudgets {
		if line.Line != int64(i+1) || line.Runs != 10 || line.RunsPerCopy != 1 || line.Copies != 10 || line.SpareRuns != 0 {
			t.Fatalf("line %d = %+v", i+1, line)
		}
	}
	approx(t, "5x10 expected attempts", got.ExpectedAttempts, 50/.30)
	// Whole-step rounding gives ceil(50/.30)=167; summing rounded per-line
	// attempts gives 5*ceil(10/.30)=170 and must not be used.
	if got.SuggestedAttempts != 167 || got.SuggestedAttempts == 5*34 {
		t.Fatalf("suggested attempts = %d, want 167 (not 5x34)", got.SuggestedAttempts)
	}
	approx(t, "5x10 expected successes", got.ExpectedSuccesses, 167*.30)
	if len(got.Materials) != 2 || got.Materials[0].Quantity != 334 || got.Materials[1].Quantity != 334 ||
		got.SourceCopyQuantity != 167 || got.DecryptorQuantity != 0 || got.RelicQuantity != 0 {
		t.Fatalf("5x10 requirements = %+v", got)
	}
	if got.InventionWorkSeconds != 167*63900 || got.CopyingWorkSeconds != 167*4800 {
		t.Fatalf("5x10 work seconds = invention %d copying %d", got.InventionWorkSeconds, got.CopyingWorkSeconds)
	}
	if got.CopyingWorkSeconds == 167*30*4800 {
		t.Fatalf("5x10 charged full BPC copying: %+v", got)
	}
	approx(t, "5x10 expected material", got.Needs[0].ExpectedQuantity, 2*(50/.30))
	approx(t, "5x10 expected source copy", got.Needs[2].ExpectedQuantity, 50/.30)
}

func TestPlanScienceVariableRemainderDoesNotOvercountAttempts(t *testing.T) {
	// CEVE-style remainder split 4*80+10 (one Plan entry, five physical slots).
	got, err := PlanScience(ScienceInput{
		Origin: testJaguarOrigin, Materials: testJaguarMaterials(), SourceKind: ScienceSourceBlueprint,
		LineRuns: []int64{80, 80, 80, 80, 10}, SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Lines != 5 || got.TotalRequiredRuns != 330 || got.TotalCopies != 330 || got.SpareRunsTotal != 0 {
		t.Fatalf("4x80+10 budget = %+v", got)
	}
	approx(t, "4x80+10 expected attempts", got.ExpectedAttempts, 330/.30)
	if got.SuggestedAttempts != 1100 {
		t.Fatalf("4x80+10 suggested attempts = %d, want 1100", got.SuggestedAttempts)
	}
	perSlotRounded := int64(4*math.Ceil(80/.30) + math.Ceil(10/.30))
	if got.SuggestedAttempts == perSlotRounded {
		t.Fatalf("4x80+10 summed rounded attempts %d instead of rounding once", perSlotRounded)
	}
	if perSlotRounded != 1102 {
		t.Fatalf("per-slot rounded fixture = %d, want 1102", perSlotRounded)
	}
	wantRuns := []int64{80, 80, 80, 80, 10}
	for i, line := range got.LineBudgets {
		if line.Runs != wantRuns[i] || line.Copies != wantRuns[i] || line.CopyRuns != wantRuns[i] || line.SpareRuns != 0 {
			t.Fatalf("remainder line %d = %+v", i+1, line)
		}
	}
	if len(got.Materials) != 2 || got.Materials[0].Quantity != 2200 ||
		got.SourceCopyQuantity != 1100 || got.InventionWorkSeconds != 1100*63900 {
		t.Fatalf("4x80+10 requirements = %+v", got)
	}

	// Accelerant remainder: per-copy runs=2; 80 -> 40 copies, 10 -> 5 copies.
	accel, err := PlanScience(ScienceInput{
		Origin: testJaguarOrigin, Decryptor: testAccelerant, Materials: testJaguarMaterials(),
		SourceKind: ScienceSourceBlueprint, LineRuns: []int64{80, 80, 80, 80, 10},
		SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
	})
	if err != nil {
		t.Fatal(err)
	}
	if accel.TotalCopies != 4*40+5 || accel.SuggestedAttempts != 459 {
		t.Fatalf("Accelerant remainder copies/attempts = %d/%d, want 165/459", accel.TotalCopies, accel.SuggestedAttempts)
	}
	accelPerSlotRounded := int64(4*math.Ceil(40/.36) + math.Ceil(5/.36))
	if accelPerSlotRounded != 462 || accel.SuggestedAttempts == accelPerSlotRounded {
		t.Fatalf("Accelerant per-slot rounded = %d, suggested = %d", accelPerSlotRounded, accel.SuggestedAttempts)
	}
}

func TestPlanScienceVariableSlotsCarryPerSlotSpareRuns(t *testing.T) {
	got, err := PlanScience(ScienceInput{
		Origin: testJaguarOrigin, Decryptor: testAccelerant, Materials: testJaguarMaterials(),
		SourceKind: ScienceSourceBlueprint, LineRuns: []int64{10, 3, 1},
		SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.RunsPerCopy != 2 || got.TotalRequiredRuns != 14 || got.TotalCopies != 5+2+1 ||
		got.TotalCopyRuns != 16 || got.SpareRunsTotal != 2 || got.SpareRunsPerLine != 0 {
		t.Fatalf("spare budget = %+v", got)
	}
	want := []ScienceLineBudget{
		{Line: 1, Runs: 10, RunsPerCopy: 2, Copies: 5, CopyRuns: 10, SpareRuns: 0},
		{Line: 2, Runs: 3, RunsPerCopy: 2, Copies: 2, CopyRuns: 4, SpareRuns: 1},
		{Line: 3, Runs: 1, RunsPerCopy: 2, Copies: 1, CopyRuns: 2, SpareRuns: 1},
	}
	for i := range want {
		if got.LineBudgets[i] != want[i] {
			t.Fatalf("line %d = %+v, want %+v", i+1, got.LineBudgets[i], want[i])
		}
	}
}

func TestPlanScienceT2BlueprintAndRelicConsumables(t *testing.T) {
	jaguar, err := PlanScience(ScienceInput{
		Origin: testJaguarOrigin, Materials: testJaguarMaterials(), SourceKind: ScienceSourceBlueprint,
		RunsPerLine: 1, Lines: 1, SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
	})
	if err != nil {
		t.Fatal(err)
	}
	if jaguar.SourceCopyTypeID != 691 || jaguar.SourceCopyQuantity != 4 ||
		jaguar.RelicTypeID != 0 || jaguar.RelicQuantity != 0 || jaguar.DecryptorQuantity != 0 {
		t.Fatalf("Jaguar consumables = %+v", jaguar)
	}
	if len(jaguar.Needs) != 3 ||
		jaguar.Needs[0].Kind != ScienceNeedMaterial || jaguar.Needs[0].PerAttempt != 2 || jaguar.Needs[0].Quantity != 8 ||
		jaguar.Needs[2].Kind != ScienceNeedSourceCopy || jaguar.Needs[2].PerAttempt != 1 || jaguar.Needs[2].Quantity != 4 {
		t.Fatalf("Jaguar needs = %+v", jaguar.Needs)
	}
	approx(t, "Jaguar material expected", jaguar.Needs[0].ExpectedQuantity, 2*3.3333333333333335)
	approx(t, "Jaguar source expected", jaguar.Needs[2].ExpectedQuantity, 3.3333333333333335)

	tengu, err := PlanScience(ScienceInput{
		Origin: testTenguIntact, Materials: testTenguMaterials(), SourceKind: ScienceSourceRelic,
		RunsPerLine: 1, Lines: 1, SkillMultiplier: 1, InventionSecondsPerAttempt: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tengu.RelicTypeID != 30752 || tengu.RelicQuantity != 4 ||
		tengu.SourceCopyTypeID != 0 || tengu.SourceCopyQuantity != 0 || tengu.DecryptorQuantity != 0 {
		t.Fatalf("Tengu consumables = %+v", tengu)
	}
	if len(tengu.Needs) != 3 || tengu.Needs[2].Kind != ScienceNeedRelic || tengu.Needs[2].PerAttempt != 1 || tengu.Needs[2].Quantity != 4 {
		t.Fatalf("Tengu needs = %+v", tengu.Needs)
	}

	withDecryptor, err := PlanScience(ScienceInput{
		Origin: testTenguWrecked, Decryptor: testAccelerant, Materials: testTenguMaterials(),
		SourceKind: ScienceSourceRelic, RunsPerLine: 1, Lines: 2, SkillMultiplier: 1,
		InventionSecondsPerAttempt: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if withDecryptor.DecryptorTypeID != 34201 || withDecryptor.DecryptorQuantity != 12 ||
		withDecryptor.RelicQuantity != 12 || withDecryptor.SourceCopyQuantity != 0 || withDecryptor.RelicTypeID != 30754 {
		t.Fatalf("Wrecked Accelerant consumables = %+v", withDecryptor)
	}
	if len(withDecryptor.Needs) != 4 || withDecryptor.Needs[2].Kind != ScienceNeedDecryptor ||
		withDecryptor.Needs[3].Kind != ScienceNeedRelic || withDecryptor.Needs[3].Quantity != 12 {
		t.Fatalf("Wrecked Accelerant needs = %+v", withDecryptor.Needs)
	}
	approx(t, "Wrecked Accelerant decryptor expected", withDecryptor.Needs[2].ExpectedQuantity, 11.904761904761905)
}

func TestPlanScienceCopyingWorkSeconds(t *testing.T) {
	base := ScienceInput{
		Origin: testJaguarOrigin, Materials: testJaguarMaterials(), SourceKind: ScienceSourceBlueprint,
		RunsPerLine: 1, Lines: 1, SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
	}
	noCopy, err := PlanScience(base)
	if err != nil {
		t.Fatal(err)
	}
	if noCopy.CopyingPlanned || noCopy.CopyingWorkSeconds != 0 || noCopy.SourceCopyQuantity != 4 || noCopy.SourceCopyTypeID != 691 {
		t.Fatalf("existing-source-copies result = %+v", noCopy)
	}
	base.SourceCopying = &ScienceCopying{SecondsPerRun: 4800, MaxRunsPerCopy: 30}
	copying, err := PlanScience(base)
	if err != nil {
		t.Fatal(err)
	}
	if !copying.CopyingPlanned || copying.CopyingSecondsPerRun != 4800 || copying.CopyingMaxRunsPerCopy != 30 ||
		copying.SourceRunsPerAttempt != 1 || copying.CopyingWorkSeconds != 4*1*4800 || copying.SourceCopyQuantity != 4 {
		t.Fatalf("copying result = %+v", copying)
	}
	if copying.CopyingWorkSeconds == 4*30*4800 {
		t.Fatalf("copying charged full 30-run BPC: %+v", copying)
	}
	approx(t, "expected copying work seconds", copying.ExpectedCopyingWorkSeconds, (1.0/.30)*4800)

	relicInput := ScienceInput{
		Origin: testTenguIntact, Materials: testTenguMaterials(), SourceKind: ScienceSourceRelic,
		RunsPerLine: 1, Lines: 1, SkillMultiplier: 1, InventionSecondsPerAttempt: 3600,
	}
	relic, err := PlanScience(relicInput)
	if err != nil {
		t.Fatal(err)
	}
	if relic.CopyingPlanned || relic.CopyingWorkSeconds != 0 || relic.ExpectedCopyingWorkSeconds != 0 {
		t.Fatalf("relic copying = %+v", relic)
	}
	relicInput.SourceCopying = &ScienceCopying{SecondsPerRun: 4800, MaxRunsPerCopy: 30}
	if _, err := PlanScience(relicInput); err == nil {
		t.Fatal("relic accepted source copying")
	}
}

func TestPlanScienceProbabilityCapAndExplicitSkills(t *testing.T) {
	origin := InventionOrigin{BlueprintID: 90001, ProductBlueprintID: 90002, Runs: 1, Probability: .8}
	decryptor := &Decryptor{TypeID: 90003, Probability: 1.5, RunsDelta: 0}
	got, err := PlanScience(ScienceInput{
		Origin: origin, Decryptor: decryptor, Materials: []Ingredient{{TypeID: 90004, Quantity: 1}},
		SourceKind: ScienceSourceBlueprint, RunsPerLine: 1, Lines: 1, SkillMultiplier: 1,
		InventionSecondsPerAttempt: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Probability != 1 || got.BaseProbability != .8 || got.DecryptorProbabilityMultiplier != 1.5 || got.SkillMultiplier != 1 {
		t.Fatalf("probability factors = %+v", got)
	}
	if got.ExpectedAttempts != 1 || got.SuggestedAttempts != 1 || got.ExpectedSuccesses != 1 {
		t.Fatalf("capped attempts/successes = %v/%d/%v", got.ExpectedAttempts, got.SuggestedAttempts, got.ExpectedSuccesses)
	}

	skillInput := ScienceInput{
		Origin:    InventionOrigin{BlueprintID: 90011, ProductBlueprintID: 90012, Runs: 1, Probability: .4},
		Decryptor: &Decryptor{TypeID: 90013, Probability: 1.5}, Materials: []Ingredient{{TypeID: 90014, Quantity: 1}},
		SourceKind: ScienceSourceRelic, RunsPerLine: 1, Lines: 2, SkillMultiplier: 2,
		InventionSecondsPerAttempt: 60,
	}
	got, err = PlanScience(skillInput)
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseProbability != .4 || got.DecryptorProbabilityMultiplier != 1.5 || got.SkillMultiplier != 2 ||
		got.Probability != 1 || got.TotalCopies != 2 || got.SuggestedAttempts != 2 || got.ExpectedSuccesses != 2 {
		t.Fatalf("explicit skill factor = %+v", got)
	}

	uncapped := skillInput
	uncapped.SkillMultiplier = 1.5
	uncapped.Origin.Probability = .3
	uncapped.Decryptor = &Decryptor{TypeID: 90015, Probability: 1.2}
	got, err = PlanScience(uncapped)
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "uncapped probability", got.Probability, .54)
	approx(t, "uncapped expected attempts", got.ExpectedAttempts, 2/.54)
	if got.SuggestedAttempts != 4 {
		t.Fatalf("uncapped suggested attempts = %d, want 4", got.SuggestedAttempts)
	}
	approx(t, "uncapped expected successes", got.ExpectedSuccesses, 4*.54)

	for _, multiplier := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		bad := skillInput
		bad.SkillMultiplier = multiplier
		if _, err := PlanScience(bad); err == nil {
			t.Fatalf("skill multiplier %v accepted", multiplier)
		}
	}
}

func TestPlanSciencePublishedDecryptorExactDivisionDoesNotOvercount(t *testing.T) {
	tests := []struct {
		name        string
		decryptor   *Decryptor
		copies      int64
		runsPerCopy int64
		probability float64
		attempts    int64
		naiveOver   bool
	}{
		{"Accelerant 1.2", &Decryptor{TypeID: 34201, Probability: 1.2, MaterialDelta: 2, TimeDelta: 10, RunsDelta: 1}, 9, 2, .36, 25, false},
		{"Attainment 1.8", &Decryptor{TypeID: 34202, Probability: 1.8, MaterialDelta: -1, TimeDelta: 4, RunsDelta: 4}, 27, 5, .54, 50, false},
		{"Augmentation 0.6", &Decryptor{TypeID: 34203, Probability: .6, MaterialDelta: -2, TimeDelta: 2, RunsDelta: 9}, 9, 10, .18, 50, false},
		{"Parity 1.5", &Decryptor{TypeID: 34204, Probability: 1.5, MaterialDelta: 1, TimeDelta: -2, RunsDelta: 3}, 9, 4, .45, 20, true},
		{"Process 1.1", &Decryptor{TypeID: 34205, Probability: 1.1, MaterialDelta: 3, TimeDelta: 6, RunsDelta: 0}, 33, 1, .33, 100, false},
		{"Symmetry 1.0", &Decryptor{TypeID: 34206, Probability: 1.0, MaterialDelta: 1, TimeDelta: 8, RunsDelta: 2}, 3, 3, .30, 10, false},
		{"Optimized Attainment 1.9", &Decryptor{TypeID: 34207, Probability: 1.9, MaterialDelta: 1, TimeDelta: -2, RunsDelta: 2}, 57, 3, .57, 100, false},
		{"Optimized Augmentation 0.9", &Decryptor{TypeID: 34208, Probability: .9, MaterialDelta: 2, TimeDelta: 0, RunsDelta: 7}, 27, 8, .27, 100, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runs := tc.copies * tc.runsPerCopy
			got, err := PlanScience(ScienceInput{
				Origin: testJaguarOrigin, Decryptor: tc.decryptor, Materials: testJaguarMaterials(),
				SourceKind: ScienceSourceBlueprint, RunsPerLine: runs, Lines: 1,
				SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.RunsPerCopy != tc.runsPerCopy || got.TotalCopies != tc.copies ||
				got.SuggestedAttempts != tc.attempts {
				t.Fatalf("runs/copies/attempts = %d/%d/%d, want %d/%d/%d",
					got.RunsPerCopy, got.TotalCopies, got.SuggestedAttempts, tc.runsPerCopy, tc.copies, tc.attempts)
			}
			approx(t, "probability", got.Probability, tc.probability)
			if got.ExpectedAttempts != float64(tc.attempts) {
				t.Fatalf("expected attempts = %.17g, want exact %d", got.ExpectedAttempts, tc.attempts)
			}
			if tc.naiveOver {
				naive := math.Ceil(float64(tc.copies) / (0.3 * tc.decryptor.Probability))
				if naive <= float64(tc.attempts) {
					t.Fatalf("fixture naive ceil = %v, expected overcount", naive)
				}
				if got.SuggestedAttempts == int64(naive) {
					t.Fatalf("overcounted exact division: got %d, naive %v", got.SuggestedAttempts, naive)
				}
			}
			// On exact division, expected successes at suggested attempts is
			// exactly the required whole copies.
			if got.ExpectedSuccesses != float64(tc.copies) {
				t.Fatalf("expected successes = %.17g, want %d", got.ExpectedSuccesses, tc.copies)
			}
		})
	}
}

func validScienceInput() ScienceInput {
	return ScienceInput{
		Origin: testJaguarOrigin, Materials: testJaguarMaterials(), SourceKind: ScienceSourceBlueprint,
		RunsPerLine: 1, Lines: 1, SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
	}
}

func TestPlanSciencePartialMaterialsUnavailable(t *testing.T) {
	got, err := PlanScience(ScienceInput{
		Origin: testJaguarOrigin, Materials: nil, MaterialsUnavailable: true,
		SourceKind: ScienceSourceBlueprint, LineRuns: []int64{10, 10, 10, 10, 10},
		SkillMultiplier: 1, InventionSecondsPerAttempt: 63900,
		SourceCopying: &ScienceCopying{SecondsPerRun: 4800, MaxRunsPerCopy: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Partial || !got.MaterialsUnavailable || got.TimeUnavailable {
		t.Fatalf("partial flags = %+v", got)
	}
	if len(got.Materials) != 0 {
		t.Fatalf("invented materials for unavailable SDE input: %+v", got.Materials)
	}
	if len(got.Needs) != 1 || got.Needs[0].Kind != ScienceNeedSourceCopy ||
		got.Needs[0].TypeID != 691 || got.Needs[0].Quantity != 167 {
		t.Fatalf("partial needs = %+v", got.Needs)
	}
	if got.SuggestedAttempts != 167 || got.SourceCopyQuantity != 167 ||
		got.InventionWorkSeconds != 167*63900 || got.CopyingWorkSeconds != 167*4800 {
		t.Fatalf("partial calculation = %+v", got)
	}
	approx(t, "partial expected attempts", got.ExpectedAttempts, 50/.30)
	approx(t, "partial expected successes", got.ExpectedSuccesses, 167*.30)

	relic, err := PlanScience(ScienceInput{
		Origin: testTenguIntact, Materials: nil, MaterialsUnavailable: true,
		SourceKind: ScienceSourceRelic, RunsPerLine: 1, Lines: 1,
		SkillMultiplier: 1, InventionSecondsPerAttempt: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !relic.Partial || len(relic.Materials) != 0 || len(relic.Needs) != 1 ||
		relic.Needs[0].Kind != ScienceNeedRelic || relic.Needs[0].Quantity != 4 ||
		relic.RelicQuantity != 4 || relic.SuggestedAttempts != 4 {
		t.Fatalf("partial relic result = %+v", relic)
	}
}

func TestPlanSciencePartialTimeUnavailable(t *testing.T) {
	got, err := PlanScience(ScienceInput{
		Origin: testJaguarOrigin, Materials: testJaguarMaterials(), SourceKind: ScienceSourceBlueprint,
		RunsPerLine: 1, Lines: 1, SkillMultiplier: 1,
		InventionSecondsPerAttempt: 0, TimeUnavailable: true,
		SourceCopying: &ScienceCopying{SecondsPerRun: 4800, MaxRunsPerCopy: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Partial || !got.TimeUnavailable || got.MaterialsUnavailable {
		t.Fatalf("partial flags = %+v", got)
	}
	if got.InventionSecondsPerAttempt != 0 || got.InventionWorkSeconds != 0 || got.ExpectedInventionWorkSeconds != 0 {
		t.Fatalf("invented invention time for unavailable duration: %+v", got)
	}
	if got.SuggestedAttempts != 4 || got.TotalCopies != 1 ||
		len(got.Materials) != 2 || got.Materials[0].Quantity != 8 || got.SourceCopyQuantity != 4 {
		t.Fatalf("partial quantities = %+v", got)
	}
	approx(t, "partial probability", got.Probability, .30)
	approx(t, "partial expected attempts", got.ExpectedAttempts, 1/.30)
	approx(t, "partial expected successes", got.ExpectedSuccesses, 4*.30)
	if !got.CopyingPlanned || got.CopyingWorkSeconds != 4*4800 || got.CopyingMaxRunsPerCopy != 30 {
		t.Fatalf("known copying time lost with unavailable invention time: %+v", got)
	}
	approx(t, "partial expected copying", got.ExpectedCopyingWorkSeconds, (1/.30)*4800)

	both, err := PlanScience(ScienceInput{
		Origin: testTenguWrecked, Materials: nil, SourceKind: ScienceSourceRelic,
		LineRuns: []int64{1, 1}, SkillMultiplier: 1,
		MaterialsUnavailable: true, TimeUnavailable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !both.Partial || !both.MaterialsUnavailable || !both.TimeUnavailable ||
		both.Materials != nil || len(both.Needs) != 1 || both.Needs[0].Kind != ScienceNeedRelic ||
		both.RelicQuantity != 15 || both.SuggestedAttempts != 15 ||
		both.InventionWorkSeconds != 0 || both.ExpectedInventionWorkSeconds != 0 {
		t.Fatalf("both unavailable result = %+v", both)
	}
	approx(t, "both unavailable attempts", both.ExpectedAttempts, 2/.14)
	approx(t, "both unavailable successes", both.ExpectedSuccesses, 15*.14)
}

func TestPlanScienceRejectsInvalidAndMissingInputs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*ScienceInput)
	}{
		{"missing origin blueprint", func(in *ScienceInput) { in.Origin.BlueprintID = 0 }},
		{"missing product blueprint", func(in *ScienceInput) { in.Origin.ProductBlueprintID = 0 }},
		{"missing source kind", func(in *ScienceInput) { in.SourceKind = "" }},
		{"unknown source kind", func(in *ScienceInput) { in.SourceKind = "copy" }},
		{"zero runs per line", func(in *ScienceInput) { in.RunsPerLine = 0 }},
		{"negative runs per line", func(in *ScienceInput) { in.RunsPerLine = -1 }},
		{"zero lines", func(in *ScienceInput) { in.Lines = 0 }},
		{"excess lines", func(in *ScienceInput) { in.Lines = MaxGrossLines + 1 }},
		{"zero variable line slot", func(in *ScienceInput) { in.LineRuns = []int64{10, 0, 10} }},
		{"negative variable line slot", func(in *ScienceInput) { in.LineRuns = []int64{10, -1} }},
		{"excess variable line slots", func(in *ScienceInput) {
			in.LineRuns = make([]int64, MaxGrossLines+1)
			for i := range in.LineRuns {
				in.LineRuns[i] = 1
			}
		}},
		{"variable total copies overflow", func(in *ScienceInput) {
			in.Origin.Runs = 1
			in.Origin.Probability = 1
			in.LineRuns = []int64{math.MaxInt64/2 + 1, math.MaxInt64/2 + 1}
		}},
		{"variable copy budget overflow", func(in *ScienceInput) {
			in.Origin.Runs = 2
			in.Origin.Probability = 1
			in.LineRuns = []int64{math.MaxInt64}
		}},
		{"zero skill_multiplier", func(in *ScienceInput) { in.SkillMultiplier = 0 }},
		{"nan skill_multiplier", func(in *ScienceInput) { in.SkillMultiplier = math.NaN() }},
		{"infinite skill_multiplier", func(in *ScienceInput) { in.SkillMultiplier = math.Inf(1) }},
		{"missing invention seconds", func(in *ScienceInput) { in.InventionSecondsPerAttempt = 0 }},
		{"negative invention seconds", func(in *ScienceInput) { in.InventionSecondsPerAttempt = -1 }},
		{"negative invention seconds with unavailable flag", func(in *ScienceInput) {
			in.InventionSecondsPerAttempt = -1
			in.TimeUnavailable = true
		}},
		{"missing materials", func(in *ScienceInput) { in.Materials = nil }},
		{"empty materials", func(in *ScienceInput) { in.Materials = []Ingredient{} }},
		{"zero material type", func(in *ScienceInput) { in.Materials[0].TypeID = 0 }},
		{"invalid material with unavailable flag", func(in *ScienceInput) {
			in.MaterialsUnavailable = true
			in.Materials[0].TypeID = 0
		}},
		{"zero material quantity", func(in *ScienceInput) { in.Materials[0].Quantity = 0 }},
		{"duplicate material", func(in *ScienceInput) { in.Materials[1].TypeID = in.Materials[0].TypeID }},
		{"material collides decryptor", func(in *ScienceInput) {
			in.Decryptor = testAccelerant
			in.Materials[0].TypeID = 34201
		}},
		{"material collides source copy", func(in *ScienceInput) { in.Materials[0].TypeID = 691 }},
		{"zero decryptor type", func(in *ScienceInput) {
			in.Decryptor = &Decryptor{TypeID: 0, Probability: 1.2}
		}},
		{"zero decryptor probability", func(in *ScienceInput) {
			in.Decryptor = &Decryptor{TypeID: 34201, Probability: 0}
		}},
		{"nan decryptor probability", func(in *ScienceInput) {
			in.Decryptor = &Decryptor{TypeID: 34201, Probability: math.NaN()}
		}},
		{"zero origin probability", func(in *ScienceInput) { in.Origin.Probability = 0 }},
		{"nan origin probability", func(in *ScienceInput) { in.Origin.Probability = math.NaN() }},
		{"origin probability above one", func(in *ScienceInput) { in.Origin.Probability = 1.5 }},
		{"zero origin runs", func(in *ScienceInput) { in.Origin.Runs = 0 }},
		{"decryptor leaves no runs", func(in *ScienceInput) {
			in.Decryptor = &Decryptor{TypeID: 34201, Probability: 1.2, RunsDelta: -1}
		}},
		{"invented ME out of range", func(in *ScienceInput) {
			in.Decryptor = &Decryptor{TypeID: 34201, Probability: 1.2, MaterialDelta: -3}
		}},
		{"invented TE above range", func(in *ScienceInput) {
			in.Decryptor = &Decryptor{TypeID: 34201, Probability: 1.2, TimeDelta: 20}
		}},
		{"invented TE below range", func(in *ScienceInput) {
			in.Decryptor = &Decryptor{TypeID: 34201, Probability: 1.2, TimeDelta: -5}
		}},
		{"zero copying seconds", func(in *ScienceInput) {
			in.SourceCopying = &ScienceCopying{SecondsPerRun: 0, MaxRunsPerCopy: 30}
		}},
		{"zero copying max runs", func(in *ScienceInput) {
			in.SourceCopying = &ScienceCopying{SecondsPerRun: 4800, MaxRunsPerCopy: 0}
		}},
		{"material quantity overflow", func(in *ScienceInput) { in.Materials[0].Quantity = math.MaxInt64 }},
		{"invention work seconds overflow", func(in *ScienceInput) {
			in.InventionSecondsPerAttempt = math.MaxInt64/2 + 1
		}},
		{"copying work seconds overflow", func(in *ScienceInput) {
			in.SourceCopying = &ScienceCopying{SecondsPerRun: math.MaxInt64/2 + 1, MaxRunsPerCopy: 30}
		}},
		{"total copies overflow", func(in *ScienceInput) {
			in.Origin.Runs = 1
			in.Origin.Probability = 1
			in.RunsPerLine = math.MaxInt64/1000 + 1
			in.Lines = 1000
		}},
		{"copy budget overflow", func(in *ScienceInput) {
			in.Origin.Runs = 2
			in.Origin.Probability = 1
			in.RunsPerLine = math.MaxInt64
			in.Lines = 1
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := validScienceInput()
			tc.mutate(&in)
			if _, err := PlanScience(in); err == nil {
				t.Fatalf("invalid input accepted: %+v", in)
			}
		})
	}
}
