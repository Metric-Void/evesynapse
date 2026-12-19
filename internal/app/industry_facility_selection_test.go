package app

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/industryrules"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

const (
	selectionJita    = int64(30000142)
	selectionLowsec  = int64(30002813)
	selectionNullsec = int64(30004759)
	selectionWH      = int64(31000001)
)

func seedFacilitySelectionSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	_, err := app.pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES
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
		(35835,1137,3),(35835,1547,2),(35835,1132,400),(35835,2056,3),(35835,48,14000),(35835,11,900000),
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

func insertSelectionFacility(t *testing.T, app *Application, userID int64, name string, systemID, hullID int64, activity string, isDefault, eligibleAuto bool, rigs []industryfac.FittedRig, services []int64, assumedServices bool) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity,is_default,eligible_for_auto)
		VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		userID, name, systemID, hullID, activity, isDefault, eligibleAuto).Scan(&id); err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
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

func selectionTx(t *testing.T, app *Application) pgx.Tx {
	t.Helper()
	tx, err := app.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func TestIndustryFacilityEligibilityMatrix(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedFacilitySelectionSDE(t, app)
	raitaruRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	raitaru := insertSelectionFacility(t, app, user.ID, "Highsec Raitaru", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, false, raitaruRig, []int64{35878}, true)
	// Save a valid service first, then simulate stale/unsupported saved service
	// data (SaveAssumedServices would reject the incompatible hull itself).
	raitaruLow := insertSelectionFacility(t, app, user.ID, "Lowsec Raitaru Capital", selectionLowsec,
		industryfac.RaitaruTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35878}, true)
	if _, err := app.pool.Exec(ctx, `UPDATE industry_facility_services SET service_type_id=35881 WHERE facility_id=$1`, raitaruLow); err != nil {
		t.Fatal(err)
	}
	azbelLow := insertSelectionFacility(t, app, user.ID, "Lowsec Azbel", selectionLowsec,
		industryfac.AzbelTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35881}, true)
	sotiyoHigh := insertSelectionFacility(t, app, user.ID, "Highsec Sotiyo", selectionJita,
		industryfac.SotiyoTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35878}, true)
	if _, err := app.pool.Exec(ctx, `UPDATE industry_facility_services SET service_type_id=35881 WHERE facility_id=$1`, sotiyoHigh); err != nil {
		t.Fatal(err)
	}
	sotiyoNull := insertSelectionFacility(t, app, user.ID, "Nullsec Sotiyo", selectionNullsec,
		industryfac.SotiyoTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35881}, true)
	sotiyoSuperNull := insertSelectionFacility(t, app, user.ID, "Nullsec Supercap Sotiyo", selectionNullsec,
		industryfac.SotiyoTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35877}, true)
	tataraHigh := insertSelectionFacility(t, app, user.ID, "Highsec Tatara", selectionJita,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, nil, false)
	if _, err := app.pool.Exec(ctx, `INSERT INTO industry_facility_services(facility_id,slot,service_type_id) VALUES($1,0,45537)`, tataraHigh); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE user_industry_facilities SET service_fit_mode='assumed' WHERE id=$1`, tataraHigh); err != nil {
		t.Fatal(err)
	}
	tataraNull := insertSelectionFacility(t, app, user.ID, "Nullsec Tatara", selectionNullsec,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)
	raitaruWH := insertSelectionFacility(t, app, user.ID, "Wormhole Raitaru", selectionWH,
		industryfac.RaitaruTypeID, "manufacturing", false, true, raitaruRig, []int64{35878}, true)
	tataraWH := insertSelectionFacility(t, app, user.ID, "Wormhole Tatara", selectionWH,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)
	athanorComposite := insertSelectionFacility(t, app, user.ID, "Null Composite Athanor", selectionNullsec,
		reactionplan.AthanorTypeID, "reaction", false, true, []industryfac.FittedRig{{Slot: 0, TypeID: 46486}}, []int64{45537}, true)
	athanorNonmatchingRig := insertSelectionFacility(t, app, user.ID, "Null Hybrid Rig Athanor", selectionNullsec,
		reactionplan.AthanorTypeID, "reaction", false, true, []industryfac.FittedRig{{Slot: 0, TypeID: 46490}}, []int64{45537}, true)
	athanorUnsupportedService := insertSelectionFacility(t, app, user.ID, "Null Hybrid Service Athanor", selectionNullsec,
		reactionplan.AthanorTypeID, "reaction", false, true, []industryfac.FittedRig{{Slot: 0, TypeID: 46486}}, []int64{45538}, true)

	tx := selectionTx(t, app)
	rifter, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, raitaru, 587, "manufacturing")
	if err != nil || math.Abs(rifter.Factors.Material-0.9702) > 1e-9 ||
		rifter.Factors.Time != 0.85 || rifter.Factors.Cost != 0.97 || rifter.Band != "high" {
		t.Fatalf("highsec Raitaru Rifter %+v: %v", rifter, err)
	}
	// eligible_for_auto=false must not block explicit saved-site resolution.
	jaguar, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, raitaru, 11400, "manufacturing")
	if err != nil || math.Abs(jaguar.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("highsec Raitaru Jaguar %+v: %v", jaguar, err)
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, raitaru, []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}); err != nil {
		t.Fatal(err)
	}
	if got, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, raitaru, 587, "manufacturing"); err != nil || math.Abs(got.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("reverse rig Rifter %+v: %v", got, err)
	}
	if got, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, raitaru, 11400, "manufacturing"); err != nil || math.Abs(got.Factors.Material-0.9702) > 1e-9 {
		t.Fatalf("reverse rig Jaguar %+v: %v", got, err)
	}

	// Archon (carrier, group 547) is not supported by a Raitaru's basic
	// manufacturing service, nor by its hull for a capital shipyard service.
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, raitaru, 23757, "manufacturing"); err == nil {
		t.Fatal("Raitaru with basic manufacturing service accepted Archon")
	}
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, raitaruLow, 23757, "manufacturing"); err == nil {
		t.Fatal("Raitaru with incompatible capital service accepted Archon")
	}
	archon, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, azbelLow, 23757, "manufacturing")
	if err != nil || math.Abs(archon.Factors.Material-0.99) > 1e-9 ||
		archon.Factors.Time != 0.8 || archon.Factors.Cost != 0.96 || archon.Band != "low" {
		t.Fatalf("Azbel Archon %+v: %v", archon, err)
	}
	archonSotiyo, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, sotiyoNull, 23757, "manufacturing")
	if err != nil || math.Abs(archonSotiyo.Factors.Material-0.99) > 1e-9 ||
		archonSotiyo.Factors.Time != 0.7 || archonSotiyo.Factors.Cost != 0.95 || archonSotiyo.Band != "null" {
		t.Fatalf("Sotiyo Archon %+v: %v", archonSotiyo, err)
	}
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, sotiyoHigh, 23757, "manufacturing"); err == nil {
		t.Fatal("highsec Sotiyo accepted Archon manufacturing")
	}
	// Sotiyo's own disallowInHighSec hull restriction rejects even a basic
	// product whose service fits, independent of the service restrictions.
	sotiyoHighBasic := insertSelectionFacility(t, app, user.ID, "Highsec Basic Sotiyo", selectionJita,
		industryfac.SotiyoTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35878}, true)
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, sotiyoHighBasic, 587, "manufacturing"); err == nil {
		t.Fatal("highsec Sotiyo hull restriction not enforced")
	}
	// Supercapital shipyard is restricted by disallowInEmpireSpace: allowed in
	// null/wormhole, rejected in low and high security, and only on Sotiyo.
	avatarNull, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, sotiyoSuperNull, 11567, "manufacturing")
	if err != nil || math.Abs(avatarNull.Factors.Material-0.99) > 1e-9 || avatarNull.Band != "null" {
		t.Fatalf("Sotiyo Avatar in nullsec %+v: %v", avatarNull, err)
	}
	sotiyoSuperLow := insertSelectionFacility(t, app, user.ID, "Lowsec Supercap Sotiyo", selectionLowsec,
		industryfac.SotiyoTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35878}, true)
	if _, err := app.pool.Exec(ctx, `UPDATE industry_facility_services SET service_type_id=35877 WHERE facility_id=$1`, sotiyoSuperLow); err != nil {
		t.Fatal(err)
	}
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, sotiyoSuperLow, 11567, "manufacturing"); err == nil {
		t.Fatal("supercapital shipyard accepted in lowsec")
	}

	// High-security reactions are rejected even when the service fit otherwise
	// passes; null and wormhole reactions remain valid.
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, tataraHigh, 900003, "reaction"); err == nil || !errors.Is(err, reactionplan.ErrHighsec) {
		t.Fatalf("highsec reaction error = %v, want ErrHighsec", err)
	}
	reaction, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, tataraNull, 900003, "reaction")
	if err != nil || reaction.Factors.Material != 1 || reaction.Factors.Time != 0.75 || reaction.Factors.Cost != 1 || reaction.Band != "null" {
		t.Fatalf("nullsec reaction %+v: %v", reaction, err)
	}
	// A valid non-matching reactor rig resolves neutral rig factors for a
	// composite product, while a service that does not support the product
	// fails eligibility even when the fitted rig matches it.
	composite, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, athanorComposite, 900003, "reaction")
	if err != nil || math.Abs(composite.Factors.Material-0.978) > 1e-9 || composite.Factors.Time != 1 || composite.Band != "null" {
		t.Fatalf("matching composite rig on Athanor %+v: %v", composite, err)
	}
	nonmatchingRig, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, athanorNonmatchingRig, 900003, "reaction")
	if err != nil || nonmatchingRig.Factors.Material != 1 || nonmatchingRig.Factors.Time != 1 || nonmatchingRig.Band != "null" {
		t.Fatalf("valid non-matching hybrid rig on Athanor %+v: %v", nonmatchingRig, err)
	}
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, athanorUnsupportedService, 900003, "reaction"); err == nil ||
		!strings.Contains(err.Error(), "no assumed service supports product 900003") {
		t.Fatalf("unsupported hybrid service error = %v", err)
	}
	whRift, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, raitaruWH, 587, "manufacturing")
	if err != nil || math.Abs(whRift.Factors.Material-0.94842) > 1e-9 || whRift.Band != "wh" {
		t.Fatalf("wormhole Raitaru Rifter %+v: %v", whRift, err)
	}
	whReaction, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, tataraWH, 900003, "reaction")
	if err != nil || whReaction.Factors.Time != 0.75 || whReaction.Band != "wh" {
		t.Fatalf("wormhole reaction %+v: %v", whReaction, err)
	}
	// Supercapital shipyard sovereignty requirements allow null only; a
	// wormhole site must not be treated as nullsec for this restriction.
	sotiyoSuperWH := insertSelectionFacility(t, app, user.ID, "Wormhole Supercap Sotiyo", selectionWH,
		industryfac.SotiyoTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35878}, true)
	if _, err := app.pool.Exec(ctx, `UPDATE industry_facility_services SET service_type_id=35877 WHERE facility_id=$1`, sotiyoSuperWH); err != nil {
		t.Fatal(err)
	}
	if _, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, sotiyoSuperWH, 11567, "manufacturing"); err == nil {
		t.Fatal("supercapital shipyard accepted in wormhole space")
	}
	// A configured null site with the required service resolves while marking
	// the IHub/SovHub upgrade as an assumption, not verified evidence.
	sel := industryfac.FacilitySelectionRequest{UserID: user.ID, Activity: "manufacturing", ProductID: 11567, ExplicitFacilityID: sotiyoSuperNull}
	selected, err := industryfac.SelectSavedFacility(ctx, tx, sel)
	if err != nil || selected.Status != industryfac.FacilitySelected ||
		!selected.Explanation.ServiceRequiresSovereigntyUpgrade || !selected.Explanation.SovereigntyUpgradeAssumed ||
		!selected.ServiceRequiresSovereigntyUpgrade || !selected.SovereigntyUpgradeAssumed ||
		!strings.Contains(selected.Explanation.Text, "assumed") || !strings.Contains(selected.Explanation.Text, "not verified") {
		t.Fatalf("null supercapital sovereignty assumption %+v: %v", selected, err)
	}
}

func TestIndustryFacilitySelectionPrecedenceAndRanking(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedFacilitySelectionSDE(t, app)
	bestRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	weakRig := []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}
	alpha := insertSelectionFacility(t, app, user.ID, "Alpha Raitaru", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, bestRig, []int64{35878}, true)
	beta := insertSelectionFacility(t, app, user.ID, "Beta Raitaru", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, weakRig, []int64{35878}, true)
	gamma := insertSelectionFacility(t, app, user.ID, "Gamma Default", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", true, true, bestRig, []int64{35878}, true)
	delta := insertSelectionFacility(t, app, user.ID, "Delta Disabled", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", true, false, bestRig, []int64{35878}, true)
	legacyID := insertSelectionFacility(t, app, user.ID, "Legacy Tier", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, nil, false)
	// Make the legacy row look tier-configured; it must still be rejected.
	if _, err := app.pool.Exec(ctx, `UPDATE user_industry_facilities SET me_rig='t2',te_rig='t2' WHERE id=$1`, legacyID); err != nil {
		t.Fatal(err)
	}
	tx := selectionTx(t, app)
	req := industryfac.FacilitySelectionRequest{UserID: user.ID, Activity: "manufacturing", ProductID: 587}
	sel, err := industryfac.SelectSavedFacility(ctx, tx, req)
	if err != nil {
		t.Fatal(err)
	}
	if sel.Status != industryfac.FacilitySelected || sel.Source != industryfac.FacilitySourceAutomatic || sel.FacilityID != gamma {
		t.Fatalf("automatic default selection = %+v", sel)
	}
	if math.Abs(sel.Factors.Material-0.9702) > 1e-9 || sel.Explanation.HullName != "Raitaru" || sel.Explanation.Band != "high" ||
		len(sel.Explanation.Rigs) != 1 || sel.Explanation.Rigs[0].TypeID != 37154 ||
		!strings.Contains(sel.Explanation.Text, "Standup M-Set Basic Small Ship Manufacturing Material Efficiency I") || !strings.Contains(sel.Explanation.Text, "Raitaru") ||
		!strings.Contains(sel.Explanation.Text, "Manufacturing Plant") {
		t.Fatalf("selection explanation incomplete: %+v", sel.Explanation)
	}
	if len(sel.Explanation.Rigs) != 1 || !sel.Explanation.Rigs[0].Applies ||
		len(sel.Explanation.Rigs[0].Dimensions) != 1 || sel.Explanation.Rigs[0].Dimensions[0] != "material" ||
		!strings.Contains(sel.Explanation.Text, "applies: material") {
		t.Fatalf("applied rig evidence incorrect: %+v", sel.Explanation)
	}
	if len(sel.Candidates) != 5 {
		t.Fatalf("candidate count = %d, want 5", len(sel.Candidates))
	}
	for _, c := range sel.Candidates {
		switch c.FacilityID {
		case alpha, beta, gamma:
			if !c.Eligible {
				t.Fatalf("eligible candidate %d rejected: %+v", c.FacilityID, c)
			}
		case delta:
			if c.Eligible || len(c.Reasons) == 0 || !strings.Contains(strings.Join(c.Reasons, ";"), "disabled") {
				t.Fatalf("disabled candidate %+v", c)
			}
		case legacyID:
			if c.Eligible || !strings.Contains(strings.Join(c.Reasons, ";"), "legacy") {
				t.Fatalf("legacy candidate %+v", c)
			}
		}
	}
	// With the default flag removed, tied material/time candidates fall back
	// to stable saved ID (alpha before gamma).
	if _, err := tx.Exec(ctx, `UPDATE user_industry_facilities SET is_default=false WHERE id=$1`, gamma); err != nil {
		t.Fatal(err)
	}
	sel, err = industryfac.SelectSavedFacility(ctx, tx, req)
	if err != nil || sel.FacilityID != alpha {
		t.Fatalf("stable-ID tie break = %d %+v %v", sel.FacilityID, sel, err)
	}
	// Rig evidence for a mismatched product: the Rifter-only rig does not
	// apply to Jaguar, while the Jaguar-only rig does.
	jaguarSel, err := industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 11400, ExplicitFacilityID: alpha,
	})
	if err != nil || math.Abs(jaguarSel.Factors.Material-0.99) > 1e-9 ||
		len(jaguarSel.Explanation.Rigs) != 1 || jaguarSel.Explanation.Rigs[0].Applies ||
		len(jaguarSel.Explanation.Rigs[0].Dimensions) != 0 ||
		!strings.Contains(jaguarSel.Explanation.Text, "does not apply") {
		t.Fatalf("jaguar mismatched rig evidence %+v: %v", jaguarSel, err)
	}
	jaguarMatched, err := industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 11400, ExplicitFacilityID: beta,
	})
	if err != nil || math.Abs(jaguarMatched.Factors.Material-0.9702) > 1e-9 ||
		len(jaguarMatched.Explanation.Rigs) != 1 || !jaguarMatched.Explanation.Rigs[0].Applies ||
		!strings.Contains(jaguarMatched.Explanation.Text, "applies: material") {
		t.Fatalf("jaguar matched rig evidence %+v: %v", jaguarMatched, err)
	}
	rifterMismatched, err := industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 587, ExplicitFacilityID: beta,
	})
	if err != nil || math.Abs(rifterMismatched.Factors.Material-0.99) > 1e-9 ||
		len(rifterMismatched.Explanation.Rigs) != 1 || rifterMismatched.Explanation.Rigs[0].Applies ||
		!strings.Contains(rifterMismatched.Explanation.Text, "does not apply") {
		t.Fatalf("rifter mismatched rig evidence %+v: %v", rifterMismatched, err)
	}
	// Pinning/precedence: explicit wins over copied blueprint, even if worse.
	sel, err = industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 587,
		ExplicitFacilityID: beta, BlueprintFacilityID: alpha,
	})
	if err != nil || sel.Status != industryfac.FacilitySelected || sel.Source != industryfac.FacilitySourceExplicit ||
		sel.FacilityID != beta || math.Abs(sel.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("explicit precedence %+v: %v", sel, err)
	}
	// Explicit choice ignores eligible_for_auto=false (pinning).
	sel, err = industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 587, ExplicitFacilityID: delta,
	})
	if err != nil || sel.Status != industryfac.FacilitySelected || sel.FacilityID != delta ||
		sel.Explanation.Source != industryfac.FacilitySourceExplicit {
		t.Fatalf("explicit disabled pin %+v: %v", sel, err)
	}
	// Copied blueprint site is used when no explicit job site exists.
	sel, err = industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 587, BlueprintFacilityID: beta,
	})
	if err != nil || sel.Status != industryfac.FacilitySelected || sel.Source != industryfac.FacilitySourceBlueprint ||
		sel.FacilityID != beta {
		t.Fatalf("blueprint precedence %+v: %v", sel, err)
	}
	// Invalid/removed explicit and blueprint sites require review and never
	// fall back to the otherwise valid automatic site.
	for _, req := range []industryfac.FacilitySelectionRequest{
		{UserID: user.ID, Activity: "manufacturing", ProductID: 587, ExplicitFacilityID: 999999},
		{UserID: user.ID, Activity: "manufacturing", ProductID: 587, BlueprintFacilityID: 999999},
		{UserID: user.ID, Activity: "manufacturing", ProductID: 587, ExplicitFacilityID: legacyID},
		{UserID: user.ID, Activity: "manufacturing", ProductID: 23757, ExplicitFacilityID: alpha},
	} {
		sel, err = industryfac.SelectSavedFacility(ctx, tx, req)
		var review *industryfac.ReviewRequiredError
		if err == nil || !errors.As(err, &review) || sel.Status != industryfac.FacilityReviewRequired || !sel.Review {
			t.Fatalf("invalid explicit selection %+v = %+v %v", req, sel, err)
		}
	}
	// Auto selection with no eligible product-compatible site yields base
	// estimates and assign_required, not an invented unknown site.
	sel, err = industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 23757,
	})
	if err != nil || sel.Status != industryfac.FacilityAssignRequired || sel.Source != industryfac.FacilitySourceNone ||
		sel.Factors.Material != 1 || sel.Factors.Time != 1 || sel.Factors.Cost != 1 || sel.Explanation.FacilityID != 0 {
		t.Fatalf("archon auto assign %+v: %v", sel, err)
	}
	if _, err := industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: user.ID, Activity: "manufacturing", ProductID: 999999,
	}); err == nil {
		t.Fatal("unknown product accepted")
	}

	// All disabled sites stay out of automatic selection.
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	disabled := insertSelectionFacility(t, app, other.ID, "Only Disabled", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, false, bestRig, []int64{35878}, true)
	sel, err = industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: other.ID, Activity: "manufacturing", ProductID: 587,
	})
	if err != nil || sel.Status != industryfac.FacilityAssignRequired || sel.Factors.Material != 1 ||
		sel.Explanation.FacilityID != 0 || len(sel.Candidates) != 1 || sel.Candidates[0].FacilityID != disabled || sel.Candidates[0].Eligible {
		t.Fatalf("disabled-only auto selection %+v: %v", sel, err)
	}
	sel, err = industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: other.ID, Activity: "manufacturing", ProductID: 587, ExplicitFacilityID: disabled,
	})
	if err != nil || sel.Status != industryfac.FacilitySelected || sel.FacilityID != disabled {
		t.Fatalf("disabled explicit selection %+v: %v", sel, err)
	}
}

func TestIndustryServiceSecurityClassAndWhBand(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedFacilitySelectionSDE(t, app)
	tx := selectionTx(t, app)

	hull, services, err := industryfac.ServiceFitFacts(ctx, tx, industryfac.AzbelTypeID, []int64{35881}, "low")
	if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || !*services[0].SecurityAllowed {
		t.Fatalf("Azbel lowsec capital shipyard facts %+v %+v: %v", hull, services, err)
	}
	hull, services, err = industryfac.ServiceFitFacts(ctx, tx, industryfac.AzbelTypeID, []int64{35881}, "high")
	if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || *services[0].SecurityAllowed ||
		industryrules.ValidateServiceFit(hull, services) == nil {
		t.Fatalf("highsec capital shipyard not denied: %+v %+v %v", hull, services, err)
	}
	for _, band := range []string{"wh", "wormhole"} {
		hull, services, err = industryfac.ServiceFitFacts(ctx, tx, industryfac.AzbelTypeID, []int64{35881}, band)
		if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || !*services[0].SecurityAllowed ||
			industryrules.ValidateServiceFit(hull, services) != nil {
			t.Fatalf("%s band capital shipyard facts %+v %+v: %v", band, hull, services, err)
		}
		hull, services, err = industryfac.ServiceFitFacts(ctx, tx, reactionplan.TataraTypeID, []int64{45537}, band)
		if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || !*services[0].SecurityAllowed ||
			industryrules.ValidateServiceFit(hull, services) != nil {
			t.Fatalf("%s band reactor facts %+v %+v: %v", band, hull, services, err)
		}
	}
	// Supercapital shipyard: disallowInEmpireSpace blocks high and low, but
	// null and wormhole remain valid (and only Sotiyo fits it).
	for band, want := range map[string]bool{"high": false, "low": false, "null": true, "wh": false, "wormhole": false} {
		hull, services, err = industryfac.ServiceFitFacts(ctx, tx, industryfac.SotiyoTypeID, []int64{35877}, band)
		if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || *services[0].SecurityAllowed != want {
			t.Fatalf("%s supercapital security allowed=%v want %v: %+v %v", band, services, want, services, err)
		}
	}
	// Unknown or malformed onlineMaxSecurityClass values remain fail-closed
	// (nil SecurityAllowed, rejected by ValidateServiceFit) rather than guessed.
	if _, err := tx.Exec(ctx, `INSERT INTO sde_types(type_id,name,group_id,published) VALUES(35900,'Unknown Security Class Service',1415,1);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(35900,6306);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35900,30,1),(35900,50,1),(35900,1299,1404),(35900,2431,1),(35900,2581,3)`); err != nil {
		t.Fatal(err)
	}
	hull, services, err = industryfac.ServiceFitFacts(ctx, tx, industryfac.RaitaruTypeID, []int64{35900}, "low")
	if err != nil || len(services) != 1 || services[0].SecurityAllowed != nil ||
		industryrules.ValidateServiceFit(hull, services) == nil {
		t.Fatalf("unknown security class not fail-closed: %+v %+v %v", hull, services, err)
	}
	// Sovereignty-upgrade requirement is detected from stored attributes and
	// is true only for supercapital shipyard among the fixture services.
	if required, err := industryfac.ServiceRequiresSovereigntyUpgrade(ctx, tx, 35877); err != nil || !required {
		t.Fatalf("supercapital sovereignty requirement = %v, %v", required, err)
	}
	if required, err := industryfac.ServiceRequiresSovereigntyUpgrade(ctx, tx, 35881); err != nil || required {
		t.Fatalf("capital shipyard sovereignty requirement = %v, %v", required, err)
	}
	if required, err := industryfac.ServiceRequiresSovereigntyUpgrade(ctx, tx, 45537); err != nil || required {
		t.Fatalf("reactor sovereignty requirement = %v, %v", required, err)
	}
	// RigCatalog accepts BandOf's "wh" spelling as well as "wormhole".
	mods, err := industryfac.RigCatalog(ctx, tx, []int64{37154}, "wh")
	if err != nil || len(mods) != 1 || math.Abs(mods[0].SecurityMult-2.1) > 1e-9 {
		t.Fatalf("wh rig catalog %+v: %v", mods, err)
	}
	mods, err = industryfac.RigCatalog(ctx, tx, []int64{37154}, "wormhole")
	if err != nil || len(mods) != 1 || math.Abs(mods[0].SecurityMult-2.1) > 1e-9 {
		t.Fatalf("wormhole rig catalog %+v: %v", mods, err)
	}
	// Class 1 with otherwise valid hull/product/security: lowsec allowed,
	// highsec denied; smoke valid product resolution in lowsec.
	fac := insertSelectionFacility(t, app, user.ID, "Azbel Low", selectionLowsec,
		industryfac.AzbelTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35881}, true)
	factors, err := industryfac.ResolveEligibleExact(ctx, tx, user.ID, fac, 23757, "manufacturing")
	if err != nil || factors.Band != "low" {
		t.Fatalf("valid lowsec capital product %+v: %v", factors, err)
	}
}

func TestIndustryServiceFitRealSDE(t *testing.T) {
	dsn := os.Getenv("EVESYNAPSE_REAL_SDE_DSN")
	if dsn == "" {
		t.Skip("EVESYNAPSE_REAL_SDE_DSN not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Real SDE build 3851707: reactors and capital shipyards carry
	// onlineMaxSecurityClass=1 (lowsec), supercapital shipyards carry
	// disallowInEmpireSpace=1. Class 1 must work in low/null/wormhole and be
	// refused in high security; supercapital shipyards must remain out of
	// empire space.
	low := func(band string, hull, service int64) bool {
		t.Helper()
		hullFacts, services, err := industryfac.ServiceFitFacts(ctx, tx, hull, []int64{service}, band)
		if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil {
			t.Fatalf("real SDE %d on %d %s: %+v %+v %v", service, hull, band, hullFacts, services, err)
		}
		return *services[0].SecurityAllowed
	}
	if !low("low", industryfac.AzbelTypeID, 35881) || low("high", industryfac.AzbelTypeID, 35881) {
		t.Fatal("real capital shipyard security class 1 mismatch")
	}
	if !low("low", reactionplan.TataraTypeID, 45537) || low("high", reactionplan.TataraTypeID, 45537) {
		t.Fatal("real reactor security class 1 mismatch")
	}
	if low("low", industryfac.SotiyoTypeID, 35877) || low("high", industryfac.SotiyoTypeID, 35877) ||
		low("wh", industryfac.SotiyoTypeID, 35877) || low("wormhole", industryfac.SotiyoTypeID, 35877) ||
		!low("null", industryfac.SotiyoTypeID, 35877) {
		t.Fatal("real supercapital shipyard empire/sovereignty restriction mismatch")
	}
	if !low("wh", industryfac.AzbelTypeID, 35881) || !low("wormhole", industryfac.AzbelTypeID, 35881) ||
		!low("wh", reactionplan.TataraTypeID, 45537) {
		t.Fatal("real wormhole band spelling or ordinary wormhole support mismatch")
	}
	if required, err := industryfac.ServiceRequiresSovereigntyUpgrade(ctx, tx, 35877); err != nil || !required {
		t.Fatalf("real supercapital sovereignty requirement = %v, %v", required, err)
	}
	if required, err := industryfac.ServiceRequiresSovereigntyUpgrade(ctx, tx, 35881); err != nil || required {
		t.Fatalf("real capital shipyard sovereignty requirement = %v, %v", required, err)
	}
}
