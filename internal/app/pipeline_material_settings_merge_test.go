package app

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

func seedMaterialMergeSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name)
		 VALUES (2814,0,'Compressed Gas')`,
		`INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES
		 (88101,'Gas A',0,1),(88102,'Gas B',0,1),
		 (88201,'Compressed Gas A',2814,1),(88202,'Compressed Gas B',2814,1),
		 (88301,'Material A',0,1),(88302,'Material B',0,1)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (88201,1),(88202,1)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
		 (88201,88101,1),(88202,88102,1)`,
		`INSERT INTO sde_compressible_types(type_id,compressed_type_id) VALUES
		 (88101,88201),(88102,88202)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed merge material SDE: %v", err)
		}
	}
}

func loadMergeMaterialSettings(t *testing.T, app *Application, store pipeline.Store, userID int64) pipeline.MaterialSettings {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	settings, err := store.LoadMaterialSettings(ctx, tx, userID)
	if err != nil {
		t.Fatalf("load material settings for user %d: %v", userID, err)
	}
	return settings
}

func TestMergeAccountsMaterialSettingsKeepsDestinationAndInvalidatesRevisions(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	kept, _ := q.CreateUser(ctx)
	from, _ := q.CreateUser(ctx)
	seedMaterialMergeSDE(t, app)
	store := pipeline.Store{Pool: app.pool}
	requireOK := func(err error, what string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	keptDefault := pipeline.MaterialRule{Source: "buy", Percent: 110, Courier: true}
	fromDefault := pipeline.MaterialRule{Source: "sell", Percent: 80}
	requireOK(store.SaveMaterialRule(ctx, kept.ID, 1, 0, &keptDefault), "save kept default")
	requireOK(store.SaveMaterialRule(ctx, from.ID, 1, 0, &fromDefault), "save source default")

	keptOverride := pipeline.MaterialRule{Source: "fixed", Fixed: 10, Percent: 100}
	fromOverride := pipeline.MaterialRule{Source: "sell", Percent: 50}
	fromOnlyOverride := pipeline.MaterialRule{Source: "estimated", Percent: 120}
	requireOK(store.SaveMaterialRule(ctx, kept.ID, 2, 88301, &keptOverride), "save kept override")
	requireOK(store.SaveMaterialRule(ctx, from.ID, 2, 88301, &fromOverride), "save source conflicting override")
	requireOK(store.SaveMaterialRule(ctx, from.ID, 3, 88302, &fromOnlyOverride), "save source-only override")

	requireOK(store.SaveGasChoices(ctx, kept.ID, 3, map[int64]int64{88101: 88201, 88102: 0}), "save kept gas choices")
	requireOK(store.SaveGasChoices(ctx, from.ID, 4, map[int64]int64{88101: 88201, 88102: 88202}), "save source gas choices")
	// Make the source's conflicting gas row carry a different value so the
	// destination-wins rule is observable on the same primary key.
	if _, err := app.pool.Exec(ctx, `UPDATE pipeline_gas_choices
		SET compressed_type_id=99999 WHERE user_id=$1 AND gas_type_id=88101`, from.ID); err != nil {
		t.Fatalf("make source gas conflict: %v", err)
	}

	keptBefore := loadMergeMaterialSettings(t, app, store, kept.ID)
	fromBefore := loadMergeMaterialSettings(t, app, store, from.ID)
	if keptBefore.Revision != 4 || fromBefore.Revision != 5 {
		t.Fatalf("pre-merge revisions kept=%d source=%d, want 4 and 5", keptBefore.Revision, fromBefore.Revision)
	}
	if _, err := app.mergeAccounts(ctx, from.ID, kept.ID); err != nil {
		t.Fatalf("merge: %v", err)
	}

	got := loadMergeMaterialSettings(t, app, store, kept.ID)
	if got.Revision != keptBefore.Revision+1 || got.Default != keptDefault {
		t.Fatalf("merged settings = %+v, want kept default and revision %d", got, keptBefore.Revision+1)
	}
	wantOverrides := map[int64]pipeline.MaterialRule{
		88301: keptOverride,
		88302: fromOnlyOverride,
	}
	if !reflect.DeepEqual(got.Overrides, wantOverrides) {
		t.Fatalf("merged overrides = %+v, want %+v", got.Overrides, wantOverrides)
	}
	wantCompressed := map[int64]int64{88101: 88201, 88102: 88202}
	if !reflect.DeepEqual(got.Compressed, wantCompressed) {
		t.Fatalf("merged gas choices = %+v, want %+v", got.Compressed, wantCompressed)
	}

	sourceAfter := loadMergeMaterialSettings(t, app, store, from.ID)
	if sourceAfter.Revision != fromBefore.Revision+1 || sourceAfter.Default != fromDefault {
		t.Fatalf("source settings after merge = %+v", sourceAfter)
	}
	// Both accounts' old revisions, for material and gas writes alike, are
	// rejected after the merge.
	replacement := pipeline.MaterialRule{Source: "sell", Percent: 100}
	if err := store.SaveMaterialRule(ctx, kept.ID, keptBefore.Revision, 0, &replacement); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale kept material save = %v, want ErrConflict", err)
	}
	if err := store.SaveMaterialRule(ctx, from.ID, fromBefore.Revision, 0, &replacement); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale source material save = %v, want ErrConflict", err)
	}
	validChoices := map[int64]int64{88101: 88201, 88102: 88202}
	if err := store.SaveGasChoices(ctx, kept.ID, keptBefore.Revision, validChoices); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale kept gas save = %v, want ErrConflict", err)
	}
	if err := store.SaveGasChoices(ctx, from.ID, fromBefore.Revision, validChoices); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale source gas save = %v, want ErrConflict", err)
	}
}

func TestMergeAccountsMaterialSettingsMoveWhenDestinationHasNoSettings(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	kept, _ := q.CreateUser(ctx)
	from, _ := q.CreateUser(ctx)
	seedMaterialMergeSDE(t, app)
	store := pipeline.Store{Pool: app.pool}
	requireOK := func(err error, what string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	keptBefore := loadMergeMaterialSettings(t, app, store, kept.ID)
	if keptBefore.Revision != 1 {
		t.Fatalf("empty destination revision = %d, want 1", keptBefore.Revision)
	}
	sourceDefault := pipeline.MaterialRule{Source: "buy", Fixed: 0, Percent: 115, Courier: true}
	sourceOverride := pipeline.MaterialRule{Source: "fixed", Fixed: 7, Percent: 100}
	requireOK(store.SaveMaterialRule(ctx, from.ID, 1, 0, &sourceDefault), "save source default")
	requireOK(store.SaveMaterialRule(ctx, from.ID, 2, 88301, &sourceOverride), "save source override")
	requireOK(store.SaveGasChoices(ctx, from.ID, 3, map[int64]int64{88101: 88201, 88102: 0}), "save source gas choice")
	fromBefore := loadMergeMaterialSettings(t, app, store, from.ID)
	if fromBefore.Revision != 4 {
		t.Fatalf("source revision = %d, want 4", fromBefore.Revision)
	}

	if _, err := app.mergeAccounts(ctx, from.ID, kept.ID); err != nil {
		t.Fatalf("merge: %v", err)
	}
	got := loadMergeMaterialSettings(t, app, store, kept.ID)
	if got.Revision != fromBefore.Revision+1 || got.Default != sourceDefault ||
		!reflect.DeepEqual(got.Overrides, map[int64]pipeline.MaterialRule{88301: sourceOverride}) ||
		!reflect.DeepEqual(got.Compressed, map[int64]int64{88101: 88201}) {
		t.Fatalf("destination did not inherit source material settings: %+v", got)
	}
	sourceAfter := loadMergeMaterialSettings(t, app, store, from.ID)
	// The source settings row is retained with its original preferences and an
	// incremented revision; its overrides and gas choices moved to the kept
	// account because the kept account had no conflicts.
	if sourceAfter.Revision != fromBefore.Revision+1 || sourceAfter.Default != sourceDefault ||
		len(sourceAfter.Overrides) != 0 || len(sourceAfter.Compressed) != 0 {
		t.Fatalf("source account after move = %+v", sourceAfter)
	}
	replacement := pipeline.MaterialRule{Source: "sell", Percent: 100}
	if err := store.SaveMaterialRule(ctx, kept.ID, keptBefore.Revision, 0, &replacement); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale empty destination save = %v, want ErrConflict", err)
	}
	if err := store.SaveMaterialRule(ctx, from.ID, fromBefore.Revision, 0, &replacement); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale source save after move = %v, want ErrConflict", err)
	}
}

func TestMergeAccountsMaterialSettingsSourceRevisionTwoCannotMatchStaleForm(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	kept, _ := q.CreateUser(ctx)
	from, _ := q.CreateUser(ctx)
	store := pipeline.Store{Pool: app.pool}

	// Only the source has settings, at revision 2 (the exact revision a fresh
	// reinserted source row would have after the old move-then-increment path).
	sourceDefault := pipeline.MaterialRule{Source: "buy", Percent: 125, Courier: true}
	if err := store.SaveMaterialRule(ctx, from.ID, 1, 0, &sourceDefault); err != nil {
		t.Fatal(err)
	}
	keptBefore := loadMergeMaterialSettings(t, app, store, kept.ID)
	fromBefore := loadMergeMaterialSettings(t, app, store, from.ID)
	if keptBefore.Revision != 1 || fromBefore.Revision != 2 || fromBefore.Default != sourceDefault {
		t.Fatalf("pre-merge settings kept=%+v source=%+v", keptBefore, fromBefore)
	}

	if _, err := app.mergeAccounts(ctx, from.ID, kept.ID); err != nil {
		t.Fatalf("merge: %v", err)
	}
	got := loadMergeMaterialSettings(t, app, store, kept.ID)
	if got.Revision != fromBefore.Revision+1 || got.Default != sourceDefault {
		t.Fatalf("kept settings after source-only merge = %+v", got)
	}
	sourceAfter := loadMergeMaterialSettings(t, app, store, from.ID)
	if sourceAfter.Revision != fromBefore.Revision+1 || sourceAfter.Default != sourceDefault {
		t.Fatalf("retained source row = %+v, want source preference and revision %d",
			sourceAfter, fromBefore.Revision+1)
	}
	replacement := pipeline.MaterialRule{Source: "sell", Percent: 100}
	if err := store.SaveMaterialRule(ctx, kept.ID, keptBefore.Revision, 0, &replacement); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale original kept form accepted: %v", err)
	}
	if err := store.SaveMaterialRule(ctx, from.ID, fromBefore.Revision, 0, &replacement); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale original source revision-2 form accepted: %v", err)
	}
}

func TestMergeAccountsPipelineOrderingPreservesQueuedMembership(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	kept, _ := q.CreateUser(ctx)
	from, _ := q.CreateUser(ctx)
	insertJob := func(userID int64, name string, position int64, queued bool) int64 {
		t.Helper()
		var id int64
		if err := app.pool.QueryRow(ctx, `INSERT INTO pipeline_jobs
			(user_id,name,position,target_mode,max_depth,queued)
			VALUES($1,$2,$3,'build_new',0,$4) RETURNING id`,
			userID, name, position, queued).Scan(&id); err != nil {
			t.Fatalf("insert job %s: %v", name, err)
		}
		return id
	}
	kept1 := insertJob(kept.ID, "kept queued one", 5, true)
	kept2 := insertJob(kept.ID, "kept queued two", 9, true)
	keptSaved := insertJob(kept.ID, "kept saved", 7, false)
	source1 := insertJob(from.ID, "source queued one", 3, true)
	source2 := insertJob(from.ID, "source queued two", 7, true)
	sourceSaved := insertJob(from.ID, "source saved", 2, false)

	if _, err := app.mergeAccounts(ctx, from.ID, kept.ID); err != nil {
		t.Fatalf("merge: %v", err)
	}
	type jobRow struct {
		userID   int64
		position int64
		queued   bool
		revision int64
	}
	got := map[int64]jobRow{}
	rows, err := app.pool.Query(ctx, `SELECT id,user_id,position,queued,revision
		FROM pipeline_jobs WHERE user_id IN ($1,$2) ORDER BY id`, kept.ID, from.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		var row jobRow
		if err := rows.Scan(&id, &row.userID, &row.position, &row.queued, &row.revision); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		got[id] = row
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 {
		t.Fatalf("jobs after merge = %+v, want 6 moved rows", got)
	}
	want := map[int64]jobRow{
		kept1:       {userID: kept.ID, position: 0, queued: true, revision: 2},
		kept2:       {userID: kept.ID, position: 1, queued: true, revision: 2},
		source1:     {userID: kept.ID, position: 2, queued: true, revision: 2},
		source2:     {userID: kept.ID, position: 3, queued: true, revision: 2},
		keptSaved:   {userID: kept.ID, position: 7, queued: false, revision: 2},
		sourceSaved: {userID: kept.ID, position: 2, queued: false, revision: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged jobs = %+v, want %+v", got, want)
	}
}
