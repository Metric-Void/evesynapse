package pipeline

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func matGasOpen(t *testing.T) (Store, *pgxpool.Pool, int64, int64) {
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
	createUser := func() int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&id); err != nil {
			t.Fatalf("create test user: %v", err)
		}
		return id
	}
	return Store{Pool: pool}, pool, createUser(), createUser()
}

func matGasSeedCatalog(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
		 (1032,0,'Gas Clouds Materials'),(2814,1032,'Compressed Gas'),
		 (9000,2814,'Compressed Gas Child'),(9999,0,'Other Group')`,
		`INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES
		 (30376,'Fullerite-C50',0,1),
		 (30377,'Fullerite-C320',0,1),
		 (30378,'Fullerite-C280',0,1),
		 (30379,'Fullerite-C70',0,1),
		 (30380,'Fullerite-C72',0,1),
		 (30381,'Fullerite-C84',0,1),
		 (30382,'Non-gas normal',0,1),
		 (30383,'Fullerite-C60',0,1),
		 (30384,'Fullerite-C90',0,1),
		 (30385,'Unpublished normal',0,0),
		 (62400,'Compressed Fullerite-C60',2814,1),
		 (62401,'Compressed Fullerite-C84',2814,1),
		 (62402,'Compressed Fullerite-C72',2814,1),
		 (62403,'Compressed Fullerite-C70',2814,1),
		 (62404,'Compressed Fullerite-C280',2814,1),
		 (62405,'Compressed Fullerite-C50',9000,1),
		 (62406,'Compressed Fullerite-C320',2814,1),
		 (62399,'Compressed Fullerite-C90',2814,1),
		 (62410,'Compressed non-gas',9999,1),
		 (62411,'Compressed unpublished gas',2814,0)`,
		`INSERT INTO sde_compressible_types(type_id,compressed_type_id) VALUES
		 (30376,62405),(30377,62406),(30378,62404),(30379,62403),
		 (30380,62402),(30381,62401),(30382,62410),(30383,62400),
		 (30384,62399),(30385,62411)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES
		 (30376,1),(30377,1),(30378,1),(30379,1),(30380,1),(30381,1),
		 (30382,1),(30383,1),(30385,1),
		 (62400,1),(62401,1),(62402,2),(62403,1),(62404,1),(62405,1),
		 (62406,1),(62410,1),(62411,1)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
		 (62400,30383,1),(62400,30377,1),
		 (62401,30381,2),
		 (62402,30380,1),
		 (62403,30377,1),
		 (62405,30376,1),
		 (62406,30377,1),
		 (62410,30382,1),
		 (62411,30385,1)`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("seed material/gas SDE: %v", err)
		}
	}
}

func matGasLoadSettings(t *testing.T, s Store, pool *pgxpool.Pool, userID int64) MaterialSettings {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	got, err := s.LoadMaterialSettings(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func matGasCatalog(t *testing.T, pool *pgxpool.Pool) []GasPair {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	got, err := Store{}.GasCatalog(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func matGasBaseChoices() map[int64]int64 {
	return map[int64]int64{
		30376: 62405,
		30377: 62406,
		30378: 0,
		30379: 0,
		30380: 0,
		30381: 0,
		30383: 0,
		30384: 0,
	}
}

func TestCompressedGasRequiredExact(t *testing.T) {
	for _, tc := range []struct {
		quantity int64
		want     int64
	}{
		{0, 0}, {1, 2}, {2, 3}, {5, 6}, {10, 11}, {95, 100}, {96, 102},
		{100, 106}, {190, 200}, {191, 202},
	} {
		got, err := CompressedGasRequired(tc.quantity)
		if err != nil || got != tc.want {
			t.Fatalf("CompressedGasRequired(%d) = %d, %v; want %d", tc.quantity, got, err, tc.want)
		}
	}
	if _, err := CompressedGasRequired(-1); err == nil {
		t.Fatal("negative gas quantity accepted")
	}
	if _, err := CompressedGasRequired(math.MaxInt64); err == nil {
		t.Fatal("overflowing compressed gas quantity accepted")
	}
}

func TestGasCatalogValidationAndFiltering(t *testing.T) {
	s, pool, _, _ := matGasOpen(t)
	matGasSeedCatalog(t, pool)

	catalog := matGasCatalog(t, pool)
	wantOrder := []int64{30376, 30377, 30378, 30379, 30380, 30381, 30383, 30384}
	if len(catalog) != len(wantOrder) {
		t.Fatalf("catalog = %+v, want %d pairs", catalog, len(wantOrder))
	}
	byType := make(map[int64]GasPair, len(catalog))
	for i, pair := range catalog {
		if pair.TypeID != wantOrder[i] {
			t.Fatalf("catalog[%d] = %+v, want type %d", i, pair, wantOrder[i])
		}
		byType[pair.TypeID] = pair
	}
	if pair := byType[30376]; pair.CompressedID != 62405 || pair.Issue != "" ||
		pair.Name != "Fullerite-C50" || pair.CompressedName != "Compressed Fullerite-C50" {
		t.Fatalf("child-group pair = %+v", pair)
	}
	if pair := byType[30377]; pair.CompressedID != 62406 || pair.Issue != "" ||
		pair.Name != "Fullerite-C320" || pair.CompressedName != "Compressed Fullerite-C320" {
		t.Fatalf("valid pair = %+v", pair)
	}
	wantIssues := map[int64]string{
		30378: "missing decompression output",
		30379: "decompression output does not match paired gas",
		30380: "unsupported decompression portion size",
		30381: "unsupported decompression ratio",
		30383: "ambiguous decompression output",
		30384: "missing or invalid portion size",
	}
	for typeID, want := range wantIssues {
		pair := byType[typeID]
		if pair.Issue != want {
			t.Fatalf("pair %d issue = %q, want %q", typeID, pair.Issue, want)
		}
	}
	for _, excluded := range []int64{30382, 30385} {
		if _, ok := byType[excluded]; ok {
			t.Fatalf("excluded pair %d was returned", excluded)
		}
	}

	// The catalog remains valid inside the caller's read transaction and
	// returns no error for an empty candidate set.
	tx, err := pool.BeginTx(context.Background(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck
	if _, err := tx.Exec(context.Background(), `DELETE FROM sde_compressible_types`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GasCatalog(context.Background(), tx); err != nil || len(got) != 0 {
		t.Fatalf("empty catalog = %+v, %v", got, err)
	}
}

func TestMaterialSettingsStorageValidationAndIsolation(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := matGasOpen(t)
	matGasSeedCatalog(t, pool)

	defaults := matGasLoadSettings(t, s, pool, owner)
	if defaults.Revision != 1 || defaults.Default != (MaterialRule{Source: "sell", Percent: 100}) ||
		len(defaults.Overrides) != 0 || len(defaults.Compressed) != 0 ||
		defaults.Overrides == nil || defaults.Compressed == nil {
		t.Fatalf("default material settings = %+v", defaults)
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadMaterialSettings(ctx, tx, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero user load = %v", err)
	}
	if _, err := s.LoadMaterialSettings(ctx, tx, owner+1000000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user load = %v", err)
	}
	tx.Rollback(ctx) //nolint:errcheck

	defaultRule := MaterialRule{Source: "buy", Fixed: 0, Percent: 105, Courier: true}
	if err := s.SaveMaterialRule(ctx, owner, defaults.Revision, 0, &defaultRule); err != nil {
		t.Fatal(err)
	}
	got := matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 2 || got.Default != defaultRule || len(got.Overrides) != 0 {
		t.Fatalf("saved default = %+v", got)
	}
	// Stale revision is rejected without changing the stored default.
	if err := s.SaveMaterialRule(ctx, owner, defaults.Revision, 0,
		&MaterialRule{Source: "sell", Percent: 10}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale default save = %v", err)
	}
	if again := matGasLoadSettings(t, s, pool, owner); again.Revision != 2 || again.Default != defaultRule {
		t.Fatalf("stale save changed settings: %+v", again)
	}

	estimated := MaterialRule{Source: "estimated", Percent: 110, Courier: true}
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, 30377, &estimated); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 3 || got.Overrides[30377] != estimated || len(got.Overrides) != 1 {
		t.Fatalf("saved estimated override = %+v", got)
	}
	fixed := MaterialRule{Source: "fixed", Fixed: 0, Percent: 100}
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, 30376, &fixed); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 4 || got.Overrides[30376] != fixed || got.Overrides[30377] != estimated {
		t.Fatalf("saved zero fixed override = %+v", got)
	}
	// A fixed-price rule may use any finite nonnegative percentage.
	zeroPercent := MaterialRule{Source: "fixed", Fixed: 1, Percent: 0}
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, 30378, &zeroPercent); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 5 || got.Overrides[30378] != zeroPercent {
		t.Fatalf("saved zero percent override = %+v", got)
	}
	// Clearing an override restores inheritance.
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, 30377, nil); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 6 || len(got.Overrides) != 2 {
		t.Fatalf("cleared override = %+v", got)
	}
	if _, exists := got.Overrides[30377]; exists {
		t.Fatal("cleared override still present")
	}
	if got.Default != defaultRule {
		t.Fatalf("clearing override changed default: %+v", got)
	}
	// Clearing the default restores the built-in default.
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, 0, nil); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 7 || got.Default != (MaterialRule{Source: "sell", Percent: 100}) {
		t.Fatalf("reset default = %+v", got)
	}

	invalidRules := []struct {
		name string
		rule MaterialRule
	}{
		{"empty source", MaterialRule{Source: "", Percent: 100}},
		{"unknown source", MaterialRule{Source: "market", Percent: 100}},
		{"negative fixed", MaterialRule{Source: "buy", Fixed: -1, Percent: 100}},
		{"nan fixed", MaterialRule{Source: "buy", Fixed: math.NaN(), Percent: 100}},
		{"inf fixed", MaterialRule{Source: "buy", Fixed: math.Inf(1), Percent: 100}},
		{"negative percent", MaterialRule{Source: "sell", Percent: -0.1}},
		{"nan percent", MaterialRule{Source: "sell", Percent: math.NaN()}},
		{"inf percent", MaterialRule{Source: "sell", Percent: math.Inf(1)}},
		{"fixed negative amount", MaterialRule{Source: "fixed", Fixed: -5, Percent: 100}},
	}
	for _, tc := range invalidRules {
		t.Run("invalid "+tc.name, func(t *testing.T) {
			if err := s.SaveMaterialRule(ctx, owner, got.Revision, 30377, &tc.rule); err == nil {
				t.Fatal("invalid rule accepted")
			}
			if err := s.SaveMaterialRule(ctx, owner, got.Revision, 0, &tc.rule); err == nil {
				t.Fatal("invalid default accepted")
			}
		})
	}
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, 999999, &estimated); err == nil {
		t.Fatal("unknown material type accepted")
	}
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, -1, &estimated); err == nil {
		t.Fatal("negative material type accepted")
	}
	if err := s.SaveMaterialRule(ctx, owner, 0, 0, &estimated); err == nil {
		t.Fatal("zero revision accepted")
	}
	if err := s.SaveMaterialRule(ctx, 0, got.Revision, 0, &estimated); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero user write = %v", err)
	}
	if err := s.SaveMaterialRule(ctx, owner+1000000, got.Revision, 0, &estimated); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user write = %v", err)
	}
	if afterFailures := matGasLoadSettings(t, s, pool, owner); afterFailures.Revision != 7 ||
		!reflect.DeepEqual(afterFailures.Overrides, got.Overrides) {
		t.Fatalf("failed saves changed settings: %+v", afterFailures)
	}

	// Account isolation: another user has independent defaults and overrides.
	otherDefaults := matGasLoadSettings(t, s, pool, other)
	if otherDefaults.Revision != 1 || otherDefaults.Default != (MaterialRule{Source: "sell", Percent: 100}) ||
		len(otherDefaults.Overrides) != 0 {
		t.Fatalf("other account defaults = %+v", otherDefaults)
	}
	otherRule := MaterialRule{Source: "sell", Percent: 50}
	if err := s.SaveMaterialRule(ctx, other, otherDefaults.Revision, 30377, &otherRule); err != nil {
		t.Fatal(err)
	}
	if otherSettings := matGasLoadSettings(t, s, pool, other); otherSettings.Revision != 2 ||
		otherSettings.Overrides[30377] != otherRule {
		t.Fatalf("other account override = %+v", otherSettings)
	}
	if ownerSettings := matGasLoadSettings(t, s, pool, owner); ownerSettings.Revision != 7 {
		t.Fatalf("other account write changed owner revision: %+v", ownerSettings)
	} else if _, exists := ownerSettings.Overrides[30377]; exists {
		t.Fatalf("other account write leaked to owner: %+v", ownerSettings)
	}

	// Database constraints independently reject malformed rows.
	for _, query := range []string{
		`UPDATE pipeline_material_settings SET default_source='bogus' WHERE user_id=$1`,
		`UPDATE pipeline_material_settings SET default_percent=-1 WHERE user_id=$1`,
		`UPDATE pipeline_material_settings SET default_percent='NaN' WHERE user_id=$1`,
		`UPDATE pipeline_material_settings SET default_fixed='Infinity' WHERE user_id=$1`,
		`UPDATE pipeline_material_settings SET default_fixed=-1 WHERE user_id=$1`,
	} {
		if _, err := pool.Exec(ctx, query, owner); err == nil {
			t.Fatalf("schema accepted invalid material settings: %s", query)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE pipeline_material_settings
		SET default_source='fixed',default_fixed=0 WHERE user_id=$1`, owner); err != nil {
		t.Fatalf("schema rejected explicit zero fixed default: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_material_overrides
		(user_id,type_id,source,fixed,percent,courier) VALUES($1,999999,'fixed',-1,100,false)`, owner); err == nil {
		t.Fatal("schema accepted negative fixed override")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_gas_choices
		(user_id,gas_type_id,compressed_type_id) VALUES($1,30377,30377)`, owner); err == nil {
		t.Fatal("schema accepted identity gas mapping")
	}
}

func TestGasChoicesSaveLoadAndStaleMappings(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := matGasOpen(t)
	matGasSeedCatalog(t, pool)

	settings := matGasLoadSettings(t, s, pool, owner)
	if err := s.SaveGasChoices(ctx, owner, settings.Revision, matGasBaseChoices()); err != nil {
		t.Fatal(err)
	}
	got := matGasLoadSettings(t, s, pool, owner)
	wantCompressed := map[int64]int64{30376: 62405, 30377: 62406}
	if got.Revision != 2 || !reflect.DeepEqual(got.Compressed, wantCompressed) ||
		got.Default != (MaterialRule{Source: "sell", Percent: 100}) || len(got.Overrides) != 0 {
		t.Fatalf("saved gas choices = %+v", got)
	}

	modify := func(fn func(map[int64]int64)) map[int64]int64 {
		m := matGasBaseChoices()
		fn(m)
		return m
	}
	badChoices := []struct {
		name    string
		choices map[int64]int64
	}{
		{"missing type", modify(func(m map[int64]int64) { delete(m, 30384) })},
		{"unknown type", modify(func(m map[int64]int64) { m[30382] = 0 })},
		{"wrong compressed", modify(func(m map[int64]int64) { m[30377] = 62405 })},
		{"other pair compressed", modify(func(m map[int64]int64) { m[30376] = 62406 })},
		{"negative choice", modify(func(m map[int64]int64) { m[30377] = -1 })},
		{"disabled pair compressed", modify(func(m map[int64]int64) { m[30378] = 62404 })},
		{"ambiguous pair compressed", modify(func(m map[int64]int64) { m[30383] = 62400 })},
		{"unknown compressed id", modify(func(m map[int64]int64) { m[30377] = 99999 })},
	}
	for _, tc := range badChoices {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.SaveGasChoices(ctx, owner, got.Revision, tc.choices); !errors.Is(err, ErrConflict) {
				t.Fatalf("bad choices error = %v, want ErrConflict", err)
			}
		})
	}
	if err := s.SaveGasChoices(ctx, owner, settings.Revision, matGasBaseChoices()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale gas save = %v", err)
	}
	if err := s.SaveGasChoices(ctx, 0, got.Revision, matGasBaseChoices()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero user gas save = %v", err)
	}
	if err := s.SaveGasChoices(ctx, owner+1000000, got.Revision, matGasBaseChoices()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user gas save = %v", err)
	}
	if afterFailures := matGasLoadSettings(t, s, pool, owner); afterFailures.Revision != 2 ||
		!reflect.DeepEqual(afterFailures.Compressed, wantCompressed) {
		t.Fatalf("failed gas saves changed settings: %+v", afterFailures)
	}

	// Gas choices share the material settings revision.
	if err := s.SaveMaterialRule(ctx, owner, got.Revision, 0,
		&MaterialRule{Source: "sell", Percent: 90}); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 3 {
		t.Fatalf("shared revision after material save = %d", got.Revision)
	}
	if err := s.SaveGasChoices(ctx, owner, 2, matGasBaseChoices()); !errors.Is(err, ErrConflict) {
		t.Fatalf("gas save with pre-material revision = %v", err)
	}

	// Other accounts remain isolated and share no choices or revision.
	otherSettings := matGasLoadSettings(t, s, pool, other)
	if otherSettings.Revision != 1 || len(otherSettings.Compressed) != 0 {
		t.Fatalf("other gas settings = %+v", otherSettings)
	}
	if err := s.SaveGasChoices(ctx, other, otherSettings.Revision, matGasBaseChoices()); err != nil {
		t.Fatal(err)
	}
	if otherAfter := matGasLoadSettings(t, s, pool, other); otherAfter.Revision != 2 ||
		!reflect.DeepEqual(otherAfter.Compressed, wantCompressed) {
		t.Fatalf("other saved gas settings = %+v", otherAfter)
	}
	if ownerAfter := matGasLoadSettings(t, s, pool, owner); ownerAfter.Revision != 3 ||
		!reflect.DeepEqual(ownerAfter.Compressed, wantCompressed) {
		t.Fatalf("other gas save changed owner = %+v", ownerAfter)
	}

	// A saved choice whose pair becomes invalid is surfaced as a negative
	// compressed ID on load, and saving it again is rejected as stale.
	if _, err := pool.Exec(ctx, `UPDATE sde_reprocessing SET quantity=2 WHERE type_id=62406`); err != nil {
		t.Fatal(err)
	}
	stale := matGasLoadSettings(t, s, pool, owner)
	if stale.Compressed[30377] != -62406 || stale.Compressed[30376] != 62405 {
		t.Fatalf("stale invalid pair mapping = %+v", stale.Compressed)
	}
	if err := s.SaveGasChoices(ctx, owner, stale.Revision, matGasBaseChoices()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale pair save = %v", err)
	}

	// A changed compressed counterpart is also surfaced as stale while a
	// current mapping saves normally.
	if _, err := pool.Exec(ctx, `UPDATE sde_reprocessing SET quantity=1 WHERE type_id=62406`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,market_group_id,published)
		VALUES(62420,'Compressed Fullerite-C320 v2',2814,1);
		INSERT INTO sde_type_physics(type_id,portion_size) VALUES(62420,1);
		INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES(62420,30377,1);
		UPDATE sde_compressible_types SET compressed_type_id=62420 WHERE type_id=30377`); err != nil {
		t.Fatal(err)
	}
	stale = matGasLoadSettings(t, s, pool, owner)
	if stale.Compressed[30377] != -62406 || stale.Compressed[30376] != 62405 {
		t.Fatalf("stale changed counterpart mapping = %+v", stale.Compressed)
	}
	updated := matGasBaseChoices()
	updated[30377] = 62420
	if err := s.SaveGasChoices(ctx, owner, stale.Revision, updated); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 4 || got.Compressed[30377] != 62420 || got.Compressed[30376] != 62405 {
		t.Fatalf("updated counterpart mapping = %+v", got)
	}

	// A removed displayed pair leaves its saved mapping stale on load; saving
	// the complete current catalog clears it.
	if _, err := pool.Exec(ctx, `UPDATE sde_types SET published=0 WHERE type_id=30376`); err != nil {
		t.Fatal(err)
	}
	stale = matGasLoadSettings(t, s, pool, owner)
	if stale.Compressed[30376] != -62405 || stale.Compressed[30377] != 62420 {
		t.Fatalf("removed pair stale mapping = %+v stale", stale.Compressed)
	}
	current := matGasBaseChoices()
	delete(current, 30376)
	current[30377] = 62420
	if err := s.SaveGasChoices(ctx, owner, stale.Revision, current); err != nil {
		t.Fatal(err)
	}
	got = matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 5 || len(got.Compressed) != 1 || got.Compressed[30377] != 62420 {
		t.Fatalf("cleared removed pair mapping = %+v", got)
	}

	// Gas choice validation errors mention the conflicting choices so callers
	// can surface an actionable message.
	if err := validateGasChoices([]GasPair{{TypeID: 1, CompressedID: 2}},
		map[int64]int64{1: 3}); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "unavailable or stale") {
		t.Fatalf("gas choice error = %v", err)
	}
}
