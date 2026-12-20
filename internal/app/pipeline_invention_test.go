package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestPipelineInventionReferenceData(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id)
		VALUES(34201,'Accelerant Decryptor',1,1304),
		(691,'Rifter Blueprint',1,0),(692,'Jaguar Blueprint Source',1,0),
		(693,'Unpublished Origin',0,0),(11401,'Jaguar Blueprint',1,0);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value)
		VALUES(34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,1);
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		VALUES(691,11401,1,0.3),(692,11401,2,0.4),(693,11401,3,0.5);
		INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity) VALUES(691,20416,2)`)
	if err != nil {
		t.Fatal(err)
	}
	origins, err := pipeline.InventionOrigins(ctx, tx, 11401)
	if err != nil || len(origins) != 2 || origins[0].BlueprintID != 691 || origins[1].Runs != 2 {
		t.Fatalf("invention origins %+v: %v", origins, err)
	}
	materials, err := pipeline.InventionMaterials(ctx, tx, 691)
	if err != nil || len(materials) != 1 || materials[0].TypeID != 20416 || materials[0].Quantity != 2 {
		t.Fatalf("invention materials %+v: %v", materials, err)
	}
	if _, err := pipeline.InventionMaterials(ctx, tx, 692); err == nil {
		t.Fatal("missing invention inputs accepted")
	}
	decryptors, err := pipeline.Decryptors(ctx, tx)
	if err != nil || len(decryptors) != 1 || decryptors[0].Probability != 1.2 ||
		decryptors[0].MaterialDelta != 2 || decryptors[0].TimeDelta != 10 || decryptors[0].RunsDelta != 1 {
		t.Fatalf("decryptors %+v: %v", decryptors, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sde_type_attributes WHERE type_id=34201 AND attribute_id=1124`); err != nil {
		t.Fatal(err)
	}
	if _, err := pipeline.Decryptors(ctx, tx); err == nil {
		t.Fatal("missing decryptor modifier accepted")
	}
}

func TestPipelineTargetDecryptorChangesGrossME(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id)
		VALUES(691,'Source blueprint',1,1),(11401,'Jaguar blueprint',1,1),(11535,'Jaguar',1,1),
		(34201,'Accelerant Decryptor',1,1304);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		VALUES(11401,11535,1,false);
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		VALUES(11401,34,100);
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		VALUES(691,11401,1,0.3);
		INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity)
		VALUES(691,20416,2);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value)
		VALUES(34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,1)`)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	code, body := getPage(t, app, cookie, "/industry/pipelines/search?q=Jaguar")
	if code != http.StatusOK || !strings.Contains(body, `"Inventable":true`) {
		t.Fatalf("inventable product search %d %s", code, body)
	}
	form := url.Values{"action": {"create"}, "revision": {"1"}, "name": {"Jaguar"}, "mode": {"build_new"},
		"product_id": {"11535"}, "recipe_kind": {"blueprint"}, "recipe_id": {"11401"},
		"runs": {"1"}, "lines": {"1"}, "target_me": {""}, "target_decryptor": {"34201"}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", form); code != http.StatusSeeOther {
		t.Fatalf("create %d %s", code, body)
	}
	_, jobs, err := (pipeline.Store{Pool: app.pool}).List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || jobs[0].Targets[0].DecryptorOverride == nil || *jobs[0].Targets[0].DecryptorOverride != 34201 {
		t.Fatalf("saved selection %+v: %v", jobs, err)
	}
	code, body = getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d", jobs[0].ID))
	if code != http.StatusOK || !strings.Contains(body, "Accelerant Decryptor") ||
		!strings.Contains(body, "Estimated invention: 3 attempts") || !strings.Contains(body, `value="34201" selected`) {
		t.Fatalf("invention view %d %s", code, body)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	gross, _, err := pipeline.BuildJobGross(ctx, tx, user.ID, jobs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var quantity int64
	for _, row := range gross {
		if row.TypeID == 34 {
			quantity = row.Intermediate
		}
	}
	if quantity != 96 {
		t.Fatalf("decryptor ME gross material = %d, want 96", quantity)
	}
}
