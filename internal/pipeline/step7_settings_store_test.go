package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func snapStep7Open(t *testing.T) (Store, *pgxpool.Pool, int64, int64) {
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

func snapStep7SeedSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (71001,'Normal A formula',1),(71002,'Raw A formula',1),
		 (71003,'Normal B formula',1),(71004,'Raw B1 formula',1),
		 (71006,'Hidden raw formula',0),
		 (71010,'Root blueprint',1),(71011,'Intermediate blueprint',1),
		 (72001,'Normal product A',1),(72002,'Raw product A',1),(72003,'Normal product B',1),
		 (72004,'Raw product B1',1),(72006,'Hidden raw product',1),
		 (72010,'Root product',1),(73001,'Intermediate',1),(73002,'Raw input',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (71001,72001,10,10,true),(71002,72002,100,10,true),
		 (71003,72003,1,10,true),(71004,72004,1,10,true),(71006,72006,1,10,true),
		 (71010,72010,1,60,false),(71011,73001,1,60,false)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
		 (72002,72001,15),(72004,72003,1),(72006,72001,1)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES
		 (72002,100),(72004,1),(72006,1)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (71010,73001,1),(71011,73002,1)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed step7 SDE: %v", err)
		}
	}
}

func snapStep7Revision(t *testing.T, s Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func snapStep7Decode(t *testing.T, raw []byte) copiedDefaultsSnapshot {
	t.Helper()
	var stored struct {
		Blueprints []BlueprintDefault `json:"blueprints"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("decode copied defaults %s: %v", raw, err)
	}
	return copiedDefaultsSnapshot{Blueprints: stored.Blueprints}
}

func snapStep7AssertNoReactionSettings(t *testing.T, raw []byte) {
	t.Helper()
	for _, forbidden := range []string{`"reaction_routes"`, `"scrap_yield"`, `"ores"`, `"compressed_gas"`, `"ice"`, `"unrefined_reactions"`, `"moon_ores"`, `"ore_yield"`, `"fee_fraction"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("copied defaults stored global/account setting %s: %s", forbidden, raw)
		}
	}
}

func snapStep7ReadRaw(t *testing.T, pool *pgxpool.Pool, userID, jobID int64) []byte {
	t.Helper()
	var raw []byte
	if err := pool.QueryRow(context.Background(), `SELECT copied_defaults FROM pipeline_jobs WHERE id=$1 AND user_id=$2`,
		jobID, userID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func snapStep7Preview(t *testing.T, pool *pgxpool.Pool, userID, jobID int64) DefaultsPreview {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	preview, err := PreviewDefaults(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func TestStep7LoadReprocessingSettingsInTransaction(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := snapStep7Open(t)

	load := func(userID int64) ReprocessingSettings {
		t.Helper()
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		got, err := LoadReprocessingSettings(ctx, tx, userID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	defaults := load(owner)
	if defaults.OreYield != .5 || defaults.ScrapYield != .5 || defaults.FeeFraction != 0 ||
		defaults.Ores || defaults.CompressedGas || defaults.Ice || defaults.UnrefinedReactions || defaults.MoonOres {
		t.Fatalf("default transaction settings = %+v", defaults)
	}
	if err := s.SaveReprocessingSettings(ctx, owner, ReprocessingSettings{
		OreYield: .7, ScrapYield: 0, FeeFraction: .025,
		Ores: true, CompressedGas: true, Ice: true, UnrefinedReactions: true, MoonOres: true,
	}); err != nil {
		t.Fatal(err)
	}
	got := load(owner)
	if got.OreYield != .7 || got.ScrapYield != 0 || got.FeeFraction != .025 ||
		!got.Ores || !got.CompressedGas || !got.Ice || !got.UnrefinedReactions || !got.MoonOres {
		t.Fatalf("stored transaction settings = %+v", got)
	}
	if otherSettings := load(other); otherSettings.OreYield != .5 || otherSettings.ScrapYield != .5 || otherSettings.Ores {
		t.Fatalf("other account settings leaked: %+v", otherSettings)
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := LoadReprocessingSettings(ctx, tx, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid owner load: %v", err)
	}
	if err := s.SaveReprocessingSettings(ctx, owner, ReprocessingSettings{OreYield: math.NaN()}); err == nil {
		t.Fatal("NaN yield accepted")
	}
}

func TestStep7CopiedSnapshotCreatePreviewReapplyAndLegacy(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := snapStep7Open(t)
	snapStep7SeedSDE(t, pool)

	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
		VALUES($1,'blueprint',71011,true,7,9,5),($1,'blueprint',71010,true,2,4,3)`, owner); err != nil {
		t.Fatal(err)
	}
	// Save routes out of product order; global reads must sort them.
	if err := s.SaveReactionChoices(ctx, owner, []ReactionChoice{
		{ProductID: 72003, NormalFormula: 71003, RawFormula: 71004, UseRaw: true},
		{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: false},
	}); err != nil {
		t.Fatal(err)
	}
	// Global zero scrap yield and stock switches must never enter job snapshots.
	if err := s.SaveReprocessingSettings(ctx, owner, ReprocessingSettings{
		OreYield: .7, ScrapYield: 0, FeeFraction: .02, Ores: true, CompressedGas: true,
		Ice: true, UnrefinedReactions: true, MoonOres: true,
	}); err != nil {
		t.Fatal(err)
	}
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{Name: "Step7 snapshot", Note: "Keep job note", Mode: "build_new",
		Targets: []Target{{ProductID: 72010, RecipeKind: "blueprint", RecipeID: 71010, RunsPerLine: 2, Lines: 3}}})
	if err != nil {
		t.Fatal(err)
	}
	raw := snapStep7ReadRaw(t, pool, owner, jobID)
	snapStep7AssertNoReactionSettings(t, raw)
	snapshot := snapStep7Decode(t, raw)
	if len(snapshot.Blueprints) != 2 || snapshot.Blueprints[0].RecipeID != 71010 || snapshot.Blueprints[1].RecipeID != 71011 {
		t.Fatalf("copied blueprints not sorted: %+v", snapshot.Blueprints)
	}
	first := snapStep7Preview(t, pool, owner, jobID)
	if first.Token == "" || len(first.Before) != 2 || len(first.After) != 2 ||
		first.Before[0].RecipeID != 71010 || first.Before[1].RecipeID != 71011 ||
		first.After[0].RecipeID != 71010 || first.After[1].RecipeID != 71011 {
		t.Fatalf("first preview = %+v", first)
	}
	// Foreign ownership is still rejected before preview.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewDefaults(ctx, tx, other, jobID); !errors.Is(err, ErrNotFound) {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("foreign preview: %v", err)
	}
	tx.Rollback(ctx) //nolint:errcheck

	// A legacy copied_defaults document retains historical reaction keys. They
	// are ignored by snapshot parsing and calculations use the current global
	// settings.
	legacy, err := json.Marshal(struct {
		Blueprints     []BlueprintDefault `json:"blueprints"`
		ReactionRoutes []ReactionChoice   `json:"reaction_routes"`
		ScrapYield     float64            `json:"scrap_yield"`
	}{
		Blueprints: snapshot.Blueprints,
		ReactionRoutes: []ReactionChoice{
			{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: true},
		},
		ScrapYield: 0.15,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE pipeline_jobs SET copied_defaults=$1::jsonb WHERE id=$2`, string(legacy), jobID); err != nil {
		t.Fatal(err)
	}
	legacyPreview := snapStep7Preview(t, pool, owner, jobID)
	if legacyPreview.Token != first.Token || len(legacyPreview.Before) != 2 || len(legacyPreview.After) != 2 {
		t.Fatalf("legacy preview = %+v", legacyPreview)
	}

	// Add job-wide settings that must survive a normal reapply but reset only
	// on the explicit clear.
	rev := snapStep7Revision(t, s, owner)
	me := int32(5)
	if err := s.SetOverride(ctx, owner, rev, jobID, Override{ProductID: 73001, MaterialEfficiency: &me}); err != nil {
		t.Fatal(err)
	}
	rev = snapStep7Revision(t, s, owner)
	if err := s.SetIntermediateRoute(ctx, owner, rev, jobID, 73001,
		&Route{ProductID: 73001, Kind: "blueprint", RecipeID: 71011}); err != nil {
		t.Fatal(err)
	}
	rev = snapStep7Revision(t, s, owner)

	// Changing global routes and scrap yield does not invalidate the blueprint
	// preview token.
	if err := s.SaveReprocessingSettings(ctx, owner, ReprocessingSettings{
		OreYield: .7, ScrapYield: .25, FeeFraction: .02, Ores: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReactionChoices(ctx, owner, []ReactionChoice{
		{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: true},
		{ProductID: 72003, NormalFormula: 71003, RawFormula: 71004, UseRaw: false},
	}); err != nil {
		t.Fatal(err)
	}
	second := snapStep7Preview(t, pool, owner, jobID)
	if second.Token != legacyPreview.Token {
		t.Fatalf("second preview = %+v", second)
	}

	// Blueprint default changes invalidate the token; stale reapply is rejected.
	if _, err := pool.Exec(ctx, `UPDATE pipeline_blueprint_defaults SET max_runs_per_line=9
		WHERE user_id=$1 AND recipe_kind='blueprint' AND recipe_id=71011`, owner); err != nil {
		t.Fatal(err)
	}
	stalePreview := snapStep7Preview(t, pool, owner, jobID)
	if stalePreview.Token == second.Token {
		t.Fatalf("blueprint default change kept token: %+v", stalePreview)
	}
	if err := s.ReapplyDefaults(ctx, owner, rev, jobID, second.Token, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale token reapply = %v", err)
	}
	if err := s.ReapplyDefaults(ctx, other, snapStep7Revision(t, s, other), jobID, stalePreview.Token, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign reapply = %v", err)
	}
	if err := s.ReapplyDefaults(ctx, owner, rev, jobID, stalePreview.Token, false); err != nil {
		t.Fatal(err)
	}
	raw = snapStep7ReadRaw(t, pool, owner, jobID)
	snapStep7AssertNoReactionSettings(t, raw)
	_, jobs, err := s.List(ctx, owner)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload job: %+v %v", jobs, err)
	}
	reapplied := snapStep7Decode(t, jobs[0].Defaults)
	if len(reapplied.Blueprints) != 2 || reapplied.Blueprints[0].RecipeID != 71010 ||
		reapplied.Blueprints[1].RecipeID != 71011 || reapplied.Blueprints[1].MaxRunsPerLine != 9 {
		t.Fatalf("reapplied snapshot = %+v", reapplied)
	}
	if jobs[0].Note != "Keep job note" || jobs[0].Targets[0].RunsPerLine != 2 || jobs[0].Targets[0].Lines != 3 {
		t.Fatalf("reapply lost job-wide note/splits: %+v", jobs[0])
	}
	var overrides, choices int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_overrides WHERE job_id=$1 AND product_type_id=73001`, jobID).Scan(&overrides); err != nil || overrides != 1 {
		t.Fatalf("reapply lost override %d: %v", overrides, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=73001`, jobID).Scan(&choices); err != nil || choices != 1 {
		t.Fatalf("reapply lost choice %d: %v", choices, err)
	}

	// Explicit clear resets overrides/choices while preserving notes/splits.
	// Changing global reaction settings still does not change the token.
	if err := s.SaveReprocessingSettings(ctx, owner, ReprocessingSettings{
		OreYield: .7, ScrapYield: .8, FeeFraction: .02,
	}); err != nil {
		t.Fatal(err)
	}
	third := snapStep7Preview(t, pool, owner, jobID)
	if third.Token != stalePreview.Token {
		t.Fatalf("third preview = %+v", third)
	}
	rev = snapStep7Revision(t, s, owner)
	if err := s.ReapplyDefaults(ctx, owner, rev, jobID, third.Token, true); err != nil {
		t.Fatal(err)
	}
	raw = snapStep7ReadRaw(t, pool, owner, jobID)
	snapStep7AssertNoReactionSettings(t, raw)
	_, jobs, err = s.List(ctx, owner)
	if err != nil || len(jobs) != 1 || jobs[0].Note != "Keep job note" ||
		jobs[0].Targets[0].RunsPerLine != 2 || jobs[0].Targets[0].Lines != 3 {
		t.Fatalf("clear reapply lost notes/splits: %+v %v", jobs, err)
	}
	cleared := snapStep7Decode(t, jobs[0].Defaults)
	if len(cleared.Blueprints) != 2 || cleared.Blueprints[1].MaxRunsPerLine != 9 {
		t.Fatalf("clear reapply snapshot = %+v", cleared)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_overrides WHERE job_id=$1`, jobID).Scan(&overrides); err != nil || overrides != 0 {
		t.Fatalf("clear reapply kept override %d: %v", overrides, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1`, jobID).Scan(&choices); err != nil || choices != 0 {
		t.Fatalf("clear reapply kept choice %d: %v", choices, err)
	}
	// Global settings were never copied into the job.
	var storedYield float64
	if err := pool.QueryRow(ctx, `SELECT scrap_yield FROM pipeline_reprocessing_settings WHERE user_id=$1`, owner).Scan(&storedYield); err != nil || storedYield != .8 {
		t.Fatalf("global scrap yield = %v, %v", storedYield, err)
	}
}

func TestStep7HistoricalCopiedDefaultsKeysIgnoredAndStripped(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, _ := snapStep7Open(t)
	snapStep7SeedSDE(t, pool)

	// Historical keys with invalid value shapes are ignored, not rejected.
	legacy := json.RawMessage(`{"blueprints":[{"recipe_kind":"blueprint","recipe_id":71010,"make_product":true,"material_efficiency":2,"time_efficiency":4,"max_runs_per_line":3}],"reaction_routes":"not-an-array","scrap_yield":9}`)
	parsed, err := parseCopiedDefaults(legacy)
	if err != nil || len(parsed.Blueprints) != 1 || parsed.Blueprints[0].RecipeID != 71010 {
		t.Fatalf("parse historical defaults = %+v, %v", parsed, err)
	}
	jobID, err := s.Create(ctx, owner, 1, Definition{Name: "Historical defaults", Mode: "build_new", Defaults: legacy,
		Targets: []Target{{ProductID: 72010, RecipeKind: "blueprint", RecipeID: 71010, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	raw := snapStep7ReadRaw(t, pool, owner, jobID)
	snapStep7AssertNoReactionSettings(t, raw)
	if snapshot := snapStep7Decode(t, raw); len(snapshot.Blueprints) != 1 || snapshot.Blueprints[0].MaxRunsPerLine != 3 {
		t.Fatalf("created blueprint defaults = %+v", snapshot.Blueprints)
	}

	// Updating with a historical document also strips reaction keys.
	updated := json.RawMessage(`{"blueprints":[{"recipe_kind":"blueprint","recipe_id":71010,"make_product":true,"material_efficiency":2,"time_efficiency":4,"max_runs_per_line":4}],"reaction_routes":[{"product_id":72001,"normal_formula_id":71001,"raw_formula_id":71002,"use_raw":true}],"scrap_yield":0.15}`)
	rev := snapStep7Revision(t, s, owner)
	if err := s.Update(ctx, owner, rev, jobID, Definition{Name: "Historical defaults", Mode: "build_new", Defaults: updated,
		Targets: []Target{{ProductID: 72010, RecipeKind: "blueprint", RecipeID: 71010, RunsPerLine: 1, Lines: 1}}}); err != nil {
		t.Fatal(err)
	}
	raw = snapStep7ReadRaw(t, pool, owner, jobID)
	snapStep7AssertNoReactionSettings(t, raw)
	if snapshot := snapStep7Decode(t, raw); len(snapshot.Blueprints) != 1 || snapshot.Blueprints[0].MaxRunsPerLine != 4 {
		t.Fatalf("updated blueprint defaults = %+v", snapshot.Blueprints)
	}
}

func TestStep7ReactionDiscoveryAndAtomicChoices(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := snapStep7Open(t)
	snapStep7SeedSDE(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published) VALUES (71005,'Raw B2 formula',1),(72005,'Raw product B2',1);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		VALUES (71005,72005,1,10,true);
		INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (72005,72003,1);
		INSERT INTO sde_type_physics(type_id,portion_size) VALUES (72005,1)`); err != nil {
		t.Fatal(err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pairs, err := DiscoverReactionPairs(ctx, tx)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 3 {
		t.Fatalf("discovered pairs = %+v, want all 3 unique published candidates", pairs)
	}
	ambiguous := map[int64][]ReactionPair{}
	for _, pair := range pairs {
		ambiguous[pair.ProductID] = append(ambiguous[pair.ProductID], pair)
		if pair.RawFormula == 71006 || pair.ProductID == 72006 {
			t.Fatalf("unpublished candidate returned: %+v", pair)
		}
	}
	if len(ambiguous[72001]) != 1 || len(ambiguous[72003]) != 2 {
		t.Fatalf("ambiguous candidates = %+v", ambiguous)
	}

	// Ambiguous single-product write is rejected and writes nothing.
	if err := s.SaveReactionChoice(ctx, owner, 72003, 71003, 71004, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("ambiguous single write = %v", err)
	}
	if err := s.SaveReactionChoice(ctx, owner, 72001, 71001, 71002, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReactionChoice(ctx, owner, 72001, 71001, 99999, true); err == nil {
		t.Fatal("tampered single write accepted")
	}
	if err := s.SaveReactionChoice(ctx, 0, 72001, 71001, 71002, true); err == nil {
		t.Fatal("unauthenticated write accepted")
	}
	// Unambiguous products can be saved while the ambiguous product is flagged
	// and left unwritten.
	if err := s.SaveReactionChoices(ctx, owner, []ReactionChoice{
		{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: true},
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := s.ReactionChoices(ctx, owner)
	if err != nil || len(saved) != 1 || saved[0].ProductID != 72001 || !saved[0].UseRaw {
		t.Fatalf("saved routes = %+v %v", saved, err)
	}

	badBatches := []struct {
		name    string
		choices []ReactionChoice
	}{
		{"ambiguous choice", []ReactionChoice{
			{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: false},
			{ProductID: 72003, NormalFormula: 71003, RawFormula: 71004, UseRaw: true},
		}},
		{"duplicate product", []ReactionChoice{
			{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: false},
			{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: true},
		}},
		{"incomplete", []ReactionChoice{}},
		{"tampered formula", []ReactionChoice{
			{ProductID: 72001, NormalFormula: 71001, RawFormula: 99999, UseRaw: false},
		}},
		{"unknown product", []ReactionChoice{
			{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: false},
			{ProductID: 79999, NormalFormula: 71001, RawFormula: 71002, UseRaw: true},
		}},
	}
	for _, tc := range badBatches {
		if err := s.SaveReactionChoices(ctx, owner, tc.choices); !errors.Is(err, ErrConflict) {
			t.Fatalf("%s: err = %v, want ErrConflict", tc.name, err)
		}
		got, err := s.ReactionChoices(ctx, owner)
		if err != nil || len(got) != 1 || got[0].ProductID != 72001 || !got[0].UseRaw {
			t.Fatalf("%s changed stored routes: %+v %v", tc.name, got, err)
		}
	}
	if got, err := s.ReactionChoices(ctx, other); err != nil || len(got) != 0 {
		t.Fatalf("foreign routes changed: %+v %v", got, err)
	}

	// SDE changes never rewrite a saved route automatically; stale saves are
	// rejected instead.
	if _, err := pool.Exec(ctx, `UPDATE sde_types SET published=0 WHERE type_id=71001`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReactionChoices(ctx, owner); err != nil || len(got) != 1 || !got[0].UseRaw ||
		got[0].NormalFormula != 71001 || got[0].RawFormula != 71002 {
		t.Fatalf("saved route auto-switched after SDE change: %+v %v", got, err)
	}
	if err := s.SaveReactionChoices(ctx, owner, []ReactionChoice{
		{ProductID: 72001, NormalFormula: 71001, RawFormula: 71002, UseRaw: true},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save = %v", err)
	}
}
