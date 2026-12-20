package industryfac

import (
	"context"
	"os"
	"slices"
	"testing"

	"evesynapse/internal/industryrules"
	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
	"github.com/jackc/pgx/v5"
)

// Minimal actual SDE excerpt for Step 5 families: release 20261217T111834Z,
// build 3857798, sde_import_version 29 (from local SDE step5_sde_fixture.sql /
// PROVENANCE.md). Type-list 583 is intentionally absent: only line 186 references
// it and no installation service maps to line 186.
const pipelineFamilySDE = `
INSERT INTO sde_categories(category_id,name) VALUES (4,'Material'),(6,'Ship'),(17,'Commodity'),(65,'Structure');
INSERT INTO sde_groups(group_id,name,category_id) VALUES (25,'Frigate',6),(547,'Carrier',6),(873,'Capital Construction Components',17),(1404,'Engineering Complex',65),(536,'Structure Components',17),(429,'Composite',4),(1136,'Fuel Block',4);
INSERT INTO sde_types(type_id,name,group_id,market_group_id,published) VALUES
 (587,'Rifter',25,64,1),(23757,'Archon',547,818,1),(21017,'Capital Armor Plates',873,781,1),(35825,'Raitaru',1404,2324,1),(21949,'Structure Hangar Array',536,1865,1),(16682,'Hypersynaptic Fibers',429,499,1),(4312,'Oxygen Fuel Block',1136,1870,1);
INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time,base_cost) VALUES
 (175,1,'Structure Basic Manufacturing',1,1,1),(176,1,'Structure Capital Shipyard',1,1,1),(182,9,'Standup Composite Reactor',1,1,1);
INSERT INTO sde_industry_line_details(line_id,member_kind,member_id,material_multiplier,time_multiplier,cost_multiplier) VALUES
 (175,'category',4,1,1,1),(175,'category',17,1,1,1),(175,'category',65,1,1,1),(175,'group',25,1,1,1),
 (176,'group',485,1,1,1),(176,'group',547,1,1,1),(176,'group',883,1,1,1),(176,'group',1538,1,1,1),(176,'group',4594,1,1,1),(176,'group',5120,1,1,1),
 (182,'group',428,1,1,1),(182,'group',429,1,1,1),(182,'group',4932,1,1,1);
INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES (35878,175),(35881,176),(45537,182);
INSERT INTO sde_industry_filters(filter_id,name) VALUES (5,'Small T1 Ships'),(6,'Small T2 Ships'),(11,'Capital Ships'),(12,'Structures'),(13,'Capital Components'),(18,'Composite Reactions');
INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
 (5,'group',25),(6,'group',324),(11,'group',547),(12,'category',65),(12,'group',536),(12,'group',1136),(13,'group',873),(18,'group',428),(18,'group',429),(18,'group',4932);
INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
 (37154,'manufacturing','material',2544,5),(43855,'manufacturing','material',2550,6),(37173,'manufacturing','material',2575,11),(43870,'manufacturing','material',2559,13),(43875,'manufacturing','material',2561,12),(46486,'reaction','material',2718,18);
`

func TestMain(m *testing.M) {
	os.Exit(pgtest.TestMainWithTemplate(m, func(dsn string) error {
		conn, pool, err := store.Open(context.Background(), dsn)
		if err != nil {
			return err
		}
		conn.Close()
		pool.Close()
		return nil
	}))
}

// pipelineFamilyTx creates an isolated embedded-Postgres database and seeds it.
func pipelineFamilyTx(t *testing.T) pgx.Tx {
	t.Helper()
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("store.Open embedded test DB: %v", err)
	}
	t.Cleanup(func() { conn.Close(); pool.Close() })
	seed, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec(ctx, pipelineFamilySDE); err != nil {
		t.Fatalf("seed family SDE excerpt: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	return tx
}

func TestPipelineFamilyServiceEligibility(t *testing.T) {
	ctx := context.Background()
	tx := pipelineFamilyTx(t)
	for _, tc := range []struct {
		name                  string
		service, product, act int64
		wantLines             []int64
	}{
		{"35878 Rifter", 35878, 587, 1, []int64{175}},
		{"35878 Raitaru", 35878, 35825, 1, []int64{175}},
		{"35878 Archon", 35878, 23757, 1, nil},
		{"35878 capital component", 35878, 21017, 1, []int64{175}},
		{"35881 Archon", 35881, 23757, 1, []int64{176}},
		{"35881 capital component", 35881, 21017, 1, nil},
		{"35881 Raitaru", 35881, 35825, 1, nil},
		{"45537 Hypersynaptic", 45537, 16682, 9, []int64{182}},
		{"45537 fuel block", 45537, 4312, 9, nil},
	} {
		got, err := CheckServiceProduct(ctx, tx, tc.service, tc.product, tc.act)
		if err != nil || got.Unresolved || !slices.Equal(got.MatchingLines, tc.wantLines) {
			t.Errorf("%s: CheckServiceProduct = %+v, %v; want lines %v resolved", tc.name, got, err, tc.wantLines)
		}
	}
}

func TestPipelineFamilyRigFilterEligibility(t *testing.T) {
	ctx := context.Background()
	tx := pipelineFamilyTx(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	filters := map[int64]*industryrules.Filter{}
	rows, err := tx.Query(ctx, `SELECT filter_id FROM sde_industry_filters ORDER BY filter_id`)
	must(err)
	for rows.Next() {
		var id int64
		must(rows.Scan(&id))
		filters[id] = &industryrules.Filter{Groups: map[int64]bool{}, Categories: map[int64]bool{}}
	}
	must(rows.Err())
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT filter_id,member_kind,member_id FROM sde_industry_filter_members`)
	must(err)
	for rows.Next() {
		var id, member int64
		var kind string
		must(rows.Scan(&id, &kind, &member))
		f := filters[id]
		if kind == "group" {
			f.Groups[member] = true
		} else {
			f.Categories[member] = true
		}
	}
	must(rows.Err())
	rows.Close()
	type rigModifier struct {
		mod      industryrules.Modifier
		filterID int64
	}
	entries := map[int64][]rigModifier{}
	mods := map[int64][]industryrules.Modifier{}
	rows, err = tx.Query(ctx, `SELECT type_id,activity,dimension,attribute_id,filter_id FROM sde_industry_modifiers`)
	must(err)
	for rows.Next() {
		var rigID, attrID, filterID int64
		var activity, dimension string
		must(rows.Scan(&rigID, &activity, &dimension, &attrID, &filterID))
		var filter *industryrules.Filter
		if filterID != 0 {
			filter = filters[filterID]
			if filter == nil {
				t.Fatalf("missing filter %d", filterID)
			}
		}
		mod := industryrules.Modifier{RigID: rigID, Activity: activity, Dimension: dimension, Filter: filter}
		entries[rigID] = append(entries[rigID], rigModifier{mod: mod, filterID: filterID})
		mods[rigID] = append(mods[rigID], mod)
	}
	must(rows.Err())
	rows.Close()
	for _, tc := range []struct {
		name         string
		product, rig int64
		activity     string
		wantApplies  bool
		wantFilters  []int64
	}{
		{"Rifter small T1", 587, 37154, "manufacturing", true, []int64{5}},
		{"Raitaru structure", 35825, 43875, "manufacturing", true, []int64{12}},
		{"Raitaru small T1 excluded", 35825, 37154, "manufacturing", false, nil},
		{"Raitaru small T2 excluded", 35825, 43855, "manufacturing", false, nil},
		{"Raitaru component structure", 21949, 43875, "manufacturing", true, []int64{12}},
		{"Raitaru component small T1 excluded", 21949, 37154, "manufacturing", false, nil},
		{"Archon capital hull", 23757, 37173, "manufacturing", true, []int64{11}},
		{"Archon capital component", 21017, 43870, "manufacturing", true, []int64{13}},
		{"Capital component not hull filter", 21017, 37173, "manufacturing", false, nil},
		{"Hypersynaptic composite", 16682, 46486, "reaction", true, []int64{18}},
		{"Fuel block structure", 4312, 43875, "manufacturing", true, []int64{12}},
		{"Fuel block not composite reaction", 4312, 46486, "reaction", false, nil},
	} {
		product, err := loadSelectionProduct(ctx, tx, tc.product)
		must(err)
		applies, dims := rigApplicability(tc.rig, mods[tc.rig], product, tc.activity)
		matched := map[int64]bool{}
		for _, entry := range entries[tc.rig] {
			if entry.mod.Activity == tc.activity && modifierMatchesProduct(entry.mod, product) && entry.filterID > 0 {
				matched[entry.filterID] = true
			}
		}
		gotFilters := make([]int64, 0, len(matched))
		for id := range matched {
			gotFilters = append(gotFilters, id)
		}
		slices.Sort(gotFilters)
		if applies != tc.wantApplies || !slices.Equal(gotFilters, tc.wantFilters) {
			t.Errorf("%s: applies=%v dims=%v filters=%v, want applies=%v filters=%v",
				tc.name, applies, dims, gotFilters, tc.wantApplies, tc.wantFilters)
		}
	}
}
