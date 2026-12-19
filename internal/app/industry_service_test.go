package app

import (
	"context"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/industryrules"
)

func TestIndustryServiceProductCoverage(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(25,'Frigate',6),(547,'Carrier',6),(30,'Titan',6);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(587,'Rifter',25,1),(23758,'Archon',547,1),(11567,'Avatar',30,1);
		INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time)
		VALUES(175,1,'Basic',1,1),(176,1,'Capital',1,1),(177,1,'Supercapital',1,1);
		INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES
		(35878,175),(35881,176),(35877,176),(35877,177);
		INSERT INTO sde_industry_line_details(line_id,member_kind,member_id)
		VALUES(175,'group',25),(176,'group',547),(177,'group',30)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		service, product int64
		want             bool
	}{
		{35878, 587, true}, {35878, 23758, false}, {35881, 23758, true},
		{35881, 11567, false}, {35877, 11567, true},
	} {
		got, err := industryfac.CheckServiceProduct(ctx, tx, tc.service, tc.product, 1)
		if err != nil || got.Unresolved || (len(got.MatchingLines) > 0) != tc.want {
			t.Fatalf("service %d product %d: %+v %v", tc.service, tc.product, got, err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO sde_industry_line_details(line_id,member_kind,member_id)
		VALUES(175,'type_list',42)`); err != nil {
		t.Fatal(err)
	}
	got, err := industryfac.CheckServiceProduct(ctx, tx, 35878, 587, 1)
	if err != nil || !got.Unresolved {
		t.Fatalf("unresolved type-list treated as certain: %+v %v", got, err)
	}
}

func TestIndustryServiceFitFacts(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES(1404,'Complex',65),(999,'Service',66);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(35826,'Azbel',1404,1),(35878,'Manufacturing Plant',999,1),(35881,'Capital Shipyard',999,1);
		INSERT INTO sde_attribute_types(attribute_id,name) VALUES
		(11,'powerOutput'),(48,'cpuOutput'),(2056,'serviceSlots'),(30,'power'),(50,'cpu'),
		(1299,'canFitShipGroup02'),(1303,'canFitShipType2'),(2431,'maxTypeFitted'),(2581,'onlineMaxSecurityClass');
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,11,800000),(35825,48,12000),(35825,2056,3),
		(35878,30,60000),(35878,50,300),(35878,1299,1404),(35878,2431,1),
		(35881,30,80000),(35881,50,600),(35881,1303,35826),(35881,2581,1);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(35878,6306),(35881,6306);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9)`)
	if err != nil {
		t.Fatal(err)
	}
	hull, services, err := industryfac.ServiceFitFacts(ctx, tx, 35825, []int64{35878}, "high")
	if err != nil || len(services) != 1 || industryrules.ValidateServiceFit(hull, services) != nil {
		t.Fatalf("manufacturing service facts %+v %+v: %v", hull, services, err)
	}
	hull, services, err = industryfac.ServiceFitFacts(ctx, tx, 35825, []int64{35881}, "low")
	if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || !*services[0].SecurityAllowed ||
		industryrules.ValidateServiceFit(hull, services) == nil {
		t.Fatalf("capital lowsec class and hull restrictions not preserved %+v %+v: %v", hull, services, err)
	}
	hull, services, err = industryfac.ServiceFitFacts(ctx, tx, 35825, []int64{35881}, "high")
	if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || *services[0].SecurityAllowed ||
		industryrules.ValidateServiceFit(hull, services) == nil {
		t.Fatalf("capital highsec class restriction not preserved %+v %+v: %v", hull, services, err)
	}
	hull, services, err = industryfac.ServiceFitFacts(ctx, tx, 35825, []int64{35878}, "wh")
	if err != nil || len(services) != 1 || services[0].SecurityAllowed == nil || !*services[0].SecurityAllowed ||
		industryrules.ValidateServiceFit(hull, services) != nil {
		t.Fatalf("wormhole band not accepted %+v %+v: %v", hull, services, err)
	}
	if _, _, err := industryfac.ServiceFitFacts(ctx, tx, 35825, []int64{99999}, "high"); err == nil {
		t.Fatal("missing service accepted")
	}
	var facilityID int64
	if err := tx.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,system_id,hull_type_id,activity)
		VALUES($1,'Test',30000142,35825,'manufacturing') RETURNING id`, user.ID).Scan(&facilityID); err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveAssumedServices(ctx, tx, user.ID, facilityID, []int64{35878}); err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveAssumedServices(ctx, tx, other.ID, facilityID, nil); err == nil {
		t.Fatal("foreign service fit accepted")
	}
	if err := industryfac.SaveAssumedServices(ctx, tx, user.ID, facilityID, []int64{35881}); err == nil {
		t.Fatal("incompatible or unverified service accepted")
	}
	var mode string
	var serviceID int64
	if err := tx.QueryRow(ctx, `SELECT f.service_fit_mode,s.service_type_id FROM user_industry_facilities f
		JOIN industry_facility_services s ON s.facility_id=f.id WHERE f.id=$1`, facilityID).Scan(&mode, &serviceID); err != nil ||
		mode != "assumed" || serviceID != 35878 {
		t.Fatalf("service fit not preserved: %q %d %v", mode, serviceID, err)
	}
}
