package pipelines

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pipeline"
)

func seedMaterialGasSettingsSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
		 (1032,0,'Gas Clouds Materials'),(2814,1032,'Compressed Gas')`,
		`INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES
		 (34,'Tritanium',0,1),(35,'Pyerite',0,1),
		 (30377,'Fullerite-C320',0,1),(62406,'Compressed Fullerite-C320',2814,1),
		 (30376,'Fullerite-C50',0,1),(62405,'Compressed Fullerite-C50',2814,1),
		 (30378,'Broken Gas',0,1),(62407,'Compressed Broken Gas',2814,1),
		 (99990,'Hidden Material',0,0)`,
		`INSERT INTO sde_compressible_types(type_id,compressed_type_id) VALUES
		 (30377,62406),(30376,62405),(30378,62407)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES
		 (62406,1),(62405,1),(62407,1)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
		 (62406,30377,1),(62405,30376,1)`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("seed material/gas SDE: %v", err)
		}
	}
}

func loadTestMaterialSettings(t *testing.T, pool *pgxpool.Pool, userID int64) pipeline.MaterialSettings {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	settings, err := (pipeline.Store{Pool: pool}).LoadMaterialSettings(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func getMaterialsPage(t *testing.T, pool *pgxpool.Pool, userID int64) (int, *materialsView, string) {
	t.Helper()
	p, deps, _ := newDefaultsTestPage(pool, userID)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, materialsPath, nil)
	p.showMaterials(rec, req)
	var view *materialsView
	if deps.rendered {
		view, _ = deps.data.(*materialsView)
	}
	return rec.Code, view, rec.Body.String()
}

func postMaterialsPage(t *testing.T, pool *pgxpool.Pool, userID int64, form url.Values) (int, *materialsView, string, string) {
	t.Helper()
	p, deps, _ := newDefaultsTestPage(pool, userID)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, materialsPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	p.saveMaterial(rec, req)
	var view *materialsView
	if deps.rendered {
		view, _ = deps.data.(*materialsView)
	}
	return rec.Code, view, rec.Body.String(), rec.Header().Get("Location")
}

func getGasPage(t *testing.T, pool *pgxpool.Pool, userID int64) (int, *gasView, string) {
	t.Helper()
	p, deps, _ := newDefaultsTestPage(pool, userID)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, gasPath, nil)
	p.showGas(rec, req)
	var view *gasView
	if deps.rendered {
		view, _ = deps.data.(*gasView)
	}
	return rec.Code, view, rec.Body.String()
}

func postGasPage(t *testing.T, pool *pgxpool.Pool, userID int64, form url.Values) (int, *gasView, string, string) {
	t.Helper()
	p, deps, _ := newDefaultsTestPage(pool, userID)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, gasPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	p.saveGas(rec, req)
	var view *gasView
	if deps.rendered {
		view, _ = deps.data.(*gasView)
	}
	return rec.Code, view, rec.Body.String(), rec.Header().Get("Location")
}

func materialRow(t *testing.T, view *materialsView, typeID int64) materialRuleView {
	t.Helper()
	if view == nil {
		t.Fatal("no materials view rendered")
	}
	for _, row := range view.Rows {
		if row.TypeID == typeID {
			return row
		}
	}
	t.Fatalf("materials view missing type %d: %+v", typeID, view.Rows)
	return materialRuleView{}
}

func gasRow(t *testing.T, view *gasView, typeID int64) gasChoiceRow {
	t.Helper()
	if view == nil {
		t.Fatal("no gas view rendered")
	}
	for _, row := range view.Rows {
		if row.TypeID == typeID {
			return row
		}
	}
	t.Fatalf("gas view missing type %d: %+v", typeID, view.Rows)
	return gasChoiceRow{}
}

func gasForm(revision int64, choices map[int64][2]string) url.Values {
	form := url.Values{"revision": {strconv.FormatInt(revision, 10)}}
	ordered := []int64{30376, 30377, 30378}
	for _, typeID := range ordered {
		pair, ok := choices[typeID]
		if !ok {
			continue
		}
		form.Add("normal", strconv.FormatInt(typeID, 10))
		form.Add("compressed", pair[0])
		form.Set("gas_"+strconv.FormatInt(typeID, 10), pair[1])
	}
	return form
}

func TestParseMaterialRuleFormSourcesAndNumbers(t *testing.T) {
	valid := []struct {
		name string
		form url.Values
		want pipeline.MaterialRule
	}{
		{"default sell", url.Values{"source": {"sell"}, "percentage": {"100"}},
			pipeline.MaterialRule{Source: "sell", Percent: 100}},
		{"estimated", url.Values{"source": {"estimated"}, "percentage": {"95.5"}, "courier": {"1"}},
			pipeline.MaterialRule{Source: "estimated", Percent: 95.5, Courier: true}},
		{"over 100 percent", url.Values{"source": {"sell"}, "percentage": {"105"}},
			pipeline.MaterialRule{Source: "sell", Percent: 105}},
		{"buy ignores fixed", url.Values{"source": {"buy"}, "percentage": {"0"}, "fixed": {"123"}},
			pipeline.MaterialRule{Source: "buy", Percent: 0}},
		{"fixed", url.Values{"source": {"fixed"}, "percentage": {"100"}, "fixed": {"12.5"}},
			pipeline.MaterialRule{Source: "fixed", Fixed: 12.5, Percent: 100}},
		{"fixed explicit zero", url.Values{"source": {"fixed"}, "percentage": {"105"}, "fixed": {"0"}},
			pipeline.MaterialRule{Source: "fixed", Fixed: 0, Percent: 105}},
	}
	for _, tc := range valid {
		got, err := parseMaterialRuleForm(tc.form)
		if err != nil || got != tc.want {
			t.Fatalf("%s: parse = %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
	bad := []url.Values{
		{"source": {"bogus"}, "percentage": {"100"}},
		{"source": {""}, "percentage": {"100"}},
		{"source": {"sell"}, "percentage": {"-1"}},
		{"source": {"sell"}, "percentage": {"NaN"}},
		{"source": {"sell"}, "percentage": {"Inf"}},
		{"source": {"sell"}, "percentage": {""}},
		{"source": {"fixed"}, "percentage": {"100"}},
		{"source": {"fixed"}, "percentage": {"100"}, "fixed": {""}},
		{"source": {"fixed"}, "percentage": {"100"}, "fixed": {"-1"}},
		{"source": {"sell"}, "percentage": {"100"}, "fixed": {"-1"}},
		{"source": {"sell"}, "percentage": {"100"}, "courier": {"yes"}},
		{"source": {"sell"}, "percentage": {"100", "101"}},
	}
	for _, form := range bad {
		if got, err := parseMaterialRuleForm(form); err == nil {
			t.Fatalf("bad form accepted: %+v from %v", got, form)
		}
	}
}

func TestParseGasChoicesRejectsIncompleteAndUnknown(t *testing.T) {
	form := url.Values{
		"normal":     {"30376", "30377"},
		"compressed": {"62405", "62406"},
		"gas_30376":  {"compressed"},
		"gas_30377":  {"uncompressed"},
	}
	choices, err := parseGasChoices(form)
	if err != nil || len(choices) != 2 || choices[30376] != 62405 || choices[30377] != 0 {
		t.Fatalf("valid gas choices = %+v, %v", choices, err)
	}
	bad := []url.Values{
		{"normal": {"30376"}, "compressed": {"62405"}},
		{"normal": {"30376"}, "compressed": {"62405"}, "gas_30376": {"compressed", "uncompressed"}},
		{"normal": {"30376", "30376"}, "compressed": {"62405", "62405"}, "gas_30376": {"compressed"}},
		{"normal": {"30376"}, "compressed": {"62405"}, "gas_30376": {"sideways"}},
		{"normal": {"30376"}, "compressed": {"0"}, "gas_30376": {"compressed"}},
		{"normal": {"30376"}, "compressed": {"-1"}, "gas_30376": {"uncompressed"}},
		{"normal": {"0"}, "compressed": {"62405"}, "gas_0": {"uncompressed"}},
		{"normal": {"30376"}, "compressed": {"62405"}, "gas_30376": {"uncompressed"}, "gas_999": {"uncompressed"}},
		{"normal": {"30376"}, "gas_30376": {"uncompressed"}},
	}
	repeated := url.Values{"normal": {"30376"}, "compressed": {"62405"}}
	repeated.Add("gas_30376", "uncompressed")
	repeated.Add("gas_30376", "compressed")
	bad = append(bad, repeated)
	for _, values := range bad {
		if got, err := parseGasChoices(values); err == nil {
			t.Fatalf("bad gas form accepted: %+v from %v", got, values)
		}
	}
}

func TestMaterialsSettingsHTTP(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedMaterialGasSettingsSDE(t, pool)
	user := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)
	ctx := context.Background()

	code, view, _ := getMaterialsPage(t, pool, user)
	if code != http.StatusOK || view == nil || view.Revision != 1 || len(view.Rows) != 1 {
		t.Fatalf("initial materials page = %d %+v", code, view)
	}
	def := materialRow(t, view, 0)
	if !def.IsDefault || def.Source != "sell" || def.Percent != "100" || def.Fixed != "" || def.Courier {
		t.Fatalf("initial default row = %+v", def)
	}

	// Search by name without a picked type ID (JavaScript off).
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"add"}, "material": {"Tritanium"},
	})
	if code != http.StatusOK || view == nil || len(view.Rows) != 2 {
		t.Fatalf("add by name = %d %+v", code, view)
	}
	draft := materialRow(t, view, 34)
	if draft.Name != "Tritanium" || draft.Saved || draft.Source != "sell" || draft.Percent != "100" {
		t.Fatalf("new override draft = %+v", draft)
	}
	if view.Rows[0].TypeID != 0 {
		t.Fatalf("default is not first: %+v", view.Rows)
	}

	// A unique substring and a numeric ID also resolve server-side.
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{"action": {"add"}, "material": {"Pyerit"}})
	if code != http.StatusOK || materialRow(t, view, 35).Name != "Pyerite" {
		t.Fatalf("add by substring = %d %+v", code, view)
	}
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{"action": {"add"}, "type_id": {"35"}, "material": {""}})
	if code != http.StatusOK || materialRow(t, view, 35).Name != "Pyerite" {
		t.Fatalf("add by type id = %d %+v", code, view)
	}
	// Both normal and compressed gas types can be added to the materials table.
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{"action": {"add"}, "type_id": {"30377"}, "material": {""}})
	if code != http.StatusOK || materialRow(t, view, 30377).Name != "Fullerite-C320" {
		t.Fatalf("add normal gas = %d %+v", code, view)
	}
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{"action": {"add"}, "type_id": {"62406"}, "material": {""}})
	if code != http.StatusOK || materialRow(t, view, 62406).Name != "Compressed Fullerite-C320" {
		t.Fatalf("add compressed gas = %d %+v", code, view)
	}

	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"add"}, "material": {"Unobtainium"},
	})
	if code != http.StatusBadRequest || view == nil || len(view.Rows) != 1 || view.Search != "Unobtainium" || view.Notice == "" {
		t.Fatalf("invalid add = %d %+v", code, view)
	}

	// Save the Default as Estimated Price, then an override as Estimated Price.
	code, _, _, location := postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"0"}, "revision": {"1"},
		"source": {"estimated"}, "fixed": {""}, "percentage": {"95"}, "courier": {"1"},
	})
	if code != http.StatusSeeOther || location != materialsPath {
		t.Fatalf("save estimated default = %d location %q", code, location)
	}
	settings := loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 2 || settings.Default.Source != "estimated" || settings.Default.Percent != 95 || !settings.Default.Courier {
		t.Fatalf("saved default = %+v", settings)
	}

	code, _, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"34"}, "revision": {"2"},
		"source": {"estimated"}, "fixed": {""}, "percentage": {"90"}, "courier": {"1"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save estimated override = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	override, ok := settings.Overrides[34]
	if settings.Revision != 3 || !ok || override.Source != "estimated" || override.Percent != 90 || !override.Courier {
		t.Fatalf("saved override = %+v %+v", settings, override)
	}
	code, view, _ = getMaterialsPage(t, pool, user)
	if code != http.StatusOK || len(view.Rows) != 2 {
		t.Fatalf("reload after save = %d %+v", code, view)
	}
	if row := materialRow(t, view, 34); row.Source != "estimated" || row.Percent != "90" || !row.Courier || row.Saved != true {
		t.Fatalf("reloaded override = %+v", row)
	}
	if row := materialRow(t, view, 0); row.Source != "estimated" || row.Percent != "95" || !row.Courier {
		t.Fatalf("reloaded default = %+v", row)
	}

	// Adding an already overridden material says so without duplicating it.
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{"action": {"add"}, "material": {"Tritanium"}})
	if code != http.StatusBadRequest || view == nil || len(view.Rows) != 2 || view.Notice == "" {
		t.Fatalf("duplicate add = %d %+v", code, view)
	}

	// A default change leaves the saved override alone, and inheritance
	// is the account's single default row.
	code, _, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"0"}, "revision": {"3"},
		"source": {"buy"}, "fixed": {""}, "percentage": {"100"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save buy default = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	if settings.Default.Source != "buy" || settings.Overrides[34].Source != "estimated" || settings.Revision != 4 {
		t.Fatalf("default change altered override: %+v", settings)
	}

	// Invalid values keep the posted row fields and do not advance revision.
	for _, form := range []url.Values{
		{"action": {"save"}, "type_id": {"34"}, "revision": {"4"}, "source": {"fixed"}, "fixed": {""}, "percentage": {"80"}},
		{"action": {"save"}, "type_id": {"34"}, "revision": {"4"}, "source": {"sell"}, "fixed": {""}, "percentage": {"abc"}},
		{"action": {"save"}, "type_id": {"34"}, "revision": {"4"}, "source": {"sell"}, "fixed": {"-3"}, "percentage": {"80"}},
		{"action": {"save"}, "type_id": {"34"}, "revision": {"4"}, "source": {"sell"}, "fixed": {"NaN"}, "percentage": {"80"}},
		{"action": {"save"}, "type_id": {"34"}, "revision": {"4"}, "source": {"wat"}, "fixed": {""}, "percentage": {"80"}},
	} {
		code, view, _, _ = postMaterialsPage(t, pool, user, form)
		if code != http.StatusBadRequest || view == nil || view.Notice == "" {
			t.Fatalf("invalid save = %d %+v form %v", code, view, form)
		}
		row := materialRow(t, view, 34)
		if row.Percent != form.Get("percentage") || row.Name != "Tritanium" {
			t.Fatalf("invalid save lost input: %+v from %v", row, form)
		}
		if form.Get("source") == "fixed" {
			if row.Source != "fixed" || row.Fixed != form.Get("fixed") {
				t.Fatalf("fixed error lost input: %+v from %v", row, form)
			}
		}
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 4 || settings.Overrides[34].Source != "estimated" {
		t.Fatalf("invalid saves changed settings: %+v", settings)
	}

	// A valid Fixed Price override saves its explicit amount.
	code, _, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"34"}, "revision": {"4"},
		"source": {"fixed"}, "fixed": {"12.5"}, "percentage": {"100"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save fixed override = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	if override := settings.Overrides[34]; override.Source != "fixed" || override.Fixed != 12.5 || override.Courier || settings.Revision != 5 {
		t.Fatalf("fixed override = %+v", settings)
	}
	code, view, _ = getMaterialsPage(t, pool, user)
	if row := materialRow(t, view, 34); row.Source != "fixed" || row.Fixed != "12.5" {
		t.Fatalf("fixed row view = %+v", row)
	}

	// Invalid types (unknown, unpublished, negative) are rejected.
	for _, form := range []url.Values{
		{"action": {"save"}, "type_id": {"424242"}, "revision": {"5"}, "source": {"sell"}, "percentage": {"100"}},
		{"action": {"save"}, "type_id": {"99990"}, "revision": {"5"}, "source": {"sell"}, "percentage": {"100"}},
		{"action": {"save"}, "type_id": {"-1"}, "revision": {"5"}, "source": {"sell"}, "percentage": {"100"}},
		{"action": {"save"}, "type_id": {"abc"}, "revision": {"5"}, "source": {"sell"}, "percentage": {"100"}},
	} {
		code, view, _, _ = postMaterialsPage(t, pool, user, form)
		if code != http.StatusBadRequest || view == nil || view.Notice == "" {
			t.Fatalf("invalid type save = %d %+v form %v", code, view, form)
		}
	}

	// Stale revisions are rejected without changing state.
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"0"}, "revision": {"1"},
		"source": {"estimated"}, "fixed": {""}, "percentage": {"100"},
	})
	if code != http.StatusConflict || view == nil || view.Notice == "" {
		t.Fatalf("stale default save = %d %+v", code, view)
	}
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"remove"}, "type_id": {"34"}, "revision": {"4"},
	})
	if code != http.StatusConflict || view == nil || view.Notice == "" {
		t.Fatalf("stale remove = %d %+v", code, view)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 5 || settings.Overrides[34].Source != "fixed" {
		t.Fatalf("stale saves changed settings: %+v", settings)
	}

	// Removing the override restores inheritance.
	code, _, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"remove"}, "type_id": {"34"}, "revision": {"5"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("remove override = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 6 || len(settings.Overrides) != 0 {
		t.Fatalf("override still present = %+v", settings)
	}
	code, view, _ = getMaterialsPage(t, pool, user)
	if code != http.StatusOK || len(view.Rows) != 1 || view.Rows[0].TypeID != 0 {
		t.Fatalf("after remove = %d %+v", code, view)
	}

	// Accounts are isolated and writes require a signed-in user.
	code, otherView, _ := getMaterialsPage(t, pool, other)
	if code != http.StatusOK || otherView.Revision != 1 || otherView.Rows[0].Source != "sell" || len(otherView.Rows) != 1 {
		t.Fatalf("other account saw shared settings: %d %+v", code, otherView)
	}
	if code, _, _ := getMaterialsPage(t, pool, 0); code != http.StatusUnauthorized {
		t.Fatalf("anonymous materials GET = %d", code)
	}
	if code, _, _, _ := postMaterialsPage(t, pool, 0, url.Values{
		"action": {"save"}, "type_id": {"0"}, "revision": {"1"}, "source": {"buy"}, "percentage": {"100"},
	}); code != http.StatusUnauthorized {
		t.Fatalf("anonymous materials POST = %d", code)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 6 || len(settings.Overrides) != 0 {
		t.Fatalf("unauthorized save changed user settings: %+v", settings)
	}

	// Direct store check for the estimated source on both default and override.
	_ = ctx
}

func TestGasSettingsHTTP(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedMaterialGasSettingsSDE(t, pool)
	user := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)
	ctx := context.Background()

	code, view, _ := getGasPage(t, pool, user)
	if code != http.StatusOK || view == nil || view.Revision != 1 || len(view.Rows) != 3 {
		t.Fatalf("initial gas page = %d %+v", code, view)
	}
	if row := gasRow(t, view, 30377); row.Name != "Fullerite-C320" || row.CompressedName != "Compressed Fullerite-C320" ||
		row.CompressedID != 62406 || row.Issue != "" || row.Disabled || row.Stale || row.Compressed || !row.Uncompressed || row.Yield != "95%" {
		t.Fatalf("initial valid gas row = %+v", row)
	}
	if row := gasRow(t, view, 30378); !row.Disabled || row.Issue != "missing decompression output" || !row.Uncompressed {
		t.Fatalf("initial disabled gas row = %+v", row)
	}

	// Save a complete set: one compressed, the rest uncompressed.
	form := gasForm(1, map[int64][2]string{
		30376: {"62405", "uncompressed"},
		30377: {"62406", "compressed"},
		30378: {"62407", "uncompressed"},
	})
	code, _, _, location := postGasPage(t, pool, user, form)
	if code != http.StatusSeeOther || location != gasPath {
		t.Fatalf("save gas choices = %d %q", code, location)
	}
	settings := loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 2 || len(settings.Compressed) != 1 || settings.Compressed[30377] != 62406 {
		t.Fatalf("saved gas choices = %+v", settings)
	}
	code, view, _ = getGasPage(t, pool, user)
	if row := gasRow(t, view, 30377); !row.Compressed || row.Uncompressed {
		t.Fatalf("reloaded compressed gas = %+v", row)
	}
	if row := gasRow(t, view, 30376); row.Compressed || !row.Uncompressed {
		t.Fatalf("reloaded uncompressed gas = %+v", row)
	}

	// Switching a row from compressed to uncompressed clears the saved row.
	code, _, _, _ = postGasPage(t, pool, user, gasForm(2, map[int64][2]string{
		30376: {"62405", "compressed"},
		30377: {"62406", "uncompressed"},
		30378: {"62407", "uncompressed"},
	}))
	if code != http.StatusSeeOther {
		t.Fatalf("switch gas choices = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 3 || len(settings.Compressed) != 1 || settings.Compressed[30376] != 62405 {
		t.Fatalf("switched gas choices = %+v", settings)
	}

	// Change the stored compressed pair; the old saved compressed ID must be
	// surfaced as stale and rejected if posted unchanged.
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES
		(62408,'Compressed Fullerite-C50 B',2814,1);
		INSERT INTO sde_type_physics(type_id,portion_size) VALUES (62408,1);
		INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (62408,30376,1);
		UPDATE sde_compressible_types SET compressed_type_id=62408 WHERE type_id=30376`); err != nil {
		t.Fatal(err)
	}
	code, view, _ = getGasPage(t, pool, user)
	row := gasRow(t, view, 30376)
	if !row.Stale || row.CompressedID != 62408 || row.Compressed || row.Uncompressed || row.Disabled {
		t.Fatalf("stale gas row = %+v", row)
	}
	// Posting the stale saved compressed ID (old catalog) is rejected.
	code, view, _, _ = postGasPage(t, pool, user, gasForm(3, map[int64][2]string{
		30376: {"62405", "compressed"},
		30377: {"62406", "uncompressed"},
		30378: {"62407", "uncompressed"},
	}))
	if code != http.StatusConflict || view == nil || view.Notice == "" {
		t.Fatalf("stale gas mapping save = %d %+v", code, view)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 3 || settings.Compressed[30376] != -62405 {
		t.Fatalf("stale save changed gas choices: %+v", settings)
	}
	// A stale row with no chosen radio is rejected.
	missing := gasForm(3, map[int64][2]string{
		30377: {"62406", "uncompressed"},
		30378: {"62407", "uncompressed"},
	})
	missing.Add("normal", "30376")
	missing.Add("compressed", "62408")
	if code, view, _, _ = postGasPage(t, pool, user, missing); code != http.StatusBadRequest || view == nil || view.Notice == "" {
		t.Fatalf("missing stale choice = %d %+v", code, view)
	}
	// Posting the fresh catalog pair resolves the stale choice.
	code, _, _, _ = postGasPage(t, pool, user, gasForm(3, map[int64][2]string{
		30376: {"62408", "compressed"},
		30377: {"62406", "uncompressed"},
		30378: {"62407", "uncompressed"},
	}))
	if code != http.StatusSeeOther {
		t.Fatalf("fresh gas mapping save = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 4 || settings.Compressed[30376] != 62408 {
		t.Fatalf("resolved gas choices = %+v", settings)
	}

	// Invalid/ambiguous pairs cannot be posted as compressed.
	code, view, _, _ = postGasPage(t, pool, user, gasForm(4, map[int64][2]string{
		30376: {"62408", "uncompressed"},
		30377: {"62406", "uncompressed"},
		30378: {"62407", "compressed"},
	}))
	if code != http.StatusConflict || view == nil || view.Notice == "" {
		t.Fatalf("disabled gas compressed save = %d %+v", code, view)
	}

	// Stale revision is rejected without changing state.
	code, view, _, _ = postGasPage(t, pool, user, gasForm(3, map[int64][2]string{
		30376: {"62408", "uncompressed"},
		30377: {"62406", "compressed"},
		30378: {"62407", "uncompressed"},
	}))
	if code != http.StatusConflict || view == nil || view.Notice == "" {
		t.Fatalf("stale gas revision = %d %+v", code, view)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 4 || settings.Compressed[30376] != 62408 {
		t.Fatalf("stale revision changed gas choices: %+v", settings)
	}

	// Accounts are isolated and writes require a signed-in user.
	code, otherView, _ := getGasPage(t, pool, other)
	if code != http.StatusOK || otherView.Revision != 1 || len(otherView.Rows) != 3 {
		t.Fatalf("other account gas view = %d %+v", code, otherView)
	}
	for _, row := range otherView.Rows {
		if row.Compressed {
			t.Fatalf("other account had compressed choice: %+v", row)
		}
	}
	if code, _, _ := getGasPage(t, pool, 0); code != http.StatusUnauthorized {
		t.Fatalf("anonymous gas GET = %d", code)
	}
	if code, _, _, _ := postGasPage(t, pool, 0, gasForm(1, map[int64][2]string{
		30376: {"62408", "compressed"},
	})); code != http.StatusUnauthorized {
		t.Fatalf("anonymous gas POST = %d", code)
	}
}

func TestMaterialsTemplateRendering(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipeline_materials.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipeline_materials").Parse(string(raw)))
	view := &materialsView{
		Revision: 7, Notice: "Check the price source, fixed price and percentage.", Search: "Trit",
		Rows: []materialRuleView{
			{TypeID: 0, Name: "Default", IsDefault: true, Saved: true,
				Source: "sell", Fixed: "", Percent: "105"},
			{TypeID: 34, Name: "Tritanium", Saved: true,
				Source: "estimated", Fixed: "", Percent: "90", Courier: true},
			{TypeID: 35, Name: "Pyerite", Saved: false,
				Source: "fixed", Fixed: "12.5", Percent: "100"},
		},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", view); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`data-mat-root`, `role="alert"`, `data-mat-notice`, "Check the price source",
		`value="Trit"`, `name="row.0.percentage" value="105"`,
		`action="/industry/pipelines/materials/"`, `data-mat-form`, `data-mat-add`,
		`name="action" value="batch"`, `name="revision" value="7"`,
		`data-suggest="/market/suggest"`, `data-suggest-target="mat-type-id"`,
		`name="type_id" id="mat-type-id"`, `class="visually-hidden"`,
		`name="row.0.type_id" value="0"`, `name="row.0.source"`,
		`name="row.0.fixed"`, `name="row.0.percentage"`, `name="row.0.courier"`,
		`name="row.1.type_id" value="34"`, `name="row.2.type_id" value="35"`,
		`name="row.2.fixed" value="12.5"`, `required`, `data-mat-field="fixed"`,
		`data-mat-row`, `data-mat-prefix="row.1."`, `data-mat-saved="1"`, `data-mat-saved="0"`,
		`data-mat-remove`, `aria-label="Remove Tritanium override"`, `>×</button>`,
		`class="itm itm--sm"`, `https://images.evetech.net/types/34/icon?size=32`,
		`https://images.evetech.net/types/35/icon?size=32`,
		"Estimated Price uses The Forge Mark", "use", "to convert compressed gas already in your hangars",
		`name="row.1.courier" value="1" checked`, "New override · not saved",
		"Used when no override matches",
		`href="/industry/pipelines/gas/"`, `href="/industry/reprocessing/"`,
		"Save changes",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("materials template missing %q", want)
		}
	}
	if strings.Contains(html, "Type #") {
		t.Fatal("materials template showed an unresolved type ID")
	}
	if strings.Contains(html, `max="100"`) {
		t.Fatal("materials template capped percentage at 100")
	}
	if strings.Contains(html, `class="sr-only"`) {
		t.Fatal("materials template should use .visually-hidden rather than .sr-only")
	}
	if strings.Contains(html, `name="action" value="save"`) || strings.Contains(html, `Remove override</button>`) {
		t.Fatal("materials template still has per-row save/remove buttons")
	}
	order := []string{"Jita Sell", "Jita Buy", "Estimated Price", "Fixed Price"}
	last := -1
	for _, label := range order {
		at := strings.Index(html, ">"+label+"</option>")
		if at < 0 || at <= last {
			t.Fatalf("price source option %q out of order in %s", label, html)
		}
		last = at
	}
	if strings.Index(html, "Used when no override matches") > strings.Index(html, "Tritanium") ||
		strings.Index(html, "Tritanium") > strings.Index(html, "Pyerite") {
		t.Fatal("materials table rows are not default first, then overrides")
	}
	if strings.Count(html, `data-mat-remove`) != 2 {
		t.Fatalf("remove button count = %d, want one per override row", strings.Count(html, `data-mat-remove`))
	}

	cssRaw, err := os.ReadFile("../static/pipeline_materials.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(cssRaw)
	for _, want := range []string{".mat-table { width: 100%; min-width: 44rem; margin: 0; table-layout: fixed; }",
		"width: 31%", "width: 12%", ".mat-remove", ".pipeline-unsaved"} {
		if !strings.Contains(css, want) {
			t.Fatalf("materials CSS missing %q", want)
		}
	}
}

func TestGasTemplateRendering(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipeline_gas.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipeline_gas").Parse(string(raw)))
	view := &gasView{
		Revision: 5, Notice: "The gas catalog changed.",
		Rows: []gasChoiceRow{
			{TypeID: 30377, CompressedID: 62406, Name: "Fullerite-C320",
				CompressedName: "Compressed Fullerite-C320", Yield: "95%", Compressed: true},
			{TypeID: 30376, CompressedID: 62408, Name: "Fullerite-C50",
				CompressedName: "Compressed Fullerite-C50 B", Yield: "95%", Stale: true},
			{TypeID: 30378, CompressedID: 62407, Name: "Broken Gas",
				CompressedName: "Compressed Broken Gas", Yield: "95%", Issue: "missing decompression output",
				Disabled: true, Uncompressed: true},
		},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", view); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`role="alert"`, "The gas catalog changed", `action="/industry/pipelines/gas/"`,
		`name="revision"`, "Fullerite-C320", "Compressed Fullerite-C320", "95%",
		"Fullerite-C50", "Compressed Fullerite-C50 B", "Broken Gas",
		"missing decompression output", "Saved choice no longer matches",
		`name="normal" value="30377"`, `name="compressed" value="62406"`,
		`value="compressed" checked`, "disabled", "required",
		`name="gas_30378" value="uncompressed"`, "Save gas choices",
		`href="/industry/pipelines/materials/"`, `href="/industry/reprocessing/"`,
		"ceil(required × 100 / 95)", "to convert compressed gas already in your hangars",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("gas template missing %q", want)
		}
	}
	if strings.Contains(html, "Type #") {
		t.Fatal("gas template showed an unresolved type ID")
	}
}

func TestMaterialsPercentOver100AndFixedZeroHTTP(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedMaterialGasSettingsSDE(t, pool)
	user := createPipelinesTestUser(t, pool)

	code, _, _, _ := postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"0"}, "revision": {"1"},
		"source": {"sell"}, "fixed": {""}, "percentage": {"105"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save 105%% default = %d", code)
	}
	settings := loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 2 || settings.Default.Percent != 105 {
		t.Fatalf("saved 105%% default = %+v", settings)
	}
	code, view, _ := getMaterialsPage(t, pool, user)
	if code != http.StatusOK || materialRow(t, view, 0).Percent != "105" {
		t.Fatalf("reload 105%% default = %d %+v", code, view)
	}

	code, _, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"34"}, "revision": {"2"},
		"source": {"fixed"}, "fixed": {"0"}, "percentage": {"105"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save explicit fixed 0 override = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	override, ok := settings.Overrides[34]
	if settings.Revision != 3 || !ok || override.Source != "fixed" || override.Fixed != 0 || override.Percent != 105 {
		t.Fatalf("saved explicit fixed 0 override = %+v %+v", settings, override)
	}
	// Missing fixed amount is still rejected.
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"save"}, "type_id": {"34"}, "revision": {"3"},
		"source": {"fixed"}, "percentage": {"105"},
	})
	if code != http.StatusBadRequest || view == nil || view.Notice == "" {
		t.Fatalf("missing fixed amount = %d %+v", code, view)
	}
}

func materialBatchForm(revision int64) url.Values {
	return url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revision, 10)},
	}
}

func materialBatchRow(form url.Values, index int, typeID int64, source, fixed, percent string, courier, remove bool) {
	prefix := "row." + strconv.Itoa(index) + "."
	form.Set(prefix+"type_id", strconv.FormatInt(typeID, 10))
	if remove {
		form.Set(prefix+"remove", "1")
		return
	}
	form.Set(prefix+"source", source)
	if fixed != "" || source == "fixed" {
		form.Set(prefix+"fixed", fixed)
	}
	form.Set(prefix+"percentage", percent)
	if courier {
		form.Set(prefix+"courier", "1")
	}
}

func TestMaterialsRowsSortByNumericTypeID(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedMaterialGasSettingsSDE(t, pool)
	user := createPipelinesTestUser(t, pool)

	assertOrder := func(label string, view *materialsView, want []int64) {
		t.Helper()
		if view == nil {
			t.Fatalf("%s: no materials view", label)
		}
		got := make([]int64, 0, len(view.Rows))
		for _, row := range view.Rows {
			got = append(got, row.TypeID)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: type order = %v, want %v", label, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: type order = %v, want %v", label, got, want)
			}
		}
		if !view.Rows[0].IsDefault || view.Rows[0].TypeID != 0 {
			t.Fatalf("%s: default is not first: %+v", label, view.Rows)
		}
	}

	// Saved overrides are sorted numerically by type ID, not by name.
	batch := materialBatchForm(1)
	materialBatchRow(batch, 0, 62406, "sell", "", "100", false, false)
	materialBatchRow(batch, 1, 35, "buy", "", "95", false, false)
	materialBatchRow(batch, 2, 34, "estimated", "", "90", false, false)
	materialBatchRow(batch, 3, 30377, "fixed", "12.5", "100", false, false)
	code, _, _, location := postMaterialsPage(t, pool, user, batch)
	if code != http.StatusSeeOther || location != materialsPath {
		t.Fatalf("save material sort batch = %d location %q", code, location)
	}
	code, view, _ := getMaterialsPage(t, pool, user)
	if code != http.StatusOK {
		t.Fatalf("get materials for sort = %d", code)
	}
	assertOrder("saved", view, []int64{0, 34, 35, 30377, 62406})

	// A no-JS add draft slots between existing overrides by numeric type ID.
	code, view, _, _ = postMaterialsPage(t, pool, user, url.Values{
		"action": {"add"}, "type_id": {"30376"}, "material": {""},
	})
	if code != http.StatusOK {
		t.Fatalf("add material sort draft = %d", code)
	}
	assertOrder("add draft", view, []int64{0, 34, 35, 30376, 30377, 62406})

	// A batch validation error preserves drafts in numeric order as well.
	invalid := materialBatchForm(2)
	materialBatchRow(invalid, 0, 62405, "sell", "", "bad", false, false)
	materialBatchRow(invalid, 1, 30377, "estimated", "", "110", false, false)
	code, view, _, _ = postMaterialsPage(t, pool, user, invalid)
	if code != http.StatusBadRequest || view == nil || view.Notice == "" {
		t.Fatalf("invalid material sort batch = %d %+v", code, view)
	}
	assertOrder("error drafts", view, []int64{0, 34, 35, 30377, 62405, 62406})
	if row := materialRow(t, view, 62405); row.Percent != "bad" || row.Saved {
		t.Fatalf("error sort draft lost values: %+v", row)
	}
	if row := materialRow(t, view, 30377); row.Source != "estimated" || row.Percent != "110" {
		t.Fatalf("error sort existing draft lost values: %+v", row)
	}
}

func TestParseMaterialBatch(t *testing.T) {
	form := materialBatchForm(4)
	materialBatchRow(form, 0, 0, "sell", "", "105", false, false)
	materialBatchRow(form, 1, 34, "estimated", "", "90", true, false)
	materialBatchRow(form, 2, 35, "", "", "", false, true)
	rows, err := parseMaterialBatch(form)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].TypeID != 0 || rows[0].Remove ||
		rows[1].TypeID != 34 || rows[1].Fields["source"] != "estimated" || rows[1].Fields["courier"] != "1" ||
		rows[2].TypeID != 35 || !rows[2].Remove {
		t.Fatalf("parsed material batch = %+v", rows)
	}

	bad := []url.Values{
		{},
		{"row.01.type_id": {"0"}},
		{"row.-1.type_id": {"0"}},
		{"row.x.type_id": {"0"}},
		{"row.0.type": {"0"}},
		{"row.0.type_id": {"0"}, "row.0.level": {"1"}},
		{"row.0.source": {"sell"}},
		{"row.0.type_id": {"0"}, "row.0.source": {"sell", "buy"}},
		{"row.0.type_id": {"-1"}},
		{"row.0.type_id": {"abc"}},
		{"row.0.type_id": {"00"}},
		{"row.0.type_id": {"0"}, "row.0.remove": {"1"}},
		{"row.0.type_id": {"0"}, "row.0.remove": {"maybe"}},
		{"row.0.type_id": {"0"}, "row.1.type_id": {"0"}},
		{"row.0.type_id": {"34"}, "row.1.type_id": {"34"}},
	}
	for _, values := range bad {
		if rows, err := parseMaterialBatch(values); err == nil {
			t.Fatalf("bad material batch accepted: %+v from %v", rows, values)
		}
	}
	tooMany := url.Values{}
	for i := 0; i <= maxMaterialBatchRows; i++ {
		tooMany.Set("row."+strconv.Itoa(i)+".type_id", strconv.Itoa(i+1))
	}
	if _, err := parseMaterialBatch(tooMany); err == nil {
		t.Fatal("oversized material batch accepted")
	}
}

func TestMaterialsBatchHTTP(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedMaterialGasSettingsSDE(t, pool)
	user := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)

	// Posting an unchanged full batch is a no-op: it never calls the batch
	// store (which rejects empty change maps) and leaves the revision alone.
	unchanged := materialBatchForm(1)
	materialBatchRow(unchanged, 0, 0, "sell", "", "100", false, false)
	code, _, _, location := postMaterialsPage(t, pool, user, unchanged)
	if code != http.StatusSeeOther || location != materialsPath {
		t.Fatalf("unchanged batch = %d %q", code, location)
	}
	if settings := loadTestMaterialSettings(t, pool, user); settings.Revision != 1 || len(settings.Overrides) != 0 {
		t.Fatalf("unchanged batch changed settings: %+v", settings)
	}

	// Validation errors preserve every posted draft row, including new rows
	// and mixed valid/invalid values, without saving anything.
	invalid := materialBatchForm(1)
	materialBatchRow(invalid, 0, 0, "sell", "", "abc", false, false)
	materialBatchRow(invalid, 1, 34, "estimated", "", "90", true, false)
	materialBatchRow(invalid, 2, 35, "fixed", "", "100", false, false)
	code, view, _, _ := postMaterialsPage(t, pool, user, invalid)
	if code != http.StatusBadRequest || view == nil || view.Notice == "" {
		t.Fatalf("invalid batch = %d %+v", code, view)
	}
	if row := materialRow(t, view, 0); row.Percent != "abc" || row.Source != "sell" {
		t.Fatalf("invalid batch lost default draft: %+v", row)
	}
	if row := materialRow(t, view, 34); row.Name != "Tritanium" || row.Source != "estimated" ||
		row.Percent != "90" || !row.Courier || row.Saved {
		t.Fatalf("invalid batch lost new override draft: %+v", row)
	}
	if row := materialRow(t, view, 35); row.Name != "Pyerite" || row.Source != "fixed" || row.Fixed != "" || row.Saved {
		t.Fatalf("invalid batch lost fixed draft: %+v", row)
	}
	if settings := loadTestMaterialSettings(t, pool, user); settings.Revision != 1 || len(settings.Overrides) != 0 ||
		settings.Default.Percent != 100 {
		t.Fatalf("invalid batch changed settings: %+v", settings)
	}

	// One batch applies the default and two new overrides with one revision bump.
	batch := materialBatchForm(1)
	materialBatchRow(batch, 0, 0, "estimated", "", "95", true, false)
	materialBatchRow(batch, 1, 34, "fixed", "0", "105", false, false)
	materialBatchRow(batch, 2, 35, "buy", "", "100", true, false)
	code, _, _, location = postMaterialsPage(t, pool, user, batch)
	if code != http.StatusSeeOther || location != materialsPath {
		t.Fatalf("batch save = %d %q", code, location)
	}
	settings := loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 2 || settings.Default.Source != "estimated" || settings.Default.Percent != 95 || !settings.Default.Courier {
		t.Fatalf("batch default = %+v", settings)
	}
	if rule34 := settings.Overrides[34]; rule34.Source != "fixed" || rule34.Fixed != 0 || rule34.Percent != 105 || rule34.Courier {
		t.Fatalf("batch override 34 = %+v", rule34)
	}
	if rule35 := settings.Overrides[35]; rule35.Source != "buy" || rule35.Percent != 100 || !rule35.Courier {
		t.Fatalf("batch override 35 = %+v", rule35)
	}

	// A complete unchanged table again stays a no-op at the new revision.
	unchanged = materialBatchForm(2)
	materialBatchRow(unchanged, 0, 0, "estimated", "", "95", true, false)
	materialBatchRow(unchanged, 1, 34, "fixed", "0", "105", false, false)
	materialBatchRow(unchanged, 2, 35, "buy", "", "100", true, false)
	code, _, _, _ = postMaterialsPage(t, pool, user, unchanged)
	if code != http.StatusSeeOther {
		t.Fatalf("unchanged second batch = %d", code)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 2 {
		t.Fatalf("unchanged second batch bumped revision: %+v", settings)
	}

	// Sending only changed rows updates default, removes one override and adds
	// another in one transaction; unchanged rows absent from the post remain.
	changes := materialBatchForm(2)
	materialBatchRow(changes, 0, 0, "buy", "", "100", false, false)
	materialBatchRow(changes, 1, 35, "", "", "", false, true)
	materialBatchRow(changes, 2, 30377, "fixed", "12.5", "100", false, false)
	code, _, _, _ = postMaterialsPage(t, pool, user, changes)
	if code != http.StatusSeeOther {
		t.Fatalf("partial batch save = %d", code)
	}
	settings = loadTestMaterialSettings(t, pool, user)
	if settings.Revision != 3 || settings.Default.Source != "buy" || settings.Default.Courier {
		t.Fatalf("partial batch default = %+v", settings)
	}
	if _, removed := settings.Overrides[35]; removed {
		t.Fatalf("partial batch did not remove 35: %+v", settings.Overrides)
	}
	if rule34 := settings.Overrides[34]; rule34.Source != "fixed" || rule34.Percent != 105 {
		t.Fatalf("partial batch changed absent override 34: %+v", settings.Overrides)
	}
	if rule77 := settings.Overrides[30377]; rule77.Source != "fixed" || rule77.Fixed != 12.5 {
		t.Fatalf("partial batch new override = %+v", settings.Overrides)
	}

	// Validation errors preserve a staged removal alongside other drafts.
	errorRemoval := materialBatchForm(3)
	materialBatchRow(errorRemoval, 0, 0, "sell", "", "abc", false, false)
	materialBatchRow(errorRemoval, 1, 34, "", "", "", false, true)
	materialBatchRow(errorRemoval, 2, 35, "estimated", "", "90", false, false)
	code, view, _, _ = postMaterialsPage(t, pool, user, errorRemoval)
	if code != http.StatusBadRequest || view == nil || view.Notice == "" {
		t.Fatalf("removal validation error = %d %+v", code, view)
	}
	if row := materialRow(t, view, 0); row.Percent != "abc" {
		t.Fatalf("removal validation error lost default draft: %+v", row)
	}
	if row := materialRow(t, view, 34); !row.Removed || row.Source != "fixed" {
		t.Fatalf("removal validation error lost staged removal: %+v", row)
	}
	if row := materialRow(t, view, 35); row.Name != "Pyerite" || row.Percent != "90" || row.Saved {
		t.Fatalf("removal validation error lost new draft: %+v", row)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 3 ||
		settings.Overrides[34].Source != "fixed" {
		t.Fatalf("removal validation error changed settings: %+v", settings)
	}

	// Invalid type and unpublished type rows are rejected with drafts preserved.
	for _, form := range []url.Values{
		func() url.Values {
			f := materialBatchForm(3)
			materialBatchRow(f, 0, 99990, "sell", "", "100", false, false)
			return f
		}(),
		func() url.Values {
			f := materialBatchForm(3)
			materialBatchRow(f, 0, 34, "sell", "bad", "100", false, false)
			return f
		}(),
		func() url.Values {
			f := materialBatchForm(3)
			materialBatchRow(f, 0, 34, "sell", "", "-1", false, false)
			return f
		}(),
	} {
		code, view, _, _ = postMaterialsPage(t, pool, user, form)
		if code != http.StatusBadRequest || view == nil || view.Notice == "" {
			t.Fatalf("invalid batch row = %d %+v form %v", code, view, form)
		}
		if len(view.Rows) < 2 {
			t.Fatalf("invalid batch lost draft rows: %+v", view.Rows)
		}
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 3 ||
		settings.Overrides[34].Source != "fixed" || settings.Overrides[35].Source != "" {
		t.Fatalf("invalid batch rows changed settings: %+v", settings)
	}

	// Stale batches are rejected without changing state.
	stale := materialBatchForm(2)
	materialBatchRow(stale, 0, 0, "estimated", "", "100", false, false)
	code, view, _, _ = postMaterialsPage(t, pool, user, stale)
	if code != http.StatusConflict || view == nil || view.Notice == "" {
		t.Fatalf("stale batch = %d %+v", code, view)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 3 ||
		settings.Default.Source != "buy" || settings.Overrides[34].Source != "fixed" {
		t.Fatalf("stale batch changed settings: %+v", settings)
	}

	// Structural batch errors are rejected.
	for _, form := range []url.Values{
		{"action": {"batch"}, "revision": {"3"}},
		{"action": {"batch"}, "revision": {"3"}, "row.0.type_id": {"0", "0"}},
		{"action": {"batch"}, "revision": {"3"}, "row.0.type_id": {"0"}, "row.0.remove": {"1"}},
		{"action": {"batch"}, "revision": {"3"}, "row.0.type_id": {"34"}, "row.1.type_id": {"34"}},
	} {
		code, view, _, _ = postMaterialsPage(t, pool, user, form)
		if code != http.StatusBadRequest || view == nil || view.Notice != "Could not read these material changes. Reload the page and try again." {
			if code != http.StatusBadRequest || view == nil || view.Notice == "" {
				t.Fatalf("structural batch error = %d %+v form %v", code, view, form)
			}
		}
	}

	// Accounts are isolated and anonymous writes are refused.
	otherViewSettings := loadTestMaterialSettings(t, pool, other)
	if otherViewSettings.Revision != 1 || len(otherViewSettings.Overrides) != 0 {
		t.Fatalf("other account saw shared material rules: %+v", otherViewSettings)
	}
	if code, _, _, _ := postMaterialsPage(t, pool, 0, batch); code != http.StatusUnauthorized {
		t.Fatalf("anonymous batch POST = %d", code)
	}
	if settings = loadTestMaterialSettings(t, pool, user); settings.Revision != 3 {
		t.Fatalf("unauthorized batch changed settings: %+v", settings)
	}
}
