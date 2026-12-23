package pipeline

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func newProjectionFixture(t *testing.T) (Store, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open projection test database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (100,'Product 100',1,0),(200,'Raw 200',1,0),(900,'Blueprint 900',1,0),
		 (1,'Parent Product',1,0),(2,'Child Product',1,0),(3,'Raw 3',1,0),
		 (11,'Parent Blueprint',1,0),(22,'Child Blueprint',1,0),
		 (95000,'Reaction Product',1,0),(95001,'Reaction Input',1,0),(91100,'Reaction Formula',1,0),
		 (96000,'PI Product',1,0),(96001,'PI Input',1,0),
		 (91001,'Normal Reaction Formula',1,0),(91002,'Raw Reaction Formula',1,0),
		 (92001,'Normal Reaction Product',1,0),(93001,'Raw Intermediate',1,0),
		 (94001,'Raw Input A',1,0),(94002,'Raw Input B',1,0),(94003,'Normal Only Input',1,0),
		 (94004,'Raw Byproduct',1,0),
		 (691,'Origin Blueprint',1,105),(587,'Origin Product',1,0),
		 (11400,'Invented Product',1,0),(11401,'Invented Blueprint',1,0),
		 (20172,'Datacore A',1,0),(20424,'Datacore B',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction,copying_time_seconds,invention_time_seconds,max_production_limit) VALUES
		 (900,100,1,60,false,0,0,0),
		 (11,1,1,10,false,0,0,0),(22,2,1,10,false,0,0,0),
		 (91100,95000,1,3600,true,0,0,0),
		 (91001,92001,200,3600,true,0,0,0),(91002,93001,1,1800,true,0,0,0),
		 (11401,11400,1,600,false,0,0,0),
		 (691,587,1,60,false,4800,63900,30)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (900,200,1),(11,2,1),(22,3,1),(91100,95001,2),
		 (91001,94003,10),(91002,94001,100),(91002,94002,5),
		 (11401,200,1)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
		 (93001,92001,73),(93001,94004,173)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (93001,1)`,
		`INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES (99001,'PI',600)`,
		`INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity) VALUES
		 (99001,96000,false,1),(99001,96001,true,10)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		 VALUES (691,11401,1,0.30)`,
		`INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (691,20172,2),(691,20424,2)`,
		`INSERT INTO sde_blueprint_activities(blueprint_type_id,activity,time) VALUES
		 (691,'copying',4800),(691,'invention',63900),(11401,'manufacturing',600)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed projection SDE: %v", err)
		}
	}
	s := Store{Pool: pool, ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		id := explicitID
		if id == 0 {
			id = copiedID
		}
		return Site{ID: id, Name: "Test Site", Source: "explicit", Material: 1, Time: 1, Cost: 1}, nil
	}}
	return s, pool
}

func projectionUser(t *testing.T, s Store, pool *pgxpool.Pool) int64 {
	t.Helper()
	var userID int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create projection user: %v", err)
	}
	return userID
}

func projectionFacility(t *testing.T, pool *pgxpool.Pool, userID int64, name string, location *int64, activity string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO user_industry_facilities
		(user_id,name,structure_id,system_id,hull_type_id,activity)
		VALUES($1,$2,$3,1,35825,$4) RETURNING id`,
		userID, name, location, activity).Scan(&id); err != nil {
		t.Fatalf("create projection facility: %v", err)
	}
	return id
}

func projectionLocation(id int64) *int64 {
	return &id
}

func projectionRevision(t *testing.T, s Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatalf("list projection queue: %v", err)
	}
	return rev
}

func projectionCreateJob(t *testing.T, s Store, userID int64, mode string, targets []Target) int64 {
	t.Helper()
	rev := projectionRevision(t, s, userID)
	id, err := s.CreateValidated(context.Background(), userID, rev, Definition{
		Name: fmt.Sprintf("Projection %d", len(targets)), Mode: mode, Targets: targets,
	})
	if err != nil {
		t.Fatalf("create projection job: %v", err)
	}
	return id
}

func projectionProcess(t *testing.T, s Store, userID int64, supply []SupplyLot) ([]Job, []JobProjection) {
	t.Helper()
	ctx := context.Background()
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatalf("list projection jobs: %v", err)
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	projections, err := s.ProjectQueue(ctx, tx, userID, jobs, supply)
	if err != nil {
		t.Fatalf("project queue: %v", err)
	}
	return jobs, projections
}

func projectionForJob(t *testing.T, projections []JobProjection, jobID int64) JobProjection {
	t.Helper()
	for _, projection := range projections {
		if projection.JobID == jobID {
			return projection
		}
	}
	t.Fatalf("projection for job %d missing in %+v", jobID, projections)
	return JobProjection{}
}

func projectionStepForProduct(t *testing.T, projection JobProjection, productID int64) StepProjection {
	t.Helper()
	for _, key := range projection.StepOrder {
		step := projection.Steps[key]
		if step.ProductID == productID {
			return step
		}
	}
	t.Fatalf("step for product %d missing in job %d: %+v", productID, projection.JobID, projection.Steps)
	return StepProjection{}
}

func projectionBalance(balances []QueuePoolBalance, typeID, locationID int64, kind SupplyKind) QueuePoolBalance {
	for _, balance := range balances {
		if balance.TypeID == typeID && balance.LocationID == locationID && balance.Kind == kind {
			return balance
		}
	}
	return QueuePoolBalance{}
}

func projectionBalancePresent(balances []QueuePoolBalance, typeID, locationID int64, kind SupplyKind) bool {
	for _, balance := range balances {
		if balance.TypeID == typeID && balance.LocationID == locationID && balance.Kind == kind {
			return true
		}
	}
	return false
}

func projectionTestSupplyHangar(typeID, locationID, quantity int64) SupplyLot {
	return SupplyLot{TypeID: typeID, LocationID: locationID, Kind: Hangar, Quantity: quantity,
		OwnerKind: "character", OwnerID: 77, SiteID: locationID, HangarID: locationID}
}

func projectionTestSupplyIncoming(typeID, locationID, quantity, jobID int64) SupplyLot {
	return SupplyLot{TypeID: typeID, LocationID: locationID, Kind: Production, Quantity: quantity,
		SourceJobs: []ProductionConversionSource{{JobID: jobID, Quantity: quantity}}}
}

func TestProjectQueueFinishTableEveryRow(t *testing.T) {
	s, pool := newProjectionFixture(t)

	t.Run("row1 300 hangar 100 incoming finishes with 100+100 left", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		facility := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
		jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: 200, Lines: 1, FacilityID: &facility,
		}})
		supply := []SupplyLot{
			projectionTestSupplyHangar(100, 1000, 300),
			projectionTestSupplyIncoming(100, 1000, 100, 11),
		}
		_, projections := projectionProcess(t, s, userID, supply)
		projection := projectionForJob(t, projections, jobID)
		step := projectionStepForProduct(t, projection, 100)
		if step.Live.Remaining != 0 || step.Live.Runs != 0 || step.Live.AllocatedHangar != 200 ||
			step.Live.AllocatedIncoming != 0 || step.Live.BatchExcess != 0 || step.Live.LeftInPool != 200 ||
			!step.FinishEligible || step.FinishReason != "" || step.StockOnly.Remaining != 0 {
			t.Fatalf("row1 step = %+v", step)
		}
		h := projectionBalance(projection.PoolBalances, 100, 1000, Hangar)
		w := projectionBalance(projection.PoolBalances, 100, 1000, Production)
		if h.InitialQuantity != 300 || h.UsedByJob != 200 || h.RemainingQuantity != 100 ||
			w.InitialQuantity != 100 || w.UsedByJob != 0 || w.RemainingQuantity != 100 {
			t.Fatalf("row1 balances = h %+v w %+v", h, w)
		}
		if len(projection.Reservations) != 1 || projection.Reservations[0].Quantity != 200 {
			t.Fatalf("row1 reservations = %+v", projection.Reservations)
		}
	})

	t.Run("row2 100 hangar 300 incoming is short and not finishable", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		facility := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
		jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: 200, Lines: 1, FacilityID: &facility,
		}})
		supply := []SupplyLot{
			projectionTestSupplyHangar(100, 1000, 100),
			projectionTestSupplyIncoming(100, 1000, 300, 12),
		}
		_, projections := projectionProcess(t, s, userID, supply)
		projection := projectionForJob(t, projections, jobID)
		step := projectionStepForProduct(t, projection, 100)
		if step.Live.Remaining != 0 || step.Live.Runs != 0 || step.Live.AllocatedHangar != 100 ||
			step.Live.AllocatedIncoming != 100 || step.StockOnly.Remaining != 100 ||
			step.StockOnlyCovered || step.FinishEligible ||
			step.FinishReason != "100 covered by incoming production" {
			t.Fatalf("row2 step = %+v", step)
		}
		w := projectionBalance(projection.PoolBalances, 100, 1000, Production)
		h := projectionBalance(projection.PoolBalances, 100, 1000, Hangar)
		if h.RemainingQuantity != 0 || w.UsedByJob != 100 || w.RemainingQuantity != 200 {
			t.Fatalf("row2 balances = h %+v w %+v", h, w)
		}
	})

	t.Run("row3 remote hangar finishes and keeps shipping", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		facilityA := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
		jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: 200, Lines: 1, FacilityID: &facilityA,
		}})
		supply := []SupplyLot{projectionTestSupplyHangar(100, 2000, 200)}
		_, projections := projectionProcess(t, s, userID, supply)
		projection := projectionForJob(t, projections, jobID)
		step := projectionStepForProduct(t, projection, 100)
		if step.Live.Remaining != 0 || step.Live.Runs != 0 || step.Live.AllocatedHangar != 200 ||
			!step.FinishEligible || step.FinishReason != "" {
			t.Fatalf("row3 step = %+v", step)
		}
		if len(projection.Reservations) != 1 {
			t.Fatalf("row3 reservations = %+v", projection.Reservations)
		}
		r := projection.Reservations[0]
		if !r.NeedsShipping || r.LocationUnknown || r.SourceLocationID != 2000 ||
			r.DestinationLocationID != 1000 || r.DestinationSiteID != facilityA || r.Quantity != 200 {
			t.Fatalf("row3 transfer reservation = %+v", r)
		}
	})

	t.Run("row4 earlier job reserves 150 leaving 50 short in stock-only", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		facility := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
		earlierID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: 150, Lines: 1, FacilityID: &facility,
		}})
		currentID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: 200, Lines: 1, FacilityID: &facility,
		}})
		supply := []SupplyLot{
			projectionTestSupplyHangar(100, 1000, 300),
			projectionTestSupplyIncoming(100, 1000, 100, 41),
		}
		_, projections := projectionProcess(t, s, userID, supply)
		earlier := projectionForJob(t, projections, earlierID)
		earlierStep := projectionStepForProduct(t, earlier, 100)
		if earlierStep.Live.AllocatedHangar != 150 || earlierStep.Live.Remaining != 0 || len(earlier.Reservations) != 1 ||
			earlier.Reservations[0].PriorJobID != 0 {
			t.Fatalf("row4 earlier = %+v reservations=%+v", earlierStep, earlier.Reservations)
		}
		current := projectionForJob(t, projections, currentID)
		currentStep := projectionStepForProduct(t, current, 100)
		if currentStep.Live.Remaining != 0 || currentStep.Live.AllocatedHangar != 150 ||
			currentStep.Live.AllocatedIncoming != 50 || currentStep.Live.Runs != 0 ||
			currentStep.StockOnly.Remaining != 50 || currentStep.StockOnlyCovered || currentStep.FinishEligible ||
			currentStep.FinishReason != "50 covered by incoming production" {
			t.Fatalf("row4 current step = %+v", currentStep)
		}
		if len(current.PriorUsage) != 1 || current.PriorUsage[0].JobID != earlierID ||
			current.PriorUsage[0].TypeID != 100 || current.PriorUsage[0].Kind != Hangar ||
			current.PriorUsage[0].Quantity != 150 {
			t.Fatalf("row4 prior usage = %+v", current.PriorUsage)
		}
		h := projectionBalance(current.PoolBalances, 100, 1000, Hangar)
		w := projectionBalance(current.PoolBalances, 100, 1000, Production)
		if h.InitialQuantity != 300 || h.PriorUsed != 150 || h.UsedByJob != 150 || h.RemainingQuantity != 0 ||
			w.InitialQuantity != 100 || w.PriorUsed != 0 || w.UsedByJob != 50 || w.RemainingQuantity != 50 {
			t.Fatalf("row4 balances = h %+v w %+v", h, w)
		}
		if len(current.Reservations) != 2 {
			t.Fatalf("row4 reservations = %+v", current.Reservations)
		}
		if current.Reservations[0].SourceKind != Hangar || current.Reservations[0].PriorJobID != earlierID ||
			current.Reservations[1].SourceKind != Production || current.Reservations[1].PriorJobID != 0 {
			t.Fatalf("row4 current reservation provenance = %+v", current.Reservations)
		}
	})

	t.Run("row5 incoming only is not finishable", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		facility := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
		jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: 200, Lines: 1, FacilityID: &facility,
		}})
		supply := []SupplyLot{projectionTestSupplyIncoming(100, 1000, 200, 51)}
		_, projections := projectionProcess(t, s, userID, supply)
		projection := projectionForJob(t, projections, jobID)
		step := projectionStepForProduct(t, projection, 100)
		if step.Live.Remaining != 0 || step.Live.AllocatedIncoming != 200 || step.Live.Runs != 0 ||
			step.StockOnly.Remaining != 200 || step.StockOnlyCovered || step.FinishEligible ||
			step.FinishReason != "200 covered by incoming production" {
			t.Fatalf("row5 step = %+v", step)
		}
	})

	t.Run("row6 unrefined conversion on finishes and ships, off gives no credit", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		facilityA := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "reaction")
		jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001,
			RunsPerLine: 1, Lines: 1, FacilityID: &facilityA,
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
		projection := projectionForJob(t, projections, jobID)
		step := projectionStepForProduct(t, projection, 92001)
		if step.Live.Remaining != 0 || step.Live.Runs != 0 || step.Live.AllocatedHangar != 200 ||
			!step.FinishEligible || step.FinishReason != "" {
			t.Fatalf("row6 conversion-on step = %+v", step)
		}
		if len(projection.Reservations) != 1 {
			t.Fatalf("row6 conversion-on reservations = %+v", projection.Reservations)
		}
		r := projection.Reservations[0]
		if r.TypeID != 92001 || r.Quantity != 200 || !r.NeedsShipping || !r.Converted ||
			r.Category != ReprocessingScrap || r.SourceLocationID != 2000 || r.DestinationLocationID != 1000 ||
			len(r.SourceLots) != 1 || r.SourceLots[0] != (StockConversionSource{LotID: 1, Quantity: 5}) {
			t.Fatalf("row6 conversion-on reservation = %+v", r)
		}
		if !projectionBalancePresent(projection.PoolBalances, 94004, 2000, Hangar) ||
			projectionBalance(projection.PoolBalances, 94004, 2000, Hangar).RemainingQuantity != 475 {
			t.Fatalf("row6 byproduct balance = %+v", projection.PoolBalances)
		}

		off, err := ConvertSupply(stock, nil, catalog, ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: false})
		if err != nil {
			t.Fatal(err)
		}
		_, projections = projectionProcess(t, s, userID, off.Lots)
		projection = projectionForJob(t, projections, jobID)
		step = projectionStepForProduct(t, projection, 92001)
		if step.Live.AllocatedHangar != 0 || step.Live.AllocatedIncoming != 0 || step.Live.Runs != 1 ||
			step.Live.Remaining != 200 || step.StockOnly.Remaining != 200 ||
			step.FinishEligible || step.FinishReason != "200 short before production" {
			t.Fatalf("row6 conversion-off step = %+v", step)
		}
		if projectionBalancePresent(projection.PoolBalances, 92001, 2000, Hangar) {
			t.Fatalf("row6 conversion-off unexpectedly credited Neo Mercurite: %+v", projection.PoolBalances)
		}
	})
}

func TestProjectQueueQueueCarryReorderDeleteAndManualFinish(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
	target := []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 200, Lines: 1, FacilityID: &facility,
	}}
	jobA := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target)
	jobB := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target)
	supply := []SupplyLot{
		projectionTestSupplyHangar(100, 1000, 250),
		projectionTestSupplyIncoming(100, 1000, 100, 61),
	}
	_, projections := projectionProcess(t, s, userID, supply)
	a := projectionForJob(t, projections, jobA)
	b := projectionForJob(t, projections, jobB)
	aStep := projectionStepForProduct(t, a, 100)
	bStep := projectionStepForProduct(t, b, 100)
	if aStep.Live.AllocatedHangar != 200 || aStep.Live.AllocatedIncoming != 0 || aStep.Live.Remaining != 0 ||
		!aStep.FinishEligible || aStep.FinishReason != "" ||
		bStep.Live.AllocatedHangar != 50 || bStep.Live.AllocatedIncoming != 100 || bStep.Live.Remaining != 50 ||
		bStep.Live.Runs != 50 || bStep.StockOnly.Remaining != 150 || bStep.StockOnlyCovered || bStep.FinishEligible ||
		bStep.FinishReason != "50 short before production" {
		t.Fatalf("queue carry A=%+v B=%+v", aStep, bStep)
	}
	if len(b.Reservations) != 2 || b.Reservations[0].Quantity != 50 || b.Reservations[0].PriorJobID != jobA ||
		b.Reservations[1].Quantity != 100 || b.Reservations[1].SourceKind != Production {
		t.Fatalf("queue carry B reservations = %+v", b.Reservations)
	}

	// Reorder B before A: the winner reverses.
	rev := projectionRevision(t, s, userID)
	if err := s.Reorder(ctx, userID, rev, []int64{jobB, jobA}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	_, projections = projectionProcess(t, s, userID, supply)
	a = projectionForJob(t, projections, jobA)
	b = projectionForJob(t, projections, jobB)
	aStep = projectionStepForProduct(t, a, 100)
	bStep = projectionStepForProduct(t, b, 100)
	if bStep.Live.AllocatedHangar != 200 || bStep.Live.Remaining != 0 ||
		aStep.Live.AllocatedHangar != 50 || aStep.Live.AllocatedIncoming != 100 || aStep.Live.Remaining != 50 {
		t.Fatalf("reordered queue A=%+v B=%+v", aStep, bStep)
	}

	// Delete A: its supply is released and B is fully covered by hangar stock.
	rev = projectionRevision(t, s, userID)
	if err := s.Delete(ctx, userID, rev, jobA); err != nil {
		t.Fatalf("delete A: %v", err)
	}
	_, projections = projectionProcess(t, s, userID, supply)
	if len(projections) != 1 {
		t.Fatalf("projections after delete = %+v", projections)
	}
	b = projectionForJob(t, projections, jobB)
	bStep = projectionStepForProduct(t, b, 100)
	if bStep.Live.AllocatedHangar != 200 || bStep.Live.Remaining != 0 || bStep.Live.Runs != 0 ||
		!bStep.FinishEligible {
		t.Fatalf("B after deleting A = %+v", bStep)
	}
	if projectionBalance(b.PoolBalances, 100, 1000, Hangar).RemainingQuantity != 50 ||
		projectionBalance(b.PoolBalances, 100, 1000, Production).RemainingQuantity != 100 {
		t.Fatalf("B balances after deleting A = %+v", b.PoolBalances)
	}

	// Manually finishing an uncovered line changes no quantity, purchase or
	// later-job allocation.
	user2 := projectionUser(t, s, pool)
	facility2 := projectionFacility(t, pool, user2, "A", projectionLocation(1000), "manufacturing")
	target2 := []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 200, Lines: 1, FacilityID: &facility2,
	}}
	uncoveredJob := projectionCreateJob(t, s, user2, ProjectionModeStockTarget, target2)
	laterJob := projectionCreateJob(t, s, user2, ProjectionModeStockTarget, target2)
	supply2 := []SupplyLot{
		projectionTestSupplyHangar(100, 1000, 100),
		projectionTestSupplyIncoming(100, 1000, 50, 62),
	}
	_, before := projectionProcess(t, s, user2, supply2)
	beforeUncovered := projectionStepForProduct(t, projectionForJob(t, before, uncoveredJob), 100)
	beforeLater := projectionStepForProduct(t, projectionForJob(t, before, laterJob), 100)
	if beforeUncovered.Live.Remaining != 50 || beforeUncovered.FinishEligible {
		t.Fatalf("uncovered line before mark = %+v", beforeUncovered)
	}
	stepProgress := StepProgressLines(projectionForJob(t, before, uncoveredJob).Gross.Lines)
	if len(stepProgress) != 1 {
		t.Fatalf("uncovered progress steps = %+v", stepProgress)
	}
	rev2 := projectionRevision(t, s, user2)
	if err := s.SetStepState(ctx, user2, rev2, uncoveredJob, stepProgress[0].StepKey, stepProgress[0].Signature, "finish"); err != nil {
		t.Fatalf("manual finish uncovered line: %v", err)
	}
	_, after := projectionProcess(t, s, user2, supply2)
	afterUncovered := projectionStepForProduct(t, projectionForJob(t, after, uncoveredJob), 100)
	afterLater := projectionStepForProduct(t, projectionForJob(t, after, laterJob), 100)
	if !reflect.DeepEqual(afterUncovered.Live, beforeUncovered.Live) ||
		!reflect.DeepEqual(afterLater.Live, beforeLater.Live) ||
		afterUncovered.FinishEligible != beforeUncovered.FinishEligible ||
		!reflect.DeepEqual(projectionForJob(t, after, uncoveredJob).PoolBalances, projectionForJob(t, before, uncoveredJob).PoolBalances) {
		t.Fatalf("manual finish changed quantities: before=%+v/%+v after=%+v/%+v", beforeUncovered, beforeLater, afterUncovered, afterLater)
	}
}

func TestProjectQueueTargetModesHiddenChildrenAndFinalModes(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()

	t.Run("on-hand parent covers hidden child but incoming parent does not", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		facility := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
		// Child product 2 is made through copied blueprint default.
		if _, err := pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
			(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
			VALUES($1,'blueprint',22,true,0,0,100)`, userID); err != nil {
			t.Fatal(err)
		}
		jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 1, RecipeKind: "blueprint", RecipeID: 11, RunsPerLine: 1, Lines: 1, FacilityID: &facility,
		}})

		// On-hand parent finishes; child is hidden and covered, raw 3 absent.
		_, projections := projectionProcess(t, s, userID, []SupplyLot{projectionTestSupplyHangar(1, 1000, 1)})
		projection := projectionForJob(t, projections, jobID)
		parent := projectionStepForProduct(t, projection, 1)
		child := projectionStepForProduct(t, projection, 2)
		if !parent.FinishEligible || parent.Live.Remaining != 0 || !child.FinishEligible ||
			child.Live.Requested != 0 || child.StockOnly.Requested != 0 ||
			!parent.StockOnlyCovered || !child.StockOnlyCovered {
			t.Fatalf("on-hand parent/child = parent %+v child %+v", parent, child)
		}
		// Child gross was present, live expanded no raw demand.
		if child.Gross.Requested != 1 || child.Gross.Runs != 1 {
			t.Fatalf("hidden child gross = %+v", child.Gross)
		}
		for _, row := range projection.Live.Rows {
			if row.TypeID == 3 && row.Intermediate != 0 {
				t.Fatalf("hidden child expanded raw demand live: %+v", projection.Live.Rows)
			}
		}

		// Incoming parent covers live but not stock-only. The parent directly
		// allocated incoming production stays ineligible, while its child has
		// no live demand and is finish-eligible; stock-only coverage stays false.
		_, projections = projectionProcess(t, s, userID, []SupplyLot{projectionTestSupplyIncoming(1, 1000, 1, 71)})
		projection = projectionForJob(t, projections, jobID)
		parent = projectionStepForProduct(t, projection, 1)
		child = projectionStepForProduct(t, projection, 2)
		if parent.Live.Remaining != 0 || parent.Live.AllocatedIncoming != 1 ||
			parent.FinishEligible || parent.FinishReason != "1 covered by incoming production" ||
			parent.StockOnlyCovered || child.Live.Requested != 0 || child.StockOnly.Remaining != 1 ||
			child.StockOnlyCovered || !child.FinishEligible || child.FinishReason != "" {
			t.Fatalf("incoming parent/child = parent %+v child %+v", parent, child)
		}
		for _, row := range projection.Live.Rows {
			if row.TypeID == 3 && row.Intermediate != 0 {
				t.Fatalf("incoming-covered parent expanded child raw live: %+v", projection.Live.Rows)
			}
		}

		// Build-new root covered only by incoming must still not be finishable.
		rev := projectionRevision(t, s, userID)
		if err := s.Delete(ctx, userID, rev, jobID); err != nil {
			t.Fatal(err)
		}
		buildJob := projectionCreateJob(t, s, userID, ProjectionModeBuildNew, []Target{{
			ProductID: 1, RecipeKind: "blueprint", RecipeID: 11, RunsPerLine: 1, Lines: 1, FacilityID: &facility,
		}})
		_, projections = projectionProcess(t, s, userID, []SupplyLot{projectionTestSupplyIncoming(1, 1000, 1, 72)})
		buildProjection := projectionForJob(t, projections, buildJob)
		buildParent := projectionStepForProduct(t, buildProjection, 1)
		if buildParent.Live.Remaining != 0 || buildParent.Live.AllocatedIncoming != 1 ||
			buildParent.Live.Runs != 0 || buildParent.FinishEligible ||
			buildParent.FinishReason != "1 covered by incoming production" {
			t.Fatalf("build-new covered-by-jobs root = %+v", buildParent)
		}
	})

	t.Run("both target modes retain settings and suggest one then two", func(t *testing.T) {
		makeModeJob := func(mode string) (int64, int64) {
			userID := projectionUser(t, s, pool)
			facility := projectionFacility(t, pool, userID, "A", projectionLocation(1000), "manufacturing")
			targets := []Target{{
				ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
				RunsPerLine: 1, Lines: 2, FacilityID: &facility,
			}}
			return userID, projectionCreateJob(t, s, userID, mode, targets)
		}
		buildUser, buildJob := makeModeJob(ProjectionModeBuildNew)
		stockUser, stockJob := makeModeJob(ProjectionModeStockTarget)
		supply := []SupplyLot{
			projectionTestSupplyHangar(100, 1000, 1),
			projectionTestSupplyIncoming(100, 1000, 1, 81),
		}
		_, buildProjections := projectionProcess(t, s, buildUser, supply)
		_, stockProjections := projectionProcess(t, s, stockUser, supply)
		buildStep := projectionStepForProduct(t, projectionForJob(t, buildProjections, buildJob), 100)
		stockStep := projectionStepForProduct(t, projectionForJob(t, stockProjections, stockJob), 100)
		if buildStep.Live.Requested != 2 || buildStep.Live.AllocatedHangar != 0 ||
			buildStep.Live.AllocatedIncoming != 1 || buildStep.Live.Remaining != 1 ||
			buildStep.Live.Runs != 1 || buildStep.Live.Lines != 1 {
			t.Fatalf("build-new one stocked one active = %+v", buildStep.Live)
		}
		if stockStep.Live.AllocatedHangar != 1 || stockStep.Live.AllocatedIncoming != 1 ||
			stockStep.Live.Remaining != 0 || stockStep.Live.Runs != 0 || stockStep.Live.Lines != 0 {
			t.Fatalf("stock-target one stocked one active = %+v", stockStep.Live)
		}

		// After delivery: two in hangar, none active. Build new still suggests
		// two until edited; stock target still suggests zero.
		delivered := []SupplyLot{projectionTestSupplyHangar(100, 1000, 2)}
		_, buildProjections = projectionProcess(t, s, buildUser, delivered)
		_, stockProjections = projectionProcess(t, s, stockUser, delivered)
		buildStep = projectionStepForProduct(t, projectionForJob(t, buildProjections, buildJob), 100)
		stockStep = projectionStepForProduct(t, projectionForJob(t, stockProjections, stockJob), 100)
		if buildStep.Live.AllocatedHangar != 0 || buildStep.Live.Remaining != 2 ||
			buildStep.Live.Runs != 2 || buildStep.Live.Lines != 2 {
			t.Fatalf("build-new after delivery = %+v", buildStep.Live)
		}
		if stockStep.Live.AllocatedHangar != 2 || stockStep.Live.Remaining != 0 || stockStep.Live.Runs != 0 {
			t.Fatalf("stock-target after delivery = %+v", stockStep.Live)
		}
		// Original target definitions were not rewritten by projection.
		for _, check := range []struct {
			userID int64
			mode   string
		}{{buildUser, ProjectionModeBuildNew}, {stockUser, ProjectionModeStockTarget}} {
			_, jobs, err := s.List(ctx, check.userID)
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 1 || jobs[0].Mode != check.mode || len(jobs[0].Targets) != 1 ||
				jobs[0].Targets[0].RunsPerLine != 1 || jobs[0].Targets[0].Lines != 2 {
				t.Fatalf("target settings rewritten: %+v", jobs)
			}
		}
	})
}

func TestProjectQueueMapsFacilityIDsToPhysicalLocations(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Mapped Raitaru", projectionLocation(1000), "manufacturing")
	unbound := projectionFacility(t, pool, userID, "Unbound", nil, "manufacturing")
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 100, Lines: 1, FacilityID: &facility,
	}})
	supply := []SupplyLot{projectionTestSupplyHangar(100, 1000, 100)}
	_, projections := projectionProcess(t, s, userID, supply)
	projection := projectionForJob(t, projections, jobID)
	step := projectionStepForProduct(t, projection, 100)
	if step.SiteID != facility || step.LocationID != 1000 || step.Live.AllocatedHangar != 100 ||
		step.Live.Remaining != 0 || !step.FinishEligible {
		t.Fatalf("facility-mapped step = %+v", step)
	}
	if len(projection.Reservations) != 1 || projection.Reservations[0].NeedsShipping ||
		projection.Reservations[0].LocationUnknown ||
		projection.Reservations[0].DestinationSiteID != facility ||
		projection.Reservations[0].DestinationLocationID != 1000 ||
		projection.Reservations[0].SourceLocationID != 1000 {
		t.Fatalf("facility-mapped reservation = %+v", projection.Reservations)
	}
	// Gross projection equals the existing BuildJobLayout exactly.
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(projection.Gross, layout) {
		t.Fatalf("gross projection differs from BuildJobLayout:\ngross=%+v\nlayout=%+v", projection.Gross, layout)
	}

	// An unbound saved facility keeps an unknown physical destination.
	unboundJob := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 100, Lines: 1, FacilityID: &unbound,
	}})
	// Delete the first job so it does not consume the supply first.
	rev := projectionRevision(t, s, userID)
	if err := s.Delete(ctx, userID, rev, jobID); err != nil {
		t.Fatal(err)
	}
	_, projections = projectionProcess(t, s, userID, supply)
	projection = projectionForJob(t, projections, unboundJob)
	step = projectionStepForProduct(t, projection, 100)
	if step.SiteID != unbound || step.LocationID != 0 || step.Live.AllocatedHangar != 100 || step.Live.Remaining != 0 {
		t.Fatalf("unbound facility step = %+v", step)
	}
	if len(projection.Reservations) != 1 || !projection.Reservations[0].NeedsShipping ||
		!projection.Reservations[0].LocationUnknown ||
		projection.Reservations[0].DestinationLocationID != 0 {
		t.Fatalf("unbound facility reservation = %+v", projection.Reservations)
	}
	// Unbound destination is not shown as ready: Finish eligibility still
	// reflects hangar quantity coverage, while transfer/shipping knowledge is
	// explicitly unknown.
	if !projection.Reservations[0].LocationUnknown {
		t.Fatal("unbound destination should be marked location unknown")
	}
}

type projectionScienceQueryTx struct {
	pgx.Tx
	queries map[string]int
}

func (tx *projectionScienceQueryTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(sql, "FROM sde_invention i"):
		tx.queries["origins"]++
	case strings.Contains(sql, "FROM sde_blueprints WHERE blueprint_type_id=ANY"):
		tx.queries["blueprints"]++
	case strings.Contains(sql, "FROM sde_blueprint_activities"):
		tx.queries["activities"]++
	case strings.Contains(sql, "FROM sde_invention_materials"):
		tx.queries["materials"]++
	case strings.Contains(sql, "LEFT JOIN sde_type_attributes"):
		tx.queries["decryptors"]++
	}
	return tx.Tx.Query(ctx, sql, args...)
}

func TestProjectQueueLoadsScienceReferenceFactsOncePerJob(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id)
		VALUES (34201,'Accelerant Decryptor',1,1304)`); err != nil {
		t.Fatalf("seed decryptor type: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,1)`); err != nil {
		t.Fatalf("seed decryptor attributes: %v", err)
	}
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	decryptor := int64(34201)
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
		RunsPerLine: 4, Lines: 1, FacilityID: &facility, DecryptorOverride: &decryptor,
	}})
	supply := []SupplyLot{projectionTestSupplyHangar(11400, 1000, 2)}
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatalf("list projection jobs: %v", err)
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	counting := &projectionScienceQueryTx{Tx: tx, queries: make(map[string]int)}
	projections, err := s.ProjectQueue(ctx, counting, userID, jobs, supply)
	if err != nil {
		t.Fatalf("project queue: %v", err)
	}
	projection := projectionForJob(t, projections, jobID)
	if len(projection.Gross.Science) != 1 || len(projection.StockOnly.Science) != 1 ||
		len(projection.Live.Science) != 1 {
		t.Fatalf("science counts gross=%+v stock=%+v live=%+v",
			projection.Gross.Science, projection.StockOnly.Science, projection.Live.Science)
	}
	grossScience, liveScience := projection.Gross.Science[0], projection.Live.Science[0]
	if grossScience.Attempts != 6 || liveScience.Attempts != 3 ||
		scienceMaterialsByType(grossScience.Materials)[20172].Quantity != 12 ||
		scienceMaterialsByType(liveScience.Materials)[20172].Quantity != 6 {
		t.Fatalf("per-pass science gross=%+v live=%+v", grossScience, liveScience)
	}
	// loadJobPlanSpec already reads origins, activities and decryptors once;
	// the shared science reference load per job adds exactly one query for
	// each SDE source rather than repeating them for all three passes.
	want := map[string]int{"origins": 2, "blueprints": 1, "activities": 2, "materials": 1, "decryptors": 2}
	if !reflect.DeepEqual(counting.queries, want) {
		t.Fatalf("queue science queries = %+v, want %+v", counting.queries, want)
	}
}

func TestProjectQueueScienceReactionAndPIStepsReexpand(t *testing.T) {
	s, pool := newProjectionFixture(t)
	userID := projectionUser(t, s, pool)
	manufacturing := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	reaction := projectionFacility(t, pool, userID, "Reactor", projectionLocation(3000), "reaction")

	scienceJob := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
		RunsPerLine: 4, Lines: 1, FacilityID: &manufacturing,
	}})
	reactionJob := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 95000, RecipeKind: "reaction", RecipeID: 91100,
		RunsPerLine: 1, Lines: 3, FacilityID: &reaction,
	}})
	piJob := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 96000, RecipeKind: "planetary", RecipeID: 99001,
		RunsPerLine: 2, Lines: 1,
	}})
	supply := []SupplyLot{
		projectionTestSupplyHangar(11400, 1000, 2),
		projectionTestSupplyHangar(20172, 1000, 10),
		projectionTestSupplyHangar(95000, 3000, 1),
		projectionTestSupplyHangar(96000, 5000, 1),
	}
	_, projections := projectionProcess(t, s, userID, supply)
	scienceProjection := projectionForJob(t, projections, scienceJob)
	scienceStep := projectionStepForProduct(t, scienceProjection, 11400)
	if scienceStep.Live.AllocatedHangar != 2 || scienceStep.Live.Remaining != 2 ||
		scienceStep.Live.Runs != 2 || scienceStep.Live.Lines != 1 {
		t.Fatalf("science live step = %+v", scienceStep.Live)
	}
	if len(scienceProjection.Gross.Science) != 1 || len(scienceProjection.Live.Science) != 1 {
		t.Fatalf("science requirements gross=%+v live=%+v", scienceProjection.Gross.Science, scienceProjection.Live.Science)
	}
	grossScience := scienceProjection.Gross.Science[0]
	liveScience := scienceProjection.Live.Science[0]
	if grossScience.RequiredCopies != 4 || grossScience.Attempts != 14 ||
		liveScience.RequiredCopies != 2 || liveScience.Attempts != 7 {
		t.Fatalf("science attempts gross=%+v live=%+v", grossScience, liveScience)
	}
	scienceBought := map[int64]BoughtQuantities{}
	for _, row := range scienceProjection.Bought {
		scienceBought[row.TypeID] = row
	}
	if row := scienceBought[20172]; row.Requested != 14 || row.AllocatedHangar != 10 || row.Remaining != 4 {
		t.Fatalf("science material 20172 = %+v bought=%+v", row, scienceProjection.Bought)
	}
	if row := scienceBought[20424]; row.Requested != 14 || row.AllocatedHangar != 0 || row.Remaining != 14 {
		t.Fatalf("science material 20424 = %+v", row)
	}
	var scienceReservations int
	for _, reservation := range scienceProjection.Reservations {
		if reservation.TypeID == 20172 && reservation.Quantity == 10 && reservation.ConsumerKey == scienceStep.StepKey {
			scienceReservations++
		}
	}
	if scienceReservations != 1 {
		t.Fatalf("science reservations = %+v", scienceProjection.Reservations)
	}

	reactionProjection := projectionForJob(t, projections, reactionJob)
	reactionStep := projectionStepForProduct(t, reactionProjection, 95000)
	if reactionStep.Kind != "reaction" || reactionStep.Live.AllocatedHangar != 1 ||
		reactionStep.Live.Remaining != 2 || reactionStep.Live.Runs != 2 || reactionStep.Live.Lines != 2 ||
		len(projectionStepLinesForTest(reactionProjection.Live, reactionStep.StepKey)) != 2 {
		t.Fatalf("reaction live step = %+v", reactionStep)
	}
	for _, step := range reactionProjection.Live.Steps {
		if step.ProductID == 95000 && (step.ME != 0 || step.TE != 0) {
			t.Fatalf("reaction used research efficiencies: %+v", step)
		}
	}

	piProjection := projectionForJob(t, projections, piJob)
	piStep := projectionStepForProduct(t, piProjection, 96000)
	if piStep.Kind != "planetary" || piStep.Live.AllocatedHangar != 1 ||
		piStep.Live.Remaining != 1 || piStep.Live.Runs != 1 ||
		piStep.SiteID != 0 || piStep.LocationID != 0 {
		t.Fatalf("PI live step = %+v", piStep.Live)
	}
	var piReservation *QueueReservation
	for i := range piProjection.Reservations {
		if piProjection.Reservations[i].TypeID == 96000 {
			piReservation = &piProjection.Reservations[i]
		}
	}
	if piReservation == nil || !piReservation.LocationUnknown || !piReservation.NeedsShipping ||
		piReservation.DestinationSiteID != 0 || piReservation.DestinationLocationID != 0 {
		t.Fatalf("PI reservation = %+v", piProjection.Reservations)
	}
	for _, step := range piProjection.Live.Steps {
		if step.ProductID == 96000 && (step.ME != 0 || step.TE != 0 || step.Site.ID != 0) {
			t.Fatalf("PI step applied site/efficiencies: %+v", step)
		}
	}

	// Fully stock-covered invented step schedules no work and therefore no
	// science requirement in the live pass, while gross still carries one.
	coveredUser := projectionUser(t, s, pool)
	coveredFacility := projectionFacility(t, pool, coveredUser, "Factory", projectionLocation(1000), "manufacturing")
	coveredJob := projectionCreateJob(t, s, coveredUser, ProjectionModeStockTarget, []Target{{
		ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
		RunsPerLine: 4, Lines: 1, FacilityID: &coveredFacility,
	}})
	_, coveredProjections := projectionProcess(t, s, coveredUser, []SupplyLot{
		projectionTestSupplyHangar(11400, 1000, 4),
	})
	covered := projectionForJob(t, coveredProjections, coveredJob)
	coveredStep := projectionStepForProduct(t, covered, 11400)
	if coveredStep.Live.Runs != 0 || coveredStep.Live.Remaining != 0 || !coveredStep.FinishEligible ||
		len(covered.Live.Science) != 0 || len(covered.Gross.Science) != 1 {
		t.Fatalf("covered science step=%+v live science=%+v gross science=%+v", coveredStep,
			covered.Live.Science, covered.Gross.Science)
	}
}

func projectionStepLinesForTest(layout Layout, key string) []GrossLine {
	var out []GrossLine
	for _, line := range layout.Lines {
		if line.StepKey == key {
			out = append(out, line)
		}
	}
	return out
}
