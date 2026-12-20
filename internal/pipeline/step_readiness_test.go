package pipeline

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func projectionInsertBlueprint(t *testing.T, pool *pgxpool.Pool, productID, blueprintID, output, materialID, materialQty int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		($1,'Projection Product',1,0),($2,'Projection Blueprint',1,0),($3,'Projection Material',1,0)
		ON CONFLICT (type_id) DO NOTHING`, productID, blueprintID, materialID); err != nil {
		t.Fatalf("seed projection readiness types: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sde_blueprints
		(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction,copying_time_seconds,invention_time_seconds,max_production_limit)
		VALUES($1,$2,$3,60,false,0,0,0) ON CONFLICT (blueprint_type_id) DO NOTHING`,
		blueprintID, productID, output); err != nil {
		t.Fatalf("seed projection readiness blueprint: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		VALUES($1,$2,$3) ON CONFLICT (blueprint_type_id,material_type_id) DO UPDATE SET quantity=EXCLUDED.quantity`,
		blueprintID, materialID, materialQty); err != nil {
		t.Fatalf("seed projection readiness material: %v", err)
	}
}

func assertStepReadiness(t *testing.T, label string, step StepProjection, wantRuns int64, wantSplit, wantAll bool) {
	t.Helper()
	if step.StartableRuns != wantRuns || step.CanStartSplit != wantSplit || step.CanStartAll != wantAll {
		t.Fatalf("%s readiness = runs %d split %v all %v, want runs %d split %v all %v (live=%+v)",
			label, step.StartableRuns, step.CanStartSplit, step.CanStartAll,
			wantRuns, wantSplit, wantAll, step.Live)
	}
}

func TestProjectQueueStartabilitySharedIngredientIndependentSteps(t *testing.T) {
	s, pool := newProjectionFixture(t)
	projectionInsertBlueprint(t, pool, 300, 3000, 1, 200, 150)
	projectionInsertBlueprint(t, pool, 301, 3010, 1, 200, 150)
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{
		{ProductID: 300, RecipeKind: "blueprint", RecipeID: 3000, RunsPerLine: 1, Lines: 1, FacilityID: &facility},
		{ProductID: 301, RecipeKind: "blueprint", RecipeID: 3010, RunsPerLine: 1, Lines: 1, FacilityID: &facility},
	})
	_, projections := projectionProcess(t, s, userID, []SupplyLot{projectionTestSupplyHangar(200, 2000, 200)})
	projection := projectionForJob(t, projections, jobID)
	cStep := projectionStepForProduct(t, projection, 300)
	dStep := projectionStepForProduct(t, projection, 301)
	assertStepReadiness(t, "C", cStep, 1, true, true)
	assertStepReadiness(t, "D", dStep, 1, true, true)
	// Live allocation still consumed 150 for C and only 50 for D, but both
	// independent steps see the full 200 pre-job quantity for readiness.
	if cStep.Live.Runs != 1 || dStep.Live.Runs != 1 {
		t.Fatalf("shared live suggestions C=%+v D=%+v", cStep.Live, dStep.Live)
	}
	balance := projectionBalance(projection.PoolBalances, 200, 2000, Hangar)
	if balance.InitialQuantity != 200 || balance.PriorUsed != 0 ||
		balance.UsedByJob != 200 || balance.RemainingQuantity != 0 {
		t.Fatalf("shared live balance = %+v", balance)
	}
}

func TestProjectQueueStartabilityFiveByFortyThresholds(t *testing.T) {
	s, pool := newProjectionFixture(t)
	for _, tc := range []struct {
		qty       int64
		wantRuns  int64
		wantSplit bool
		wantAll   bool
	}{
		{39, 39, false, false},
		{40, 40, true, false},
		{200, 200, true, true},
	} {
		t.Run(fmt.Sprintf("hangar %d", tc.qty), func(t *testing.T) {
			userID := projectionUser(t, s, pool)
			facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
			jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
				ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
				RunsPerLine: 40, Lines: 5, FacilityID: &facility,
			}})
			// Ingredient hangar supply at another location is still eligible
			// for readiness (any site).
			_, projections := projectionProcess(t, s, userID, []SupplyLot{
				projectionTestSupplyHangar(200, 2000, tc.qty),
			})
			step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 100)
			if step.Live.Runs != 200 || !reflect.DeepEqual(step.Live.LineRuns, []int64{40, 40, 40, 40, 40}) {
				t.Fatalf("live five-by-forty suggestion = %+v", step.Live)
			}
			assertStepReadiness(t, fmt.Sprintf("hangar %d", tc.qty), step, tc.wantRuns, tc.wantSplit, tc.wantAll)
		})
	}
}

func TestProjectQueueStartabilityTailAndShorterRemainder(t *testing.T) {
	s, pool := newProjectionFixture(t)
	for _, tc := range []struct {
		qty       int64
		wantRuns  int64
		wantSplit bool
		wantAll   bool
	}{
		{9, 9, false, false},
		{10, 10, true, false},
		{15, 15, true, false},
		{170, 170, true, true},
	} {
		t.Run(fmt.Sprintf("ingredient %d", tc.qty), func(t *testing.T) {
			userID := projectionUser(t, s, pool)
			facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
			jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
				ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
				RunsPerLine: 40, Lines: 5, FacilityID: &facility,
			}})
			// 30 final-product stock leaves 170 runs = 4*40 + 10; the real
			// 10-run remainder is startable when 10 ingredient units fit, while
			// 9 becomes only a numeric partial and cannot start a whole line.
			supply := []SupplyLot{
				projectionTestSupplyHangar(100, 1000, 30),
				projectionTestSupplyHangar(200, 2000, tc.qty),
			}
			_, projections := projectionProcess(t, s, userID, supply)
			step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 100)
			if step.Live.Runs != 170 || !reflect.DeepEqual(step.Live.LineRuns, []int64{40, 40, 40, 40, 10}) {
				t.Fatalf("live tail suggestion = %+v", step.Live)
			}
			assertStepReadiness(t, fmt.Sprintf("ingredient %d", tc.qty), step, tc.wantRuns, tc.wantSplit, tc.wantAll)
		})
	}
}

func TestProjectQueueStartabilityAdjustedPerLineRounding(t *testing.T) {
	s, pool := newProjectionFixture(t)
	projectionInsertBlueprint(t, pool, 401, 4010, 1, 402, 5)
	me := int32(10)
	for _, tc := range []struct {
		qty       int64
		wantRuns  int64
		wantSplit bool
		wantAll   bool
	}{
		// Each 7-run line costs ceil(5*7*0.9) = 32, so two lines cost 64
		// rather than the pooled 63.
		{63, 13, true, false},
		{64, 14, true, true},
	} {
		t.Run(fmt.Sprintf("ingredient %d", tc.qty), func(t *testing.T) {
			userID := projectionUser(t, s, pool)
			facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
			jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
				ProductID: 401, RecipeKind: "blueprint", RecipeID: 4010,
				RunsPerLine: 7, Lines: 2, MaterialEfficiency: &me, FacilityID: &facility,
			}})
			_, projections := projectionProcess(t, s, userID, []SupplyLot{
				projectionTestSupplyHangar(402, 2000, tc.qty),
			})
			step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 401)
			if step.Live.Runs != 14 || !reflect.DeepEqual(step.Live.LineRuns, []int64{7, 7}) {
				t.Fatalf("adjusted rounding split = %+v", step.Live)
			}
			assertStepReadiness(t, fmt.Sprintf("ingredient %d", tc.qty), step, tc.wantRuns, tc.wantSplit, tc.wantAll)
		})
	}
}

func TestLiveStepStartabilitySiteFactorMinimumAndPI(t *testing.T) {
	// ME 10 and site material .9 combine per line: ceil(5*7*.9*.9) = 29.
	cfg := testPlanConfig(100, 900, 1, []Ingredient{{200, 5}}, 10, 0, 7, 60, testPlanSite(1, .9, 1))
	got, split, all, err := liveStepStartability(cfg, 14, []int64{7, 7}, map[int64]int64{200: 57})
	if err != nil {
		t.Fatal(err)
	}
	if got != 13 || !split || all {
		t.Fatalf("site/ME readiness = %d %v %v, want 13 true false", got, split, all)
	}

	// Base 1 at a .5 site factor falls back to the one-per-run minimum.
	minCfg := testPlanConfig(101, 901, 1, []Ingredient{{200, 1}}, 0, 0, 5, 60, testPlanSite(1, .5, 1))
	got, split, all, err = liveStepStartability(minCfg, 10, []int64{5, 5}, map[int64]int64{200: 9})
	if err != nil || got != 9 || !split || all {
		t.Fatalf("minimum-floor readiness = %d %v %v %v, want 9 true false", got, split, all, err)
	}

	// Planetary steps ignore saved site factors: 10 raw per 3-run line means
	// 30 per line, 60 for two lines, even with a .5 site factor present.
	piCfg := testPlanConfig(96000, 99001, 1, []Ingredient{{96001, 10}}, 0, 0, 3, 600, testPlanSite(1, .5, 1))
	piCfg.Route.Kind = "planetary"
	got, split, all, err = liveStepStartability(piCfg, 6, []int64{3, 3}, map[int64]int64{96001: 59})
	if err != nil || got != 5 || !split || all {
		t.Fatalf("PI readiness = %d %v %v %v, want 5 true false", got, split, all, err)
	}
}

func TestProjectQueueStartabilityUsesHangarAfterEarlierJobs(t *testing.T) {
	s, pool := newProjectionFixture(t)
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	earlierID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 40, Lines: 1, FacilityID: &facility,
	}})
	currentID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 20, Lines: 5, FacilityID: &facility,
	}})
	_, projections := projectionProcess(t, s, userID, []SupplyLot{
		projectionTestSupplyHangar(200, 2000, 100),
	})
	earlier := projectionForJob(t, projections, earlierID)
	earlierStep := projectionStepForProduct(t, earlier, 100)
	assertStepReadiness(t, "earlier", earlierStep, 40, true, true)

	current := projectionForJob(t, projections, currentID)
	currentStep := projectionStepForProduct(t, current, 100)
	if currentStep.Live.Runs != 100 || !reflect.DeepEqual(currentStep.Live.LineRuns, []int64{20, 20, 20, 20, 20}) {
		t.Fatalf("current suggestion = %+v", currentStep.Live)
	}
	// 100 initial - 40 used by the earlier job = 60 available before this job.
	assertStepReadiness(t, "current", currentStep, 60, true, false)
	balance := projectionBalance(current.PoolBalances, 200, 2000, Hangar)
	if balance.InitialQuantity != 100 || balance.PriorUsed != 40 ||
		balance.UsedByJob != 60 || balance.RemainingQuantity != 0 {
		t.Fatalf("current ingredient balance = %+v", balance)
	}
}

func TestProjectQueueStartabilityIgnoresIncomingProduction(t *testing.T) {
	s, pool := newProjectionFixture(t)
	for _, tc := range []struct {
		name      string
		supply    []SupplyLot
		wantRuns  int64
		wantSplit bool
		wantAll   bool
	}{
		{
			name: "mixed hangar and incoming",
			supply: []SupplyLot{
				projectionTestSupplyHangar(200, 2000, 5),
				projectionTestSupplyIncoming(200, 2000, 10, 801),
			},
			wantRuns: 5, wantSplit: false, wantAll: false,
		},
		{
			name: "incoming only",
			supply: []SupplyLot{
				projectionTestSupplyIncoming(200, 2000, 10, 802),
			},
			wantRuns: 0, wantSplit: false, wantAll: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := projectionUser(t, s, pool)
			facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
			jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
				ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
				RunsPerLine: 10, Lines: 1, FacilityID: &facility,
			}})
			_, projections := projectionProcess(t, s, userID, tc.supply)
			step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 100)
			if step.Live.Runs != 10 || !reflect.DeepEqual(step.Live.LineRuns, []int64{10}) {
				t.Fatalf("live suggestion = %+v", step.Live)
			}
			assertStepReadiness(t, tc.name, step, tc.wantRuns, tc.wantSplit, tc.wantAll)
		})
	}
}

func TestProjectQueueStartabilityUnrefinedUsesRawRecipe(t *testing.T) {
	s, pool := newProjectionFixture(t)
	createRawJob := func(t *testing.T) (int64, int64) {
		t.Helper()
		userID := projectionUser(t, s, pool)
		rawTestGlobalSettings(t, pool, userID, []ReactionChoice{
			{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
		}, .55)
		facility := projectionFacility(t, pool, userID, "Reactor", projectionLocation(3000), "reaction")
		jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001,
			RunsPerLine: 1, Lines: 1, FacilityID: &facility,
		}})
		return userID, jobID
	}
	t.Run("raw formula inputs supply raw runs", func(t *testing.T) {
		userID, jobID := createRawJob(t)
		_, projections := projectionProcess(t, s, userID, []SupplyLot{
			projectionTestSupplyHangar(94001, 4000, 500),
			projectionTestSupplyHangar(94002, 4000, 25),
		})
		step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 92001)
		if step.Live.Runs != 5 || !reflect.DeepEqual(step.Live.LineRuns, []int64{5}) {
			t.Fatalf("unrefined live suggestion = %+v", step.Live)
		}
		assertStepReadiness(t, "unrefined full", step, 5, true, true)
	})
	t.Run("normal-only input does not satisfy raw recipe", func(t *testing.T) {
		userID, jobID := createRawJob(t)
		_, projections := projectionProcess(t, s, userID, []SupplyLot{
			projectionTestSupplyHangar(94003, 4000, 10000),
		})
		step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 92001)
		assertStepReadiness(t, "unrefined normal only", step, 0, false, false)
	})
	t.Run("partial raw input arithmetic", func(t *testing.T) {
		userID, jobID := createRawJob(t)
		_, projections := projectionProcess(t, s, userID, []SupplyLot{
			projectionTestSupplyHangar(94001, 4000, 399),
			projectionTestSupplyHangar(94002, 4000, 25),
		})
		step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 92001)
		assertStepReadiness(t, "unrefined partial", step, 3, false, false)
	})
}

func TestProjectQueueStartabilityIncludesEnabledConversions(t *testing.T) {
	s, pool := newProjectionFixture(t)
	projectionInsertBlueprint(t, pool, 500, 5000, 1, 92001, 200)
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 500, RecipeKind: "blueprint", RecipeID: 5000,
		RunsPerLine: 1, Lines: 1, FacilityID: &facility,
	}})
	stock := []StockLot{{
		LotID: 1, OwnerKind: "character", OwnerID: 42, SiteID: 2000, HangarID: 2000, DivisionID: 0,
		TypeID: 93001, Quantity: 5,
	}}
	catalog := ReprocessingCatalog{93001: {
		TypeID: 93001, Category: ReprocessingScrap, PortionSize: 1,
		Outputs: []Ingredient{{92001, 73}, {94004, 173}},
	}}
	on, err := ConvertSupply(stock, nil, catalog, ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: true})
	if err != nil {
		t.Fatal(err)
	}
	_, projections := projectionProcess(t, s, userID, on.Lots)
	step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 500)
	if step.Live.Runs != 1 {
		t.Fatalf("conversion-on live suggestion = %+v", step.Live)
	}
	assertStepReadiness(t, "conversion on", step, 1, true, true)

	off, err := ConvertSupply(stock, nil, catalog, ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: false})
	if err != nil {
		t.Fatal(err)
	}
	_, projections = projectionProcess(t, s, userID, off.Lots)
	step = projectionStepForProduct(t, projectionForJob(t, projections, jobID), 500)
	if step.Live.Runs != 1 {
		t.Fatalf("conversion-off live suggestion = %+v", step.Live)
	}
	assertStepReadiness(t, "conversion off", step, 0, false, false)
}

func TestProjectQueueStartabilityZeroLiveRunsNeverReady(t *testing.T) {
	s, pool := newProjectionFixture(t)
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 10, Lines: 1, FacilityID: &facility,
	}})
	_, projections := projectionProcess(t, s, userID, []SupplyLot{
		projectionTestSupplyHangar(100, 1000, 10),
		projectionTestSupplyHangar(200, 2000, 1000),
	})
	step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 100)
	if step.Live.Runs != 0 || step.Live.LineRuns != nil || !step.FinishEligible {
		t.Fatalf("zero live step = %+v", step)
	}
	assertStepReadiness(t, "zero live", step, 0, false, false)
}

func TestProjectQueueStartabilityExcludesInventionConsumables(t *testing.T) {
	s, pool := newProjectionFixture(t)
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
		RunsPerLine: 4, Lines: 1, FacilityID: &facility,
	}})
	// Only direct manufacturing material 200 is supplied; invention datacores
	// 20172/20424 are absent and must not block start readiness.
	_, projections := projectionProcess(t, s, userID, []SupplyLot{
		projectionTestSupplyHangar(200, 2000, 4),
	})
	step := projectionStepForProduct(t, projectionForJob(t, projections, jobID), 11400)
	if step.Live.Runs != 4 || !reflect.DeepEqual(step.Live.LineRuns, []int64{4}) {
		t.Fatalf("invented live suggestion = %+v", step.Live)
	}
	assertStepReadiness(t, "invented direct ingredients", step, 4, true, true)
}
