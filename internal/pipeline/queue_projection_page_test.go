package pipeline

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestProjectQueuePageMatchesFullProjectionAtFirstMidLast(t *testing.T) {
	s, pool := newProjectionFixture(t)
	ctx := context.Background()
	userID := projectionUser(t, s, pool)
	manufacturing := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	reaction := projectionFacility(t, pool, userID, "Reactor", projectionLocation(3000), "reaction")

	jobIDs := []int64{
		projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
			RunsPerLine: 4, Lines: 1, FacilityID: &manufacturing,
		}}),
		projectionCreateJob(t, s, userID, ProjectionModeBuildNew, []Target{{
			ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
			RunsPerLine: 5, Lines: 1, FacilityID: &manufacturing,
		}}),
		projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 1, RecipeKind: "blueprint", RecipeID: 11,
			RunsPerLine: 3, Lines: 1, FacilityID: &manufacturing,
		}}),
		projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 95000, RecipeKind: "reaction", RecipeID: 91100,
			RunsPerLine: 2, Lines: 1, FacilityID: &reaction,
		}}),
		projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
			ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
			RunsPerLine: 6, Lines: 1, FacilityID: &manufacturing,
		}}),
	}
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != len(jobIDs) {
		t.Fatalf("jobs=%d want %d", len(jobs), len(jobIDs))
	}
	supply := []SupplyLot{
		projectionTestSupplyHangar(11400, 1000, 4),
		projectionTestSupplyHangar(200, 1000, 27),
		projectionTestSupplyHangar(20172, 1000, 9),
		projectionTestSupplyHangar(2, 1000, 1),
		projectionTestSupplyHangar(95000, 3000, 1),
		projectionTestSupplyIncoming(200, 1000, 30, 501),
		projectionTestSupplyIncoming(95001, 3000, 4, 502),
	}
	block := func() *pgx.Tx {
		tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		return &tx
	}
	var full []JobProjection
	tx := block()
	full, err = s.ProjectQueue(ctx, *tx, userID, jobs, supply)
	(*tx).Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("full project queue: %v", err)
	}

	for _, tc := range []struct {
		name  string
		index int
	}{
		{"first", 0},
		{"mid", len(jobs) / 2},
		{"last", len(jobs) - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := block()
			page, err := s.ProjectQueuePage(ctx, *tx, userID, jobs, supply, jobs[tc.index].ID)
			(*tx).Rollback(ctx) //nolint:errcheck
			if err != nil {
				t.Fatalf("page project queue: %v", err)
			}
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
					t.Fatalf("job %d step lines differ\n got=%+v\nwant=%+v", jobs[i].ID, page.StepLines[i], want)
				}
			}
		})
	}

	t.Run("no selected job", func(t *testing.T) {
		tx := block()
		page, err := s.ProjectQueuePage(ctx, *tx, userID, jobs, supply, 0)
		(*tx).Rollback(ctx) //nolint:errcheck
		if err != nil {
			t.Fatalf("page project queue: %v", err)
		}
		if page.Selected != nil {
			t.Fatalf("selected projection = %+v, want nil", page.Selected)
		}
		for i := range jobs {
			want := StepProgressLines(full[i].Gross.Lines)
			if !reflect.DeepEqual(page.StepLines[i], want) {
				t.Fatalf("job %d step lines differ", jobs[i].ID)
			}
		}
	})

	t.Run("invalid mode errors match", func(t *testing.T) {
		bad := append([]Job(nil), jobs...)
		bad[len(bad)-1].Mode = "invalid"
		tx := block()
		_, fullErr := s.ProjectQueue(ctx, *tx, userID, bad, supply)
		(*tx).Rollback(ctx) //nolint:errcheck
		tx = block()
		_, pageErr := s.ProjectQueuePage(ctx, *tx, userID, bad, supply, jobs[0].ID)
		(*tx).Rollback(ctx) //nolint:errcheck
		if fullErr == nil || pageErr == nil || fullErr.Error() != pageErr.Error() {
			t.Fatalf("errors full=%v page=%v", fullErr, pageErr)
		}
	})
}
