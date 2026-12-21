package pipeline

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func newInventionOpsTestStore(t *testing.T) (*Store, *pgxpool.Pool, int64) {
	t.Helper()
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	for _, query := range []string{
		`INSERT INTO sde_groups(group_id,name,category_id) VALUES (1304,'Decryptors',1) ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91001,'Invented Blueprint',1,0),(92001,'Invented Product',1,0),
		 (91101,'Source Blueprint',1,0),(93001,'Invention Input',1,0),
		 (94201,'Accelerant Decryptor',1,1304)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,max_production_limit,copying_time_seconds,invention_time_seconds,is_reaction)
		 VALUES(91001,92001,1,60,100,0,0,false),
		       (91101,93001,1,60,10,120,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES (91001,93001,4)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES (91101,91001,2,0.5)`,
		`INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity) VALUES (91101,93001,3)`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		 (94201,1112,1.2),(94201,1113,2),(94201,1114,10),(94201,1124,1)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed: %v\n%s", err, query)
		}
	}
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return &Store{Pool: pool}, pool, userID
}

func inventionOpsTestLayout(t *testing.T, s *Store, userID, jobID int64) Layout {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func inventionOpsTestRevision(t *testing.T, s *Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func TestInventionOperationKeyIsStableAcrossQuantityEdits(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newInventionOpsTestStore(t)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{
		Name: "Invention job", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	before := inventionOpsTestLayout(t, s, owner, jobID)
	if len(before.Science) != 1 || before.Science[0].Attempts == 0 {
		t.Fatalf("science before edit = %+v", before.Science)
	}
	firstKey := InventionOperationKey(before.Science[0])
	if !InventionOperationExists(before, firstKey) {
		t.Fatalf("operation key %q missing from layout", firstKey)
	}

	rev := inventionOpsTestRevision(t, s, owner)
	_, jobs, err := s.List(ctx, owner)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list before edit: %+v %v", jobs, err)
	}
	edited := jobs[0].Definition
	edited.Targets[0].RunsPerLine = 3
	edited.Targets[0].Lines = 2
	if err := s.UpdateValidated(ctx, owner, rev, jobID, edited); err != nil {
		t.Fatal(err)
	}
	after := inventionOpsTestLayout(t, s, owner, jobID)
	if len(after.Science) != 1 {
		t.Fatalf("science after edit = %+v", after.Science)
	}
	if after.Science[0].Attempts == before.Science[0].Attempts {
		t.Fatalf("quantity edit did not change attempts: %d", after.Science[0].Attempts)
	}
	if got := InventionOperationKey(after.Science[0]); got != firstKey {
		t.Fatalf("operation key changed across quantity edit: %q -> %q", firstKey, got)
	}
	// A different decryptor is incompatible and gets its own operation key.
	withDecryptor := after.Science[0]
	withDecryptor.DecryptorID = 94201
	if got := InventionOperationKey(withDecryptor); got == firstKey {
		t.Fatalf("different decryptor kept key %q", got)
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_invention_ops WHERE job_id=$1`, jobID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Fatalf("status rows before any action = %d", stored)
	}
}

func TestSetInventionStatusLifecycleOwnershipRevisionAndDelete(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newInventionOpsTestStore(t)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{
		Name: "Invention lifecycle", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	layout := inventionOpsTestLayout(t, s, owner, jobID)
	key := InventionOperationKey(layout.Science[0])

	read := func(userID int64) map[string]string {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		got, err := ReadInventionStatuses(ctx, tx, userID, jobID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	rev := inventionOpsTestRevision(t, s, owner)
	for _, status := range []string{InventionStatusStarted, InventionStatusPaused, InventionStatusStarted, InventionStatusFinished} {
		if err := s.SetInventionStatus(ctx, owner, rev, jobID, key, status); err != nil {
			t.Fatalf("set %s: %v", status, err)
		}
		rev++
		if got := inventionOpsTestRevision(t, s, owner); got != rev {
			t.Fatalf("revision after %s = %d, want %d", status, got, rev)
		}
		statuses := read(owner)
		if statuses[key] != status {
			t.Fatalf("stored status = %q, want %q", statuses[key], status)
		}
		if len(statuses) != 1 {
			t.Fatalf("stored statuses = %+v", statuses)
		}
	}
	// Stale revision is rejected without changing status or revision.
	if err := s.SetInventionStatus(ctx, owner, rev-1, jobID, key, InventionStatusPaused); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale invention status error = %v, want ErrConflict", err)
	}
	if got := read(owner)[key]; got != InventionStatusFinished {
		t.Fatalf("stale action changed status to %q", got)
	}
	// Unknown operation keys and invalid states are rejected.
	if err := s.SetInventionStatus(ctx, owner, rev, jobID, "invention:v1;unknown", InventionStatusStarted); !errors.Is(err, ErrConflict) {
		t.Fatalf("unknown operation error = %v, want ErrConflict", err)
	}
	if err := s.SetInventionStatus(ctx, owner, rev, jobID, key, "running"); err == nil {
		t.Fatal("invalid invention status accepted")
	}
	if err := s.SetInventionStatus(ctx, owner, rev, jobID, "", InventionStatusStarted); err == nil {
		t.Fatal("empty operation key accepted")
	}
	// Another owner cannot change the job or read its operation state.
	var other int64
	if err := pool.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	otherRev := inventionOpsTestRevision(t, s, other)
	if err := s.SetInventionStatus(ctx, other, otherRev, jobID, key, InventionStatusStarted); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign invention status error = %v, want ErrNotFound", err)
	}
	if got := read(other); len(got) != 0 {
		t.Fatalf("foreign status leaked: %+v", got)
	}
	// Reset removes the persisted override; a repeat reset still succeeds.
	if err := s.SetInventionStatus(ctx, owner, rev, jobID, key, InventionStatusNotStarted); err != nil {
		t.Fatalf("reset: %v", err)
	}
	rev++
	if got := read(owner); len(got) != 0 {
		t.Fatalf("reset left statuses: %+v", got)
	}
	if err := s.SetInventionStatus(ctx, owner, rev, jobID, key, InventionStatusStarted); err != nil {
		t.Fatalf("start before delete: %v", err)
	}
	rev++
	// Deleting the job cascades its manual invention operations.
	if err := s.Delete(ctx, owner, rev, jobID); err != nil {
		t.Fatalf("delete job: %v", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_invention_ops WHERE job_id=$1`, jobID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("operation rows after job delete = %d", rows)
	}
}
