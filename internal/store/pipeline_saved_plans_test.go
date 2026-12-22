package store

import (
	"context"
	"testing"

	"evesynapse/internal/pgtest"
)

// Existing pipeline jobs must keep their queue membership and order when the
// saved-plan column lands. Step 276 defaults queued to true so every row
// created before the upgrade remains in the production queue.
func TestPipelineSavedPlansMigrationKeepsExistingQueue(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn := openBeforeSchemaStep(t, dsn, 276)

	var userID int64
	if err := conn.QueryRowContext(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	var firstID, secondID int64
	if err := conn.QueryRowContext(ctx, `INSERT INTO pipeline_jobs
		(user_id, name, position, target_mode, max_depth)
		VALUES ($1, 'Second', 7, 'build_new', 0) RETURNING id`, userID).Scan(&secondID); err != nil {
		t.Fatalf("seed second job: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `INSERT INTO pipeline_jobs
		(user_id, name, position, target_mode, max_depth)
		VALUES ($1, 'First', 2, 'stock_target', 3) RETURNING id`, userID).Scan(&firstID); err != nil {
		t.Fatalf("seed first job: %v", err)
	}

	var step276 schemaStep
	found := false
	for _, step := range schemaSteps() {
		if step.version == 276 {
			step276, found = step, true
			break
		}
	}
	if !found {
		t.Fatal("schema step 276 is not registered")
	}
	if err := applySchemaStep(ctx, conn, step276); err != nil {
		t.Fatalf("apply step 276: %v", err)
	}
	if n := projectionCount(t, conn,
		`SELECT count(*) FROM schema_migrations WHERE version=276 AND name=$1`, step276.name); n != 1 {
		t.Fatalf("step 276 migration record count = %d, want 1", n)
	}
	rows, err := conn.QueryContext(ctx, `SELECT id, name, position, queued, revision
		FROM pipeline_jobs WHERE user_id=$1 ORDER BY position, id`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type jobRow struct {
		id       int64
		name     string
		position int64
		queued   bool
		revision int64
	}
	var got []jobRow
	for rows.Next() {
		var row jobRow
		if err := rows.Scan(&row.id, &row.name, &row.position, &row.queued, &row.revision); err != nil {
			t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 ||
		got[0].id != firstID || got[0].name != "First" || got[0].position != 2 || !got[0].queued || got[0].revision != 1 ||
		got[1].id != secondID || got[1].name != "Second" || got[1].position != 7 || !got[1].queued || got[1].revision != 1 {
		t.Fatalf("jobs after migration = %+v", got)
	}
}
