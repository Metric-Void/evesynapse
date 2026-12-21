package industryfac

import (
	"context"
	"math"
	"strings"
	"testing"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Actual SDE values for the local F2OY-X Copy Invention fixture: Raitaru
// (35825) with invention rigs 43881 (Invention Accelerator II), 43879
// (Invention Cost Optimization I) and 43892 (Blueprint Copy Accelerator II),
// services 45550 (Hyasyoda Research Lab) and 35886 (Invention Lab I), system
// 30004013 (F2OY-X) and activity 8 Structure Invention line 181.
const inventionFacilitySDE = `
INSERT INTO sde_categories(category_id,name) VALUES (4,'Material'),(6,'Ship'),(65,'Structure'),(66,'Structure Module');
INSERT INTO sde_groups(group_id,name,category_id) VALUES
 (1404,'Engineering Complex',65),(1406,'Refinery',65),(1415,'Structure Engineering Service Module',66),
 (1842,'Invention Cost Optimization Rig M',66),(1843,'Invention Accelerator Rig M',66),(1849,'Blueprint Copy Accelerator Rig M',66),
 (25,'Frigate',6);
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (35825,'Raitaru',1404,1),(35826,'Azbel',1404,1),(35827,'Sotiyo',1404,1),(35835,'Athanor',1406,1),
 (35886,'Standup Invention Lab I',1415,1),(45550,'Standup Hyasyoda Research Lab',1415,1),(35878,'Standup Manufacturing Plant I',1415,1),
 (43881,'Standup M-Set Invention Accelerator II',1843,1),(43879,'Standup M-Set Invention Cost Optimization I',1842,1),(43892,'Standup M-Set Blueprint Copy Accelerator II',1849,1),
 (587,'Rifter',25,1);
INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
 (11,'powerOutput',0),(30,'power',0),(48,'cpuOutput',0),(50,'cpu',0),
 (1074,'disallowInEmpireSpace',0),(1132,'upgradeCapacity',0),(1137,'rigSlots',0),
 (1153,'upgradeCost',0),(1298,'canFitShipGroup01',0),(1299,'canFitShipGroup02',0),(1300,'canFitShipGroup03',0),
 (1544,'maxGroupFitted',0),(1547,'rigSize',0),(1970,'disallowInHighSec',0),(2056,'serviceSlots',0),
 (2355,'hiSecModifier',1),(2356,'lowSecModifier',1),(2357,'nullSecModifier',1),(2358,'securityModifier',1),
 (2431,'maxTypeFitted',0),(2581,'onlineMaxSecurityClass',2),
 (1595,'requiresIHubUpgrade',0),(5688,'requiresSovHubUpgrade',0),
 (2600,'strEngMatBonus',1),(2601,'strEngCostBonus',1),(2602,'strEngTimeBonus',1),
 (2563,'attributeInventionCostMultiplier',1),(2564,'attributeInventionTimeMultiplier',1),(2570,'attributeBPCopyTimeMultiplier',1),
 (2593,'attributeEngRigTimeBonus',0),(2594,'attributeEngRigMatBonus',0),(2595,'attributeEngRigCostBonus',0);
INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
 (35825,11,800000),(35825,48,12000),(35825,2056,3),(35825,1137,3),(35825,1547,2),(35825,1132,400),(35825,2600,0.99),(35825,2601,0.97),(35825,2602,0.85),
 (35826,11,1800000),(35826,48,22000),(35826,2056,5),(35826,1137,3),(35826,1547,3),(35826,1132,400),(35826,2600,0.99),(35826,2601,0.96),(35826,2602,0.8),
 (35827,11,3000000),(35827,48,38000),(35827,2056,6),(35827,1137,3),(35827,1547,4),(35827,1132,400),(35827,1970,1),(35827,2600,0.99),(35827,2601,0.95),(35827,2602,0.7),
 (35835,11,900000),(35835,48,14000),(35835,2056,3),(35835,1137,3),(35835,1547,2),(35835,1132,400),
 (43879,1153,100),(43879,1547,2),(43879,1544,1),(43879,1298,1657),(43879,1299,1404),(43879,1300,1406),(43879,2355,1),(43879,2356,1.9),(43879,2357,2.1),(43879,2358,1),(43879,2593,0),(43879,2594,0),(43879,2595,-10),
 (43881,1153,150),(43881,1547,2),(43881,1544,1),(43881,1298,1657),(43881,1299,1404),(43881,1300,1406),(43881,2355,1),(43881,2356,1.9),(43881,2357,2.1),(43881,2358,1),(43881,2593,-24),(43881,2594,0),(43881,2595,0),
 (43892,1153,150),(43892,1547,2),(43892,1544,1),(43892,1298,1657),(43892,1299,1404),(43892,1300,1406),(43892,2355,1),(43892,2356,1.9),(43892,2357,2.1),(43892,2358,1),(43892,2593,-24),(43892,2594,0),(43892,2595,0),
 (35886,30,30000),(35886,50,700),(35886,1298,1657),(35886,1299,1404),(35886,1300,1406),(35886,2431,1),
 (45550,30,25000),(45550,50,600),(45550,1298,1657),(45550,1299,1404),(45550,1300,1406),(45550,2431,1),
 (35878,30,60000),(35878,50,300),(35878,1298,1657),(35878,1299,1404),(35878,1300,1406),(35878,2431,1);
INSERT INTO sde_effects(effect_id,name) VALUES
 (2663,'rigSlot'),(6306,'serviceSlot'),
 (6830,'rigInventionCostBonus'),(6831,'rigInventionTimeBonus'),(6837,'rigCopyTimeBonus'),
 (6842,'structureEngineeringRigSecurityModification');
INSERT INTO sde_type_effects(type_id,effect_id) VALUES
 (43879,2663),(43879,6830),(43881,2663),(43881,6831),(43892,2663),(43892,6837),
 (35886,6306),(45550,6306),(35878,6306);
INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
 (6830,'structureID','ItemModifier',2563,2595,6),
 (6831,'structureID','ItemModifier',2564,2593,6),
 (6837,'structureID','ItemModifier',2570,2593,6),
 (6842,'itemID','ItemModifier',2593,2358,4),(6842,'itemID','ItemModifier',2594,2358,4),(6842,'itemID','ItemModifier',2595,2358,4);
INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
 (35825,'invention','cost',2601,0),(35825,'invention','time',2602,0),
 (35826,'invention','cost',2601,0),(35826,'invention','time',2602,0),
 (35827,'invention','cost',2601,0),(35827,'invention','time',2602,0),
 (35825,'manufacturing','cost',2601,0),(35825,'manufacturing','time',2602,0),(35825,'manufacturing','material',2600,0),
 (43879,'invention','cost',2563,0),(43881,'invention','time',2564,0),(43892,'copying','time',2570,0);
INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time) VALUES
 (175,1,'Structure Basic Manufacturing',1,1),(181,8,'Structure Invention',1,1),(180,5,'Structure Blueprint Copying',1,1);
INSERT INTO sde_industry_line_details(line_id,member_kind,member_id) VALUES
 (175,'group',25),(180,'category',6),(181,'category',6),(181,'group',973);
INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES
 (35878,175),(35886,181),(45550,180);
INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
 (30000142,'Jita',10000002,0.9),(30002813,'Lowsec',10000002,0.3),
 (30004013,'F2OY-X',10000050,-0.032618),(30004014,'4-2UXV',10000050,-0.019444),
 (31000001,'J123456',10000019,-1);
INSERT INTO industry_cost_indices(solar_system_id,activity,cost_index,fetched_at) VALUES
 (30000142,'manufacturing',0.05,now()),(30000142,'invention',0.025,now()),
 (30002813,'manufacturing',0.02,now()),(30002813,'invention',0.01,now()),
 (30004013,'manufacturing',0.0264,now()),(30004013,'invention',0.0366,now()),
 (30004014,'manufacturing',0.0393,now()),(30004014,'invention',0.0014,now());
`

func inventionTestPool(t *testing.T) *pgxpool.Pool {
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
	if _, err := seed.Exec(ctx, inventionFacilitySDE); err != nil {
		t.Fatalf("seed invention SDE fixture: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return pool
}

func inventionTestTx(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func createInventionUser(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertInventionFacility(t *testing.T, pool *pgxpool.Pool, userID int64, name string, systemID, hullID int64,
	activity string, isDefault, eligibleAuto bool, taxPct float64, rigs []FittedRig, services []int64, assumed bool) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity,is_default,eligible_for_auto,facility_tax_pct)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		userID, name, systemID, hullID, activity, isDefault, eligibleAuto, taxPct).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if rigs != nil || assumed {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		if rigs != nil {
			if err := SaveExactRigFit(ctx, tx, userID, id, rigs); err != nil {
				t.Fatalf("save invention rigs for %s: %v", name, err)
			}
		}
		if assumed {
			if err := SaveAssumedServices(ctx, tx, userID, id, services); err != nil {
				t.Fatalf("save invention services for %s: %v", name, err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestInventionFacilityActualF2OYXFixture(t *testing.T) {
	ctx := context.Background()
	pool := inventionTestPool(t)
	userID := createInventionUser(t, pool)
	mainID := insertInventionFacility(t, pool, userID, "F2OY-X Copy Invention",
		30004013, RaitaruTypeID, "manufacturing", false, true, 2,
		[]FittedRig{{Slot: 0, TypeID: 43881}, {Slot: 1, TypeID: 43879}, {Slot: 2, TypeID: 43892}},
		[]int64{45550, 35886}, true)
	// Rejected candidates that must not win: disabled, manufacturing-only
	// service, legacy rigs, and another account's faster site.
	insertInventionFacility(t, pool, userID, "Disabled Invention",
		30004013, RaitaruTypeID, "manufacturing", true, false, 0,
		[]FittedRig{{Slot: 0, TypeID: 43881}}, []int64{35886}, true)
	insertInventionFacility(t, pool, userID, "Manufacturing Only",
		30004013, RaitaruTypeID, "manufacturing", false, true, 0,
		[]FittedRig{{Slot: 0, TypeID: 43879}}, []int64{35878}, true)
	insertInventionFacility(t, pool, userID, "Legacy Invention",
		30004013, RaitaruTypeID, "manufacturing", false, true, 0, nil, []int64{35886}, true)
	otherUser := createInventionUser(t, pool)
	insertInventionFacility(t, pool, otherUser, "Other Account Faster Invention",
		30004013, RaitaruTypeID, "manufacturing", false, true, 0,
		[]FittedRig{{Slot: 0, TypeID: 43881}, {Slot: 1, TypeID: 43879}, {Slot: 2, TypeID: 43892}},
		[]int64{35886}, true)

	tx := inventionTestTx(t, pool)
	got, err := SelectInventionFacility(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != mainID || got.Name != "F2OY-X Copy Invention" {
		t.Fatalf("selected invention facility %+v, want %d F2OY-X Copy Invention", got, mainID)
	}
	if !nearlyEqual(got.Time, 0.4216) || !nearlyEqual(got.Cost, 0.7663) {
		t.Fatalf("invention multipliers time=%v cost=%v, want 0.4216/0.7663", got.Time, got.Cost)
	}
	wantFee := 0.0366*0.7663 + 0.02 + 0.04
	if !got.FeeKnown || !nearlyEqual(got.FeeRate, wantFee) {
		t.Fatalf("invention fee rate=%v known=%v, want %v known", got.FeeRate, got.FeeKnown, wantFee)
	}
	for _, fragment := range []string{
		"F2OY-X Copy Invention", "Raitaru (35825)", "band null", "Standup Invention Lab I",
		"service Standup Invention Lab I (35886) activity 8 line 181",
		"Standup M-Set Invention Accelerator II", "applies: time",
		"Standup M-Set Invention Cost Optimization I", "applies: cost",
		"Standup M-Set Blueprint Copy Accelerator II", "does not apply to invention",
		"invention cost index", "success probability unchanged",
	} {
		if !strings.Contains(got.Explanation, fragment) {
			t.Fatalf("explanation lacks %q: %s", fragment, got.Explanation)
		}
	}
}

func TestInventionFacilityRankingAndPermissions(t *testing.T) {
	ctx := context.Background()
	pool := inventionTestPool(t)
	timeRig := []FittedRig{{Slot: 0, TypeID: 43881}}
	costRig := []FittedRig{{Slot: 0, TypeID: 43879}}
	bothRigs := []FittedRig{{Slot: 0, TypeID: 43881}, {Slot: 1, TypeID: 43879}}
	inventionService := []int64{35886}

	// Fastest time wins even when its installation cost is higher.
	rankUser := createInventionUser(t, pool)
	slowCheap := insertInventionFacility(t, pool, rankUser, "Slow Cheap",
		30004013, RaitaruTypeID, "manufacturing", false, true, 0, costRig, inventionService, true)
	fastExpensive := insertInventionFacility(t, pool, rankUser, "Fast Expensive",
		30004013, RaitaruTypeID, "manufacturing", false, true, 5, timeRig, inventionService, true)
	tx := inventionTestTx(t, pool)
	got, err := SelectInventionFacility(ctx, tx, rankUser)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != fastExpensive || got.Name != "Fast Expensive" || !nearlyEqual(got.Time, 0.85*0.496) {
		t.Fatalf("fastest time selection = %+v, want %d fast site despite higher fee", got, fastExpensive)
	}
	if got.ID == slowCheap {
		t.Fatal("slower facility won")
	}

	// Same time/cost fit ties break on lower invention installation cost:
	// system 30004014 has the lower invention index even though its
	// manufacturing index is higher. The saved manufacturing SCI override on
	// the other facility is not inherited for invention.
	feeUser := createInventionUser(t, pool)
	manufacturingFavoured := insertInventionFacility(t, pool, feeUser, "Manufacturing Favoured",
		30004013, RaitaruTypeID, "manufacturing", false, true, 0, bothRigs, inventionService, true)
	if _, err := pool.Exec(ctx, `UPDATE user_industry_facilities SET sci_override_pct=0.0001 WHERE id=$1`, manufacturingFavoured); err != nil {
		t.Fatal(err)
	}
	inventionCheaper := insertInventionFacility(t, pool, feeUser, "Invention Cheaper",
		30004014, RaitaruTypeID, "manufacturing", false, true, 0, bothRigs, inventionService, true)
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, feeUser)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != inventionCheaper || !got.FeeKnown || !nearlyEqual(got.FeeRate, 0.0014*0.7663+0.04) {
		t.Fatalf("fee tie break selection = %+v, want invention index facility %d", got, inventionCheaper)
	}

	// Same system/fit/time: lower facility tax then lower saved ID.
	taxUser := createInventionUser(t, pool)
	higherTax := insertInventionFacility(t, pool, taxUser, "Higher Tax",
		30004013, RaitaruTypeID, "manufacturing", false, true, 3, bothRigs, inventionService, true)
	lowerTax := insertInventionFacility(t, pool, taxUser, "Lower Tax",
		30004013, RaitaruTypeID, "manufacturing", false, true, 1, bothRigs, inventionService, true)
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, taxUser)
	if err != nil || got.ID != lowerTax || got.ID == higherTax {
		t.Fatalf("tax tie break selection = %+v, want lower tax facility %d: %v", got, lowerTax, err)
	}
	idUser := createInventionUser(t, pool)
	firstID := insertInventionFacility(t, pool, idUser, "First Stable ID",
		30004013, RaitaruTypeID, "manufacturing", false, true, 1, bothRigs, inventionService, true)
	insertInventionFacility(t, pool, idUser, "Second Stable ID",
		30004013, RaitaruTypeID, "manufacturing", true, true, 1, bothRigs, inventionService, true)
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, idUser)
	if err != nil || got.ID != firstID {
		t.Fatalf("stable ID tie break selection = %+v, want %d: %v", got, firstID, err)
	}

	// Missing invention cost index (wormhole) does not block selection; it
	// reports an unknown fee and keeps the exact multipliers.
	whUser := createInventionUser(t, pool)
	whID := insertInventionFacility(t, pool, whUser, "Wormhole Invention",
		31000001, RaitaruTypeID, "manufacturing", false, true, 1, bothRigs, inventionService, true)
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, whUser)
	if err != nil || got.ID != whID || got.FeeKnown || got.FeeRate != 0 ||
		!nearlyEqual(got.Time, 0.4216) || !nearlyEqual(got.Cost, 0.7663) ||
		!strings.Contains(got.Explanation, "fee rate unavailable") ||
		!strings.Contains(got.Explanation, "invention cost index") {
		t.Fatalf("wormhole unknown fee selection = %+v: %v", got, err)
	}

	// No eligible facility returns neutral base multipliers without an error.
	noneUser := createInventionUser(t, pool)
	insertInventionFacility(t, pool, noneUser, "Disabled Only",
		30004013, RaitaruTypeID, "manufacturing", true, false, 0, bothRigs, inventionService, true)
	insertInventionFacility(t, pool, noneUser, "Wrong Saved Activity",
		30004013, RaitaruTypeID, "reaction", false, true, 0, bothRigs, inventionService, true)
	insertInventionFacility(t, pool, noneUser, "Unknown Service Fit",
		30004013, RaitaruTypeID, "manufacturing", false, true, 0, bothRigs, nil, false)
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, noneUser)
	if err != nil || got.ID != 0 || got.Time != 1 || got.Cost != 1 || got.FeeRate != 0 || got.FeeKnown ||
		!strings.Contains(got.Explanation, "No eligible saved Engineering Complex") ||
		!strings.Contains(got.Explanation, "disabled for automatic selection") {
		t.Fatalf("unavailable invention selection = %+v: %v", got, err)
	}
	emptyUser := createInventionUser(t, pool)
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, emptyUser)
	if err != nil || got.ID != 0 || got.Time != 1 || got.Cost != 1 || !strings.Contains(got.Explanation, "No eligible") {
		t.Fatalf("no saved facilities selection = %+v: %v", got, err)
	}

	// Sotiyo is denied in high security by the hull restriction even with an
	// otherwise fitting invention service.
	sotiyoUser := createInventionUser(t, pool)
	insertInventionFacility(t, pool, sotiyoUser, "Highsec Sotiyo",
		30000142, SotiyoTypeID, "manufacturing", false, true, 0, []FittedRig{}, inventionService, true)
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, sotiyoUser)
	if err != nil || got.ID != 0 || !strings.Contains(got.Explanation, "cannot operate in Highsec security space") {
		t.Fatalf("highsec Sotiyo invention = %+v: %v", got, err)
	}
}

func TestInventionFacilityRequiresSDEDataAndExactRigs(t *testing.T) {
	ctx := context.Background()
	pool := inventionTestPool(t)
	userID := createInventionUser(t, pool)
	insertInventionFacility(t, pool, userID, "Deleted Activity 8 Line",
		30004013, RaitaruTypeID, "manufacturing", false, true, 0,
		[]FittedRig{{Slot: 0, TypeID: 43881}}, []int64{35886}, true)
	if _, err := pool.Exec(ctx, `UPDATE sde_industry_lines SET activity_id=5 WHERE line_id=181`); err != nil {
		t.Fatal(err)
	}
	tx := inventionTestTx(t, pool)
	got, err := SelectInventionFacility(ctx, tx, userID)
	if err != nil || got.ID != 0 || !strings.Contains(got.Explanation, "activity 8") {
		t.Fatalf("facility without SDE activity 8 line = %+v: %v", got, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sde_industry_lines SET activity_id=8 WHERE line_id=181`); err != nil {
		t.Fatal(err)
	}
	// Manufacturing hull modifiers must not substitute for missing invention
	// hull modifiers.
	if _, err := pool.Exec(ctx, `DELETE FROM sde_industry_modifiers WHERE type_id=35825 AND activity='invention'`); err != nil {
		t.Fatal(err)
	}
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, userID)
	if err != nil || got.ID != 0 || !strings.Contains(got.Explanation, "hull invention time/cost data unavailable") {
		t.Fatalf("facility without invention hull modifiers = %+v: %v", got, err)
	}
	// An invalid exact rig fit is rejected rather than estimated.
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
		(35825,'invention','cost',2601,0),(35825,'invention','time',2602,0)`); err != nil {
		t.Fatal(err)
	}
	var facilityID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM user_industry_facilities WHERE user_id=$1`, userID).Scan(&facilityID); err != nil {
		t.Fatal(err)
	}
	// Replace the storage-level fit with one valid Raitaru time rig (the
	// saved fit's validity is checked by the shared exact-fit validator).
	if _, err := pool.Exec(ctx, `DELETE FROM industry_facility_rigs WHERE facility_id=$1 AND slot<>0`, facilityID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE industry_facility_rigs SET rig_type_id=43881 WHERE facility_id=$1`, facilityID); err != nil {
		t.Fatal(err)
	}
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, userID)
	if err != nil || got.ID != facilityID || !nearlyEqual(got.Time, 0.4216) {
		t.Fatalf("exact single time rig selection = %+v: %v", got, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// Duplicate slot failures are rejected by common exact rig storage; an
	// unsupported rig modifier (nil industry sources and not neutral) makes
	// the candidate unavailable.
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,group_id,published) VALUES (920401,'Fixture Missing Modifier Rig',1842,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(920401,1547,2),(920401,1153,100),(920401,1544,1),(920401,1298,1657),(920401,1299,1404),(920401,1300,1406),(920401,2355,1),(920401,2356,1.9),(920401,2357,2.1),(920401,2358,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sde_type_effects(type_id,effect_id) VALUES (920401,2663)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE industry_facility_rigs SET rig_type_id=920401 WHERE facility_id=$1`, facilityID); err != nil {
		t.Fatal(err)
	}
	tx = inventionTestTx(t, pool)
	got, err = SelectInventionFacility(ctx, tx, userID)
	if err != nil || got.ID != 0 || !strings.Contains(got.Explanation, "invention rig factors unavailable") {
		t.Fatalf("facility with unresolved rig modifier = %+v: %v", got, err)
	}
	if math.Abs(got.Time-1) > 1e-12 || got.Cost != 1 {
		t.Fatalf("unavailable result multipliers = %+v", got)
	}
}
