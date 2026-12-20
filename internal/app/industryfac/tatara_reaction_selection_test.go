package industryfac

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Actual SDE values read from the local isolated stack for the saved Tatara
// reaction fit: hull 35836, rigs 46496 (Reactor Efficiency I) and 46640
// (Reprocessing Monitor II), services 45537/45538/45539, and reaction product
// 16673 (Composite, group 429). The reprocessing rig has valid fitting facts
// and non-industry effects but no sde_industry_modifiers rows, so it must be
// neutral rather than failing the whole exact fit.
const tataraReactionSDE = `
INSERT INTO sde_categories(category_id,name) VALUES (4,'Material'),(6,'Ship'),(65,'Structure'),(66,'Structure Module');
INSERT INTO sde_groups(group_id,name,category_id) VALUES
 (1406,'Refinery',65),(1322,'Structure Resource Processing Service Module',66),
 (1939,'Structure Reactor Rig L - Efficiency',66),(1944,'Structure Resource Rig L - Reprocessing',66),
 (428,'Intermediate Materials',4),(429,'Composite',4),(4932,'Unrefined Mineral',4),
 (974,'Hybrid Polymers',4),(712,'Biochemical Material',4),(4096,'Molecular-Forged Materials',4),
 (25,'Frigate',6);
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (35836,'Tatara',1406,1),
 (45537,'Standup Composite Reactor I',1322,1),(45538,'Standup Hybrid Reactor I',1322,1),(45539,'Standup Biochemical Reactor I',1322,1),
 (46496,'Standup L-Set Reactor Efficiency I',1939,1),(46640,'Standup L-Set Reprocessing Monitor II',1944,1),
 (16673,'Fernite Carbide',429,1),(16656,'Fernite Alloy',428,1),(587,'Rifter',25,1),
 (920399,'Fixture Missing Industry Modifier Rig',1944,1);
INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
 (11,'powerOutput',0),(30,'power',0),(48,'cpuOutput',0),(50,'cpu',0),
 (1074,'disallowInEmpireSpace',0),(1132,'upgradeCapacity',0),(1137,'rigSlots',0),
 (1153,'upgradeCost',0),(1298,'canFitShipGroup01',0),(1299,'canFitShipGroup02',0),(1300,'canFitShipGroup03',0),
 (1544,'maxGroupFitted',0),(1547,'rigSize',0),(1970,'disallowInHighSec',0),(2056,'serviceSlots',0),
 (2355,'hiSecModifier',1),(2356,'lowSecModifier',1),(2357,'nullSecModifier',1),(2358,'securityModifier',1),
 (2431,'maxTypeFitted',0),(2581,'onlineMaxSecurityClass',2),
 (1595,'requiresIHubUpgrade',0),(5688,'requiresSovHubUpgrade',0),
 (717,'refiningYieldMultiplier',0),
 (2713,'RefRigTimeBonus',0),(2714,'RefRigMatBonus',0),
 (2715,'reactionHybTimeMultiplier',1),(2716,'reactionHybMatMultiplier',1),
 (2717,'reactionCompTimeMultiplier',1),(2718,'reactionCompMatMultiplier',1),
 (2719,'reactionBioTimeMultiplier',1),(2720,'reactionBioMatMultiplier',1),
 (2721,'strReactionTimeMultiplier',1),
 (2444,'asteroidOreYield',0),(2445,'moonOreYield',0),(2448,'iceYield',0);
INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
 (35836,11,2200000),(35836,48,29000),(35836,1132,400),(35836,1137,3),(35836,1547,3),(35836,2056,5),(35836,2721,0.75),
 (46496,1547,3),(46496,1153,100),(46496,1544,1),(46496,1300,1406),(46496,1970,1),
 (46496,2356,1),(46496,2357,1.1),(46496,2358,1),(46496,2713,-20),(46496,2714,-2),
 (46640,1547,3),(46640,1153,150),(46640,1544,1),(46640,1298,1657),(46640,1299,1404),(46640,1300,1406),
 (46640,2355,1),(46640,2356,1.06),(46640,2357,1.12),(46640,2358,1),(46640,717,0.53),
 (45537,30,40000),(45537,50,200),(45537,1298,1406),(45537,1970,1),(45537,2431,1),(45537,2581,1),
 (45538,30,40000),(45538,50,200),(45538,1298,1406),(45538,1970,1),(45538,2431,1),(45538,2581,1),
 (45539,30,40000),(45539,50,200),(45539,1298,1406),(45539,1970,1),(45539,2431,1),(45539,2581,1),
 (920399,1547,3),(920399,1153,100),(920399,1544,1),(920399,1300,1406),(920399,2357,1.1);
INSERT INTO sde_effects(effect_id,name) VALUES
 (2663,'rigSlot'),(6306,'serviceSlot'),
 (6673,'structureReprocessingRigSecurityModification'),(6674,'structureRigAsteroidOreYield'),
 (6675,'structureRigMoonOreYield'),(6678,'structureRigIceYield'),
 (6969,'rigReactionHybTimeBonus'),(6970,'rigReactionHybMatBonus'),
 (6971,'rigReactionCompTimeBonus'),(6973,'rigReactionCompMatBonus'),
 (6974,'rigReactionBioTimeBonus'),(6975,'rigReactionBioMatBonus'),
 (6976,'structureReactionRigSecurityModification');
INSERT INTO sde_type_effects(type_id,effect_id) VALUES
 (46496,2663),(46496,6969),(46496,6970),(46496,6971),(46496,6973),(46496,6974),(46496,6975),(46496,6976),
 (46640,2663),(46640,6673),(46640,6674),(46640,6675),(46640,6678),
 (45537,6306),(45538,6306),(45539,6306),(920399,2663);
INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
 (6969,'structureID','ItemModifier',2715,2713,6),(6970,'structureID','ItemModifier',2716,2714,6),
 (6971,'structureID','ItemModifier',2717,2713,6),(6973,'structureID','ItemModifier',2718,2714,6),
 (6974,'structureID','ItemModifier',2719,2713,6),(6975,'structureID','ItemModifier',2720,2714,6),
 (6976,'itemID','ItemModifier',2713,2358,4),(6976,'itemID','ItemModifier',2714,2358,4),
 (6673,'itemID','ItemModifier',717,2358,4),
 (6674,'structureID','LocationGroupModifier',2444,717,-1),
 (6675,'structureID','LocationGroupModifier',2445,717,-1),
 (6678,'structureID','LocationGroupModifier',2448,717,-1);
INSERT INTO sde_industry_filters(filter_id,name) VALUES
 (16,'Hybrid Reactions'),(17,'Biochemical Reactions'),(18,'Composite Reactions');
INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
 (16,'group',974),(17,'group',712),(17,'group',4096),(18,'group',428),(18,'group',429),(18,'group',4932);
INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
 (46496,'reaction','material',2716,16),(46496,'reaction','material',2718,18),(46496,'reaction','material',2720,17),
 (46496,'reaction','time',2715,16),(46496,'reaction','time',2717,18),(46496,'reaction','time',2719,17);
INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time) VALUES
 (182,9,'Standup Composite Reactor',1,1),(183,9,'Standup Polymer Reactor',1,1),(184,9,'Standup Biochemical Reactor',1,1);
INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES
 (45537,182),(45538,183),(45539,184);
INSERT INTO sde_industry_line_details(line_id,member_kind,member_id) VALUES
 (182,'group',428),(182,'group',429),(182,'group',4932),
 (183,'group',974),(184,'group',712),(184,'group',4096);
INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
 (30004014,'Nullsec Reaction System',10000002,-0.019444);
`

func tataraReactionTestDB(t *testing.T) (*pgxpool.Pool, pgx.Tx) {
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
	if _, err := seed.Exec(ctx, tataraReactionSDE); err != nil {
		t.Fatalf("seed Tatara reaction SDE: %v", err)
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	return pool, tx
}

func insertTataraFacility(t *testing.T, pool *pgxpool.Pool, userID int64, services []int64) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity,is_default,eligible_for_auto)
		VALUES($1,'Tatara',$2,$3,'reaction',false,true) RETURNING id`,
		userID, 30004014, 35836).Scan(&id); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := SaveExactRigFit(ctx, tx, userID, id, []FittedRig{{Slot: 0, TypeID: 46496}, {Slot: 1, TypeID: 46640}}); err != nil {
		t.Fatalf("save exact reaction rigs: %v", err)
	}
	if err := SaveAssumedServices(ctx, tx, userID, id, services); err != nil {
		t.Fatalf("save assumed reaction services: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func nearlyEqual(got, want float64) bool {
	return math.Abs(got-want) < 1e-9
}

func TestSavedTataraReactionWithReprocessingRigAutoSelects(t *testing.T) {
	ctx := context.Background()
	pool, tx := tataraReactionTestDB(t)
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	facilityID := insertTataraFacility(t, pool, userID, []int64{45539, 45537, 45538})

	mods, err := RigCatalog(ctx, tx, []int64{46496, 46640}, "null")
	if err != nil {
		t.Fatalf("RigCatalog with reprocessing rig: %v", err)
	}
	if len(mods) != 6 {
		t.Fatalf("RigCatalog modifiers = %d (%+v), want 6 from reactor rig only", len(mods), mods)
	}
	for _, mod := range mods {
		if mod.RigID != 46496 || mod.Activity != "reaction" {
			t.Fatalf("unexpected modifier from non-reactor rig: %+v", mod)
		}
	}
	if _, err := RigCatalog(ctx, tx, []int64{46496, 920399}, "null"); err == nil || !strings.Contains(err.Error(), "no SDE modifier sources") {
		t.Fatalf("rig with missing industry modifier data err = %v, want fail closed", err)
	}

	for _, productID := range []int64{16673, 16656} {
		sel, err := SelectSavedFacility(ctx, tx, FacilitySelectionRequest{
			UserID:    userID,
			Activity:  "reaction",
			ProductID: productID,
		})
		if err != nil {
			t.Fatalf("product %d automatic selection: %v", productID, err)
		}
		if sel.Status != FacilitySelected || sel.Source != FacilitySourceAutomatic ||
			sel.FacilityID != facilityID || sel.Band != "null" ||
			!nearlyEqual(sel.Factors.Material, 0.978) || !nearlyEqual(sel.Factors.Time, 0.585) ||
			!nearlyEqual(sel.Factors.Cost, 1) ||
			sel.ServiceID != 45537 || len(sel.MatchingLineIDs) != 1 || sel.MatchingLineIDs[0] != 182 {
			t.Fatalf("product %d selection = %+v, want automatic Tatara with material 0.978 time 0.585 cost 1", productID, sel)
		}
		if !strings.Contains(sel.Explanation.Text, "Reactor Efficiency I") ||
			!strings.Contains(sel.Explanation.Text, "applies: material,time") ||
			!strings.Contains(sel.Explanation.Text, "Reprocessing Monitor II") ||
			!strings.Contains(sel.Explanation.Text, "does not apply") ||
			!strings.Contains(sel.Explanation.Text, "Standup Composite Reactor I") {
			t.Fatalf("product %d explanation missing rig/service evidence: %s", productID, sel.Explanation.Text)
		}
		exact, err := ResolveEligibleExact(ctx, tx, userID, facilityID, productID, "reaction")
		if err != nil {
			t.Fatalf("product %d ResolveEligibleExact: %v", productID, err)
		}
		if exact.Band != "null" || !nearlyEqual(exact.Factors.Material, 0.978) ||
			!nearlyEqual(exact.Factors.Time, 0.585) || !nearlyEqual(exact.Factors.Cost, 1) {
			t.Fatalf("product %d exact factors = %+v", productID, exact)
		}
	}

	// A genuinely wrong activity or service must still be rejected.
	if _, err := SelectSavedFacility(ctx, tx, FacilitySelectionRequest{
		UserID: userID, Activity: "manufacturing", ProductID: 16673, ExplicitFacilityID: facilityID,
	}); err == nil {
		t.Fatal("reaction Tatara accepted for manufacturing")
	} else {
		var review *ReviewRequiredError
		if !errors.As(err, &review) || !strings.Contains(review.Reason, `saved activity "reaction"`) {
			t.Fatalf("wrong activity error = %v, want review with activity mismatch", err)
		}
	}
	var otherUser int64
	if err := pool.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&otherUser); err != nil {
		t.Fatal(err)
	}
	noComposite := insertTataraFacility(t, pool, otherUser, []int64{45538, 45539})
	if _, err := SelectSavedFacility(ctx, tx, FacilitySelectionRequest{
		UserID: otherUser, Activity: "reaction", ProductID: 16673, ExplicitFacilityID: noComposite,
	}); err == nil {
		t.Fatal("Tatara without Composite Reactor accepted for a composite product")
	} else {
		var review *ReviewRequiredError
		if !errors.As(err, &review) || !strings.Contains(review.Reason, "no assumed service supports product") {
			t.Fatalf("wrong service error = %v, want review with service mismatch", err)
		}
	}
}

func TestKnownNonIndustryRigClassificationRequiresRealData(t *testing.T) {
	ctx := context.Background()
	pool, tx := tataraReactionTestDB(t)

	// Actual dogma attributes for both real rigs: the reactor rig's reaction
	// effects modify 2715-2720 from 2713/2714, while the reprocessing rig's
	// yield effects modify 2444/2445/2448 from 717. Keeping these rows in the
	// fixture is what lets a known non-industry rig be classified positively.
	for _, tc := range []struct {
		name                        string
		effectName                  string
		modifiedAttr, modifyingAttr int64
		want                        int
	}{
		{"reactor composite material", "rigReactionCompMatBonus", 2718, 2714, 1},
		{"reprocessing asteroid yield", "structureRigAsteroidOreYield", 2444, 717, 1},
	} {
		var got int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM sde_effect_modifiers em
			JOIN sde_effects ef ON ef.effect_id=em.effect_id
			WHERE ef.name=$1 AND em.modified_attr=$2 AND em.modifying_attr=$3`,
			tc.effectName, tc.modifiedAttr, tc.modifyingAttr).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("%s dogma modifier count = %d, want %d", tc.name, got, tc.want)
		}
	}

	labels, err := RigFamilyLabels(ctx, tx, []int64{46496, 46640, 920399})
	if err != nil {
		t.Fatal(err)
	}
	if labels[46496] != "Hybrid Reactions, Biochemical Reactions, Composite Reactions" ||
		labels[46640] != RigNoBonusLabel || labels[920399] != RigNoModifierDataLabel {
		t.Fatalf("RigFamilyLabels = %+v, want reactor families, neutral label, and unknown label", labels)
	}

	// Dropping 46496's industry modifier rows must not turn the reactor rig
	// into a neutral non-industry rig, even with all of its reaction dogma
	// effects still present.
	badTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badTx.Exec(ctx, `DELETE FROM sde_industry_modifiers WHERE type_id=46496`); err != nil {
		t.Fatal(err)
	}
	if _, err := RigCatalog(ctx, badTx, []int64{46496, 46640}, "null"); err == nil || !strings.Contains(err.Error(), "rig 46496") {
		t.Fatalf("dropped reactor metadata err = %v, want fail closed for 46496", err)
	}
	if labels, err := RigFamilyLabels(ctx, badTx, []int64{46496, 46640}); err != nil ||
		labels[46496] != RigNoModifierDataLabel || labels[46640] != RigNoBonusLabel {
		t.Fatalf("dropped reactor metadata labels = %+v, %v", labels, err)
	}
	if err := badTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	// An entirely empty sde_industry_modifiers table also cannot make 46496
	// neutral; only the positively known non-industry rig remains usable.
	emptyTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := emptyTx.Exec(ctx, `DELETE FROM sde_industry_modifiers`); err != nil {
		t.Fatal(err)
	}
	if _, err := RigCatalog(ctx, emptyTx, []int64{46496, 46640}, "null"); err == nil || !strings.Contains(err.Error(), "rig 46496") {
		t.Fatalf("empty industry modifier table err = %v, want fail closed for 46496", err)
	}
	if mods, err := RigCatalog(ctx, emptyTx, []int64{46640}, "null"); err != nil || len(mods) != 0 {
		t.Fatalf("empty industry modifier table neutral rig = %+v, %v; want no modifiers", mods, err)
	}
	if err := emptyTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	// Absent sde_effect_modifiers data prevents a known non-industry rig from
	// being proven neutral; it falls back to the existing unknown label and
	// fails closed in RigCatalog.
	missingTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := missingTx.Exec(ctx, `DELETE FROM sde_effect_modifiers WHERE effect_id IN (6673,6674,6675,6678)`); err != nil {
		t.Fatal(err)
	}
	if _, err := RigCatalog(ctx, missingTx, []int64{46640}, "null"); err == nil || !strings.Contains(err.Error(), "rig 46640") {
		t.Fatalf("missing dogma modifier facts err = %v, want fail closed for 46640", err)
	}
	if labels, err := RigFamilyLabels(ctx, missingTx, []int64{46640}); err != nil || labels[46640] != RigNoModifierDataLabel {
		t.Fatalf("missing dogma modifier facts labels = %+v, %v", labels, err)
	}
	if err := missingTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	// Dropping the reactor rig's own effect modifiers while leaving its
	// industry modifier rows keeps it fail-closed too.
	noFactsTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noFactsTx.Exec(ctx, `DELETE FROM sde_effect_modifiers WHERE effect_id IN (6969,6970,6971,6973,6974,6975,6976)`); err != nil {
		t.Fatal(err)
	}
	if _, err := RigCatalog(ctx, noFactsTx, []int64{46496}, "null"); err == nil {
		t.Fatal("reactor rig without dogma modifier facts was accepted")
	}
	if err := noFactsTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
}
