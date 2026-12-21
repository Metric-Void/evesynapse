package pipeline

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestStep11QueueProjectionInvariantsSupplyConservationAndNoProgressMutation
// exercises the queue projection as a read-only calculation: repeated runs and
// reordered supply lots are deterministic, allocation arithmetic conserves
// every unit, every pool balance closes, and saved manual progress/job
// definitions are never modified. It uses the disposable per-test database
// from newProjectionFixture (no shared database, no ESI).
func TestStep11QueueProjectionInvariantsSupplyConservationAndNoProgressMutation(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	userID := projectionUser(t, s, pool)
	facility := projectionFacility(t, pool, userID, "Invariant Site", projectionLocation(1000), "manufacturing")
	target := []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 200, Lines: 1, FacilityID: &facility,
	}}
	jobA := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target)
	_ = projectionCreateJob(t, s, userID, ProjectionModeStockTarget, target)

	// Save a real manual mark so the snapshots below prove calculations never
	// move progress or queue revisions.
	layout, err := buildProjectionLayout(t, s, userID, jobA)
	if err != nil {
		t.Fatal(err)
	}
	stepLines := StepProgressLines(layout.Lines)
	if len(stepLines) != 1 {
		t.Fatalf("progress lines = %+v", stepLines)
	}
	rev := projectionRevision(t, s, userID)
	if err := s.SetStepState(ctx, userID, rev, jobA, stepLines[0].StepKey, stepLines[0].Signature, "start"); err != nil {
		t.Fatalf("seed progress mark: %v", err)
	}
	rev = projectionRevision(t, s, userID)
	beforeRevision, beforeJobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	beforeProgress := projectionProgress(t, s, userID)
	if len(beforeProgress[jobA]) != 1 {
		t.Fatalf("seed progress missing: %+v", beforeProgress)
	}
	beforeRevision = rev

	supply := []SupplyLot{
		{TypeID: 100, LocationID: 1000, Kind: Hangar, Quantity: 250, OwnerKind: "character", OwnerID: 77, SiteID: 1000, HangarID: 1001,
			SourceLots: []StockConversionSource{{LotID: 11, Quantity: 250}}},
		{TypeID: 100, LocationID: 1000, Kind: Production, Quantity: 100,
			SourceJobs: []ProductionConversionSource{{JobID: 61, Quantity: 100}}},
		{TypeID: 200, LocationID: 1000, Kind: Hangar, Quantity: 500, OwnerKind: "character", OwnerID: 78, SiteID: 1000, HangarID: 1002,
			SourceLots: []StockConversionSource{{LotID: 12, Quantity: 500}}},
	}
	supplyCopy := append([]SupplyLot(nil), supply...)
	for i := range supplyCopy {
		supplyCopy[i].SourceLots = append([]StockConversionSource(nil), supply[i].SourceLots...)
		supplyCopy[i].SourceJobs = append([]ProductionConversionSource(nil), supply[i].SourceJobs...)
	}

	project := func(input []SupplyLot) []JobProjection {
		t.Helper()
		_, currentJobs, err := s.List(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		projections, err := s.ProjectQueue(ctx, tx, userID, currentJobs, input)
		if err != nil {
			t.Fatalf("ProjectQueue: %v", err)
		}
		return projections
	}

	first := project(supply)
	second := project(supply)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated projection was not deterministic:\nfirst=%+v\nsecond=%+v", first, second)
	}
	// Reverse independent input lot order: canonical allocator ordering must
	// produce identical quantities, balances, reservations and provenance.
	reordered := []SupplyLot{supply[2], supply[1], supply[0]}
	third := project(reordered)
	if !reflect.DeepEqual(first, third) {
		t.Fatalf("reordered supply changed projection:\nfirst=%+v\nthird=%+v", first, third)
	}
	if !reflect.DeepEqual(supply, supplyCopy) {
		t.Fatalf("calculation mutated caller supply: before=%+v after=%+v", supplyCopy, supply)
	}

	// Gross totals are the same calculation as the direct job layout.
	for _, job := range beforeJobs {
		var direct Layout
		direct, err = buildProjectionLayout(t, s, userID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		var projected *JobProjection
		for i := range first {
			if first[i].JobID == job.ID {
				projected = &first[i]
				break
			}
		}
		if projected == nil {
			t.Fatalf("projection for job %d missing", job.ID)
		}
		if !reflect.DeepEqual(projected.Gross.Rows, direct.Rows) ||
			len(projected.Gross.Steps) != len(direct.Steps) ||
			len(projected.Gross.Lines) != len(direct.Lines) {
			t.Fatalf("job %d gross differs from direct layout: projection=%+v direct=%+v", job.ID, projected.Gross, direct)
		}
	}

	for _, projection := range first {
		for key, step := range projection.Steps {
			for label, q := range map[string]StepSupplyQuantities{
				"gross": step.Gross, "live": step.Live, "stock": step.StockOnly,
			} {
				if q.Requested < 0 || q.AllocatedHangar < 0 || q.AllocatedIncoming < 0 ||
					q.Allocated < 0 || q.Remaining < 0 || q.Runs < 0 || q.Output < 0 ||
					q.BatchExcess < 0 || q.Lines < 0 || q.LeftInPool < 0 {
					t.Fatalf("job %d step %s %s negative quantity: %+v", projection.JobID, key, label, q)
				}
				if q.Allocated != q.AllocatedHangar+q.AllocatedIncoming {
					t.Fatalf("job %d step %s %s allocated=%d != hangar+incoming=%d",
						projection.JobID, key, label, q.Allocated, q.AllocatedHangar+q.AllocatedIncoming)
				}
				if q.AllocatedHangar+q.AllocatedIncoming+q.Remaining != q.Requested {
					t.Fatalf("job %d step %s %s conservation: %d+%d+%d != %d",
						projection.JobID, key, label, q.AllocatedHangar, q.AllocatedIncoming, q.Remaining, q.Requested)
				}
				if int64(len(q.LineRuns)) != q.Lines {
					t.Fatalf("job %d step %s %s lines=%d lineRuns=%v", projection.JobID, key, label, q.Lines, q.LineRuns)
				}
				var lineRuns int64
				for _, runs := range q.LineRuns {
					if runs <= 0 {
						t.Fatalf("job %d step %s %s non-positive line runs: %+v", projection.JobID, key, label, q.LineRuns)
					}
					lineRuns += runs
				}
				if q.Lines > 0 && lineRuns != q.Runs {
					t.Fatalf("job %d step %s %s line run sum=%d != runs=%d", projection.JobID, key, label, lineRuns, q.Runs)
				}
			}
		}
		for _, balance := range projection.PoolBalances {
			if balance.InitialQuantity < 0 || balance.PriorUsed < 0 || balance.UsedByJob < 0 || balance.RemainingQuantity < 0 {
				t.Fatalf("job %d negative pool balance: %+v", projection.JobID, balance)
			}
			if balance.InitialQuantity-balance.PriorUsed-balance.UsedByJob != balance.RemainingQuantity {
				t.Fatalf("job %d pool balance does not close: %+v", projection.JobID, balance)
			}
		}
		used := map[struct {
			TypeID, LocationID int64
			Kind               SupplyKind
		}]int64{}
		for _, r := range projection.Reservations {
			if r.Quantity <= 0 || (r.SourceKind != Hangar && r.SourceKind != Production) {
				t.Fatalf("job %d invalid reservation: %+v", projection.JobID, r)
			}
			used[struct {
				TypeID, LocationID int64
				Kind               SupplyKind
			}{r.TypeID, r.SourceLocationID, r.SourceKind}] += r.Quantity
		}
		for _, balance := range projection.PoolBalances {
			key := struct {
				TypeID, LocationID int64
				Kind               SupplyKind
			}{balance.TypeID, balance.LocationID, balance.Kind}
			if used[key] != balance.UsedByJob {
				t.Fatalf("job %d pool %+v usedByJob=%d reservations=%d", projection.JobID, key, balance.UsedByJob, used[key])
			}
		}
	}

	afterRevision, afterJobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	afterProgress := projectionProgress(t, s, userID)
	if beforeRevision != afterRevision || afterRevision != rev ||
		!reflect.DeepEqual(beforeJobs, afterJobs) || !reflect.DeepEqual(beforeProgress, afterProgress) {
		t.Fatalf("projection calculation mutated persisted state: revision %d->%d jobsEqual=%v progressEqual=%v",
			beforeRevision, afterRevision, reflect.DeepEqual(beforeJobs, afterJobs), reflect.DeepEqual(beforeProgress, afterProgress))
	}
}

func buildProjectionLayout(t *testing.T, s Store, userID, jobID int64) (Layout, error) {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Layout{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	return s.BuildJobLayout(ctx, tx, userID, jobID)
}

func projectionProgress(t *testing.T, s Store, userID int64) map[int64][]Progress {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	out, err := ReadProgress(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func step11Bounded(v int64, mod int64) int64 {
	if mod <= 0 {
		mod = 1
	}
	r := v % mod
	if r < 0 {
		r = -r
	}
	return r
}

// FuzzStep11CyclicRecipesAndInvalidQuantities keeps graph/net code honest under
// generated cycles, self-references, duplicates and invalid quantities. The
// seeds run during an ordinary go test; `-fuzz` explores mutations.
func FuzzStep11CyclicRecipesAndInvalidQuantities(f *testing.F) {
	f.Add(uint8(0), int64(1), int64(1))
	f.Add(uint8(1), int64(0), int64(-1))
	f.Add(uint8(2), int64(9223372036854775807), int64(2))
	f.Fuzz(func(t *testing.T, shape uint8, output, qty int64) {
		output = step11Bounded(output, 7)
		qty = step11Bounded(qty, 50)
		if shape%3 == 0 {
			output = 0
		}
		if shape%5 == 0 {
			qty = -qty
		}
		recipes := []Recipe{
			{ProductID: 1, Output: output, Inputs: []Ingredient{{TypeID: 2, Quantity: qty}}},
			{ProductID: 2, Output: 1, Inputs: []Ingredient{{TypeID: 3, Quantity: 1}}},
		}
		if shape%2 == 0 {
			recipes[1].Inputs = append(recipes[1].Inputs, Ingredient{TypeID: 1, Quantity: 1})
		}
		if shape%7 == 0 {
			recipes = append(recipes, Recipe{ProductID: 1, Output: 1})
		}
		targets := []Ingredient{{TypeID: 1, Quantity: qty}}
		rows, err := Gross(targets, recipes)
		if err == nil {
			for _, row := range rows {
				if row.Final < 0 || row.Intermediate < 0 || row.Runs < 0 || row.Produced < 0 {
					t.Fatalf("Gross returned negative row for shape=%d output=%d qty=%d: %+v", shape, output, qty, rows)
				}
			}
		}
		netRows, _, _, netErr := NetSupply(targets, []NetRecipe{{Recipe: recipes[0]}},
			[]SupplyLot{{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: step11Bounded(qty, 20)}}, 10, false)
		if netErr == nil {
			for _, row := range netRows {
				if row.Final < 0 || row.Intermediate < 0 || row.Runs < 0 || row.Produced < 0 || row.Remaining < 0 {
					t.Fatalf("NetSupply returned negative row for shape=%d qty=%d: %+v", shape, qty, netRows)
				}
			}
		}
	})
}
