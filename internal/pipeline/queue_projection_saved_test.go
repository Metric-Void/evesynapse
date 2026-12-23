package pipeline

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
)

func projectionJobByID(t *testing.T, jobs []Job, jobID int64) Job {
	t.Helper()
	for _, job := range jobs {
		if job.ID == jobID {
			return job
		}
	}
	t.Fatalf("job %d missing", jobID)
	return Job{}
}

func projectionJobsInOrder(t *testing.T, source []Job, order []int64, saved map[int64]bool) []Job {
	t.Helper()
	byID := make(map[int64]Job, len(source))
	for _, job := range source {
		byID[job.ID] = job
	}
	out := make([]Job, 0, len(order))
	for _, id := range order {
		job, ok := byID[id]
		if !ok {
			t.Fatalf("job %d missing from fixture", id)
		}
		job.Saved = saved[id]
		out = append(out, job)
	}
	return out
}

func projectionProjectJobs(t *testing.T, s Store, userID int64, jobs []Job, supply []SupplyLot) []JobProjection {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	projections, err := s.ProjectQueue(ctx, tx, userID, jobs, supply)
	if err != nil {
		t.Fatalf("project queue: %v", err)
	}
	if len(projections) != len(jobs) {
		t.Fatalf("projections=%d want %d", len(projections), len(jobs))
	}
	for i, job := range jobs {
		if projections[i].JobID != job.ID {
			t.Fatalf("projection index %d job=%d want %d", i, projections[i].JobID, job.ID)
		}
	}
	return projections
}

func projectionProjectPage(t *testing.T, s Store, userID int64, jobs []Job, supply []SupplyLot, selected int64) QueuePageProjection {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	page, err := s.ProjectQueuePage(ctx, tx, userID, jobs, supply, selected)
	if err != nil {
		t.Fatalf("project queue page: %v", err)
	}
	return page
}

func TestQueueSupplyAllocatorCloneWithIncomingKeepsLotAndPriorIsolation(t *testing.T) {
	lots := []SupplyLot{
		{TypeID: 100, LocationID: 1000, Kind: Hangar, Quantity: 100,
			OwnerKind: "character", OwnerID: 7, SiteID: 1000, HangarID: 1000},
		{TypeID: 100, LocationID: 1000, Kind: Production, Quantity: 80,
			SourceJobs: []ProductionConversionSource{{JobID: 55, Quantity: 80}}},
		{TypeID: 200, LocationID: 2000, Kind: Hangar, Quantity: 70,
			OwnerKind: "character", OwnerID: 7, SiteID: 2000, HangarID: 2000},
	}
	allocator, err := newQueueSupplyAllocator(lots)
	if err != nil {
		t.Fatal(err)
	}
	queuedDemands := []planAllocationDemand{
		{ProductID: 100, Quantity: 120, DestinationSiteID: 1, DestinationLocationID: 1000,
			ConsumerKey: "queued:100", StepKey: "target:1", TargetIDs: []int64{1}},
		{ProductID: 200, Quantity: 10, DestinationSiteID: 1, DestinationLocationID: 1000,
			ConsumerKey: "queued:200", StepKey: "target:1", TargetIDs: []int64{1}},
	}
	queuedResults, queuedReservations, err := allocator.allocateDemands(100, queuedDemands, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(queuedReservations) != 3 || queuedResults[0].AllocatedHangar != 100 ||
		queuedResults[0].AllocatedIncoming != 20 || queuedResults[1].AllocatedHangar != 10 {
		t.Fatalf("queued allocation results=%+v reservations=%+v", queuedResults, queuedReservations)
	}
	if allocator.remainingType(100) != 60 || allocator.remainingType(200) != 60 {
		t.Fatalf("post-queue remaining 100=%d 200=%d", allocator.remainingType(100), allocator.remainingType(200))
	}

	// Snapshot live lot and job-mark state before saved-plan clones run.
	beforeRemaining := make([]int64, len(allocator.lots))
	beforeUsed := make([][]int64, len(allocator.lots))
	for i := range allocator.lots {
		beforeRemaining[i] = allocator.lots[i].remaining
		beforeUsed[i] = append([]int64(nil), allocator.lots[i].usedByJobs...)
	}

	planDemands := []planAllocationDemand{
		{ProductID: 100, Quantity: 50, DestinationSiteID: 1, DestinationLocationID: 1000,
			ConsumerKey: "plan:100", StepKey: "target:2", TargetIDs: []int64{2}},
		{ProductID: 200, Quantity: 15, DestinationSiteID: 1, DestinationLocationID: 1000,
			ConsumerKey: "plan:200", StepKey: "target:2", TargetIDs: []int64{2}},
	}
	firstPlan := allocator.cloneWithIncoming()
	if firstPlan.remainingType(100) != 60 || firstPlan.remainingType(200) != 60 {
		t.Fatalf("first plan snapshot 100=%d 200=%d, want 60/60", firstPlan.remainingType(100), firstPlan.remainingType(200))
	}
	firstResults, firstReservations, err := firstPlan.allocateDemands(900, planDemands, true)
	if err != nil {
		t.Fatal(err)
	}
	if firstResults[0].AllocatedIncoming != 50 || firstResults[0].AllocatedHangar != 0 || firstResults[0].Remaining != 0 ||
		firstResults[1].AllocatedHangar != 15 || firstResults[1].AllocatedIncoming != 0 || firstResults[1].Remaining != 0 {
		t.Fatalf("first saved plan results=%+v reservations=%+v", firstResults, firstReservations)
	}
	if firstPlan.remainingType(100) != 10 || firstPlan.remainingType(200) != 45 {
		t.Fatalf("first saved plan remaining 100=%d 200=%d, want 10/45", firstPlan.remainingType(100), firstPlan.remainingType(200))
	}
	if len(firstReservations) != 2 {
		t.Fatalf("first saved plan reservations=%+v", firstReservations)
	}
	for _, reservation := range firstReservations {
		if reservation.PriorJobID != 100 || reservation.JobID != 900 {
			t.Fatalf("first saved reservation provenance=%+v, want prior queued job 100", reservation)
		}
	}
	sources := map[SupplyKind]QueueReservation{}
	for _, reservation := range firstReservations {
		sources[reservation.SourceKind] = reservation
	}
	if sources[Hangar].TypeID != 200 || sources[Hangar].Quantity != 15 ||
		sources[Production].TypeID != 100 || sources[Production].Quantity != 50 {
		t.Fatalf("first saved reservation sources=%+v", firstReservations)
	}

	// Marking the saved job and consuming incoming in the clone must not touch
	// the live allocator's lots, remaining totals, or usedByJobs bookkeeping.
	if allocator.remainingType(100) != 60 || allocator.remainingType(200) != 60 {
		t.Fatalf("live allocator mutated by saved plan: 100=%d 200=%d",
			allocator.remainingType(100), allocator.remainingType(200))
	}
	for i := range allocator.lots {
		if allocator.lots[i].remaining != beforeRemaining[i] {
			t.Fatalf("live lot %d remaining=%d want %d", i, allocator.lots[i].remaining, beforeRemaining[i])
		}
		if !reflect.DeepEqual(allocator.lots[i].usedByJobs, beforeUsed[i]) {
			t.Fatalf("live lot %d usedByJobs=%v want %v", i, allocator.lots[i].usedByJobs, beforeUsed[i])
		}
	}

	// A second saved-plan clone starts from the exact same post-queue state and
	// still reports the queued job as prior use, never the first saved plan.
	secondPlan := allocator.cloneWithIncoming()
	secondResults, secondReservations, err := secondPlan.allocateDemands(901, planDemands, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(secondResults, firstResults) {
		t.Fatalf("second saved plan results=%+v want %+v", secondResults, firstResults)
	}
	if len(secondReservations) != len(firstReservations) {
		t.Fatalf("second saved plan reservations=%+v", secondReservations)
	}
	for i := range secondReservations {
		if secondReservations[i].PriorJobID != 100 || secondReservations[i].JobID != 901 {
			t.Fatalf("second saved reservation[%d] provenance=%+v", i, secondReservations[i])
		}
	}
	if secondPlan.remainingType(100) != 10 || secondPlan.remainingType(200) != 45 {
		t.Fatalf("second saved plan remaining 100=%d 200=%d", secondPlan.remainingType(100), secondPlan.remainingType(200))
	}

	// Additional demands by the same saved job keep the queued prior-use ID on
	// each lot and do not leak to another saved clone.
	extra := []planAllocationDemand{{
		ProductID: 200, Quantity: 5, DestinationSiteID: 1, DestinationLocationID: 1000,
		ConsumerKey: "plan:200:again", StepKey: "target:2", TargetIDs: []int64{2},
	}}
	_, extraReservations, err := firstPlan.allocateDemands(900, extra, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(extraReservations) != 1 || extraReservations[0].PriorJobID != 100 || extraReservations[0].Quantity != 5 {
		t.Fatalf("intra-plan extra reservations=%+v", extraReservations)
	}
	thirdPlan := allocator.cloneWithIncoming()
	thirdResults, thirdReservations, err := thirdPlan.allocateDemands(902, planDemands, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(thirdResults, firstResults) {
		t.Fatalf("third saved plan affected by prior saved plans: %+v", thirdResults)
	}
	for _, reservation := range thirdReservations {
		if reservation.PriorJobID != 100 {
			t.Fatalf("third saved reservation prior job=%d want 100", reservation.PriorJobID)
		}
	}
}

func TestProjectQueueSavedPlansSharePostQueueStateAndMoveByFlag(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	target := func(runs int64) []Target {
		return []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: runs, Lines: 1, FacilityID: &facility,
		}}
	}
	queued30 := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(30))
	queued40 := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(40))
	savedA := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(50))
	savedB := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(50))
	_, listed, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	supply := []SupplyLot{projectionTestSupplyHangar(100, 1000, 100)}

	order := []int64{queued30, queued40, savedA, savedB}
	saved := map[int64]bool{savedA: true, savedB: true}
	jobs := projectionJobsInOrder(t, listed, order, saved)
	projections := projectionProjectJobs(t, s, userID, jobs, supply)

	checkSaved := func(projection JobProjection, wantRemaining int64) StepProjection {
		t.Helper()
		step := projectionStepForProduct(t, projection, 100)
		if step.Live.Requested != 50 || step.Live.AllocatedHangar != 50-wantRemaining ||
			step.Live.AllocatedIncoming != 0 || step.Live.Remaining != wantRemaining ||
			step.Live.Runs != wantRemaining || step.Live.LeftInPool != 0 ||
			step.StockOnly.AllocatedHangar != 50-wantRemaining ||
			step.StockOnly.Remaining != wantRemaining ||
			step.FinishEligible != (wantRemaining == 0) {
			t.Fatalf("job %d saved step = %+v want remaining %d", projection.JobID, step, wantRemaining)
		}
		if wantRemaining > 0 && step.FinishReason != "20 short before production" && wantRemaining == 20 {
			t.Fatalf("job %d finish reason=%q", projection.JobID, step.FinishReason)
		}
		if wantRemaining > 0 && wantRemaining == 50 && step.FinishReason != "50 short before production" {
			t.Fatalf("job %d finish reason=%q want 50 short", projection.JobID, step.FinishReason)
		}
		return step
	}
	q30 := projectionForJob(t, projections, queued30)
	q40 := projectionForJob(t, projections, queued40)
	if step := projectionStepForProduct(t, q30, 100); step.Live.AllocatedHangar != 30 || step.Live.Remaining != 0 {
		t.Fatalf("queued30 step=%+v", step)
	}
	if step := projectionStepForProduct(t, q40, 100); step.Live.AllocatedHangar != 40 || step.Live.Remaining != 0 {
		t.Fatalf("queued40 step=%+v", step)
	}
	for _, id := range []int64{savedA, savedB} {
		projection := projectionForJob(t, projections, id)
		checkSaved(projection, 20)
		if len(projection.PriorUsage) != 2 ||
			projection.PriorUsage[0].JobID != queued30 || projection.PriorUsage[0].Quantity != 30 ||
			projection.PriorUsage[1].JobID != queued40 || projection.PriorUsage[1].Quantity != 40 {
			t.Fatalf("job %d prior usage=%+v", id, projection.PriorUsage)
		}
		if len(projection.Reservations) != 1 || projection.Reservations[0].Quantity != 30 ||
			projection.Reservations[0].PriorJobID != queued40 {
			t.Fatalf("job %d reservations=%+v", id, projection.Reservations)
		}
		balance := projectionBalance(projection.PoolBalances, 100, 1000, Hangar)
		if balance.InitialQuantity != 100 || balance.PriorUsed != 70 ||
			balance.UsedByJob != 30 || balance.RemainingQuantity != 0 {
			t.Fatalf("job %d saved balance=%+v", id, balance)
		}
	}

	// Reversing display order, even with saved plans ahead of queued jobs in
	// the input slice, changes no projection result and preserves input indices.
	reordered := projectionJobsInOrder(t, listed,
		[]int64{savedB, queued30, savedA, queued40}, saved)
	reorderedProjections := projectionProjectJobs(t, s, userID, reordered, supply)
	for i, projection := range reorderedProjections {
		want := projectionForJob(t, projections, projection.JobID)
		if !reflect.DeepEqual(projection, want) {
			t.Fatalf("reordered index %d job %d differs\n got=%+v\nwant=%+v", i, projection.JobID, projection, want)
		}
	}

	// Queue savedA by changing only its flag: it now reserves the remaining 30
	// and lacks 20, leaving savedB with no remaining stock and a 50 shortfall.
	queuedAJobs := projectionJobsInOrder(t, listed, order,
		map[int64]bool{savedB: true})
	queuedA := projectionProjectJobs(t, s, userID, queuedAJobs, supply)
	queuedAStep, queuedBStep := projectionStepForProduct(t, projectionForJob(t, queuedA, savedA), 100),
		projectionStepForProduct(t, projectionForJob(t, queuedA, savedB), 100)
	if queuedAStep.Live.AllocatedHangar != 30 || queuedAStep.Live.Remaining != 20 ||
		queuedAStep.Live.Runs != 20 {
		t.Fatalf("queued savedA step=%+v", queuedAStep)
	}
	queuedAProjection := projectionForJob(t, queuedA, savedA)
	if len(queuedAProjection.PriorUsage) != 2 || len(queuedAProjection.Reservations) != 1 ||
		queuedAProjection.Reservations[0].PriorJobID != queued40 {
		t.Fatalf("queued savedA prior=%+v reservations=%+v",
			queuedAProjection.PriorUsage, queuedAProjection.Reservations)
	}
	if queuedBStep.Live.AllocatedHangar != 0 || queuedBStep.Live.Remaining != 50 ||
		queuedBStep.Live.Runs != 50 || queuedBStep.StockOnly.Remaining != 50 ||
		queuedBStep.FinishEligible || queuedBStep.FinishReason != "50 short before production" {
		t.Fatalf("savedB after queuing savedA step=%+v", queuedBStep)
	}
	savedBProjection := projectionForJob(t, queuedA, savedB)
	savedBBalance := projectionBalance(savedBProjection.PoolBalances, 100, 1000, Hangar)
	if savedBBalance.InitialQuantity != 100 || savedBBalance.PriorUsed != 100 ||
		savedBBalance.UsedByJob != 0 || savedBBalance.RemainingQuantity != 0 {
		t.Fatalf("savedB balance after queuing savedA=%+v", savedBBalance)
	}
	if len(savedBProjection.PriorUsage) != 3 ||
		savedBProjection.PriorUsage[2].JobID != savedA ||
		savedBProjection.PriorUsage[2].Quantity != 30 {
		t.Fatalf("savedB prior usage after queuing savedA=%+v", savedBProjection.PriorUsage)
	}

	// Move savedA back to plans: both saved plans independently see the same
	// post-queue 30 again.
	movedBack := projectionProjectJobs(t, s, userID, jobs, supply)
	for _, id := range []int64{savedA, savedB} {
		got := projectionForJob(t, movedBack, id)
		want := projectionForJob(t, projections, id)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("moved back job %d differs\n got=%+v\nwant=%+v", id, got, want)
		}
	}
}

func TestProjectQueueSavedPlansNoQueueSitesIncomingAndCompetingTargets(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	facility := func(userID int64) int64 {
		return projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	}
	savedRun := func(t *testing.T, s Store, userID, facility int64, runs int64) int64 {
		return projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: runs, Lines: 1, FacilityID: &facility,
		}})
	}
	listed := func(t *testing.T, s Store, userID int64) []Job {
		_, jobs, err := s.List(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		return jobs
	}

	t.Run("no queue saved plans do not consume each other", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		fac := facility(userID)
		jobA := savedRun(t, s, userID, fac, 80)
		jobB := savedRun(t, s, userID, fac, 80)
		jobs := projectionJobsInOrder(t, listed(t, s, userID), []int64{jobB, jobA},
			map[int64]bool{jobA: true, jobB: true})
		projections := projectionProjectJobs(t, s, userID, jobs, []SupplyLot{
			projectionTestSupplyHangar(100, 1000, 100),
		})
		for _, id := range []int64{jobA, jobB} {
			projection := projectionForJob(t, projections, id)
			step := projectionStepForProduct(t, projection, 100)
			if step.Live.AllocatedHangar != 80 || step.Live.Remaining != 0 || step.Live.Runs != 0 ||
				!step.FinishEligible {
				t.Fatalf("job %d no-queue step=%+v", id, step)
			}
			balance := projectionBalance(projection.PoolBalances, 100, 1000, Hangar)
			if balance.InitialQuantity != 100 || balance.PriorUsed != 0 ||
				balance.UsedByJob != 80 || balance.RemainingQuantity != 20 {
				t.Fatalf("job %d no-queue balance=%+v", id, balance)
			}
		}
	})

	t.Run("multiple sites allocate independently from each saved snapshot", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		fac := facility(userID)
		jobA := savedRun(t, s, userID, fac, 50)
		jobB := savedRun(t, s, userID, fac, 50)
		jobs := projectionJobsInOrder(t, listed(t, s, userID), []int64{jobA, jobB},
			map[int64]bool{jobA: true, jobB: true})
		projections := projectionProjectJobs(t, s, userID, jobs, []SupplyLot{
			projectionTestSupplyHangar(100, 2000, 20),
			projectionTestSupplyHangar(100, 3000, 60),
		})
		for _, id := range []int64{jobA, jobB} {
			projection := projectionForJob(t, projections, id)
			step := projectionStepForProduct(t, projection, 100)
			if step.Live.AllocatedHangar != 50 || step.Live.Remaining != 0 {
				t.Fatalf("job %d multi-site step=%+v", id, step)
			}
			if len(projection.Reservations) != 2 {
				t.Fatalf("job %d multi-site reservations=%+v", id, projection.Reservations)
			}
			first, second := projection.Reservations[0], projection.Reservations[1]
			if first.SourceLocationID != 2000 || first.Quantity != 20 ||
				second.SourceLocationID != 3000 || second.Quantity != 30 ||
				!first.NeedsShipping || !second.NeedsShipping ||
				first.DestinationLocationID != 1000 || second.DestinationLocationID != 1000 {
				t.Fatalf("job %d multi-site reservations=%+v", id, projection.Reservations)
			}
			at2000 := projectionBalance(projection.PoolBalances, 100, 2000, Hangar)
			at3000 := projectionBalance(projection.PoolBalances, 100, 3000, Hangar)
			if at2000.InitialQuantity != 20 || at2000.UsedByJob != 20 || at2000.RemainingQuantity != 0 ||
				at3000.InitialQuantity != 60 || at3000.UsedByJob != 30 || at3000.RemainingQuantity != 30 {
				t.Fatalf("job %d multi-site balances=%+v %+v", id, at2000, at3000)
			}
		}
	})

	t.Run("incoming supply is shared independently and never finishes stock", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		fac := facility(userID)
		queued := savedRun(t, s, userID, fac, 120)
		savedA := savedRun(t, s, userID, fac, 50)
		savedB := savedRun(t, s, userID, fac, 50)
		jobs := projectionJobsInOrder(t, listed(t, s, userID),
			[]int64{savedA, queued, savedB}, map[int64]bool{savedA: true, savedB: true})
		supply := []SupplyLot{
			projectionTestSupplyHangar(100, 1000, 100),
			projectionTestSupplyIncoming(100, 1000, 100, 611),
		}
		projections := projectionProjectJobs(t, s, userID, jobs, supply)
		queuedStep := projectionStepForProduct(t, projectionForJob(t, projections, queued), 100)
		if queuedStep.Live.AllocatedHangar != 100 || queuedStep.Live.AllocatedIncoming != 20 ||
			queuedStep.Live.Remaining != 0 {
			t.Fatalf("queued incoming step=%+v", queuedStep)
		}
		for _, id := range []int64{savedA, savedB} {
			projection := projectionForJob(t, projections, id)
			step := projectionStepForProduct(t, projection, 100)
			if step.Live.AllocatedHangar != 0 || step.Live.AllocatedIncoming != 50 ||
				step.Live.Remaining != 0 || step.Live.Runs != 0 {
				t.Fatalf("job %d incoming live step=%+v", id, step)
			}
			if step.StockOnly.AllocatedHangar != 0 || step.StockOnly.AllocatedIncoming != 0 ||
				step.StockOnly.Remaining != 50 || step.StockOnlyCovered || step.FinishEligible ||
				step.FinishReason != "50 covered by incoming production" {
				t.Fatalf("job %d incoming stock-only step=%+v", id, step)
			}
			if len(projection.Reservations) != 1 || projection.Reservations[0].SourceKind != Production ||
				projection.Reservations[0].Quantity != 50 ||
				projection.Reservations[0].PriorJobID != queued {
				t.Fatalf("job %d incoming reservations=%+v", id, projection.Reservations)
			}
			production := projectionBalance(projection.PoolBalances, 100, 1000, Production)
			if production.InitialQuantity != 100 || production.PriorUsed != 20 ||
				production.UsedByJob != 50 || production.RemainingQuantity != 30 {
				t.Fatalf("job %d incoming balance=%+v", id, production)
			}
			hangar := projectionBalance(projection.PoolBalances, 100, 1000, Hangar)
			if hangar.InitialQuantity != 100 || hangar.PriorUsed != 100 ||
				hangar.UsedByJob != 0 || hangar.RemainingQuantity != 0 {
				t.Fatalf("job %d incoming hangar balance=%+v", id, hangar)
			}
		}
	})

	t.Run("two targets compete inside one saved plan without affecting another", func(t *testing.T) {
		userID := projectionUser(t, s, pool)
		fac := facility(userID)
		competing, err := s.CreateValidated(ctx, userID, projectionRevision(t, s, userID), Definition{
			Name: "Competing saved plan", Mode: ProjectionModeStockTarget,
			Targets: []Target{
				{ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
					RunsPerLine: 60, Lines: 1, FacilityID: &fac},
				{ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
					RunsPerLine: 60, Lines: 1, FacilityID: &fac},
			},
		})
		if err != nil {
			t.Fatalf("create competing saved plan: %v", err)
		}
		other := savedRun(t, s, userID, fac, 70)
		all := listed(t, s, userID)
		competingJob := projectionJobByID(t, all, competing)
		if len(competingJob.Targets) != 2 {
			t.Fatalf("competing targets=%+v", competingJob.Targets)
		}
		jobs := projectionJobsInOrder(t, all, []int64{competing, other},
			map[int64]bool{competing: true, other: true})
		projections := projectionProjectJobs(t, s, userID, jobs, []SupplyLot{
			projectionTestSupplyHangar(100, 1000, 100),
		})
		competingProjection := projectionForJob(t, projections, competing)
		firstTarget, secondTarget := competingJob.Targets[0], competingJob.Targets[1]
		var firstStep, secondStep StepProjection
		for _, key := range competingProjection.StepOrder {
			step := competingProjection.Steps[key]
			if step.ProductID != 100 || !step.Root {
				continue
			}
			switch step.TargetID {
			case firstTarget.ID:
				firstStep = step
			case secondTarget.ID:
				secondStep = step
			}
		}
		if firstStep.StepKey == "" || secondStep.StepKey == "" {
			t.Fatalf("competing root steps missing: %+v", competingProjection.Steps)
		}
		if firstStep.Live.AllocatedHangar != 60 || firstStep.Live.Remaining != 0 ||
			secondStep.Live.AllocatedHangar != 40 || secondStep.Live.Remaining != 20 ||
			secondStep.Live.Runs != 20 {
			t.Fatalf("competing targets first=%+v second=%+v", firstStep, secondStep)
		}
		balance := projectionBalance(competingProjection.PoolBalances, 100, 1000, Hangar)
		if balance.InitialQuantity != 100 || balance.PriorUsed != 0 ||
			balance.UsedByJob != 100 || balance.RemainingQuantity != 0 {
			t.Fatalf("competing plan balance=%+v", balance)
		}
		otherStep := projectionStepForProduct(t, projectionForJob(t, projections, other), 100)
		if otherStep.Live.AllocatedHangar != 70 || otherStep.Live.Remaining != 0 || otherStep.Live.Runs != 0 {
			t.Fatalf("other saved plan after competing plan step=%+v", otherStep)
		}
	})
}

func TestProjectQueuePageParityWithSavedPlansInAnyInputOrder(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	target := func(runs int64) []Target {
		return []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: runs, Lines: 1, FacilityID: &facility,
		}}
	}
	queuedA := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(20))
	queuedB := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(25))
	savedA := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(40))
	savedB := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target(40))
	_, listed, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	// Put saved plans before queued jobs in the input slice to prove both full
	// and page paths process every queued reservation first regardless of order.
	order := []int64{savedB, queuedB, savedA, queuedA}
	jobs := projectionJobsInOrder(t, listed, order, map[int64]bool{savedA: true, savedB: true})
	supply := []SupplyLot{
		projectionTestSupplyHangar(100, 1000, 100),
		projectionTestSupplyIncoming(100, 1000, 30, 812),
	}
	full := projectionProjectJobs(t, s, userID, jobs, supply)

	for _, tc := range []struct {
		name  string
		index int
	}{
		{"selected saved first with queued later", 0},
		{"selected queued in middle", 1},
		{"selected saved later", 2},
		{"selected queued last", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := projectionProjectPage(t, s, userID, jobs, supply, jobs[tc.index].ID)
			if page.Selected == nil {
				t.Fatal("selected projection missing")
			}
			if !reflect.DeepEqual(*page.Selected, full[tc.index]) {
				t.Fatalf("selected projection differs\n got=%+v\nwant=%+v", *page.Selected, full[tc.index])
			}
			if len(page.StepLines) != len(jobs) {
				t.Fatalf("step lines=%d want %d", len(page.StepLines), len(jobs))
			}
			for i := range jobs {
				want := StepProgressLines(full[i].Gross.Lines)
				if !reflect.DeepEqual(page.StepLines[i], want) {
					t.Fatalf("job %d step lines differ\n got=%+v\nwant=%+v",
						jobs[i].ID, page.StepLines[i], want)
				}
			}
		})
	}

	t.Run("no selected job still returns gross lines in input order", func(t *testing.T) {
		page := projectionProjectPage(t, s, userID, jobs, supply, 0)
		if page.Selected != nil {
			t.Fatalf("selected=%+v want nil", page.Selected)
		}
		for i := range jobs {
			want := StepProgressLines(full[i].Gross.Lines)
			if !reflect.DeepEqual(page.StepLines[i], want) {
				t.Fatalf("job %d step lines differ", jobs[i].ID)
			}
		}
	})

	// Selected saved plan must evaluate queued reservations even when they
	// follow it in the input slice; compare against a request where the
	// selected saved plan is the only saved plan at the end of the slice.
	selectedSaved := projectionJobByID(t, jobs, savedB)
	page := projectionProjectPage(t, s, userID, jobs, supply, selectedSaved.ID)
	if page.Selected == nil || page.Selected.JobID != selectedSaved.ID {
		t.Fatalf("saved selected=%+v", page.Selected)
	}
	step := projectionStepForProduct(t, *page.Selected, 100)
	if step.Live.Requested != 40 || step.Live.AllocatedHangar != 40 ||
		step.Live.AllocatedIncoming != 0 || step.Live.Remaining != 0 || step.Live.Runs != 0 {
		t.Fatalf("saved selected step=%+v", step)
	}
	if len(page.Selected.PriorUsage) != 2 ||
		page.Selected.PriorUsage[0].JobID != queuedB || page.Selected.PriorUsage[0].Quantity != 25 ||
		page.Selected.PriorUsage[1].JobID != queuedA || page.Selected.PriorUsage[1].Quantity != 20 {
		t.Fatalf("saved selected prior usage=%+v", page.Selected.PriorUsage)
	}
	hangar := projectionBalance(page.Selected.PoolBalances, 100, 1000, Hangar)
	if hangar.InitialQuantity != 100 || hangar.PriorUsed != 45 ||
		hangar.UsedByJob != 40 || hangar.RemainingQuantity != 15 {
		t.Fatalf("saved selected hangar balance=%+v", hangar)
	}
}
