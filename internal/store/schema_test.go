package store

// Tests for the schema bootstrap (schema.go): every step is recorded
// in schema_migrations, a database from before that record existed
// is adopted without re-running anything, and a step that fails
// leaves nothing behind.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"

	"evesynapse/internal/pgtest"
)

func recordedSchemaSteps(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	return n
}

// TestEverySchemaFileIsAStep: a file in schema_pg that schemaSteps does
// not list never runs, and nothing else notices until the table it
// creates is missing in production.
func TestEverySchemaFileIsAStep(t *testing.T) {
	steps := map[int]bool{}
	for _, s := range schemaSteps() {
		steps[s.version] = true
	}
	files, err := os.ReadDir("schema_pg")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		var v int
		if _, err := fmt.Sscanf(f.Name(), "%03d_", &v); err != nil || !steps[v] {
			t.Errorf("schema_pg/%s is not a step in schemaSteps", f.Name())
		}
	}
}

func publicTableCount(t *testing.T, conn *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(
		`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1`, table,
	).Scan(&n); err != nil {
		t.Fatalf("look up table %s: %v", table, err)
	}
	return n
}

// TestSchemaStepsRecordedOnce: a fresh database records every
// step, and opening it again records nothing more.
func TestSchemaStepsRecordedOnce(t *testing.T) {
	dsn := pgtest.FreshDSN(t)
	want := len(schemaSteps())
	for pass := 1; pass <= 2; pass++ {
		conn, pool, err := Open(context.Background(), dsn)
		if err != nil {
			t.Fatalf("open %d: %v", pass, err)
		}
		got := recordedSchemaSteps(t, conn)
		conn.Close()
		pool.Close()
		if got != want {
			t.Fatalf("open %d: %d steps recorded, want %d", pass, got, want)
		}
	}
}

// TestSchemaConcurrentFreshStart: two processes booting on the same
// empty database at once must both succeed. The ledger is created
// under the migration lock, so CREATE TABLE IF NOT EXISTS cannot race
// in the system catalogs.
func TestSchemaConcurrentFreshStart(t *testing.T) {
	ctx := context.Background()
	want := len(schemaSteps())
	for attempt := 0; attempt < 4; attempt++ {
		dsn := pgtest.FreshDSN(t)
		start := make(chan struct{})
		type result struct {
			count int
			err   error
		}
		results := make([]result, 2)
		var wg sync.WaitGroup
		for i := range results {
			wg.Go(func() {
				<-start
				conn, pool, err := Open(ctx, dsn)
				if err != nil {
					results[i].err = err
					return
				}
				results[i].err = conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&results[i].count)
				pool.Close()
				conn.Close()
			})
		}
		close(start)
		wg.Wait()
		for i, r := range results {
			if r.err != nil {
				t.Fatalf("attempt %d: concurrent fresh Open %d: %v", attempt, i, r.err)
			}
			if r.count != want {
				t.Fatalf("attempt %d: handle %d recorded %d steps, want %d", attempt, i, r.count, want)
			}
		}
	}
}

func TestSchemaReconcilesForkMigrationNumbers(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the collision on a database that already ran the fork steps.
	_, err = conn.Exec(`ALTER TABLE fit_browse_groups DROP COLUMN icon_type_id, DROP COLUMN family_counts;
		DELETE FROM schema_migrations WHERE version IN (237, 238);
		UPDATE schema_migrations SET version = version - 13, applied_at = '2025-01-01 00:00:00+00'
		WHERE version IN (250, 251)`)
	pool.Close()
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		conn, pool, err = Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var count int
		err = conn.QueryRow(`SELECT count(*) FROM schema_migrations
			WHERE (version, name) IN ((237, 'fit_browse_icons'), (238, 'fit_browse_family_counts'))
			OR ((version, name) IN ((250, 'webauthn_credential_flags'), (251, 'market_maintenance'))
				AND applied_at = '2025-01-01 00:00:00+00')`).Scan(&count)
		pool.Close()
		conn.Close()
		if err != nil || count != 4 {
			t.Fatalf("found %d of 4 expected migration records: %v", count, err)
		}
	}
}

func TestSchemaReconcilesCorpAssetMigrationNumbers(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(`UPDATE schema_migrations SET version = 245, applied_at = '2025-01-01 00:00:00+00' WHERE version = 246;
		UPDATE schema_migrations SET version = 246, applied_at = '2025-01-01 00:00:00+00' WHERE version = 247;
		UPDATE schema_migrations SET version = 247, applied_at = '2025-01-01 00:00:00+00' WHERE version = 248`)
	pool.Close()
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		conn, pool, err = Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var count int
		err = conn.QueryRow(`SELECT count(*) FROM schema_migrations
			WHERE (version = 241 AND name = 'mark_unconstrained')
			OR ((version, name) IN ((246, 'corp_asset_settings'), (247, 'corp_snapshot_provenance'), (248, 'corp_asset_values'))
				AND applied_at = '2025-01-01 00:00:00+00')`).Scan(&count)
		pool.Close()
		conn.Close()
		if err != nil || count != 4 {
			t.Fatalf("found %d of 4 expected migration records: %v", count, err)
		}
	}
}

func TestSchemaReconcilesPreviousForkMigrations241And242(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(`DROP INDEX idx_sde_types_lower_name;
		DELETE FROM schema_migrations WHERE version = 242;
		UPDATE schema_migrations SET version = 245,
			applied_at = '2025-01-01 00:00:00+00' WHERE version = 241;
		UPDATE schema_migrations SET version = version - 9, applied_at = '2025-01-01 00:00:00+00'
		WHERE version IN (250, 251)`)
	pool.Close()
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		conn, pool, err = Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var count int
		var indexed bool
		err = conn.QueryRow(`SELECT
			(SELECT count(*) FROM schema_migrations
			 WHERE (version, name) IN ((241, 'mark_unconstrained'), (250, 'webauthn_credential_flags'), (251, 'market_maintenance'))
			   AND applied_at = '2025-01-01 00:00:00+00'),
			to_regclass('public.idx_sde_types_lower_name') IS NOT NULL`).Scan(&count, &indexed)
		pool.Close()
		conn.Close()
		if err != nil || count != 3 || !indexed {
			t.Fatalf("found %d of 3 original migration records; performance index present: %t; query error: %v", count, indexed, err)
		}
	}
}

// TestSchemaAdoptsDatabaseWithoutRecord: a database created before
// schema_migrations existed has its tables but no record of them.
// Opening it must record the steps whose objects are already there
// without running them again (re-running the baseline would fail
// on its first CREATE TABLE), and apply only the step it is
// actually missing.
func TestSchemaAdoptsDatabaseWithoutRecord(t *testing.T) {
	dsn := pgtest.FreshDSN(t)
	conn, pool, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	// Rewind to an install that stopped one step short and never
	// had the record: drop the record and the newest step's table.
	for _, stmt := range []string{`DROP TABLE schema_migrations`, `DROP TABLE clone_names`} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	conn.Close()
	pool.Close()

	conn, pool, err = Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("reopen without a record: %v", err)
	}
	defer pool.Close()
	defer conn.Close()
	if got, want := recordedSchemaSteps(t, conn), len(schemaSteps()); got != want {
		t.Fatalf("%d steps recorded after adoption, want %d", got, want)
	}
	if publicTableCount(t, conn, "clone_names") != 1 {
		t.Fatal("the missing step's table was not created on reopen")
	}
}

// TestSchemaStepIsAtomic: a step is all-or-nothing. When one of
// its statements fails, the ones before it roll back with it and
// the step is not recorded, so the next start runs it again from
// the top instead of mistaking a half-built schema for a finished
// one.
func TestSchemaStepIsAtomic(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	broken := schemaStep{
		version: 9001,
		name:    "atomic_probe",
		script: `CREATE TABLE schema_atomic_probe (id BIGINT PRIMARY KEY);
CREATE TABLE schema_atomic_probe (id BIGINT PRIMARY KEY);`,
	}
	if err := applySchemaStep(ctx, conn, broken); err == nil {
		t.Fatal("a step with a failing statement reported success")
	}
	if publicTableCount(t, conn, "schema_atomic_probe") != 0 {
		t.Fatal("the failed step left its first table behind")
	}
	var recorded int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 9001`).Scan(&recorded); err != nil {
		t.Fatalf("count record: %v", err)
	}
	if recorded != 0 {
		t.Fatal("the failed step was recorded as applied")
	}

	// Repaired, the same step applies and is recorded; applying it
	// again is a no-op (running it twice would fail on the table).
	fixed := broken
	fixed.script = `CREATE TABLE schema_atomic_probe (id BIGINT PRIMARY KEY);`
	for pass := 1; pass <= 2; pass++ {
		if err := applySchemaStep(ctx, conn, fixed); err != nil {
			t.Fatalf("apply %d of the repaired step: %v", pass, err)
		}
	}
	if publicTableCount(t, conn, "schema_atomic_probe") != 1 {
		t.Fatal("the repaired step did not create its table")
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 9001`).Scan(&recorded); err != nil {
		t.Fatalf("count record: %v", err)
	}
	if recorded != 1 {
		t.Fatalf("repaired step recorded %d times, want 1", recorded)
	}
}

// userOwnedTables are the per-user tables step 007 ties to users.
var userOwnedTables = []struct {
	name   string
	insert string // inserts one row for user $1
}{
	{"local_fittings", `INSERT INTO local_fittings (user_id, name) VALUES ($1, 'fit')`},
	{"restock_targets", `INSERT INTO restock_targets (user_id, type_id) VALUES ($1, 34)`},
	{"clone_names", `INSERT INTO clone_names (user_id, character_id, clone_id) VALUES ($1, 90000001, 1)`},
	{"wallet_history", `INSERT INTO wallet_history (user_id, character_id, day, balance, sampled_at) VALUES ($1, 0, '2026-10-01', 0, '2026-10-01T00:00:00Z')`},
}

func rowsForUser(t *testing.T, conn *sql.DB, table string, userID int64) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE user_id = $1`, userID).Scan(&n); err != nil {
		t.Fatalf("count %s rows: %v", table, err)
	}
	return n
}

// TestSchemaUserForeignKeys: a row in a per-user table needs a user
// that exists, and goes when that user does.
func TestSchemaUserForeignKeys(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	const nobody = int64(424242)
	var userID int64
	if err := conn.QueryRow(`INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	for _, table := range userOwnedTables {
		if _, err := conn.Exec(table.insert, nobody); err == nil {
			t.Errorf("%s accepted a row for a user that does not exist", table.name)
		}
		if _, err := conn.Exec(table.insert, userID); err != nil {
			t.Fatalf("%s: insert for a real user: %v", table.name, err)
		}
	}
	if _, err := conn.Exec(`DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	for _, table := range userOwnedTables {
		if n := rowsForUser(t, conn, table.name, userID); n != 0 {
			t.Errorf("%s kept %d row(s) of a deleted user", table.name, n)
		}
	}
}

// TestSchemaForeignKeyStepCleansUpOnUpgrade: a database from before
// step 007 may hold rows whose user is gone. The step removes those,
// keeps everything else, and leaves the constraint in place.
func TestSchemaForeignKeyStepCleansUpOnUpgrade(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	// Rewind to before the step: no constraints, no record of it.
	for _, table := range userOwnedTables {
		if _, err := conn.Exec(`ALTER TABLE ` + table.name + ` DROP CONSTRAINT ` + table.name + `_user_id_fkey`); err != nil {
			t.Fatalf("drop %s constraint: %v", table.name, err)
		}
	}
	if _, err := conn.Exec(`DELETE FROM schema_migrations WHERE version = 7`); err != nil {
		t.Fatalf("forget step 7: %v", err)
	}
	const nobody = int64(424242)
	var userID int64
	if err := conn.QueryRow(`INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	for _, table := range userOwnedTables {
		for _, owner := range []int64{nobody, userID} {
			if _, err := conn.Exec(table.insert, owner); err != nil {
				t.Fatalf("%s: seed row for user %d: %v", table.name, owner, err)
			}
		}
	}
	conn.Close()
	pool.Close()

	conn, pool, err = Open(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer pool.Close()
	defer conn.Close()
	for _, table := range userOwnedTables {
		if n := rowsForUser(t, conn, table.name, nobody); n != 0 {
			t.Errorf("%s still holds %d row(s) of a user that does not exist", table.name, n)
		}
		if n := rowsForUser(t, conn, table.name, userID); n != 1 {
			t.Errorf("%s holds %d row(s) of the real user, want 1", table.name, n)
		}
		if _, err := conn.Exec(table.insert, nobody); err == nil {
			t.Errorf("%s accepted an ownerless row after the step", table.name)
		}
	}
}

// TestSchemaBaselineMatchesSequentialSteps verifies that a fresh
// database initialized via schema_pg_baseline.sql is structurally
// identical to one built step-by-step from schema_pg/*.sql, and that
// every step version and seed table matches.
func TestSchemaBaselineMatchesSequentialSteps(t *testing.T) {
	ctx := context.Background()

	// DB 1: sequential steps only (bypassing baseline fast path).
	seqDSN := pgtest.FreshDSN(t)
	seqConn, err := sql.Open("pgx", seqDSN)
	if err != nil {
		t.Fatalf("open seq db: %v", err)
	}
	defer seqConn.Close()
	if _, err := seqConn.ExecContext(ctx, schemaMigrationsDDL); err != nil {
		t.Fatalf("seq schema_migrations: %v", err)
	}
	if err := migrateSchemaSteps(ctx, seqConn); err != nil {
		t.Fatalf("migrateSchemaSteps: %v", err)
	}

	// DB 2: normal Open path (uses schema_pg_baseline.sql fast path).
	baseConn, basePool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open baseline db: %v", err)
	}
	defer basePool.Close()
	defer baseConn.Close()

	checks := []struct {
		name  string
		query string
	}{
		{
			name:  "extensions",
			query: `SELECT extname FROM pg_extension ORDER BY extname`,
		},
		{
			name: "sequences",
			query: `SELECT c.relname || ':' || t.typname || ':' || s.seqstart || ':' || s.seqincrement || ':' || s.seqmin || ':' || s.seqmax || ':' || s.seqcache || ':' || s.seqcycle
				FROM pg_sequence s
				JOIN pg_class c ON c.oid = s.seqrelid
				JOIN pg_type t ON t.oid = s.seqtypid
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = 'public'
				ORDER BY c.relname`,
		},
		{
			name: "columns",
			query: `SELECT c.relname || '.' || a.attname || ':' || pg_catalog.format_type(a.atttypid, a.atttypmod) || ':' || a.attnotnull || ':' || COALESCE(pg_get_expr(ad.adbin, ad.adrelid), '') || ':' || a.attidentity::text || ':' || a.attgenerated::text
				FROM pg_attribute a
				JOIN pg_class c ON c.oid = a.attrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace
				LEFT JOIN pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
				WHERE n.nspname = 'public' AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped
				ORDER BY c.relname, a.attnum`,
		},
		{
			name: "constraints",
			query: `SELECT c.relname || ':' || con.conname || ':' || pg_get_constraintdef(con.oid, true)
				FROM pg_constraint con
				JOIN pg_class c ON c.oid = con.conrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = 'public'
				ORDER BY c.relname, con.conname`,
		},
		{
			name: "indexes",
			query: `SELECT tc.relname || ':' || ic.relname || ':' || pg_get_indexdef(i.indexrelid)
				FROM pg_index i
				JOIN pg_class ic ON ic.oid = i.indexrelid
				JOIN pg_class tc ON tc.oid = i.indrelid
				JOIN pg_namespace n ON n.oid = tc.relnamespace
				WHERE n.nspname = 'public'
				ORDER BY tc.relname, ic.relname`,
		},
		{
			name: "functions",
			query: `SELECT p.proname || '(' || pg_get_function_identity_arguments(p.oid) || '):' || pg_get_functiondef(p.oid)
				FROM pg_proc p
				JOIN pg_namespace n ON n.oid = p.pronamespace
				WHERE n.nspname = 'public'
				  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')
				ORDER BY p.proname, pg_get_function_identity_arguments(p.oid)`,
		},
		{
			name: "triggers",
			query: `SELECT c.relname || ':' || t.tgname || ':' || pg_get_triggerdef(t.oid)
				FROM pg_trigger t
				JOIN pg_class c ON c.oid = t.tgrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = 'public' AND NOT t.tgisinternal
				ORDER BY c.relname, t.tgname`,
		},
		{
			name:  "schema_migrations",
			query: `SELECT version::text || ':' || name FROM schema_migrations ORDER BY version`,
		},
	}

	queryLines := func(conn *sql.DB, q string) []string {
		rows, err := conn.QueryContext(ctx, q)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatalf("scan: %v", err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows: %v", err)
		}
		return out
	}

	for _, chk := range checks {
		want := queryLines(seqConn, chk.query)
		got := queryLines(baseConn, chk.query)
		if len(want) != len(got) {
			t.Errorf("%s count mismatch: sequential=%d baseline=%d", chk.name, len(want), len(got))
			continue
		}
		for i := range want {
			if want[i] != got[i] {
				t.Errorf("%s[%d] mismatch:\n  seq:  %s\n  base: %s", chk.name, i, want[i], got[i])
				break
			}
		}
	}

	// Verify seed tables have identical row counts.
	for _, tbl := range []string{
		"abyssal_family_weights",
		"kill_archive_restore_state",
		"kill_feed_backfill_state",
		"kill_stats_rebuild_state",
		"market_baskets",
		"market_basket_items",
	} {
		var seqN, baseN int
		if err := seqConn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&seqN); err != nil {
			t.Fatalf("seq count %s: %v", tbl, err)
		}
		if err := baseConn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&baseN); err != nil {
			t.Fatalf("base count %s: %v", tbl, err)
		}
		if seqN != baseN || seqN == 0 {
			t.Errorf("seed table %s row count mismatch: seq=%d base=%d", tbl, seqN, baseN)
		}
	}
}
