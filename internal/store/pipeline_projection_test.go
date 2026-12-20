package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pgtest"
)

// Helpers for the pipeline projection tests. They deliberately use raw SQL so
// the tests exercise the embedded schema and views directly, without relying
// on application query code.

func openProjectionDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open embedded schema: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		conn.Close()
	})
	return ctx, conn
}

func projectionExec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", strings.TrimSpace(query), err)
	}
}

func projectionUser(t *testing.T, conn *sql.DB) int64 {
	t.Helper()
	var id int64
	if err := conn.QueryRow(`INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return id
}

func projectionChar(t *testing.T, conn *sql.DB, userID, characterID int64, scopes, linkState string) {
	t.Helper()
	projectionExec(t, conn, `INSERT INTO characters
		(character_id, user_id, name, scopes, link_state)
		VALUES ($1, $2, $3, $4, $5)`,
		characterID, userID, fmt.Sprintf("Pilot %d", characterID), scopes, linkState)
}

func projectionCorp(t *testing.T, conn *sql.DB, characterID, corporationID int64) {
	t.Helper()
	projectionExec(t, conn, `INSERT INTO character_corporations
		(character_id, corporation_id, updated_at) VALUES ($1, $2, now())`,
		characterID, corporationID)
}

func projectionMoveCorp(t *testing.T, conn *sql.DB, characterID, corporationID int64) {
	t.Helper()
	projectionExec(t, conn, `UPDATE character_corporations
		SET corporation_id = $2, updated_at = now() WHERE character_id = $1`,
		characterID, corporationID)
}

func projectionSnapshot(t *testing.T, conn *sql.DB, characterID int64, kind, payload string, fetchedAt time.Time, corporationID sql.NullInt64) {
	t.Helper()
	projectionExec(t, conn, `INSERT INTO character_snapshots
		(character_id, kind, payload, fetched_at, cached_until, corporation_id)
		VALUES ($1, $2, $3, $4, $4::timestamptz + interval '1 hour', $5)
		ON CONFLICT (character_id, kind) DO UPDATE
		SET payload = EXCLUDED.payload, fetched_at = EXCLUDED.fetched_at,
		    cached_until = EXCLUDED.cached_until, corporation_id = EXCLUDED.corporation_id`,
		characterID, kind, payload, fetchedAt, corporationID)
}

func projectionAccess(t *testing.T, conn *sql.DB, characterID, corporationID int64, kind string, allowed bool, checkedAt time.Time) {
	t.Helper()
	projectionExec(t, conn, `INSERT INTO corp_snapshot_access
		(character_id, corporation_id, kind, allowed, checked_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (character_id, corporation_id, kind) DO UPDATE
		SET allowed = EXCLUDED.allowed, checked_at = EXCLUDED.checked_at`,
		characterID, corporationID, kind, allowed, checkedAt)
}

func projectionFetchState(t *testing.T, conn *sql.DB, characterID int64, kind, state, detail string, attemptedAt time.Time) {
	t.Helper()
	projectionExec(t, conn, `INSERT INTO snapshot_fetch_state
		(character_id, kind, state, detail, attempted_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (character_id, kind) DO UPDATE
		SET state = EXCLUDED.state, detail = EXCLUDED.detail, attempted_at = EXCLUDED.attempted_at`,
		characterID, kind, state, detail, attemptedAt)
}

func projectionCount(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", strings.TrimSpace(query), err)
	}
	return n
}

func TestPipelineProjectionMigrationRegistered(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn := openBeforeSchemaStep(t, dsn, 271)

	for _, view := range []string{"pipeline_asset_lots", "pipeline_job_outputs"} {
		if n := projectionCount(t, conn,
			`SELECT count(*) FROM information_schema.views WHERE table_schema='public' AND table_name=$1`, view); n != 0 {
			t.Fatalf("view %s exists before step 271", view)
		}
	}

	var step271 schemaStep
	found := false
	for _, step := range schemaSteps() {
		if step.version == 271 {
			step271, found = step, true
			break
		}
	}
	if !found {
		t.Fatal("schema step 271 is not registered")
	}
	if err := applySchemaStep(ctx, conn, step271); err != nil {
		t.Fatalf("apply step 271: %v", err)
	}
	if n := projectionCount(t, conn,
		`SELECT count(*) FROM schema_migrations WHERE version=271 AND name=$1`, step271.name); n != 1 {
		t.Fatalf("step 271 migration record count = %d, want 1", n)
	}
	for _, view := range []string{"pipeline_asset_lots", "pipeline_job_outputs"} {
		if n := projectionCount(t, conn,
			`SELECT count(*) FROM information_schema.views WHERE table_schema='public' AND table_name=$1`, view); n != 1 {
			t.Fatalf("view %s missing after step 271", view)
		}
	}
	expectedTypes := map[string]map[string]string{
		"pipeline_asset_lots": {
			"snapshot_kind": "text", "source_character_id": "bigint",
			"source_fetched_at": "timestamp with time zone", "source_cached_until": "timestamp with time zone",
			"source_membership_generation": "bigint", "owner_kind": "text", "owner_id": "bigint",
			"account_user_id": "bigint", "item_id": "bigint", "type_id": "bigint", "quantity": "bigint",
			"location_id": "bigint", "location_type": "text", "location_flag": "text",
			"is_singleton": "boolean", "is_blueprint_copy": "boolean",
		},
		"pipeline_job_outputs": {
			"snapshot_kind": "text", "source_character_id": "bigint",
			"source_fetched_at": "timestamp with time zone", "source_cached_until": "timestamp with time zone",
			"source_membership_generation": "bigint", "owner_kind": "text", "owner_id": "bigint",
			"account_user_id": "bigint", "job_id": "bigint", "installer_id": "bigint",
			"blueprint_id": "bigint", "blueprint_type_id": "bigint", "blueprint_location_id": "bigint",
			"product_type_id": "bigint", "activity_id": "bigint", "runs": "bigint",
			"licensed_runs": "bigint", "successful_runs": "bigint", "status": "text",
			"facility_id": "bigint", "station_id": "bigint", "location_id": "bigint",
			"output_location_id": "bigint", "start_date": "timestamp with time zone",
			"end_date": "timestamp with time zone", "pause_date": "timestamp with time zone",
			"completed_date": "timestamp with time zone", "duration": "bigint",
			"cost": "double precision", "probability": "double precision",
			"completed_character_id": "bigint",
		},
	}
	for view, columns := range expectedTypes {
		for column, want := range columns {
			var got string
			err := conn.QueryRow(`SELECT data_type FROM information_schema.columns
				WHERE table_schema='public' AND table_name=$1 AND column_name=$2`, view, column).Scan(&got)
			if err != nil {
				t.Fatalf("view %s missing column %s: %v", view, column, err)
			}
			if got != want {
				t.Fatalf("view %s column %s type = %q, want %q", view, column, got, want)
			}
		}
		if n := projectionCount(t, conn, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema='public' AND table_name=$1 AND data_type IN ('json','jsonb')`, view); n != 0 {
			t.Fatalf("view %s exposes %d untyped JSON columns", view, n)
		}
	}
	// Reopening must not rerun or lose the recorded step.
	reopened, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen schema: %v", err)
	}
	defer pool.Close()
	defer reopened.Close()
	if n := projectionCount(t, reopened,
		`SELECT count(*) FROM schema_migrations WHERE version=271`); n != 1 {
		t.Fatalf("step 271 recorded %d times after reopen, want 1", n)
	}
	for _, view := range []string{"pipeline_asset_lots", "pipeline_job_outputs"} {
		if n := projectionCount(t, reopened,
			`SELECT count(*) FROM information_schema.views WHERE table_schema='public' AND table_name=$1`, view); n != 1 {
			t.Fatalf("view %s missing after reopen", view)
		}
	}
}

func TestPipelineAssetLotsProvenanceAndAccess(t *testing.T) {
	ctx, conn := openProjectionDB(t)
	userA := projectionUser(t, conn)
	userB := projectionUser(t, conn)
	const (
		charOwn        = int64(91000001)
		charNoScope    = int64(91000002)
		charUnlinked   = int64(91000003)
		charRefused    = int64(91000004)
		charRefused403 = int64(91000005)
		charCorp       = int64(91000006)
		charAccountant = int64(91000007)
		charDenied     = int64(91000008)
		charLegacy     = int64(91000009)
		charWrongCorp  = int64(91000010)
		charForeign    = int64(91000012)
		corpID         = int64(98000001)
		otherCorp      = int64(98000002)
	)
	personalAssets := `[{"item_id":10,"type_id":34,"quantity":50,"location_id":60003760,"location_type":"station","location_flag":"Hangar","is_singleton":false,"is_blueprint_copy":false},` +
		`{"item_id":11,"type_id":35,"quantity":7,"location_id":10,"location_type":"item","location_flag":"Cargo","is_singleton":false,"is_blueprint_copy":true}]`
	corpAssets := `[{"item_id":20,"type_id":34,"quantity":75,"location_id":60003760,"location_type":"station","location_flag":"CorpSAG3"},` +
		`{"item_id":21,"type_id":36,"quantity":9,"location_id":20,"location_type":"item","location_flag":"Cargo"}]`
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	projectionChar(t, conn, userA, charOwn, "esi-assets.read_assets.v1", "ok")
	projectionSnapshot(t, conn, charOwn, "assets", personalAssets, at, sql.NullInt64{})
	projectionChar(t, conn, userA, charNoScope, "", "ok")
	projectionSnapshot(t, conn, charNoScope, "assets", personalAssets, at, sql.NullInt64{})
	projectionChar(t, conn, userA, charUnlinked, "esi-assets.read_assets.v1", "token_dead")
	projectionSnapshot(t, conn, charUnlinked, "assets", personalAssets, at, sql.NullInt64{})
	projectionChar(t, conn, userA, charRefused, "esi-assets.read_assets.v1", "ok")
	projectionSnapshot(t, conn, charRefused, "assets", personalAssets, at, sql.NullInt64{})
	projectionFetchState(t, conn, charRefused, "assets", "role_missing", "Director", at)
	projectionChar(t, conn, userA, charRefused403, "esi-assets.read_assets.v1", "ok")
	projectionSnapshot(t, conn, charRefused403, "assets", personalAssets, at, sql.NullInt64{})
	projectionFetchState(t, conn, charRefused403, "assets", "error", "ESI refused (403): scope denied", at)

	// Verified corporation reader with Director.
	projectionChar(t, conn, userA, charCorp, "esi-assets.read_corporation_assets.v1", "ok")
	projectionCorp(t, conn, charCorp, corpID)
	projectionSnapshot(t, conn, charCorp, "corp_roles", `{"roles":["Director"]}`, at, sql.NullInt64{})
	projectionSnapshot(t, conn, charCorp, "corp_assets", corpAssets, at, sql.NullInt64{Int64: corpID, Valid: true})
	projectionAccess(t, conn, charCorp, corpID, "corp_assets", true, at)

	// Accountant cannot read corporation assets.
	projectionChar(t, conn, userA, charAccountant, "esi-assets.read_corporation_assets.v1", "ok")
	projectionCorp(t, conn, charAccountant, corpID)
	projectionSnapshot(t, conn, charAccountant, "corp_roles", `{"roles":["Accountant"]}`, at, sql.NullInt64{})
	projectionSnapshot(t, conn, charAccountant, "corp_assets", corpAssets, at, sql.NullInt64{Int64: corpID, Valid: true})
	projectionAccess(t, conn, charAccountant, corpID, "corp_assets", true, at)

	// Recorded refusal hides even with a valid snapshot and old allow row.
	projectionChar(t, conn, userA, charDenied, "esi-assets.read_corporation_assets.v1", "ok")
	projectionCorp(t, conn, charDenied, corpID)
	projectionSnapshot(t, conn, charDenied, "corp_roles", `{"roles":["Director"]}`, at, sql.NullInt64{})
	projectionSnapshot(t, conn, charDenied, "corp_assets", corpAssets, at, sql.NullInt64{Int64: corpID, Valid: true})
	projectionAccess(t, conn, charDenied, corpID, "corp_assets", false, at)

	// Legacy snapshot without corporation provenance is never trusted.
	projectionChar(t, conn, userA, charLegacy, "esi-assets.read_corporation_assets.v1", "ok")
	projectionCorp(t, conn, charLegacy, corpID)
	projectionSnapshot(t, conn, charLegacy, "corp_roles", `{"roles":["Director"]}`, at, sql.NullInt64{})
	projectionSnapshot(t, conn, charLegacy, "corp_assets", corpAssets, at, sql.NullInt64{})
	projectionAccess(t, conn, charLegacy, corpID, "corp_assets", true, at)

	// Snapshot labelled with a different corporation is not verified.
	projectionChar(t, conn, userA, charWrongCorp, "esi-assets.read_corporation_assets.v1", "ok")
	projectionCorp(t, conn, charWrongCorp, corpID)
	projectionSnapshot(t, conn, charWrongCorp, "corp_roles", `{"roles":["Director"]}`, at, sql.NullInt64{})
	projectionSnapshot(t, conn, charWrongCorp, "corp_assets", corpAssets, at, sql.NullInt64{Int64: otherCorp, Valid: true})
	projectionAccess(t, conn, charWrongCorp, otherCorp, "corp_assets", true, at)

	// A second account's personal snapshot remains visible only to queries
	// that filter by that account; the view itself exposes no cross-account
	// row through a source owned by user A.
	projectionChar(t, conn, userB, charForeign, "esi-assets.read_assets.v1", "ok")
	projectionSnapshot(t, conn, charForeign, "assets", personalAssets, at, sql.NullInt64{})

	if got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_asset_lots WHERE account_user_id=$1`, userA); got != 4 {
		t.Fatalf("authorized asset lots for user A = %d, want 4 (2 personal + 2 verified corp)", got)
	}
	if got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_asset_lots WHERE account_user_id=$1`, userB); got != 2 {
		t.Fatalf("asset lots for user B = %d, want 2", got)
	}
	if got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_asset_lots WHERE source_character_id=$1`,
		charNoScope); got != 0 {
		t.Fatalf("unscoped character exposed %d lots", got)
	}

	// Verify typed personal lot fields and provenance.
	var (
		snapshotKind    string
		ownerKind       string
		ownerID         int64
		sourceCharacter int64
		membershipGen   int64
		itemID, typeID  int64
		quantity        int64
		locationID      int64
		locationType    string
		locationFlag    string
		isSingleton     bool
		isBlueprintCopy bool
		fetchedAt       time.Time
	)
	err := conn.QueryRowContext(ctx, `SELECT snapshot_kind, owner_kind, owner_id, source_character_id,
			source_membership_generation, item_id, type_id, quantity, location_id, location_type, location_flag,
			is_singleton, is_blueprint_copy, source_fetched_at
		FROM pipeline_asset_lots WHERE source_character_id=$1 AND item_id=$2`, charOwn, 11).Scan(
		&snapshotKind, &ownerKind, &ownerID, &sourceCharacter, &membershipGen, &itemID, &typeID, &quantity,
		&locationID, &locationType, &locationFlag, &isSingleton, &isBlueprintCopy, &fetchedAt)
	if err != nil {
		t.Fatalf("read personal lot: %v", err)
	}
	if snapshotKind != "assets" || ownerKind != "character" || ownerID != charOwn || sourceCharacter != charOwn ||
		membershipGen != 0 || itemID != 11 || typeID != 35 || quantity != 7 || locationID != 10 ||
		locationType != "item" || locationFlag != "Cargo" || isSingleton || !isBlueprintCopy ||
		!fetchedAt.Equal(at) {
		t.Fatalf("unexpected personal lot: kind=%s owner=%s/%d source=%d gen=%d item=%d/%d qty=%d loc=%d/%s/%s single=%t bpc=%t at=%s",
			snapshotKind, ownerKind, ownerID, sourceCharacter, membershipGen, itemID, typeID, quantity,
			locationID, locationType, locationFlag, isSingleton, isBlueprintCopy, fetchedAt)
	}

	// Verify verified corporation provenance and generation propagation.
	err = conn.QueryRowContext(ctx, `SELECT owner_kind, owner_id, source_character_id, source_membership_generation,
			item_id, quantity, location_flag
		FROM pipeline_asset_lots WHERE source_character_id=$1 AND item_id=20`, charCorp).Scan(
		&ownerKind, &ownerID, &sourceCharacter, &membershipGen, &itemID, &quantity, &locationFlag)
	if err != nil {
		t.Fatalf("read corporation lot: %v", err)
	}
	if ownerKind != "corporation" || ownerID != corpID || sourceCharacter != charCorp || membershipGen != 0 ||
		itemID != 20 || quantity != 75 || locationFlag != "CorpSAG3" {
		t.Fatalf("unexpected corporation lot: %s/%d source=%d gen=%d item=%d qty=%d flag=%s",
			ownerKind, ownerID, sourceCharacter, membershipGen, itemID, quantity, locationFlag)
	}

	// Leaving the corporation must invalidate the old payload; joining the
	// same corporation again bumps the generation and must not revive it.
	projectionMoveCorp(t, conn, charCorp, otherCorp)
	if got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_asset_lots WHERE source_character_id=$1`, charCorp); got != 0 {
		t.Fatalf("old corporation snapshot survived leaving: %d rows", got)
	}
	projectionMoveCorp(t, conn, charCorp, corpID)
	if got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_asset_lots WHERE source_character_id=$1`, charCorp); got != 0 {
		t.Fatalf("old corporation snapshot revived after returning: %d rows", got)
	}
	var generation int64
	if err := conn.QueryRow(`SELECT membership_generation FROM character_corporations WHERE character_id=$1`, charCorp).Scan(&generation); err != nil {
		t.Fatal(err)
	}
	if generation != 2 {
		t.Fatalf("membership generation after leave/return = %d, want 2", generation)
	}
	newAssets := `[{"item_id":30,"type_id":34,"quantity":11,"location_id":60003760,"location_type":"station","location_flag":"CorpSAG1"}]`
	projectionSnapshot(t, conn, charCorp, "corp_assets", newAssets, at.Add(time.Minute), sql.NullInt64{Int64: corpID, Valid: true})
	projectionAccess(t, conn, charCorp, corpID, "corp_assets", true, at.Add(time.Minute))
	err = conn.QueryRowContext(ctx, `SELECT source_membership_generation, item_id, quantity
		FROM pipeline_asset_lots WHERE source_character_id=$1`, charCorp).Scan(&membershipGen, &itemID, &quantity)
	if err != nil {
		t.Fatalf("read new generation lot: %v", err)
	}
	if membershipGen != generation || itemID != 30 || quantity != 11 {
		t.Fatalf("new generation lot = gen %d item %d qty %d, want gen %d item 30 qty 11",
			membershipGen, itemID, quantity, generation)
	}
}

func TestPipelineJobOutputsProvenanceReadersAndTerminalStatus(t *testing.T) {
	ctx, conn := openProjectionDB(t)
	userA := projectionUser(t, conn)
	const (
		charPersonal = int64(92000001)
		charCorpA    = int64(92000002)
		charCorpB    = int64(92000003)
		corpID       = int64(98000011)
		installer    = int64(77777777)
	)
	oldAt := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	midAt := oldAt.Add(5 * time.Minute)
	newAt := oldAt.Add(10 * time.Minute)

	objJSON := func(jobID int64, status string, runs int64, installerID int64, activity int64) string {
		obj := map[string]any{
			"job_id": jobID, "installer_id": installerID, "activity_id": activity,
			"blueprint_id": 1000 + jobID, "blueprint_type_id": 691, "blueprint_location_id": 60003761,
			"product_type_id": 587, "runs": runs, "licensed_runs": runs, "successful_runs": runs - 1,
			"status": status, "facility_id": 60003762, "station_id": 60003760, "location_id": 60003763,
			"output_location_id": 60003764, "start_date": "2026-12-20T09:00:00Z",
			"end_date": "2026-12-21T10:00:00Z", "pause_date": "2026-12-20T11:00:00Z",
			"completed_date": "2026-12-20T12:00:00Z", "duration": 86400,
			"cost": 1234.5, "probability": 0.3, "completed_character_id": 123456,
		}
		raw, err := json.Marshal(obj)
		if err != nil {
			panic(err)
		}
		return string(raw)
	}
	jobArray := func(objs ...string) string {
		return "[" + strings.Join(objs, ",") + "]"
	}

	projectionChar(t, conn, userA, charPersonal, "esi-industry.read_character_jobs.v1", "ok")
	projectionSnapshot(t, conn, charPersonal, "industry_jobs",
		jobArray(objJSON(501, "active", 5, charPersonal, 1), objJSON(502, "delivered", 2, charPersonal, 11)),
		oldAt, sql.NullInt64{})

	// Two authorized corporation readers see the same job 501; the older one
	// still says active, the newer one says delivered (terminal).
	projectionChar(t, conn, userA, charCorpA, "esi-industry.read_corporation_jobs.v1", "ok")
	projectionCorp(t, conn, charCorpA, corpID)
	projectionSnapshot(t, conn, charCorpA, "corp_roles", `{"roles":["Director"]}`, oldAt, sql.NullInt64{})
	projectionSnapshot(t, conn, charCorpA, "corp_industry_jobs",
		jobArray(
			objJSON(501, "delivered", 5, installer, 1),
			objJSON(503, "cancelled", 3, installer, 9),
			objJSON(504, "reverted", 1, installer, 1),
		), newAt, sql.NullInt64{Int64: corpID, Valid: true})
	projectionAccess(t, conn, charCorpA, corpID, "corp_industry_jobs", true, newAt)

	projectionChar(t, conn, userA, charCorpB, "esi-industry.read_corporation_jobs.v1", "ok")
	projectionCorp(t, conn, charCorpB, corpID)
	projectionSnapshot(t, conn, charCorpB, "corp_roles", `{"roles":["Factory_Manager"]}`, oldAt, sql.NullInt64{})
	projectionSnapshot(t, conn, charCorpB, "corp_industry_jobs",
		jobArray(
			objJSON(501, "active", 5, installer, 1),
			objJSON(505, "paused", 4, installer, 1),
			objJSON(506, "ready", 6, installer, 1),
			`{"job_id":507,"status":"unknown-status","runs":1}`,
			`{"job_id":508,"status":"active","runs":"bad","start_date":"not-a-date"}`,
		), midAt, sql.NullInt64{Int64: corpID, Valid: true})
	projectionAccess(t, conn, charCorpB, corpID, "corp_industry_jobs", true, midAt)

	// The views preserve all readers and all statuses (terminal included).
	if got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_job_outputs WHERE account_user_id=$1`, userA); got != 9 {
		t.Fatalf("job output rows = %d, want 9 (2 personal + 3 + 4 valid corp; unknown status excluded)", got)
	}
	for _, status := range []string{"active", "ready", "paused", "delivered", "cancelled", "reverted"} {
		if got := projectionCount(t, conn,
			`SELECT count(*) FROM pipeline_job_outputs WHERE account_user_id=$1 AND status=$2`, userA, status); got == 0 {
			t.Fatalf("terminal/known status %q missing from projection", status)
		}
	}
	if got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_job_outputs WHERE job_id=507`); got != 0 {
		t.Fatalf("unknown status job leaked %d rows", got)
	}

	// A malformed field is NULL rather than an error; the row itself stays
	// usable for job identity/status.
	var runsVal sql.NullInt64
	var startVal sql.NullTime
	if err := conn.QueryRowContext(ctx, `SELECT runs, start_date FROM pipeline_job_outputs WHERE job_id=508`).Scan(&runsVal, &startVal); err != nil {
		t.Fatalf("partial malformed job row: %v", err)
	}
	if runsVal.Valid || startVal.Valid {
		t.Fatalf("malformed job fields = runs %v start %v, want NULL", runsVal, startVal)
	}

	// Field extraction for an external installer job.
	var (
		installerID                                             int64
		blueprintID, blueprintTypeID, productTypeID, activityID int64
		runs                                                    int64
		status                                                  string
		facilityID, outputLocationID                            int64
		startDate, endDate                                      time.Time
		duration                                                int64
		cost, prob                                              float64
		completedChar                                           int64
	)
	err := conn.QueryRowContext(ctx, `SELECT installer_id, blueprint_id, blueprint_type_id, product_type_id,
			activity_id, runs, status, facility_id, output_location_id, start_date, end_date,
			duration, cost, probability, completed_character_id
		FROM pipeline_job_outputs WHERE source_character_id=$1 AND job_id=503`, charCorpA).Scan(
		&installerID, &blueprintID, &blueprintTypeID, &productTypeID, &activityID, &runs,
		&status, &facilityID, &outputLocationID, &startDate, &endDate, &duration, &cost, &prob, &completedChar)
	if err != nil {
		t.Fatalf("read extracted job: %v", err)
	}
	if installerID != installer || blueprintID != 1503 || blueprintTypeID != 691 || productTypeID != 587 ||
		activityID != 9 || runs != 3 || status != "cancelled" || facilityID != 60003762 ||
		outputLocationID != 60003764 || duration != 86400 || cost != 1234.5 || prob != 0.3 ||
		completedChar != 123456 || !startDate.Equal(time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected job fields: installer=%d blueprint=%d/%d product=%d activity=%d runs=%d status=%s facility=%d output=%d duration=%d cost=%v prob=%v completed=%d start=%s",
			installerID, blueprintID, blueprintTypeID, productTypeID, activityID, runs, status,
			facilityID, outputLocationID, duration, cost, prob, completedChar, startDate)
	}

	// The newest reader wins by job ID; older active evidence of job 501 is
	// superseded by the newer terminal delivered row, and each job is one row.
	rows, err := conn.QueryContext(ctx, `SELECT DISTINCT ON (job_id) job_id, status, source_character_id, source_fetched_at
		FROM pipeline_job_outputs
		WHERE account_user_id=$1 AND job_id IN (501, 503, 504)
		ORDER BY job_id, source_fetched_at DESC, source_character_id ASC`, userA)
	if err != nil {
		t.Fatalf("select newest reader: %v", err)
	}
	defer rows.Close()
	type picked struct {
		id     int64
		status string
		source int64
		at     time.Time
	}
	var got []picked
	for rows.Next() {
		var p picked
		if err := rows.Scan(&p.id, &p.status, &p.source, &p.at); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("deduped newest rows = %d, want 3: %+v", len(got), got)
	}
	byID := map[int64]picked{}
	for _, p := range got {
		byID[p.id] = p
	}
	if byID[501].status != "delivered" || byID[501].source != charCorpA || !byID[501].at.Equal(newAt) {
		t.Fatalf("job 501 newest = %+v, want delivered from char %d at %s", byID[501], charCorpA, newAt)
	}
	if byID[503].status != "cancelled" || byID[504].status != "reverted" {
		t.Fatalf("terminal statuses changed: %+v %+v", byID[503], byID[504])
	}
	if gotRows := projectionCount(t, conn, `SELECT count(*) FROM pipeline_job_outputs
		WHERE account_user_id=$1 AND job_id=501`, userA); gotRows != 3 {
		t.Fatalf("job 501 source rows = %d, want 3 separate reader projections", gotRows)
	}
}

func TestPipelineProjectionKeepsAssetAndJobQuantitiesSeparate(t *testing.T) {
	ctx, conn := openProjectionDB(t)
	user := projectionUser(t, conn)
	const charID = int64(93000001)
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	projectionChar(t, conn, user, charID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1", "ok")
	projectionSnapshot(t, conn, charID, "assets",
		`[{"item_id":1,"type_id":587,"quantity":100,"location_id":60003760,"location_type":"station","location_flag":"Hangar"}]`,
		at, sql.NullInt64{})
	projectionSnapshot(t, conn, charID, "industry_jobs",
		`[{"job_id":1,"installer_id":93000001,"activity_id":1,"blueprint_type_id":691,"product_type_id":587,"runs":5,"status":"active"}]`,
		at, sql.NullInt64{})

	var assetQty, jobRuns int64
	if err := conn.QueryRowContext(ctx, `SELECT quantity FROM pipeline_asset_lots WHERE source_character_id=$1 AND item_id=1`, charID).Scan(&assetQty); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT runs FROM pipeline_job_outputs WHERE source_character_id=$1 AND job_id=1`, charID).Scan(&jobRuns); err != nil {
		t.Fatal(err)
	}
	if assetQty != 100 || jobRuns != 5 {
		t.Fatalf("quantities crossed: asset=%d job runs=%d", assetQty, jobRuns)
	}
	// The projections must not expose a summed availability field or mix
	// asset units with job runs.
	for _, tc := range []struct{ view, forbidden string }{
		{"pipeline_asset_lots", "runs"},
		{"pipeline_asset_lots", "available"},
		{"pipeline_job_outputs", "quantity"},
		{"pipeline_job_outputs", "available"},
	} {
		if n := projectionCount(t, conn, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema='public' AND table_name=$1 AND column_name=$2`, tc.view, tc.forbidden); n != 0 {
			t.Fatalf("%s unexpectedly has column %s", tc.view, tc.forbidden)
		}
	}
}

func TestPipelineProjectionMalformedAndEmptyPayloadsSafe(t *testing.T) {
	ctx, conn := openProjectionDB(t)
	user := projectionUser(t, conn)
	const charID = int64(94000001)
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	projectionChar(t, conn, user, charID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1", "ok")

	assetCases := []struct {
		name    string
		payload string
		want    int
	}{
		{"empty", "", 0},
		{"blank", "   ", 0},
		{"invalid-json", "not json", 0},
		{"json-null", "null", 0},
		{"object", `{"item_id":1}`, 0},
		{"empty-array", "[]", 0},
		{"non-objects", `[null, 1, "x", {}, []]`, 0},
		{"string-number", `[{"item_id":"1","type_id":34,"quantity":1,"location_id":1}]`, 0},
		{"overflow", `[{"item_id":999999999999999999999,"type_id":34,"quantity":1,"location_id":1}]`, 0},
		{"zero-quantity", `[{"item_id":1,"type_id":34,"quantity":0,"location_id":1}]`, 0},
		{"wrong-quantity", `[{"item_id":1,"type_id":34,"quantity":"50","location_id":1}]`, 0},
		{"wrong-bool", `[{"item_id":1,"type_id":34,"quantity":50,"location_id":60003760,"is_singleton":true,"is_blueprint_copy":"nope"}]`, 1},
		{"mixed", `[null,{"item_id":2,"type_id":34,"quantity":9,"location_id":60003760,"location_type":"station","location_flag":"Hangar"},{"item_id":"bad"}]`, 1},
	}
	for _, tc := range assetCases {
		projectionSnapshot(t, conn, charID, "assets", tc.payload, at, sql.NullInt64{})
		got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_asset_lots WHERE source_character_id=$1`, charID)
		if got != tc.want {
			t.Fatalf("asset payload %s: got %d rows, want %d", tc.name, got, tc.want)
		}
	}
	projectionSnapshot(t, conn, charID, "assets", assetCases[len(assetCases)-2].payload, at, sql.NullInt64{})
	var singleton bool
	var bpc bool
	if err := conn.QueryRowContext(ctx, `SELECT is_singleton, is_blueprint_copy FROM pipeline_asset_lots WHERE source_character_id=$1`, charID).Scan(&singleton, &bpc); err != nil {
		t.Fatal(err)
	}
	if !singleton || bpc {
		t.Fatalf("malformed boolean extraction = singleton %t bpc %t, want true/false", singleton, bpc)
	}

	jobCases := []struct {
		name    string
		payload string
		want    int
	}{
		{"empty", "", 0},
		{"invalid-json", `{"job_id":1}`, 0},
		{"json-null", "null", 0},
		{"empty-array", "[]", 0},
		{"non-objects", `[null, {"job_id":1,"status":"active"}, "x"]`, 1},
		{"zero-id", `[{"job_id":0,"status":"active"}]`, 0},
		{"unknown-status", `[{"job_id":1,"status":"mystery"}]`, 0},
		{"overflow-id", `[{"job_id":999999999999999999999,"status":"active"}]`, 0},
		{"bad-fields", `[{"job_id":1,"status":"active","runs":"bad","start_date":"2026-99-99T99:99:99Z","cost":"free","probability":"x"}]`, 1},
		{"valid", `[{"job_id":1,"status":"delivered","runs":2,"activity_id":11,"product_type_id":587,"facility_id":60003762,"output_location_id":60003764,"start_date":"2026-12-20T09:00:00Z","end_date":"2026-12-21T10:00:00Z","completed_date":"2026-12-20T12:00:00Z","duration":86400,"cost":12.5,"probability":0.3}]`, 1},
	}
	for _, tc := range jobCases {
		projectionSnapshot(t, conn, charID, "industry_jobs", tc.payload, at, sql.NullInt64{})
		got := projectionCount(t, conn, `SELECT count(*) FROM pipeline_job_outputs WHERE source_character_id=$1`, charID)
		if got != tc.want {
			t.Fatalf("job payload %s: got %d rows, want %d", tc.name, got, tc.want)
		}
	}
	projectionSnapshot(t, conn, charID, "industry_jobs", jobCases[len(jobCases)-2].payload, at, sql.NullInt64{})
	var (
		runsVal          sql.NullInt64
		startVal, endVal sql.NullTime
		costVal, probVal sql.NullFloat64
	)
	if err := conn.QueryRowContext(ctx, `SELECT runs, start_date, end_date, cost, probability
		FROM pipeline_job_outputs WHERE source_character_id=$1`, charID).Scan(&runsVal, &startVal, &endVal, &costVal, &probVal); err != nil {
		t.Fatalf("partial malformed job: %v", err)
	}
	if runsVal.Valid || startVal.Valid || endVal.Valid || costVal.Valid || probVal.Valid {
		t.Fatalf("bad job fields leaked: runs=%v start=%v end=%v cost=%v prob=%v",
			runsVal, startVal, endVal, costVal, probVal)
	}
	projectionSnapshot(t, conn, charID, "industry_jobs", jobCases[len(jobCases)-1].payload, at, sql.NullInt64{})
	if err := conn.QueryRowContext(ctx, `SELECT runs, start_date, end_date, cost, probability
		FROM pipeline_job_outputs WHERE source_character_id=$1`, charID).Scan(&runsVal, &startVal, &endVal, &costVal, &probVal); err != nil {
		t.Fatalf("valid job: %v", err)
	}
	if !runsVal.Valid || runsVal.Int64 != 2 || !startVal.Valid || !endVal.Valid ||
		!costVal.Valid || costVal.Float64 != 12.5 || !probVal.Valid || probVal.Float64 != 0.3 {
		t.Fatalf("valid job parsed unexpectedly: %v %v %v %v %v", runsVal, startVal, endVal, costVal, probVal)
	}
}

// TestPipelineProjectionScale parses representative synthetic snapshots
// (100k asset lots and 1,000 jobs) through the views. It records timings for
// the report and proves the typed projections remain simple set queries at
// scale; it is skipped in -short runs.
func TestPipelineProjectionScale(t *testing.T) {
	if testing.Short() {
		t.Skip("scale fixture skipped in -short mode")
	}
	ctx, conn := openProjectionDB(t)
	user := projectionUser(t, conn)
	const (
		charAssets = int64(95000001)
		charJobs   = int64(95000002)
		assets     = 100000
		jobs       = 1000
	)
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	projectionChar(t, conn, user, charAssets, "esi-assets.read_assets.v1", "ok")
	projectionChar(t, conn, user, charJobs, "esi-industry.read_character_jobs.v1", "ok")

	var assetJSON strings.Builder
	assetJSON.Grow(assets * 140)
	assetJSON.WriteByte('[')
	for i := 0; i < assets; i++ {
		if i > 0 {
			assetJSON.WriteByte(',')
		}
		fmt.Fprintf(&assetJSON, `{"item_id":%d,"type_id":%d,"quantity":%d,"location_id":60003760,"location_type":"station","location_flag":"Hangar","is_singleton":false,"is_blueprint_copy":false}`,
			1000000+i, 34+i%50, i%100+1)
	}
	assetJSON.WriteByte(']')
	projectionSnapshot(t, conn, charAssets, "assets", assetJSON.String(), at, sql.NullInt64{})

	var jobJSON strings.Builder
	jobJSON.Grow(jobs * 260)
	jobJSON.WriteByte('[')
	for i := 0; i < jobs; i++ {
		if i > 0 {
			jobJSON.WriteByte(',')
		}
		status := "active"
		switch i % 6 {
		case 1:
			status = "ready"
		case 2:
			status = "paused"
		case 3:
			status = "delivered"
		case 4:
			status = "cancelled"
		case 5:
			status = "reverted"
		}
		fmt.Fprintf(&jobJSON, `{"job_id":%d,"installer_id":%d,"activity_id":1,"blueprint_type_id":691,"product_type_id":587,"runs":%d,"status":%q,"facility_id":60003762,"output_location_id":60003764,"start_date":"2026-12-20T09:00:00Z","end_date":"2026-12-21T10:00:00Z","duration":86400,"cost":1234.5}`,
			2000000+i, charJobs, i%20+1, status)
	}
	jobJSON.WriteByte(']')
	projectionSnapshot(t, conn, charJobs, "industry_jobs", jobJSON.String(), at, sql.NullInt64{})

	start := time.Now()
	var gotAssets, assetUnits int64
	if err := conn.QueryRowContext(ctx, `SELECT count(*), sum(quantity) FROM pipeline_asset_lots WHERE account_user_id=$1`, user).Scan(&gotAssets, &assetUnits); err != nil {
		t.Fatalf("asset scale query: %v", err)
	}
	assetDur := time.Since(start)

	start = time.Now()
	var gotJobs, jobRuns int64
	if err := conn.QueryRowContext(ctx, `SELECT count(*), sum(runs) FROM pipeline_job_outputs WHERE account_user_id=$1`, user).Scan(&gotJobs, &jobRuns); err != nil {
		t.Fatalf("job scale query: %v", err)
	}
	jobDur := time.Since(start)

	if gotAssets != assets || gotJobs != jobs {
		t.Fatalf("scale row counts = assets %d jobs %d, want %d/%d", gotAssets, gotJobs, assets, jobs)
	}
	if assetUnits <= 0 || jobRuns <= 0 {
		t.Fatalf("scale sums missing: asset units %d job runs %d", assetUnits, jobRuns)
	}
	t.Logf("pipeline projection parsing scale: %d asset lots in %s (%d units), %d jobs in %s (%d runs)",
		gotAssets, assetDur, assetUnits, gotJobs, jobDur, jobRuns)
	if assetDur > 20*time.Second || jobDur > 10*time.Second {
		t.Fatalf("projection parsing unexpectedly slow: assets %s, jobs %s", assetDur, jobDur)
	}
}
