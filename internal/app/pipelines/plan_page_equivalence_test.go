package pipelines

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/app/module"
	"evesynapse/internal/pipeline"
)

type planPageTestDeps struct {
	module.Deps
	userID int64
}

func (d planPageTestDeps) UserID(context.Context) int64 { return d.userID }

func seedPlanPageTestMarks(t *testing.T, pool *pgxpool.Pool, s pipeline.Store, userID, jobID int64) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("layout job %d: %v", jobID, err)
	}
	steps := pipeline.StepProgressLines(layout.Lines)
	if len(steps) < 2 {
		t.Fatalf("job %d steps = %d, want root and component", jobID, len(steps))
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	statusRoot := "started"
	if jobID%2 == 0 {
		statusRoot = "finished"
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
		VALUES($1,$2,'step',$3,$4,$5,$6,CASE WHEN $4='finished' THEN $6::timestamptz ELSE NULL END,$6),
		      ($1,$7,'step',$8,'finished',$9,$6,$6,$6)`,
		jobID, steps[0].StepKey, steps[0].Signature, statusRoot, "root note",
		now, steps[1].StepKey, steps[1].Signature, "component note"); err != nil {
		t.Fatalf("seed marks job %d: %v", jobID, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
		VALUES($1,'target:999','slot:0','gross:v1;root;product=92101;recipe=blueprint:91101','finished','old mark',$2,$2,$2)`,
		jobID, now); err != nil {
		t.Fatalf("seed obsolete mark job %d: %v", jobID, err)
	}
}

func TestLoadPlansPageEquivalenceFirstMidLastAndQueueSummaries(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)

	var jobIDs []int64
	for i := 0; i < 3; i++ {
		id, _ := finishTestJob(t, s, userID, true, pipeline.ProjectionModeStockTarget)
		jobIDs = append(jobIDs, id)
	}
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	revision, _, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("jobs = %d, want 3", len(jobs))
	}
	for _, id := range jobIDs {
		seedPlanPageTestMarks(t, pool, s, userID, id)
	}
	supply := []pipeline.SupplyLot{
		{TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 1, OwnerKind: "character", OwnerID: 7},
		{TypeID: 93101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 3, OwnerKind: "character", OwnerID: 7},
		{TypeID: 95101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 20, OwnerKind: "character", OwnerID: 7},
		{TypeID: 92101, LocationID: 777, Kind: pipeline.Production, Quantity: 2,
			SourceJobs: []pipeline.ProductionConversionSource{{JobID: 501, Quantity: 2}}},
	}

	marks := map[int64][]pipeline.Progress{}
	stepLinesByJob := map[int64][]pipeline.GrossLine{}
	fullByJob := map[int64]pipeline.JobProjection{}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	allMarks, err := pipeline.ReadProgress(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	full, err := s.ProjectQueue(ctx, tx, userID, jobs, supply)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("full ProjectQueue: %v", err)
	}
	for i, job := range jobs {
		marks[job.ID] = allMarks[job.ID]
		stepLinesByJob[job.ID] = pipeline.StepProgressLines(full[i].Gross.Lines)
		fullByJob[job.ID] = full[i]
	}

	expectedProgress := map[int64]progressSummary{}
	for _, job := range jobs {
		expectedProgress[job.ID], _, _ = summarize(stepLinesByJob[job.ID], marks[job.ID], false)
	}

	deps := planPageTestDeps{userID: userID}
	p := page{Deps: deps, store: s}
	for _, tc := range []struct {
		name  string
		index int
	}{
		{"first", 0},
		{"mid", len(jobs) / 2},
		{"last", len(jobs) - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := jobs[tc.index]
			v := view{
				Revision: revision, Jobs: jobs, Selected: selected, View: "plan",
				Mode: selected.Mode, PlanGroup: "grouped", supply: supply,
			}
			tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
			if err != nil {
				t.Fatal(err)
			}
			err = p.loadPlans(ctx, tx, &v)
			tx.Rollback(ctx) //nolint:errcheck
			if err != nil {
				t.Fatalf("loadPlans: %v", err)
			}
			if !reflect.DeepEqual(v.Progress, expectedProgress) {
				t.Fatalf("queue progress summaries differ\n got=%+v\nwant=%+v", v.Progress, expectedProgress)
			}
			summary, expectedLines, expectedObsolete := summarize(stepLinesByJob[selected.ID], marks[selected.ID], true)
			if v.Progress[selected.ID] != summary {
				t.Fatalf("selected progress = %+v, want %+v", v.Progress[selected.ID], summary)
			}
			if len(v.Lines) != len(expectedLines) {
				t.Fatalf("selected lines = %d, want %d", len(v.Lines), len(expectedLines))
			}
			sameTime := func(a, b *time.Time) bool {
				if a == nil || b == nil {
					return a == b
				}
				return a.Equal(*b)
			}
			for i := range expectedLines {
				got, want := v.Lines[i], expectedLines[i]
				if got.StepKey != want.StepKey || got.Signature != want.Signature ||
					got.Status != want.Status || got.Note != want.Note ||
					!sameTime(got.StartedAt, want.StartedAt) || !sameTime(got.FinishedAt, want.FinishedAt) {
					t.Fatalf("selected line %d differs\n got=%+v\nwant=%+v", i, got, want)
				}
			}
			if len(v.Obsolete) != len(expectedObsolete) || len(v.Obsolete) != 1 ||
				v.Obsolete[0].Note != "old mark" || v.Obsolete[0].Status != "finished" {
				t.Fatalf("selected obsolete = %+v, want %+v", v.Obsolete, expectedObsolete)
			}
			if len(v.LineGroups) == 0 {
				t.Fatal("selected line groups missing")
			}
			if fullSel := fullByJob[selected.ID]; len(fullSel.Reservations) == 0 && len(fullSel.PoolBalances) == 0 {
				t.Fatal("reference projection unexpectedly empty")
			}
		})
	}
}
