package app

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/industryrules"
)

// The fixture below is deliberately local to this file. It mirrors the
// relevant rows of the imported Tranquility SDE (build 3857798, import 29)
// for Step 2 of worklogs/Epic 5/Plan.md: the L-set reactor rig 46496 has
// separate hybrid (16), biochemical (17) and composite (18) material/time
// targets; Tatara is rig size 3 and has a 0.75 reaction time multiplier;
// reactor services 45537/45538/45539 map to lines 182/183/184. It does not
// read a local database, call ESI, or depend on shared test fixtures.
const (
	lset46496NullSystem  int64 = 30004759 // 1DQ1-A, security -0.385782
	lset46496LowSystem   int64 = 30002813 // Tama, security 0.282556
	lset46496HighSystem  int64 = 30000142 // Jita, security 0.945913
	lset46496Tatara      int64 = 35836
	lset46496Athanor     int64 = 35835
	lset46496Rig         int64 = 46496
	lset46496Composite   int64 = 45537 // line 182: groups 428, 429, 4932
	lset46496Hybrid      int64 = 45538 // line 183: group 974
	lset46496Biochemical int64 = 45539 // line 184: groups 712, 4096
)

func seedIndustryLSetReactor46496SDE(t *testing.T, app *Application) {
	t.Helper()
	_, err := app.pool.Exec(context.Background(), `
		INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1406,'Refinery',65),
		(1939,'Structure Reactor Rig L - Efficiency',66),
		(1322,'Structure Resource Processing Service Module',66),
		(428,'Intermediate Materials',4),
		(429,'Composite',4),
		(4932,'Unrefined Mineral',4),
		(974,'Hybrid Polymers',4),
		(712,'Biochemical Material',4),
		(4096,'Molecular-Forged Materials',4);

		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35835,'Athanor',1406,1),
		(35836,'Tatara',1406,1),
		(46496,'Standup L-Set Reactor Efficiency I',1939,1),
		(45537,'Standup Composite Reactor I',1322,1),
		(45538,'Standup Hybrid Reactor I',1322,1),
		(45539,'Standup Biochemical Reactor I',1322,1),
		(16654,'Titanium Chromide',428,1),
		(16672,'Tungsten Carbide',429,1),
		(90283,'Unrefined Tritanium',4932,1),
		(30303,'Fulleroferrocene',974,1),
		(25237,'Pure Standard Blue Pill Booster',712,1),
		(57458,'Meta-Operant Neurolink Enhancer',4096,1);

		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		(11,'powerOutput',0),
		(30,'power',0),
		(48,'cpuOutput',0),
		(50,'cpu',0),
		(1132,'upgradeCapacity',0),
		(1137,'rigSlots',0),
		(1153,'upgradeCost',0),
		(1298,'canFitShipGroup01',0),
		(1300,'canFitShipGroup03',0),
		(1544,'maxGroupFitted',0),
		(1547,'rigSize',0),
		(1970,'disallowInHighSec',0),
		(2056,'serviceSlots',0),
		(2355,'hiSecModifier',1),
		(2356,'lowSecModifier',1),
		(2357,'nullSecModifier',1),
		(2358,'securityModifier',0),
		(2431,'maxTypeFitted',0),
		(2581,'onlineMaxSecurityClass',2),
		(2713,'RefRigTimeBonus',0),
		(2714,'RefRigMatBonus',0),
		(2715,'reactionHybTimeMultiplier',1),
		(2716,'reactionHybMatMultiplier',1),
		(2717,'reactionCompTimeMultiplier',1),
		(2718,'reactionCompMatMultiplier',1),
		(2719,'reactionBioTimeMultiplier',1),
		(2720,'reactionBioMatMultiplier',1),
		(2721,'strReactionTimeMultiplier',1);

		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35836,11,2200000),
		(35836,48,29000),
		(35836,1132,400),
		(35836,1137,3),
		(35836,1547,3),
		(35836,2056,5),
		(35836,2721,0.75),
		(35835,11,900000),
		(35835,48,14000),
		(35835,1132,400),
		(35835,1137,3),
		(35835,1547,2),
		(35835,2056,3),
		(46496,1153,100),
		(46496,1300,1406),
		(46496,1544,1),
		(46496,1547,3),
		(46496,1970,1),
		(46496,2356,1),
		(46496,2357,1.1),
		(46496,2358,1),
		(46496,2713,-20),
		(46496,2714,-2),
		(45537,30,40000),(45537,50,200),(45537,1298,1406),(45537,1970,1),(45537,2431,1),(45537,2581,1),
		(45538,30,40000),(45538,50,200),(45538,1298,1406),(45538,1970,1),(45538,2431,1),(45538,2581,1),
		(45539,30,40000),(45539,50,200),(45539,1298,1406),(45539,1970,1),(45539,2431,1),(45539,2581,1);

		INSERT INTO sde_type_effects(type_id,effect_id) VALUES
		(46496,2663),
		(46496,6969),(46496,6970),
		(46496,6971),(46496,6973),
		(46496,6974),(46496,6975),
		(46496,6976),
		(45537,6306),(45538,6306),(45539,6306);

		INSERT INTO sde_effects(effect_id,name) VALUES
		(2663,'rigSlot'),
		(6969,'rigReactionHybTimeBonus'),
		(6970,'rigReactionHybMatBonus'),
		(6971,'rigReactionCompTimeBonus'),
		(6973,'rigReactionCompMatBonus'),
		(6974,'rigReactionBioTimeBonus'),
		(6975,'rigReactionBioMatBonus'),
		(6976,'structureReactionRigSecurityModification'),
		(6306,'serviceSlot');

		INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
		(6969,'structureID','ItemModifier',2715,2713,6),
		(6970,'structureID','ItemModifier',2716,2714,6),
		(6971,'structureID','ItemModifier',2717,2713,6),
		(6973,'structureID','ItemModifier',2718,2714,6),
		(6974,'structureID','ItemModifier',2719,2713,6),
		(6975,'structureID','ItemModifier',2720,2714,6),
		(6976,'itemID','ItemModifier',2713,2358,4),
		(6976,'itemID','ItemModifier',2714,2358,4);

		INSERT INTO sde_industry_filters(filter_id,name) VALUES
		(16,'Hybrid Reactions'),
		(17,'Biochemical Reactions'),
		(18,'Composite Reactions');

		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
		(16,'group',974),
		(17,'group',712),
		(17,'group',4096),
		(18,'group',428),
		(18,'group',429),
		(18,'group',4932);

		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
		(46496,'reaction','material',2716,16),
		(46496,'reaction','material',2718,18),
		(46496,'reaction','material',2720,17),
		(46496,'reaction','time',2715,16),
		(46496,'reaction','time',2717,18),
		(46496,'reaction','time',2719,17);

		INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time,base_cost) VALUES
		(182,9,'Standup Composite Reactor',1,1,1),
		(183,9,'Standup Polymer Reactor',1,1,1),
		(184,9,'Standup Biochemical Reactor',1,1,1);

		INSERT INTO sde_industry_line_details(line_id,member_kind,member_id,material_multiplier,time_multiplier,cost_multiplier) VALUES
		(182,'group',428,1,1,1),
		(182,'group',429,1,1,1),
		(182,'group',4932,1,1,1),
		(183,'group',974,1,1,1),
		(184,'group',712,1,1,1),
		(184,'group',4096,1,1,1);

		INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES
		(45537,182),
		(45538,183),
		(45539,184);

		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
		(30004759,'1DQ1-A',10000060,-0.385782),
		(30002813,'Tama',10000033,0.282556),
		(30000142,'Jita',10000002,0.945913)`)
	if err != nil {
		t.Fatalf("seed L-set 46496 SDE fixture: %v", err)
	}
}

func lset46496InsertFacility(t *testing.T, app *Application, userID int64, name string, systemID, hullID int64) int64 {
	t.Helper()
	var id int64
	if err := app.pool.QueryRow(context.Background(), `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity) VALUES($1,$2,$3,$4,'reaction') RETURNING id`,
		userID, name, systemID, hullID).Scan(&id); err != nil {
		t.Fatalf("insert L-set 46496 facility %q: %v", name, err)
	}
	return id
}

func lset46496ConfigureFacility(t *testing.T, app *Application, userID, facilityID int64, rigs []industryfac.FittedRig, services []int64) {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if rigs != nil {
		if err := industryfac.SaveExactRigFit(ctx, tx, userID, facilityID, rigs); err != nil {
			t.Fatalf("SaveExactRigFit(facility=%d): %v", facilityID, err)
		}
	}
	if services != nil {
		if err := industryfac.SaveAssumedServices(ctx, tx, userID, facilityID, services); err != nil {
			t.Fatalf("SaveAssumedServices(facility=%d, services=%v): %v", facilityID, services, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func lset46496Resolve(t *testing.T, app *Application, userID, facilityID, productID int64) industryfac.ExactFactors {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	got, err := industryfac.ResolveEligibleExact(ctx, tx, userID, facilityID, productID, "reaction")
	if err != nil {
		t.Fatalf("ResolveEligibleExact(facility=%d product=%d): %v", facilityID, productID, err)
	}
	return got
}

func lset46496AssertFactors(t *testing.T, label string, got industryfac.ExactFactors, want industryrules.Factors, wantBand string) {
	t.Helper()
	const eps = 1e-9
	if math.Abs(got.Factors.Material-want.Material) > eps ||
		math.Abs(got.Factors.Time-want.Time) > eps ||
		math.Abs(got.Factors.Cost-want.Cost) > eps ||
		got.Band != wantBand {
		t.Fatalf("%s: got material=%.12g time=%.12g cost=%.12g band=%q, want material=%.12g time=%.12g cost=%.12g band=%q",
			label, got.Factors.Material, got.Factors.Time, got.Factors.Cost, got.Band,
			want.Material, want.Time, want.Cost, wantBand)
	}
}

func TestIndustryLSetReactor46496ProductFactors(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedIndustryLSetReactor46496SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Null-sec Tatara, rig 46496 (-20% time, -2% material, null modifier 1.1)
	// and Tatara hull time 0.75:
	//   material = 1 + (-2 * 1.1 / 100) = 0.978
	//   time     = 0.75 * (1 + (-20 * 1.1 / 100)) = 0.585
	// cost has no modifier (1). Applying security twice would give 0.9758
	// and 0.5685; the exact expected values below catch that stacking.
	wantNull := industryrules.Factors{Material: 0.978, Time: 0.585, Cost: 1}
	// Low-sec uses attribute 2356 = 1 instead of null's 2357 = 1.1:
	//   material = 0.98, time = 0.75 * 0.8 = 0.6.
	wantLow := industryrules.Factors{Material: 0.98, Time: 0.6, Cost: 1}

	nullComposite := lset46496InsertFacility(t, app, user.ID, "L-Set Null Composite Tatara", lset46496NullSystem, lset46496Tatara)
	nullHybrid := lset46496InsertFacility(t, app, user.ID, "L-Set Null Hybrid Tatara", lset46496NullSystem, lset46496Tatara)
	nullBiochemical := lset46496InsertFacility(t, app, user.ID, "L-Set Null Biochemical Tatara", lset46496NullSystem, lset46496Tatara)
	rig := []industryfac.FittedRig{{Slot: 0, TypeID: lset46496Rig}}
	lset46496ConfigureFacility(t, app, user.ID, nullComposite, rig, []int64{lset46496Composite})
	lset46496ConfigureFacility(t, app, user.ID, nullHybrid, rig, []int64{lset46496Hybrid})
	lset46496ConfigureFacility(t, app, user.ID, nullBiochemical, rig, []int64{lset46496Biochemical})

	for _, tc := range []struct {
		name       string
		facilityID int64
		productID  int64
	}{
		{"composite group 428 Titanium Chromide", nullComposite, 16654},
		{"composite group 429 Tungsten Carbide", nullComposite, 16672},
		{"composite group 4932 Unrefined Tritanium", nullComposite, 90283},
		{"hybrid group 974 Fulleroferrocene", nullHybrid, 30303},
		{"biochemical group 712 Pure Standard Blue Pill Booster", nullBiochemical, 25237},
		{"biochemical group 4096 Meta-Operant Neurolink Enhancer", nullBiochemical, 57458},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := lset46496Resolve(t, app, user.ID, tc.facilityID, tc.productID)
			lset46496AssertFactors(t, tc.name, got, wantNull, "null")
		})
	}

	lowTatara := lset46496InsertFacility(t, app, user.ID, "L-Set Lowsec Composite Tatara", lset46496LowSystem, lset46496Tatara)
	lset46496ConfigureFacility(t, app, user.ID, lowTatara, rig, []int64{lset46496Composite})
	gotLow := lset46496Resolve(t, app, user.ID, lowTatara, 16672)
	lset46496AssertFactors(t, "lowsec composite Tungsten Carbide", gotLow, wantLow, "low")
}

func TestIndustryLSetReactor46496Validation(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedIndustryLSetReactor46496SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rig := []industryfac.FittedRig{{Slot: 0, TypeID: lset46496Rig}}

	// L-set 46496 is rigSize 3; Athanor is rigSize 2. The exact fit must be
	// rejected without writing slots or switching the facility to exact mode.
	athanor := lset46496InsertFacility(t, app, user.ID, "L-Set Invalid Athanor", lset46496NullSystem, lset46496Athanor)
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = industryfac.SaveExactRigFit(ctx, tx, user.ID, athanor, rig)
	_ = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("SaveExactRigFit accepted rigSize-3 46496 on rigSize-2 Athanor")
	}
	var athanorRigs int
	var athanorMode string
	if err := app.pool.QueryRow(ctx, `SELECT f.rig_fit_mode,
		(SELECT count(*) FROM industry_facility_rigs r WHERE r.facility_id=f.id)
		FROM user_industry_facilities f WHERE f.id=$1`, athanor).Scan(&athanorMode, &athanorRigs); err != nil {
		t.Fatal(err)
	}
	if athanorMode != "legacy" || athanorRigs != 0 {
		t.Fatalf("invalid Athanor fit mutated facility: mode=%q rigs=%d", athanorMode, athanorRigs)
	}

	// Unique group limit 1544 = 1 and Tatara's three slots must reject a
	// duplicate rig and an out-of-range slot as well.
	for _, tc := range []struct {
		name string
		rigs []industryfac.FittedRig
	}{
		{"duplicate group", []industryfac.FittedRig{{Slot: 0, TypeID: lset46496Rig}, {Slot: 1, TypeID: lset46496Rig}}},
		{"fourth slot", []industryfac.FittedRig{{Slot: 3, TypeID: lset46496Rig}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facility := lset46496InsertFacility(t, app, user.ID, "L-Set Reject "+tc.name, lset46496NullSystem, lset46496Tatara)
			tx, err := app.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx) //nolint:errcheck
			if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, facility, tc.rigs); err == nil {
				t.Fatalf("SaveExactRigFit accepted invalid Tatara fit: %+v", tc.rigs)
			}
		})
	}

	// A valid L-set fit plus the composite service resolves composite product,
	// but the same saved service is unsupported for a hybrid product.
	tatara := lset46496InsertFacility(t, app, user.ID, "L-Set Null Composite Only Tatara", lset46496NullSystem, lset46496Tatara)
	lset46496ConfigureFacility(t, app, user.ID, tatara, rig, []int64{lset46496Composite})
	tx, err = app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = industryfac.ResolveEligibleExact(ctx, tx, user.ID, tatara, 30303, "reaction")
	_ = tx.Rollback(ctx)
	var eligibilityErr *industryfac.FacilityEligibilityError
	if err == nil || !errors.As(err, &eligibilityErr) ||
		!strings.Contains(eligibilityErr.Reason, "no assumed service supports product") {
		t.Fatalf("composite-only service accepted hybrid product: %v", err)
	}

	// A facility with no assumed service is not silently treated as having one.
	noService := lset46496InsertFacility(t, app, user.ID, "L-Set Null No Service Tatara", lset46496NullSystem, lset46496Tatara)
	lset46496ConfigureFacility(t, app, user.ID, noService, rig, nil)
	tx, err = app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = industryfac.ResolveEligibleExact(ctx, tx, user.ID, noService, 16672, "reaction")
	_ = tx.Rollback(ctx)
	if err == nil || !errors.As(err, &eligibilityErr) ||
		!strings.Contains(eligibilityErr.Reason, "service assumptions unavailable") {
		t.Fatalf("missing assumed service was accepted: %v", err)
	}

	// The service limit maxTypeFitted = 1 rejects duplicating a service type.
	tx, err = app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = industryfac.SaveAssumedServices(ctx, tx, user.ID, tatara, []int64{lset46496Composite, lset46496Composite})
	_ = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("SaveAssumedServices accepted duplicate service type beyond maxTypeFitted=1")
	}

	// Reactor service 45537 has disallowInHighSec and onlineMaxSecurityClass=1,
	// so it cannot be assumed at a high-sec Tatara.
	highTatara := lset46496InsertFacility(t, app, user.ID, "L-Set Highsec Tatara", lset46496HighSystem, lset46496Tatara)
	tx, err = app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = industryfac.SaveAssumedServices(ctx, tx, user.ID, highTatara, []int64{lset46496Composite})
	_ = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("SaveAssumedServices accepted high-sec reactor service 45537")
	}
}
