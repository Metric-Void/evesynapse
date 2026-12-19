package app

import (
	"context"
	"math"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/reactionplan"
)

func TestIndustryExactReactionCompositeNullSec(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1406,'Refinery',65),(1934,'Structure Composite Reactor Rig M - ME',66),
		(428,'Intermediate Materials',4),(429,'Composite',4),(4932,'Unrefined Mineral',4);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35835,'Athanor',1406,1),(35836,'Tatara',1406,1),
		(46486,'Standup M-Set Composite Reactor Material Efficiency I',1934,1),
		(900003,'Composite Product',429,1);
		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		(1137,'rigSlots',0),(1547,'rigSize',0),(1132,'upgradeCapacity',0),
		(1153,'upgradeCost',0),(1544,'maxGroupFitted',0),(1300,'canFitShipGroup03',0),
		(1970,'disallowInHighSec',0),(2718,'reactionCompMatMultiplier',0),
		(2721,'strReactionTimeMultiplier',1),(2714,'RefRigMatBonus',0),
		(2355,'hiSecModifier',1),(2356,'lowSecModifier',1),(2357,'nullSecModifier',1);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35835,1137,3),(35835,1547,2),(35835,1132,400),
		(35836,1137,3),(35836,1547,3),(35836,1132,400),(35836,2721,0.75),
		(46486,1547,2),(46486,1153,100),(46486,1544,1),(46486,1300,1406),(46486,1970,1),
		(46486,2356,1),(46486,2357,1.1),(46486,2714,-2);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(46486,2663),(46486,6973),(46486,6976);
		INSERT INTO sde_effects(effect_id,name) VALUES
		(2663,'rigSlot'),(6973,'rigReactionCompMatBonus'),(6976,'structureReactionRigSecurityModification');
		INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
		(6973,'structureID','ItemModifier',2718,2714,6);
		INSERT INTO sde_industry_filters(filter_id,name) VALUES(18,'Composite Reactions');
		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
		(18,'group',428),(18,'group',429),(18,'group',4932);
		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id)
		VALUES(46486,'reaction','material',2718,18);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
		(30004759,'X-7OMU',10000060,-0.4),(30000142,'Jita',10000002,0.9)`)
	if err != nil {
		t.Fatal(err)
	}
	var athanorID int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,system_id,hull_type_id,activity)
		VALUES($1,'Null Athanor',30004759,35835,'reaction') RETURNING id`, user.ID).Scan(&athanorID); err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, athanorID, []industryfac.FittedRig{{Slot: 0, TypeID: 46486}}); err != nil {
		t.Fatal(err)
	}
	got, err := industryfac.ResolveExactReaction(ctx, tx, user.ID, athanorID, 900003)
	if err != nil || math.Abs(got.Factors.Material-0.978) > 1e-9 || got.Factors.Time != 1 || got.Band != "null" {
		t.Fatalf("composite exact reaction on Athanor %+v: %v", got, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE user_industry_facilities SET system_id=30000142 WHERE id=$1`, athanorID); err != nil {
		t.Fatal(err)
	}
	if _, err := industryfac.ResolveExactReaction(ctx, tx, user.ID, athanorID, 900003); err == nil || err != reactionplan.ErrHighsec {
		t.Fatalf("highsec exact reaction accepted: %v", err)
	}

	// Rig 46486 is a size-2 M-Set reactor rig: it fits an Athanor but not a
	// size-3 Tatara. A valid empty exact fit preserves Tatara's 0.75 hull
	// reaction time multiplier.
	var tataraID int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,system_id,hull_type_id,activity)
		VALUES($1,'Null Tatara',30004759,35836,'reaction') RETURNING id`, user.ID).Scan(&tataraID); err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, tataraID, []industryfac.FittedRig{{Slot: 0, TypeID: 46486}}); err == nil {
		t.Fatal("Tatara accepted size-2 composite reactor rig 46486")
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, tataraID, []industryfac.FittedRig{}); err != nil {
		t.Fatalf("save valid empty Tatara exact fit: %v", err)
	}
	tatara, err := industryfac.ResolveExactReaction(ctx, tx, user.ID, tataraID, 900003)
	if err != nil || tatara.Factors.Material != 1 || tatara.Factors.Time != 0.75 || tatara.Factors.Cost != 1 || tatara.Band != "null" {
		t.Fatalf("empty exact Tatara reaction %+v: %v", tatara, err)
	}
}
