package pipelines

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pgtest"
	"evesynapse/internal/pipeline"
	"evesynapse/internal/reactionplan"
	"evesynapse/internal/store"
)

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

func openPipelinesTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	conn, pool, err := store.Open(context.Background(), pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open embedded postgres: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	return pool
}

func createPipelinesTestUser(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	return id
}

const (
	pipelineTestJita    = int64(30000142)
	pipelineTestLowsec  = int64(30002813)
	pipelineTestNullsec = int64(30004759)
	pipelineTestWH      = int64(31000001)
)

func seedPipelineFacilitySDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1404,'Engineering Complex',65),(1406,'Refinery',65),
		(1415,'Structure Engineering Service Module',66),(1322,'Structure Resource Processing Service Module',66),
		(1824,'Structure Engineering Rig M - Basic Small Ship ME',66),
		(1830,'Structure Engineering Rig M - Advanced Small Ship ME',66),
		(1934,'Structure Composite Reactor Rig M - ME',66),(1936,'Structure Hybrid Reactor Rig M - ME',66),
		(25,'Frigate',6),(324,'Assault Frigate',6),(547,'Carrier',6),(30,'Titan',6),
		(428,'Intermediate Materials',4),(429,'Composite',4),(4932,'Unrefined Mineral',4),
		(974,'Hybrid Polymers',4),(712,'Biochemical Material',4),(4096,'Molecular-Forged Materials',4);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(35826,'Azbel',1404,1),(35827,'Sotiyo',1404,1),
		(35835,'Athanor',1406,1),(35836,'Tatara',1406,1),
		(37154,'Standup M-Set Basic Small Ship Manufacturing Material Efficiency I',1824,1),
		(43855,'Standup M-Set Advanced Small Ship Manufacturing Material Efficiency I',1830,1),
		(46486,'Standup M-Set Composite Reactor Material Efficiency I',1934,1),
		(46490,'Standup M-Set Hybrid Reactor Material Efficiency I',1936,1),
		(35878,'Standup Manufacturing Plant I',1415,1),(35881,'Standup Capital Shipyard I',1415,1),
		(35877,'Standup Supercapital Shipyard I',1415,1),
		(45537,'Standup Composite Reactor I',1322,1),
		(45538,'Standup Hybrid Reactor I',1322,1),
		(45539,'Standup Biochemical Reactor I',1322,1),
		(587,'Rifter',25,1),(11400,'Jaguar',324,1),(23757,'Archon',547,1),(11567,'Avatar',30,1),
		(900003,'Composite Product',429,1);
		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		(1137,'rigSlots',0),(1547,'rigSize',0),(1132,'upgradeCapacity',0),
		(1153,'upgradeCost',0),(1544,'maxGroupFitted',0),(1298,'canFitShipGroup01',0),
		(1299,'canFitShipGroup02',0),(1300,'canFitShipGroup03',0),
		(1302,'canFitShipType1',0),(1303,'canFitShipType2',0),
		(2600,'strEngMatBonus',1),(2601,'strEngCostBonus',1),(2602,'strEngTimeBonus',1),
		(2721,'strReactionTimeMultiplier',1),(2718,'reactionCompMatMultiplier',0),
		(2056,'serviceSlots',0),(48,'cpuOutput',0),(11,'powerOutput',0),
		(30,'power',0),(50,'cpu',0),(2431,'maxTypeFitted',0),
		(1970,'disallowInHighSec',0),(1074,'disallowInEmpireSpace',0),(2581,'onlineMaxSecurityClass',2),
		(2355,'hiSecModifier',1),(2356,'lowSecModifier',1),(2357,'nullSecModifier',1),
		(1595,'requiresIHubUpgrade',0),(5688,'requiresSovHubUpgrade',0),
		(2594,'attributeEngRigMatBonus',0),(2714,'RefRigMatBonus',0);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),(35825,2600,0.99),(35825,2601,0.97),(35825,2602,0.85),(35825,2056,3),(35825,48,12000),(35825,11,800000),
		(35826,1137,3),(35826,1547,3),(35826,1132,400),(35826,2600,0.99),(35826,2601,0.96),(35826,2602,0.8),(35826,2056,5),(35826,48,22000),(35826,11,1800000),
		(35827,1137,3),(35827,1547,4),(35827,1132,400),(35827,2600,0.99),(35827,2601,0.95),(35827,2602,0.7),(35827,2056,6),(35827,48,38000),(35827,11,3000000),(35827,1970,1),
		(35836,1137,3),(35836,1547,3),(35836,1132,400),(35836,2056,5),(35836,48,29000),(35836,11,2200000),(35836,2721,0.75),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),(37154,1298,1657),(37154,1299,1404),(37154,1300,1406),(37154,2594,-2),(37154,2355,1),(37154,2356,1.9),(37154,2357,2.1),
		(43855,1547,2),(43855,1153,100),(43855,1544,1),(43855,1298,1657),(43855,1299,1404),(43855,1300,1406),(43855,2594,-2),(43855,2355,1),(43855,2356,1.9),(43855,2357,2.1),
		(46486,1547,2),(46486,1153,100),(46486,1544,1),(46486,1300,1406),(46486,1970,1),(46486,2356,1),(46486,2357,1.1),(46486,2714,-2),
		(46490,1547,2),(46490,1153,100),(46490,1544,1),(46490,1300,1406),(46490,1970,1),(46490,2356,1),(46490,2357,1.1),(46490,2714,-2),
		(35878,30,60000),(35878,50,300),(35878,1298,1657),(35878,1299,1404),(35878,1300,1406),(35878,2431,1),
		(35881,30,80000),(35881,50,600),(35881,1302,35827),(35881,1303,35826),(35881,1970,1),(35881,2581,1),(35881,2431,1),
		(35877,30,120000),(35877,50,1000),(35877,1302,35827),(35877,1074,1),(35877,2581,1),(35877,2431,1),(35877,1595,2009),(35877,5688,81623),
		(45537,30,40000),(45537,50,200),(45537,1298,1406),(45537,1970,1),(45537,2581,1),(45537,2431,1),
		(45538,30,40000),(45538,50,200),(45538,1298,1406),(45538,1970,1),(45538,2581,1),(45538,2431,1),
		(45539,30,40000),(45539,50,200),(45539,1298,1406),(45539,1970,1),(45539,2581,1),(45539,2431,1);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES
		(37154,2663),(37154,6812),(37154,6842),
		(43855,2663),(43855,6818),(43855,6842),
		(46486,2663),(46486,6973),(46486,6976),
		(46490,2663),(46490,6970),(46490,6976),
		(35878,6306),(35881,6306),(35877,6306),
		(45537,6306),(45538,6306),(45539,6306);
		INSERT INTO sde_effects(effect_id,name) VALUES
		(2663,'rigSlot'),(6306,'serviceSlot'),
		(6812,'rigSmallshipManufactureMaterialBonus'),(6818,'rigAdvSmshipManufactureMaterialBonus'),
		(6842,'structureEngineeringRigSecurityModification'),
		(6970,'rigReactionHybMatBonus'),(6973,'rigReactionCompMatBonus'),
		(6976,'structureReactionRigSecurityModification');
		INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
		(6812,'structureID','ItemModifier',2544,2594,6),
		(6818,'structureID','ItemModifier',2550,2594,6),
		(6842,'itemID','ItemModifier',2593,2358,4),(6842,'itemID','ItemModifier',2594,2358,4),
		(6842,'itemID','ItemModifier',2595,2358,4),(6842,'itemID','ItemModifier',2653,2358,4),
		(6970,'structureID','ItemModifier',2716,2714,6),
		(6973,'structureID','ItemModifier',2718,2714,6),
		(6976,'itemID','ItemModifier',2713,2358,4),(6976,'itemID','ItemModifier',2714,2358,4);
		INSERT INTO sde_industry_filters(filter_id,name) VALUES
		(5,'Small T1 Ships'),(6,'Small T2 Ships'),(16,'Hybrid Reactions'),
		(17,'Biochemical Reactions'),(18,'Composite Reactions');
		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
		(5,'group',25),(6,'group',324),(16,'group',974),(17,'group',712),(17,'group',4096),
		(18,'group',428),(18,'group',429),(18,'group',4932);
		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
		(37154,'manufacturing','material',2544,5),(43855,'manufacturing','material',2550,6),
		(46486,'reaction','material',2718,18),(46490,'reaction','material',2716,16);
		INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time) VALUES
		(175,1,'Structure Basic Manufacturing',1,1),(176,1,'Structure Capital Shipyard',1,1),
		(177,1,'Structure Supercapital Shipyard',1,1),
		(182,9,'Standup Composite Reactor',1,1),(183,9,'Standup Hybrid Reactor',1,1),
		(184,9,'Standup Biochemical Reactor',1,1);
		INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES
		(35878,175),(35881,176),(35877,176),(35877,177),
		(45537,182),(45538,183),(45539,184);
		INSERT INTO sde_industry_line_details(line_id,member_kind,member_id) VALUES
		(175,'group',25),(175,'group',324),(176,'group',547),(177,'group',30),(177,'group',547),
		(182,'group',428),(182,'group',429),(182,'group',4932),
		(183,'group',974),(184,'group',712),(184,'group',4096);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
		(30000142,'Jita',10000002,0.9),(30002813,'Lowsec',10000002,0.3),
		(30004759,'Nullsec',10000060,-0.4),(31000001,'J123456',10000019,-1)`)
	if err != nil {
		t.Fatal(err)
	}
}

func insertPipelineTestFacility(t *testing.T, pool *pgxpool.Pool, userID int64, name string, systemID, hullID int64, activity string, isDefault, eligibleAuto bool, rigs []industryfac.FittedRig, services []int64, assumedServices bool) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity,is_default,eligible_for_auto)
		VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		userID, name, systemID, hullID, activity, isDefault, eligibleAuto).Scan(&id); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if rigs != nil {
		if err := industryfac.SaveExactRigFit(ctx, tx, userID, id, rigs); err != nil {
			t.Fatalf("save exact rigs for %s: %v", name, err)
		}
	}
	if assumedServices {
		if err := industryfac.SaveAssumedServices(ctx, tx, userID, id, services); err != nil {
			t.Fatalf("save services for %s: %v", name, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func resolveSiteTx(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func nearly(got, want float64) bool {
	return math.Abs(got-want) < 1e-9
}

func TestResolveSiteExplicitCopiedAutoAndInvalid(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)

	basicRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	advancedRig := []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}
	alpha := insertPipelineTestFacility(t, pool, owner, "Alpha Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)
	beta := insertPipelineTestFacility(t, pool, owner, "Beta Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, advancedRig, []int64{35878}, true)
	gamma := insertPipelineTestFacility(t, pool, owner, "Gamma Default", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", true, true, basicRig, []int64{35878}, true)
	delta := insertPipelineTestFacility(t, pool, owner, "Delta Disabled", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, false, basicRig, []int64{35878}, true)
	legacy := insertPipelineTestFacility(t, pool, owner, "Legacy Tier", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, nil, false)
	foreign := insertPipelineTestFacility(t, pool, other, "Foreign Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)
	tataraNull := insertPipelineTestFacility(t, pool, owner, "Nullsec Tatara", pipelineTestNullsec,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)

	rifter := pipeline.Route{ProductID: 587, Kind: "blueprint", RecipeID: 691}
	jaguar := pipeline.Route{ProductID: 11400, Kind: "blueprint", RecipeID: 11401}
	archon := pipeline.Route{ProductID: 23757, Kind: "blueprint", RecipeID: 23758}
	reaction := pipeline.Route{ProductID: 900003, Kind: "reaction", RecipeID: 46176}
	tx := resolveSiteTx(t, pool)

	// Explicit beats copied and automatic, with exact Rifter factors.
	site, err := ResolveSite(ctx, tx, owner, rifter, alpha, beta)
	if err != nil {
		t.Fatal(err)
	}
	if site.ID != alpha || site.Name != "Alpha Raitaru" || site.Source != "explicit" || site.Review ||
		!nearly(site.Material, 0.9702) || !nearly(site.Time, 0.85) || !nearly(site.Cost, 0.97) {
		t.Fatalf("explicit site = %+v", site)
	}
	for _, want := range []string{"source explicit", "Raitaru", "high", "Standup M-Set Basic Small Ship Manufacturing Material Efficiency I", "applies: material", "Standup Manufacturing Plant I"} {
		if !strings.Contains(site.Explanation, want) {
			t.Fatalf("explicit explanation missing %q: %s", want, site.Explanation)
		}
	}

	// Product-specific rig applicability: the Rifter rig does not reduce a
	// Jaguar; the Advanced Small Ship rig does.
	site, err = ResolveSite(ctx, tx, owner, jaguar, alpha, 0)
	if err != nil || site.Review || !nearly(site.Material, 0.99) || !strings.Contains(site.Explanation, "does not apply") {
		t.Fatalf("jaguar with rifter rig = %+v, %v", site, err)
	}
	site, err = ResolveSite(ctx, tx, owner, jaguar, beta, 0)
	if err != nil || site.Review || !nearly(site.Material, 0.9702) || !strings.Contains(site.Explanation, "applies: material") {
		t.Fatalf("jaguar with jaguar rig = %+v, %v", site, err)
	}

	// Copied blueprint facility is used when no explicit site exists.
	site, err = ResolveSite(ctx, tx, owner, rifter, 0, beta)
	if err != nil || site.Review || site.ID != beta || site.Source != "blueprint" ||
		!nearly(site.Material, 0.99) || !strings.Contains(site.Explanation, "source blueprint") {
		t.Fatalf("copied site = %+v, %v", site, err)
	}

	// Automatic selection prefers the best material factor, then the saved
	// default, and reports its hull, band and winning rig.
	site, err = ResolveSite(ctx, tx, owner, rifter, 0, 0)
	if err != nil || site.Review || site.ID != gamma || site.Source != "automatic" ||
		!nearly(site.Material, 0.9702) || !strings.Contains(site.Explanation, "Raitaru") ||
		!strings.Contains(site.Explanation, "high") ||
		!strings.Contains(site.Explanation, "Standup M-Set Basic Small Ship Manufacturing Material Efficiency I") {
		t.Fatalf("automatic site = %+v, %v", site, err)
	}

	// Explicitly pinning a site disabled for automatic selection is allowed.
	site, err = ResolveSite(ctx, tx, owner, rifter, delta, 0)
	if err != nil || site.Review || site.ID != delta || site.Source != "explicit" {
		t.Fatalf("disabled-site pin = %+v, %v", site, err)
	}

	// A valid reaction facility resolves reaction time factors and band.
	site, err = ResolveSite(ctx, tx, owner, reaction, tataraNull, 0)
	if err != nil || site.Review || site.ID != tataraNull || site.Source != "explicit" ||
		site.Material != 1 || !nearly(site.Time, 0.75) || site.Cost != 1 ||
		!strings.Contains(site.Explanation, "Tatara") || !strings.Contains(site.Explanation, "null") {
		t.Fatalf("reaction site = %+v, %v", site, err)
	}

	// Invalid explicit or copied sites require review with neutral factors and
	// never silently fall back to the valid automatic site.
	invalid := []struct {
		name     string
		route    pipeline.Route
		explicit int64
		copied   int64
		source   string
	}{
		{"missing explicit", rifter, 999999, 0, "explicit"},
		{"missing explicit with valid copy", rifter, 999999, beta, "explicit"},
		{"missing copied", rifter, 0, 999999, "blueprint"},
		{"legacy explicit", rifter, legacy, 0, "explicit"},
		{"foreign explicit", rifter, foreign, 0, "explicit"},
		{"ineligible service/product explicit", archon, alpha, 0, "explicit"},
		{"ineligible service/product copied", archon, 0, beta, "blueprint"},
		{"wrong activity explicit", reaction, alpha, 0, "explicit"},
		{"wrong activity copied", reaction, 0, beta, "blueprint"},
	}
	for _, tc := range invalid {
		site, err = ResolveSite(ctx, tx, owner, tc.route, tc.explicit, tc.copied)
		if err != nil {
			t.Fatalf("%s returned error: %v", tc.name, err)
		}
		if !site.Review || site.Material != 1 || site.Time != 1 || site.Cost != 1 ||
			site.Source != tc.source || !strings.Contains(strings.ToLower(site.Explanation), "review") {
			t.Fatalf("%s = %+v; want review with neutral factors and no fallback", tc.name, site)
		}
		wantID := tc.explicit
		if wantID == 0 {
			wantID = tc.copied
		}
		if site.ID != wantID {
			t.Fatalf("%s did not keep requested site ID %d: %+v", tc.name, wantID, site)
		}
	}

	// No eligible saved site for the product yields base neutral factors and
	// an assign-facility explanation rather than an invented winner.
	site, err = ResolveSite(ctx, tx, owner, archon, 0, 0)
	if err != nil || site.Review || site.ID != 0 || site.Name != "" || site.Source != "" ||
		site.Material != 1 || site.Time != 1 || site.Cost != 1 ||
		!strings.Contains(strings.ToLower(site.Explanation), "assign") {
		t.Fatalf("assign-facility site = %+v, %v", site, err)
	}

	// Another account with only a disabled site also gets base estimates.
	site, err = ResolveSite(ctx, tx, other, archon, 0, 0)
	if err != nil || site.Review || site.ID != 0 || site.Material != 1 || site.Time != 1 || site.Cost != 1 {
		t.Fatalf("other account assign site = %+v, %v", site, err)
	}

	// Planetary routes have no facility selection.
	site, err = ResolveSite(ctx, tx, owner, pipeline.Route{ProductID: 587, Kind: "planetary", RecipeID: 65}, 0, 0)
	if err != nil || site.Review || site.ID != 0 || site.Material != 1 || site.Time != 1 || site.Cost != 1 ||
		!strings.Contains(strings.ToLower(site.Explanation), "planetary") {
		t.Fatalf("planetary site = %+v, %v", site, err)
	}

	// A missing product classification is handled analytically: pinned sites
	// require review with neutral factors, automatic selection warns with
	// neutral factors, and a user with no candidate sites never touches SDE.
	unknownProduct := pipeline.Route{ProductID: 999999, Kind: "blueprint", RecipeID: 91001}
	noSites := createPipelinesTestUser(t, pool)
	site, err = ResolveSite(ctx, tx, noSites, unknownProduct, 0, 0)
	if err != nil || site.Review || site.ID != 0 || site.Source != "" || site.Name != "" ||
		site.Material != 1 || site.Time != 1 || site.Cost != 1 ||
		!strings.Contains(strings.ToLower(site.Explanation), "assign") ||
		strings.Contains(strings.ToLower(site.Explanation), "classification unavailable") {
		t.Fatalf("no-candidate assign site = %+v, %v", site, err)
	}
	site, err = ResolveSite(ctx, tx, owner, unknownProduct, alpha, 0)
	if err != nil || !site.Review || site.ID != alpha || site.Source != "explicit" ||
		site.Name != "Alpha Raitaru" || site.Material != 1 || site.Time != 1 || site.Cost != 1 ||
		!strings.Contains(strings.ToLower(site.Explanation), "requires review") ||
		!strings.Contains(strings.ToLower(site.Explanation), "product classification unavailable") {
		t.Fatalf("pinned missing classification site = %+v, %v", site, err)
	}
	site, err = ResolveSite(ctx, tx, owner, unknownProduct, 0, beta)
	if err != nil || !site.Review || site.ID != beta || site.Source != "blueprint" ||
		site.Name != "Beta Raitaru" || site.Material != 1 || site.Time != 1 || site.Cost != 1 ||
		!strings.Contains(strings.ToLower(site.Explanation), "product classification unavailable") {
		t.Fatalf("copied missing classification site = %+v, %v", site, err)
	}
	site, err = ResolveSite(ctx, tx, owner, unknownProduct, 0, 0)
	if err != nil || site.Review || site.ID != 0 || site.Source != "" || site.Name != "" ||
		site.Material != 1 || site.Time != 1 || site.Cost != 1 ||
		!strings.Contains(strings.ToLower(site.Explanation), "warning") ||
		!strings.Contains(strings.ToLower(site.Explanation), "product classification unavailable") {
		t.Fatalf("automatic missing classification site = %+v, %v", site, err)
	}

	// Malformed requests are errors, never silent neutral sites.
	if _, err := ResolveSite(ctx, tx, owner, pipeline.Route{ProductID: 587, Kind: "invalid", RecipeID: 691}, 0, 0); err == nil {
		t.Fatal("invalid route kind accepted")
	}
	if _, err := ResolveSite(ctx, tx, owner, rifter, -1, 0); err == nil {
		t.Fatal("negative explicit site accepted")
	}
	if _, err := ResolveSite(ctx, tx, 0, rifter, 0, 0); err == nil {
		t.Fatal("zero user accepted")
	}

	// SQL failures are returned, not converted into neutral sites.
	badCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ResolveSite(badCtx, tx, owner, rifter, 0, 0); err == nil {
		t.Fatal("cancelled SQL failure was silenced")
	}
}

func seedPipelineBlueprintSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		(91001,'Invented Blueprint',1,0),(91002,'Reaction Formula',1,0),(91003,'Plain Blueprint',1,0),
		(92001,'Invented Product',1,0),(92002,'Plain Product',1,0),(92003,'Reaction Product',1,0),
		(93001,'Origin Blueprint A',1,0),(93002,'Origin Blueprint B',1,0),
		(34201,'Decryptor',1,1304),(34202,'Not a Decryptor',1,1302);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES
		(91001,92001,1,false),(91003,92002,1,false),(91002,92003,1,true);
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		(93001,91001,1,0.4),(93002,91001,2,0.3)`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestBlueprintDefaultsOriginPersistenceAndValidation(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineBlueprintSDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)
	s := pipeline.Store{Pool: pool}

	origin := int64(93001)
	decryptor := int64(34201)
	saved := pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 91001, MakeProduct: true,
		MaterialEfficiency: 10, TimeEfficiency: 20, MaxRunsPerLine: 5,
		DecryptorTypeID: &decryptor, OriginID: &origin,
	}
	if err := s.SaveBlueprintDefault(ctx, owner, saved); err != nil {
		t.Fatalf("save origin default: %v", err)
	}
	list, err := s.ListBlueprintDefaults(ctx, owner)
	if err != nil || len(list) != 1 || list[0].OriginID == nil || *list[0].OriginID != origin ||
		list[0].DecryptorTypeID == nil || *list[0].DecryptorTypeID != decryptor {
		t.Fatalf("stored origin default = %+v, %v", list, err)
	}

	// Copied job defaults keep the invention origin.
	jobID, err := s.Create(ctx, owner, 1, pipeline.Definition{Name: "Copied origin", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, owner)
	if err != nil || len(jobs) != 1 || jobs[0].ID != jobID ||
		!strings.Contains(string(jobs[0].Defaults), `"origin_id": 93001`) {
		t.Fatalf("copied job defaults = %+v, %v", jobs, err)
	}

	// Changing defaults later leaves the copied snapshot intact and clearing
	// the origin works for new settings.
	saved.OriginID = nil
	saved.DecryptorTypeID = nil
	if err := s.SaveBlueprintDefault(ctx, owner, saved); err != nil {
		t.Fatal(err)
	}
	list, err = s.ListBlueprintDefaults(ctx, owner)
	if err != nil || len(list) != 1 || list[0].OriginID != nil || list[0].DecryptorTypeID != nil {
		t.Fatalf("cleared origin default = %+v, %v", list, err)
	}
	_, jobs, err = s.List(ctx, owner)
	if err != nil || !strings.Contains(string(jobs[0].Defaults), `"origin_id": 93001`) {
		t.Fatalf("copied origin changed with later defaults: %+v, %v", jobs, err)
	}

	// An origin must be a stored invention source for that exact blueprint.
	wrongOrigin := int64(93002)
	plainOrigin := int64(93001)
	wrongDecryptor := int64(34202)
	cases := []struct {
		name    string
		d       pipeline.BlueprintDefault
		wantErr bool
	}{
		{"valid second origin", pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91001,
			MakeProduct: true, MaxRunsPerLine: 1, OriginID: &wrongOrigin}, false},
		{"origin from another route", pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91003,
			MakeProduct: true, MaxRunsPerLine: 1, OriginID: &plainOrigin}, true},
		{"non-inventable decryptor", pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91003,
			MakeProduct: true, MaxRunsPerLine: 1, DecryptorTypeID: &decryptor}, true},
		{"non-decryptor type", pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91001,
			MakeProduct: true, MaxRunsPerLine: 1, DecryptorTypeID: &wrongDecryptor}, true},
		{"reaction keeps fixed ME/TE", pipeline.BlueprintDefault{RecipeKind: "reaction", RecipeID: 91002,
			MakeProduct: true, MaterialEfficiency: 1, MaxRunsPerLine: 1}, true},
		{"reaction rejects origin", pipeline.BlueprintDefault{RecipeKind: "reaction", RecipeID: 91002,
			MakeProduct: true, MaxRunsPerLine: 1, OriginID: &plainOrigin}, true},
		{"reaction rejects decryptor", pipeline.BlueprintDefault{RecipeKind: "reaction", RecipeID: 91002,
			MakeProduct: true, MaxRunsPerLine: 1, DecryptorTypeID: &decryptor}, true},
		{"valid reaction", pipeline.BlueprintDefault{RecipeKind: "reaction", RecipeID: 91002,
			MakeProduct: true, MaxRunsPerLine: 1}, false},
		{"zero origin", pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91001,
			MakeProduct: true, MaxRunsPerLine: 1, OriginID: new(int64)}, true},
	}
	for _, tc := range cases {
		err := s.SaveBlueprintDefault(ctx, owner, tc.d)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: SaveBlueprintDefault err=%v, want error=%v", tc.name, err, tc.wantErr)
		}
	}
	// Another account's defaults remain isolated.
	if _, err := s.ListBlueprintDefaults(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBlueprintDefault(ctx, other, "blueprint", 91001); err != pipeline.ErrNotFound {
		t.Fatalf("foreign delete = %v", err)
	}
}

func TestBlueprintSettingsSearchOriginOptionsAndFacilityValidation(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	seedPipelineBlueprintSDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		(691,'Rifter Blueprint',1,0),(11401,'Jaguar Blueprint',1,0),(23758,'Archon Blueprint',1,0),
		(46176,'Test Reaction Formula',1,0);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES
		(691,587,1,false),(11401,11400,1,false),(23758,23757,1,false),(46176,900003,1,true)`); err != nil {
		t.Fatal(err)
	}
	basicRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	alpha := insertPipelineTestFacility(t, pool, owner, "Alpha Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)
	legacy := insertPipelineTestFacility(t, pool, owner, "Legacy", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, nil, false)
	foreign := insertPipelineTestFacility(t, pool, other, "Foreign", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)
	tatara := insertPipelineTestFacility(t, pool, owner, "Tatara", pipelineTestNullsec,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)

	hooked := pipeline.Store{Pool: pool, ResolveSite: ResolveSite}
	saveWithFacility := func(kind string, recipe, facility int64) error {
		f := facility
		return hooked.SaveBlueprintDefault(ctx, owner, pipeline.BlueprintDefault{
			RecipeKind: kind, RecipeID: recipe, MakeProduct: true, MaxRunsPerLine: 1, FacilityID: &f,
		})
	}
	if err := saveWithFacility("blueprint", 691, alpha); err != nil {
		t.Fatalf("eligible exact facility rejected: %v", err)
	}
	if err := saveWithFacility("reaction", 46176, tatara); err != nil {
		t.Fatalf("eligible reaction facility rejected: %v", err)
	}
	for _, tc := range []struct {
		name     string
		kind     string
		recipe   int64
		facility int64
	}{
		{"legacy", "blueprint", 691, legacy},
		{"foreign", "blueprint", 691, foreign},
		{"wrong activity", "blueprint", 691, tatara},
		{"reaction mismatch", "reaction", 46176, alpha},
		{"ineligible product/service", "blueprint", 23758, alpha},
		{"missing product SDE", "blueprint", 91001, alpha},
		{"unpublished recipe", "blueprint", 999999, alpha},
	} {
		if err := saveWithFacility(tc.kind, tc.recipe, tc.facility); err == nil {
			t.Fatalf("%s facility accepted", tc.name)
		}
	}

	// Low-level stores without the app hook still enforce ownership and
	// activity, preserving existing callers and tests.
	low := pipeline.Store{Pool: pool}
	f := legacy
	if err := low.SaveBlueprintDefault(ctx, owner, pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 691, MakeProduct: true, MaxRunsPerLine: 1, FacilityID: &f,
	}); err != nil {
		t.Fatalf("low-level store facility save: %v", err)
	}

	tx := resolveSiteTx(t, pool)
	matches, err := searchBlueprintRecipes(ctx, tx, "Invented")
	if err != nil || len(matches) != 1 || matches[0].RecipeID != 91001 || matches[0].Kind != "blueprint" || !matches[0].Inventable {
		t.Fatalf("search by product/blueprint name = %+v, %v", matches, err)
	}
	matches, err = searchBlueprintRecipes(ctx, tx, "Test Reaction Formula")
	if err != nil || len(matches) != 1 || matches[0].RecipeID != 46176 || matches[0].Kind != "reaction" || matches[0].Inventable {
		t.Fatalf("search by formula name = %+v, %v", matches, err)
	}
	matches, err = searchBlueprintRecipes(ctx, tx, "Jaguar Blueprint")
	if err != nil || len(matches) != 1 || matches[0].RecipeID != 11401 || matches[0].ProductID != 11400 {
		t.Fatalf("search by blueprint name = %+v, %v", matches, err)
	}
	origins, err := loadOriginOptions(ctx, tx, 91001)
	if err != nil || len(origins) != 2 || origins[0].ID != 93001 || origins[0].Name != "Origin Blueprint A" ||
		origins[1].ID != 93002 || origins[1].Name != "Origin Blueprint B" {
		t.Fatalf("origin options = %+v, %v", origins, err)
	}
	originNames, err := loadOriginTypeNames(ctx, tx, []int64{93001, 93002})
	if err != nil || originNames[93001] != "Origin Blueprint A" || originNames[93002] != "Origin Blueprint B" {
		t.Fatalf("origin names = %+v, %v", originNames, err)
	}
	if origins, err := loadOriginOptions(ctx, tx, 91003); err != nil || len(origins) != 0 {
		t.Fatalf("plain blueprint origins = %+v, %v", origins, err)
	}
	display, err := loadRecipeDisplayInfo(ctx, tx, []int64{91001, 91002})
	if err != nil || display[91001].RecipeName != "Invented Blueprint" || display[91001].ProductName != "Invented Product" ||
		display[91001].IsReaction || !display[91002].IsReaction || display[91002].RecipeName != "Reaction Formula" {
		t.Fatalf("display info = %+v, %v", display, err)
	}
}

func TestBlueprintDefaultsTokensStaleTabs(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineBlueprintSDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	s := pipeline.Store{Pool: pool}

	absence := pipeline.BlueprintDefaultToken(nil)
	d := pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91001, MakeProduct: true,
		MaterialEfficiency: 10, TimeEfficiency: 20, MaxRunsPerLine: 5}
	if err := s.SaveBlueprintDefaultWithToken(ctx, owner, d, absence); err != nil {
		t.Fatalf("initial save with absence token: %v", err)
	}
	list, err := s.ListBlueprintDefaults(ctx, owner)
	if err != nil || len(list) != 1 {
		t.Fatalf("initial defaults = %+v, %v", list, err)
	}
	token1 := pipeline.BlueprintDefaultToken(&list[0])
	if token1 == absence {
		t.Fatal("saved row token equals absence token")
	}

	// A second tab that only saw the absence cannot add over the row.
	staleAdd := d
	staleAdd.MaxRunsPerLine = 9
	if err := s.SaveBlueprintDefaultWithToken(ctx, owner, staleAdd, absence); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale insert over existing row = %v, want ErrConflict", err)
	}

	// Tab A updates successfully; tab B's token is now stale.
	updated := d
	updated.MaxRunsPerLine = 6
	if err := s.SaveBlueprintDefaultWithToken(ctx, owner, updated, token1); err != nil {
		t.Fatalf("valid update: %v", err)
	}
	staleUpdate := d
	staleUpdate.MaxRunsPerLine = 99
	if err := s.SaveBlueprintDefaultWithToken(ctx, owner, staleUpdate, token1); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale update = %v, want ErrConflict", err)
	}
	if err := s.SaveBlueprintDefaultWithToken(ctx, owner, staleAdd, absence); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale insert after update = %v, want ErrConflict", err)
	}
	list, err = s.ListBlueprintDefaults(ctx, owner)
	if err != nil || len(list) != 1 || list[0].MaxRunsPerLine != 6 {
		t.Fatalf("stale update wrote or changed row: %+v, %v", list, err)
	}
	token2 := pipeline.BlueprintDefaultToken(&list[0])
	if token2 == token1 {
		t.Fatal("token did not change with saved values")
	}

	// Stale delete conflicts and leaves the row; the current token deletes.
	if err := s.DeleteBlueprintDefaultWithToken(ctx, owner, "blueprint", 91001, token1); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale delete = %v, want ErrConflict", err)
	}
	if list, err = s.ListBlueprintDefaults(ctx, owner); err != nil || len(list) != 1 {
		t.Fatalf("stale delete removed row: %+v, %v", list, err)
	}
	if err := s.DeleteBlueprintDefaultWithToken(ctx, owner, "blueprint", 91001, token2); err != nil {
		t.Fatalf("valid delete: %v", err)
	}
	if list, err = s.ListBlueprintDefaults(ctx, owner); err != nil || len(list) != 0 {
		t.Fatalf("valid delete left rows: %+v, %v", list, err)
	}

	// Legacy callers without tokens still save and delete.
	if err := s.SaveBlueprintDefault(ctx, owner, d); err != nil {
		t.Fatalf("legacy save: %v", err)
	}
	if err := s.DeleteBlueprintDefault(ctx, owner, "blueprint", 91001); err != nil {
		t.Fatalf("legacy delete: %v", err)
	}

	// Two tabs adding the same new row: the first succeeds, the second with
	// the old absence token conflicts and cannot overwrite it.
	newRow := pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91003, MakeProduct: true,
		MaterialEfficiency: 0, TimeEfficiency: 0, MaxRunsPerLine: 1}
	if err := s.SaveBlueprintDefaultWithToken(ctx, owner, newRow, absence); err != nil {
		t.Fatalf("first add: %v", err)
	}
	newRow.MakeProduct = false
	if err := s.SaveBlueprintDefaultWithToken(ctx, owner, newRow, absence); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("second stale add = %v, want ErrConflict", err)
	}
	list, err = s.ListBlueprintDefaults(ctx, owner)
	if err != nil || len(list) != 1 || !list[0].MakeProduct {
		t.Fatalf("stale add overwrote row: %+v, %v", list, err)
	}
}

func TestResolveSiteAutoAssignExplainsMatchingActivityCandidates(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	basicRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	exactRigs := []industryfac.FittedRig{}

	insertPipelineTestFacility(t, pool, owner, "Disabled Exact Tatara", pipelineTestNullsec,
		reactionplan.TataraTypeID, "reaction", false, false, exactRigs, []int64{45537}, true)
	insertPipelineTestFacility(t, pool, owner, "Legacy Highsec Tatara", pipelineTestJita,
		reactionplan.TataraTypeID, "reaction", false, true, nil, nil, false)
	broken := insertPipelineTestFacility(t, pool, owner, "Broken Rig Tatara", pipelineTestNullsec,
		reactionplan.TataraTypeID, "reaction", false, true, exactRigs, []int64{45537}, true)
	insertPipelineTestFacility(t, pool, owner, "Unrelated Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)
	if _, err := pool.Exec(ctx, `INSERT INTO industry_facility_rigs(facility_id,slot,rig_type_id) VALUES($1,0,999999)`, broken); err != nil {
		t.Fatal(err)
	}

	reaction := pipeline.Route{ProductID: 900003, Kind: "reaction", RecipeID: 46176}
	tx := resolveSiteTx(t, pool)
	site, err := ResolveSite(ctx, tx, owner, reaction, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if site.Review || site.ID != 0 || site.Material != 1 || site.Time != 1 || site.Cost != 1 {
		t.Fatalf("auto assign site = %+v, want neutral base estimates", site)
	}
	if !strings.Contains(strings.ToLower(site.Explanation), "assign") {
		t.Fatalf("explanation missing assign instruction: %s", site.Explanation)
	}
	for _, want := range []string{
		"Disabled Exact Tatara: disabled for automatic selection",
		"Legacy Highsec Tatara: legacy tier estimate requires review; exact rig slots are required; reactions cannot run in high security space",
		"Broken Rig Tatara: exact product factors unavailable; review the saved fitting",
	} {
		if !strings.Contains(site.Explanation, want) {
			t.Fatalf("explanation missing %q: %s", want, site.Explanation)
		}
	}
	for _, unwanted := range []string{"999999", "fitting data unavailable", "Unrelated Raitaru", "manufacturing", "SQL", "pgx"} {
		if strings.Contains(site.Explanation, unwanted) {
			t.Fatalf("explanation leaked %q: %s", unwanted, site.Explanation)
		}
	}
	if got := len([]rune(site.Explanation)); got > maxAutoAssignmentExplanationRunes {
		t.Fatalf("explanation length = %d, want <= %d", got, maxAutoAssignmentExplanationRunes)
	}

	// Synthetic candidate list verifies the output cap and sanitisation.
	var candidates []industryfac.FacilityCandidateEvaluation
	for i := 0; i < 8; i++ {
		candidates = append(candidates, industryfac.FacilityCandidateEvaluation{
			FacilityID: int64(i + 1),
			Activity:   "reaction",
			Name:       "Very Long Candidate Name " + strings.Repeat("x", 100),
			Reasons:    []string{"raw driver error: secret detail", "disabled for automatic selection", "reactions cannot run in high security space", "legacy tier estimate requires review; exact rig slots are required"},
		})
	}
	got := autoAssignmentReason(industryfac.FacilitySelection{Reason: assignFacilityReason, Candidates: candidates}, "reaction")
	if len([]rune(got)) > maxAutoAssignmentExplanationRunes {
		t.Fatalf("synthetic explanation length = %d, want <= %d", len([]rune(got)), maxAutoAssignmentExplanationRunes)
	}
	if strings.Contains(got, "raw driver error") || strings.Contains(got, "secret detail") {
		t.Fatalf("synthetic explanation leaked raw error: %s", got)
	}
	if strings.Count(got, "Very Long Candidate Name") > maxAutoCandidateDetails {
		t.Fatalf("synthetic explanation listed too many candidates: %s", got)
	}
	// Unrelated activity candidates are omitted entirely.
	if got := autoAssignmentReason(industryfac.FacilitySelection{Candidates: []industryfac.FacilityCandidateEvaluation{
		{FacilityID: 1, Activity: "manufacturing", Name: "Manufacturing Only", Reasons: []string{"disabled for automatic selection"}},
	}}, "reaction"); got != assignFacilityReason {
		t.Fatalf("unrelated activity explanation = %q, want base reason", got)
	}
}
