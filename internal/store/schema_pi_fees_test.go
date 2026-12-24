package store

import (
	"context"
	"testing"

	"evesynapse/internal/pgtest"
)

// TestPipelinePIFeesMigration: step 278 adds the account-owned PI customs and
// courier settings table. Missing rows default to zero fees with a 1 m³
// denominator, and the schema rejects invalid values while upgrading an
// existing database.
func TestPipelinePIFeesMigration(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn := openBeforeSchemaStep(t, dsn, 278)

	var userID int64
	if err := conn.QueryRowContext(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	var step278 schemaStep
	found := false
	for _, step := range schemaSteps() {
		if step.version == 278 {
			step278, found = step, true
			break
		}
	}
	if !found {
		t.Fatal("schema step 278 is not registered")
	}
	if n := projectionCount(t, conn,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name='pipeline_pi_fees'`); n != 0 {
		t.Fatalf("pipeline_pi_fees exists before step 278")
	}
	if err := applySchemaStep(ctx, conn, step278); err != nil {
		t.Fatalf("apply step 278: %v", err)
	}
	if n := projectionCount(t, conn,
		`SELECT count(*) FROM schema_migrations WHERE version=278 AND name=$1`, step278.name); n != 1 {
		t.Fatalf("step 278 migration record count = %d, want 1", n)
	}

	if _, err := conn.ExecContext(ctx, `INSERT INTO pipeline_pi_fees(user_id) VALUES($1)`, userID); err != nil {
		t.Fatalf("insert default PI fees: %v", err)
	}
	var customs, isk, m3, pct float64
	if err := conn.QueryRowContext(ctx, `SELECT customs_pct,courier_isk,courier_m3,courier_pct
		FROM pipeline_pi_fees WHERE user_id=$1`, userID).Scan(&customs, &isk, &m3, &pct); err != nil {
		t.Fatalf("read default PI fees: %v", err)
	}
	if customs != 0 || isk != 0 || m3 != 1 || pct != 0 {
		t.Fatalf("default PI fees = customs %v isk %v m3 %v pct %v, want 0 0 1 0", customs, isk, m3, pct)
	}

	for _, tc := range []struct {
		name string
		sql  string
	}{
		{"negative customs", `UPDATE pipeline_pi_fees SET customs_pct=-1 WHERE user_id=$1`},
		{"customs above 100", `UPDATE pipeline_pi_fees SET customs_pct=100.1 WHERE user_id=$1`},
		{"NaN customs", `UPDATE pipeline_pi_fees SET customs_pct='NaN' WHERE user_id=$1`},
		{"infinite customs", `UPDATE pipeline_pi_fees SET customs_pct='Infinity' WHERE user_id=$1`},
		{"negative courier ISK", `UPDATE pipeline_pi_fees SET courier_isk=-1 WHERE user_id=$1`},
		{"NaN courier ISK", `UPDATE pipeline_pi_fees SET courier_isk='NaN' WHERE user_id=$1`},
		{"infinite courier ISK", `UPDATE pipeline_pi_fees SET courier_isk='Infinity' WHERE user_id=$1`},
		{"zero courier volume", `UPDATE pipeline_pi_fees SET courier_m3=0 WHERE user_id=$1`},
		{"negative courier volume", `UPDATE pipeline_pi_fees SET courier_m3=-1 WHERE user_id=$1`},
		{"NaN courier volume", `UPDATE pipeline_pi_fees SET courier_m3='NaN' WHERE user_id=$1`},
		{"infinite courier volume", `UPDATE pipeline_pi_fees SET courier_m3='Infinity' WHERE user_id=$1`},
		{"negative courier percent", `UPDATE pipeline_pi_fees SET courier_pct=-1 WHERE user_id=$1`},
		{"NaN courier percent", `UPDATE pipeline_pi_fees SET courier_pct='NaN' WHERE user_id=$1`},
		{"infinite courier percent", `UPDATE pipeline_pi_fees SET courier_pct='Infinity' WHERE user_id=$1`},
	} {
		if _, err := conn.ExecContext(ctx, tc.sql, userID); err == nil {
			t.Errorf("%s accepted by schema", tc.name)
		}
	}
	if _, err := conn.ExecContext(ctx, `UPDATE pipeline_pi_fees
		SET customs_pct=100,courier_isk=0,courier_m3=0.000001,courier_pct=0 WHERE user_id=$1`, userID); err != nil {
		t.Fatalf("valid boundary PI fees rejected: %v", err)
	}
	conn.Close()

	// Normal startup on the upgraded database records the step once and keeps
	// the saved row intact.
	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen upgraded database: %v", err)
	}
	defer pool.Close()
	defer conn.Close()
	if n := projectionCount(t, conn, `SELECT count(*) FROM schema_migrations WHERE version=278`); n != 1 {
		t.Fatalf("step 278 migration record count after reopen = %d, want 1", n)
	}
	if err := conn.QueryRowContext(ctx, `SELECT customs_pct,courier_isk,courier_m3,courier_pct
		FROM pipeline_pi_fees WHERE user_id=$1`, userID).Scan(&customs, &isk, &m3, &pct); err != nil {
		t.Fatalf("read upgraded PI fees: %v", err)
	}
	if customs != 100 || isk != 0 || m3 != 0.000001 || pct != 0 {
		t.Fatalf("upgraded PI fees = customs %v isk %v m3 %v pct %v", customs, isk, m3, pct)
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM users WHERE id=$1`, userID); err != nil {
		t.Fatalf("delete owner: %v", err)
	}
	if n := projectionCount(t, conn, `SELECT count(*) FROM pipeline_pi_fees WHERE user_id=$1`, userID); n != 0 {
		t.Fatalf("PI fees row remained after owner deletion: %d", n)
	}
}
