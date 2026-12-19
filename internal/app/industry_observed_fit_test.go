package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

// seedObservedExactSDE loads the SDE facts used by the exact saved and observed
// factor fixtures: a high-sec Raitaru, an Athanor (size 2, fits M-Set rig
// 46486) and a Tatara (size 3, fits L-Set rig 46496), matching and
// non-matching ship rigs, the reverse-hull rig and a composite reactor rig.
func seedObservedExactSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	_, err := app.pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1404,'Engineering Complex',65),(1406,'Refinery',65),
		(1824,'Structure Engineering Rig M - Basic Small Ship ME',66),
		(1830,'Structure Engineering Rig M - Advanced Small Ship ME',66),
		(1934,'Structure Composite Reactor Rig M - ME',66),(1939,'Structure Reactor Rig L - Efficiency',66),
		(428,'Intermediate Materials',4),(429,'Composite',4),(4932,'Unrefined Mineral',4),
		(974,'Hybrid Polymers',4),(712,'Biochemical Material',4),(4096,'Molecular-Forged Materials',4),
		(25,'Frigate',6),(324,'Assault Frigate',6);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(35826,'Azbel',1404,1),(35827,'Sotiyo',1404,1),
		(35835,'Athanor',1406,1),(35836,'Tatara',1406,1),
		(37154,'Standup M-Set Basic Small Ship Manufacturing Material Efficiency I',1824,1),
		(37155,'Standup M-Set Basic Small Ship Manufacturing Material Efficiency II',1824,1),
		(43855,'Standup M-Set Advanced Small Ship Manufacturing Material Efficiency I',1830,1),
		(46486,'Standup M-Set Composite Reactor Material Efficiency I',1934,1),
		(46496,'Standup L-Set Reactor Efficiency I',1939,1),
		(900003,'Composite Product',429,1),(587,'Rifter',25,1),(11400,'Jaguar',324,1);
		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		(1137,'rigSlots',0),(1547,'rigSize',0),(1132,'upgradeCapacity',0),
		(1153,'upgradeCost',0),(1544,'maxGroupFitted',0),(1298,'canFitShipGroup01',0),
		(1299,'canFitShipGroup02',0),(1300,'canFitShipGroup03',0),(1970,'disallowInHighSec',0),
		(2056,'serviceSlots',0),(48,'cpuOutput',0),(11,'powerOutput',0),
		(30,'power',0),(50,'cpu',0),(2431,'maxTypeFitted',0),(2581,'onlineMaxSecurityClass',2),
		(2600,'strEngMatBonus',1),(2601,'strEngCostBonus',1),(2602,'strEngTimeBonus',1),
		(2721,'strReactionTimeMultiplier',1),(2718,'reactionCompMatMultiplier',0),
		(2713,'RefRigTimeBonus',0),(2714,'RefRigMatBonus',0),(2594,'attributeEngRigMatBonus',0),
		(2355,'hiSecModifier',1),(2356,'lowSecModifier',1),(2357,'nullSecModifier',1);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),
		(35825,2600,0.99),(35825,2601,0.97),(35825,2602,0.85),
		(35825,2056,3),(35825,48,12000),(35825,11,800000),
		(35826,1137,3),(35826,1547,3),(35826,1132,400),
		(35826,2600,0.99),(35826,2601,0.96),(35826,2602,0.8),
		(35827,1137,3),(35827,1547,4),(35827,1132,400),(35827,1970,1),
		(35827,2600,0.99),(35827,2601,0.95),(35827,2602,0.7),
		(35835,1137,3),(35835,1547,2),(35835,1132,400),
		(35835,2056,3),(35835,48,14000),(35835,11,900000),
		(35836,1137,3),(35836,1547,3),(35836,1132,400),(35836,2721,0.75),
		(35836,2056,5),(35836,48,29000),(35836,11,2200000),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),
		(37154,1298,1657),(37154,1299,1404),(37154,1300,1406),
		(37154,2594,-2),(37154,2355,1),(37154,2356,1.9),(37154,2357,2.1),
		(37155,1547,2),(37155,1153,150),(37155,1544,1),
		(37155,1298,1657),(37155,1299,1404),(37155,1300,1406),
		(37155,2594,-2.4),(37155,2355,1),(37155,2356,1.9),(37155,2357,2.1),
		(43855,1547,2),(43855,1153,100),(43855,1544,1),
		(43855,1298,1657),(43855,1299,1404),(43855,1300,1406),
		(43855,2594,-2),(43855,2355,1),(43855,2356,1.9),(43855,2357,2.1),
		(46486,1547,2),(46486,1153,100),(46486,1544,1),(46486,1300,1406),(46486,1970,1),
		(46486,2356,1),(46486,2357,1.1),(46486,2714,-2),
		(46496,1547,3),(46496,1153,100),(46496,1544,1),(46496,1300,1406),(46496,1970,1),
		(46496,2356,1),(46496,2357,1.1),(46496,2713,-20),(46496,2714,-2);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES
		(37154,2663),(37155,2663),(43855,2663),(46486,2663),(46496,2663),
		(37154,6812),(37154,6842),(43855,6818),(43855,6842),
		(46486,6973),(46486,6976),
		(46496,6969),(46496,6970),(46496,6971),(46496,6973),(46496,6974),(46496,6975),(46496,6976);
		INSERT INTO sde_effects(effect_id,name) VALUES
		(2663,'rigSlot'),(6812,'rigSmallshipManufactureMaterialBonus'),
		(6818,'rigAdvSmshipManufactureMaterialBonus'),(6842,'structureEngineeringRigSecurityModification'),
		(6969,'rigReactionHybTimeBonus'),(6970,'rigReactionHybMatBonus'),(6971,'rigReactionCompTimeBonus'),
		(6973,'rigReactionCompMatBonus'),(6974,'rigReactionBioTimeBonus'),(6975,'rigReactionBioMatBonus'),
		(6976,'structureReactionRigSecurityModification');
		INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
		(6812,'structureID','ItemModifier',2544,2594,6),
		(6818,'structureID','ItemModifier',2550,2594,6),
		(6842,'itemID','ItemModifier',2593,2358,4),(6842,'itemID','ItemModifier',2594,2358,4),
		(6842,'itemID','ItemModifier',2595,2358,4),(6842,'itemID','ItemModifier',2653,2358,4),
		(6969,'structureID','ItemModifier',2715,2713,6),
		(6970,'structureID','ItemModifier',2716,2714,6),
		(6971,'structureID','ItemModifier',2717,2713,6),
		(6973,'structureID','ItemModifier',2718,2714,6),
		(6974,'structureID','ItemModifier',2719,2713,6),
		(6975,'structureID','ItemModifier',2720,2714,6),
		(6976,'itemID','ItemModifier',2713,2358,4),(6976,'itemID','ItemModifier',2714,2358,4);
		INSERT INTO sde_industry_filters(filter_id,name) VALUES
		(5,'Small T1 Ships'),(6,'Small T2 Ships'),(16,'Hybrid Reactions'),
		(17,'Biochemical Reactions'),(18,'Composite Reactions');
		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
		(5,'group',25),(6,'group',324),(16,'group',974),(17,'group',712),(17,'group',4096),
		(18,'group',428),(18,'group',429),(18,'group',4932);
		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
		(37154,'manufacturing','material',2544,5),
		(43855,'manufacturing','material',2550,6),
		(46486,'reaction','material',2718,18),
		(46496,'reaction','material',2716,16),(46496,'reaction','material',2720,17),(46496,'reaction','material',2718,18),
		(46496,'reaction','time',2715,16),(46496,'reaction','time',2719,17),(46496,'reaction','time',2717,18);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
		(30000142,'Jita',10000002,0.9),(30004759,'X-7OMU',10000060,-0.4)`)
	if err != nil {
		t.Fatalf("seed observed exact SDE: %v", err)
	}
}

func observedFactorTx(t *testing.T, app *Application) pgx.Tx {
	t.Helper()
	tx, err := app.pool.BeginTx(context.Background(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin observed factor tx: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

// seedObservedPairAt writes a fresh authorized structures+assets pair for one
// corporation at fetchedAt and re-ingests its exact rig slots. Tests use it to
// re-establish observations after the schema's fail-closed cleanup removed
// them on an access/grant/role/membership loss.
func seedObservedPairAt(t *testing.T, app *Application, q *db.Queries, ch db.Character, corpID int64, structures esi.CorpStructures, assets []esi.Asset, fetchedAt time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: corpID, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed corporation mapping: %v", err)
	}
	mapping, err := q.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil {
		t.Fatalf("read corporation mapping: %v", err)
	}
	write := func(kind string, payload any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
			MembershipGeneration: mapping.MembershipGeneration, Kind: kind, Payload: string(raw),
			FetchedAt: fetchedAt, CachedUntil: sql.NullTime{Time: fetchedAt.Add(24 * time.Hour), Valid: true},
		})
		if err != nil || n != 1 {
			t.Fatalf("seed verified %s snapshot at %s: n=%d err=%v", kind, fetchedAt, n, err)
		}
		if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
			CharacterID: ch.CharacterID, CorporationID: corpID,
			MembershipGeneration: mapping.MembershipGeneration, Kind: kind,
			Allowed: true, CheckedAt: fetchedAt,
		}); err != nil {
			t.Fatalf("seed snapshot access: %v", err)
		}
	}
	write(esi.SnapCorpStructures, structures)
	write(esi.SnapCorpAssets, assets)
	app.storeCorpIndustryRigs(ctx, ch, corpID)
}

func TestObservedExactManufacturingUsesSnapshotNotUserFacility(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	const (
		raitaru = int64(1035000000501)
		reverse = int64(1035000000502)
	)
	future := time.Now().UTC().Add(24 * time.Hour)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "High Raitaru"},
		{StructureID: reverse, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "Reverse Raitaru"},
	}, future)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 2, TypeID: 43855, LocationID: reverse, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)

	// A user-defined facility mapped to the same structure ID lives in a
	// different system and has a different saved exact rig. Observed reads and
	// factors must ignore it and never mutate it.
	var facilityID int64
	if err := conn.QueryRowContext(ctx, `INSERT INTO user_industry_facilities
		(user_id, name, structure_id, system_id, hull_type_id, activity)
		VALUES ($1, 'Mapped Raitaru', $2, 30004759, 35825, 'manufacturing') RETURNING id`,
		user.ID, raitaru).Scan(&facilityID); err != nil {
		t.Fatalf("seed user facility: %v", err)
	}
	txWrite, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveExactRigFit(ctx, txWrite, user.ID, facilityID, []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}); err != nil {
		t.Fatalf("save user exact fit: %v", err)
	}
	if err := txWrite.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	viewer := viewerContext(t, app, user.ID)
	observed := industryfac.ObservedRigSlots(viewer, app, []int64{raitaru, reverse})
	if len(observed) != 2 {
		t.Fatalf("ObservedRigSlots = %+v, want 2 rows", observed)
	}
	for _, slot := range observed {
		if slot.HullTypeID != 35825 || slot.SystemID != 30000142 {
			t.Fatalf("observed slot missing verified snapshot metadata: %+v", slot)
		}
	}

	// Anonymous and foreign viewers get no observed rig slots.
	if got := industryfac.ObservedRigSlots(context.Background(), app, []int64{raitaru}); len(got) != 0 {
		t.Fatalf("anonymous ObservedRigSlots = %+v", got)
	}
	if got := industryfac.ObservedRigSlots(viewerContext(t, app, other.ID), app, []int64{raitaru}); len(got) != 0 {
		t.Fatalf("foreign ObservedRigSlots = %+v", got)
	}

	tx := observedFactorTx(t, app)
	rifter, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, raitaru, 587)
	if err != nil || math.Abs(rifter.Factors.Material-0.9702) > 1e-9 || rifter.Band != "high" {
		t.Fatalf("observed Rifter exact factors %+v: %v", rifter, err)
	}
	jaguar, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, raitaru, 11400)
	if err != nil || math.Abs(jaguar.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("observed Jaguar exact factors %+v: %v", jaguar, err)
	}
	reverseRifter, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, reverse, 587)
	if err != nil || math.Abs(reverseRifter.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("observed reverse-rig Rifter factors %+v: %v", reverseRifter, err)
	}
	reverseJaguar, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, reverse, 11400)
	if err != nil || math.Abs(reverseJaguar.Factors.Material-0.9702) > 1e-9 {
		t.Fatalf("observed reverse-rig Jaguar factors %+v: %v", reverseJaguar, err)
	}
	// The unified resolver reaches the same observed result.
	unified, err := industryfac.ResolveExactFit(ctx, tx, industryfac.ExactFitRequest{
		UserID: user.ID, ObservedStructureID: raitaru, ProductID: 587, Activity: "manufacturing",
	})
	if err != nil || math.Abs(unified.Factors.Material-rifter.Factors.Material) > 1e-12 {
		t.Fatalf("unified observed resolver %+v: %v", unified, err)
	}
	// The same unified resolver still resolves the distinct saved facility
	// from user_industry_facilities/its own exact rigs, not the observation.
	saved, err := industryfac.ResolveExactFit(ctx, tx, industryfac.ExactFitRequest{
		UserID: user.ID, SavedFacilityID: facilityID, ProductID: 587,
	})
	if err != nil || math.Abs(saved.Factors.Material-0.99) > 1e-9 || saved.Band != "null" {
		t.Fatalf("unified saved resolver %+v: %v", saved, err)
	}
	// Foreign viewers cannot resolve observed factors.
	if _, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, other.ID, raitaru, 587); err == nil {
		t.Fatal("foreign user resolved observed exact factors")
	}

	// The saved mapping and its exact fit remain untouched.
	var mode string
	var rigType int64
	if err := conn.QueryRowContext(ctx, `SELECT f.rig_fit_mode,r.rig_type_id
		FROM user_industry_facilities f JOIN industry_facility_rigs r ON r.facility_id=f.id
		WHERE f.id=$1`, facilityID).Scan(&mode, &rigType); err != nil {
		t.Fatal(err)
	}
	if mode != "exact" || rigType != 43855 {
		t.Fatalf("user facility changed by observed resolution: mode=%s rig=%d", mode, rigType)
	}
}

func TestObservedExactReactionFactorsAndHighsecRejection(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	const (
		nullAthanor  = int64(1035000000511)
		highAthanor  = int64(1035000000512)
		nullTatara   = int64(1035000000513)
		misfitTatara = int64(1035000000514)
		highTatara   = int64(1035000000515)
		highRaitaru  = int64(1035000000516)
	)
	future := time.Now().UTC().Add(24 * time.Hour)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: nullAthanor, CorporationID: fixtureCorpA, TypeID: 35835, SystemID: 30004759, Name: "Null Athanor"},
		{StructureID: highAthanor, CorporationID: fixtureCorpA, TypeID: 35835, SystemID: 30000142, Name: "High Athanor"},
		{StructureID: nullTatara, CorporationID: fixtureCorpA, TypeID: 35836, SystemID: 30004759, Name: "Null Tatara L-Set"},
		{StructureID: misfitTatara, CorporationID: fixtureCorpA, TypeID: 35836, SystemID: 30004759, Name: "Misfit Tatara"},
		{StructureID: highTatara, CorporationID: fixtureCorpA, TypeID: 35836, SystemID: 30000142, Name: "High Tatara L-Set"},
		{StructureID: highRaitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "High Raitaru"},
	}, future)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 46486, LocationID: nullAthanor, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 2, TypeID: 46486, LocationID: highAthanor, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 3, TypeID: 46496, LocationID: nullTatara, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 4, TypeID: 46486, LocationID: misfitTatara, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 5, TypeID: 46496, LocationID: highTatara, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 6, TypeID: 37154, LocationID: highRaitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)

	tx := observedFactorTx(t, app)
	// M-Set rig 46486 fits an Athanor (size 2); Athanor has no Tatara hull
	// time bonus, so the rig's 2% null-sec scaled material bonus is 0.978.
	got, err := industryfac.ResolveObservedExactReaction(ctx, tx, user.ID, nullAthanor, 900003)
	if err != nil || math.Abs(got.Factors.Material-0.978) > 1e-9 || got.Factors.Time != 1 || got.Band != "null" {
		t.Fatalf("observed composite reaction on Athanor %+v: %v", got, err)
	}
	if _, err := industryfac.ResolveObservedExactReaction(ctx, tx, user.ID, highAthanor, 900003); err != reactionplan.ErrHighsec {
		t.Fatalf("high-sec observed Athanor reaction error = %v, want ErrHighsec", err)
	}
	// Tatara is size 3: M-Set rig 46486 must be rejected, while the valid
	// size-3 L-Set rig 46496 composes with Tatara's 0.75 hull time multiplier.
	// 0.75 * (1 - 0.20*1.1) = 0.585 and 1 - 0.02*1.1 = 0.978.
	if _, err := industryfac.ResolveObservedExactReaction(ctx, tx, user.ID, misfitTatara, 900003); err == nil || !strings.Contains(err.Error(), "invalid rig fit") {
		t.Fatalf("Tatara accepted size-2 observed composite reactor rig 46486: %v", err)
	}
	tatara, err := industryfac.ResolveObservedExactReaction(ctx, tx, user.ID, nullTatara, 900003)
	if err != nil || math.Abs(tatara.Factors.Material-0.978) > 1e-9 || math.Abs(tatara.Factors.Time-0.585) > 1e-9 || tatara.Band != "null" {
		t.Fatalf("observed composite reaction on Tatara L-Set %+v: %v", tatara, err)
	}
	if _, err := industryfac.ResolveObservedExactReaction(ctx, tx, user.ID, highTatara, 900003); err != reactionplan.ErrHighsec {
		t.Fatalf("high-sec observed Tatara reaction error = %v, want ErrHighsec", err)
	}

	// Asking the reaction resolver for a complex or the manufacturing resolver
	// for a refinery must reject the hull mismatch.
	if _, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, highRaitaru, 587); err != nil {
		t.Fatalf("observed high Raitaru manufacturing: %v", err)
	}
	if _, err := industryfac.ResolveObservedExactReaction(ctx, tx, user.ID, highRaitaru, 900003); err == nil {
		t.Fatal("refinery resolver accepted an engineering complex")
	}
}

func TestObservedExactFactorsFailClosedOnAccessLoss(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	const raitaru = int64(1035000000521)
	structures := esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "High Raitaru"},
	}
	assets := []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}
	base := time.Now().UTC().Add(time.Minute)
	stamp := base
	seedObservedPairAt(t, app, q, ch, fixtureCorpA, structures, assets, stamp)

	viewer := viewerContext(t, app, user.ID)
	assertObservedPresent := func(step string) {
		t.Helper()
		if got := industryfac.ObservedRigSlots(viewer, app, []int64{raitaru}); len(got) != 1 {
			t.Fatalf("%s: ObservedRigSlots = %+v, want 1", step, got)
		}
		tx := observedFactorTx(t, app)
		if _, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, raitaru, 587); err != nil {
			t.Fatalf("%s: observed factors: %v", step, err)
		}
	}
	assertObservedPresent("initial")
	assertObservedClosed := func(step string) {
		t.Helper()
		if got := industryfac.ObservedRigSlots(viewer, app, []int64{raitaru}); len(got) != 0 {
			t.Fatalf("%s: ObservedRigSlots = %+v, want none", step, got)
		}
		tx := observedFactorTx(t, app)
		if _, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, raitaru, 587); err == nil {
			t.Fatalf("%s: observed factors resolved after access loss", step)
		}
	}
	reprovision := func(step string) {
		t.Helper()
		stamp = stamp.Add(time.Minute)
		seedObservedPairAt(t, app, q, ch, fixtureCorpA, structures, assets, stamp)
		assertObservedPresent(step)
	}

	// Losing either source's access record must fail closed immediately.
	if _, err := conn.ExecContext(ctx, `UPDATE corp_snapshot_access SET allowed=false
		WHERE corporation_id=$1 AND kind=$2`, fixtureCorpA, esi.SnapCorpAssets); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("assets access denied")
	reprovision("assets access restored")
	if _, err := conn.ExecContext(ctx, `UPDATE corp_snapshot_access SET allowed=false
		WHERE corporation_id=$1 AND kind=$2`, fixtureCorpA, esi.SnapCorpStructures); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("structures access denied")
	reprovision("structures access restored")

	// Missing access rows and unprovenanced snapshots fail closed too.
	if _, err := conn.ExecContext(ctx, `DELETE FROM corp_snapshot_access
		WHERE corporation_id=$1 AND kind=$2`, fixtureCorpA, esi.SnapCorpAssets); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("assets access missing")
	reprovision("assets access re-authorized")
	if _, err := conn.ExecContext(ctx, `UPDATE character_snapshots SET corporation_id=NULL
		WHERE character_id=$1 AND kind=$2`, ch.CharacterID, esi.SnapCorpAssets); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("assets snapshot provenance lost")
	reprovision("assets snapshot reprovenanced")

	// Current OAuth grants and a readable roles snapshot are part of the
	// reader authorization: losing either must fail closed.
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`,
		"esi-corporations.read_structures.v1", ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("assets scope removed")
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`,
		"esi-corporations.read_structures.v1 esi-assets.read_corporation_assets.v1", ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	reprovision("scopes restored")
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Station_Manager"}})
	assertObservedClosed("roles lacking Director")
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	reprovision("Director role restored")

	// A current corporation move invalidates the membership/access/snapshot
	// provenance through the schema triggers; observations must stop being
	// visible and resolvable for the old corporation.
	if _, err := conn.ExecContext(ctx, `UPDATE character_corporations SET corporation_id=$1
		WHERE character_id=$2`, fixtureCorpB, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("corporation membership changed")
}

func TestObservedExactSlotsRequireMatchingSourceState(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	const raitaru = int64(1035000000531)
	structures := esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "High Raitaru"},
	}
	assets := []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}
	stamp := time.Now().UTC().Add(time.Minute)
	seedObservedPairAt(t, app, q, ch, fixtureCorpA, structures, assets, stamp)
	viewer := viewerContext(t, app, user.ID)

	assertObservedPresent := func(step string) {
		t.Helper()
		got := industryfac.ObservedRigSlots(viewer, app, []int64{raitaru})
		if len(got) != 1 || got[0].HullTypeID != 35825 || got[0].SystemID != 30000142 {
			t.Fatalf("%s: ObservedRigSlots = %+v, want one verified slot", step, got)
		}
		tx := observedFactorTx(t, app)
		if _, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, raitaru, 587); err != nil {
			t.Fatalf("%s: observed factors: %v", step, err)
		}
	}
	assertObservedClosed := func(step string) {
		t.Helper()
		if got := industryfac.ObservedRigSlots(viewer, app, []int64{raitaru}); len(got) != 0 {
			t.Fatalf("%s: ObservedRigSlots = %+v, want none", step, got)
		}
		tx := observedFactorTx(t, app)
		if _, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, raitaru, 587); err == nil {
			t.Fatalf("%s: observed factors resolved from unverified source", step)
		}
	}
	restoreSlotsFromState := func(step string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, `UPDATE corp_structure_rig_slots s SET
			corp_id = src.corp_id,
			source_character_id = src.source_character_id,
			structures_fetched_at = src.structures_fetched_at,
			assets_fetched_at = src.assets_fetched_at
			FROM corp_structure_rig_slot_state src
			WHERE s.structure_id=$1 AND src.corp_id=$2`, raitaru, fixtureCorpA); err != nil {
			t.Fatal(err)
		}
		assertObservedPresent(step)
	}

	assertObservedPresent("initial")
	for _, tc := range []struct {
		name string
		sql  string
	}{
		{"source character mismatch", `UPDATE corp_structure_rig_slots
			SET source_character_id = source_character_id + 1 WHERE structure_id=$1`},
		{"structures stamp mismatch", `UPDATE corp_structure_rig_slots
			SET structures_fetched_at = structures_fetched_at + interval '1 second' WHERE structure_id=$1`},
		{"assets stamp mismatch", `UPDATE corp_structure_rig_slots
			SET assets_fetched_at = assets_fetched_at + interval '1 second' WHERE structure_id=$1`},
		{"corporation mismatch", `UPDATE corp_structure_rig_slots
			SET corp_id = $2 WHERE structure_id=$1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "corporation mismatch" {
				if _, err := conn.ExecContext(ctx, tc.sql, raitaru, fixtureCorpB); err != nil {
					t.Fatal(err)
				}
			} else if _, err := conn.ExecContext(ctx, tc.sql, raitaru); err != nil {
				t.Fatal(err)
			}
			assertObservedClosed(tc.name)
			restoreSlotsFromState(tc.name + " restored")
		})
	}

	// Older slot rows without verified source provenance fail closed.
	if _, err := conn.ExecContext(ctx, `UPDATE corp_structure_rig_slots SET
		source_character_id=NULL, structures_fetched_at=NULL, assets_fetched_at=NULL
		WHERE structure_id=$1`, raitaru); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("null source provenance")
	restoreSlotsFromState("null source provenance restored")

	// A watermark stamp that no longer matches the slot rows fails closed.
	if _, err := conn.ExecContext(ctx, `UPDATE corp_structure_rig_slot_state
		SET assets_fetched_at = assets_fetched_at + interval '1 second' WHERE corp_id=$1`, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("state stamp mismatch")
	if _, err := conn.ExecContext(ctx, `UPDATE corp_structure_rig_slot_state src SET
		source_character_id = s.source_character_id,
		structures_fetched_at = s.structures_fetched_at,
		assets_fetched_at = s.assets_fetched_at
		FROM corp_structure_rig_slots s
		WHERE src.corp_id=$1 AND s.structure_id=$2`, fixtureCorpA, raitaru); err != nil {
		t.Fatal(err)
	}
	assertObservedPresent("state stamp mismatch restored")

	// Missing source state also fails closed until a newer authorized pair
	// is ingested.
	if _, err := conn.ExecContext(ctx, `DELETE FROM corp_structure_rig_slot_state WHERE corp_id=$1`, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	assertObservedClosed("missing source state")
	stamp = stamp.Add(time.Minute)
	seedObservedPairAt(t, app, q, ch, fixtureCorpA, structures, assets, stamp)
	assertObservedPresent("newer source state ingested")
}

func TestObservedExactCrossReaderPreservesStateSource(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chA := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	chB := seedCharacter(t, q, user.ID, fixtureCharB, "Fixture B")
	const raitaru = int64(1035000000541)
	structures := esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "High Raitaru"},
	}
	assets := []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}
	seedObservedPairAt(t, app, q, chA, fixtureCorpA, structures, assets, time.Now().UTC().Add(time.Minute))

	// A second valid reader's authorized snapshots keep the observations
	// alive when the reporting reader loses assets access. State still names
	// A as the source character and stamps; reads must use B's authorization
	// without requiring state.source_character_id to be the viewing character.
	future := time.Now().UTC().Add(24 * time.Hour)
	seedObservedCorpSnapshot(t, q, chB, fixtureCorpA, esi.SnapCorpStructures, structures, future)
	seedObservedCorpSnapshot(t, q, chB, fixtureCorpA, esi.SnapCorpAssets, assets, future)
	if _, err := conn.ExecContext(ctx, `UPDATE corp_snapshot_access SET allowed=false
		WHERE character_id=$1 AND corporation_id=$2 AND kind=$3`,
		chA.CharacterID, fixtureCorpA, esi.SnapCorpAssets); err != nil {
		t.Fatal(err)
	}

	var sourceChar int64
	if err := conn.QueryRowContext(ctx, `SELECT source_character_id
		FROM corp_structure_rig_slot_state WHERE corp_id=$1`, fixtureCorpA).Scan(&sourceChar); err != nil {
		t.Fatal(err)
	}
	if sourceChar != chA.CharacterID {
		t.Fatalf("state source character = %d, want reporting reader %d", sourceChar, chA.CharacterID)
	}
	viewer := viewerContext(t, app, user.ID)
	got := industryfac.ObservedRigSlots(viewer, app, []int64{raitaru})
	if len(got) != 1 || got[0].HullTypeID != 35825 || got[0].SystemID != 30000142 {
		t.Fatalf("cross-reader ObservedRigSlots = %+v, want one verified slot", got)
	}
	tx := observedFactorTx(t, app)
	if _, err := industryfac.ResolveObservedExactManufacturing(ctx, tx, user.ID, raitaru, 587); err != nil {
		t.Fatalf("cross-reader observed factors: %v", err)
	}
}
