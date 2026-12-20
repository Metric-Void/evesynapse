package pipelines

import (
	"context"
	"testing"
)

func TestPublishedOriginBlueprintSearchAndOptions(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (92001,'Published Search Product',1,0),(91001,'Published Search Blueprint',1,0),
		 (92002,'Unsupported Search Product',1,0),(91002,'Unsupported Search Blueprint',1,0),
		 (91111,'Copy Origin Blueprint',1,0),(91112,'Unpublished Search Origin',0,0),
		 (92011,'Copy Origin Product',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,copying_time_seconds,is_reaction) VALUES
		 (91001,92001,0,false),(91002,92002,0,false),(91111,92011,120,false)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91111,91001,1,0.5),(91112,91001,1,0.5),(91112,91002,1,0.5)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	matches, err := searchBlueprintRecipes(ctx, tx, "Published Search")
	if err != nil || len(matches) != 1 || matches[0].RecipeID != 91001 || !matches[0].Inventable {
		t.Fatalf("published blueprint search = %+v, %v", matches, err)
	}
	matches, err = searchBlueprintRecipes(ctx, tx, "Unsupported Search")
	if err != nil || len(matches) != 1 || matches[0].RecipeID != 91002 || matches[0].Inventable {
		t.Fatalf("unpublished blueprint search = %+v, %v", matches, err)
	}
	origins, err := loadOriginOptions(ctx, tx, 91001)
	if err != nil || len(origins) != 1 || origins[0].ID != 91111 || origins[0].Name != "Copy Origin Blueprint" ||
		!origins[0].CanCopy {
		t.Fatalf("published origin options = %+v, %v", origins, err)
	}
	copyable, err := loadOriginCopyable(ctx, tx, []int64{91111, 91112})
	if err != nil || !copyable[91111] || copyable[91112] {
		t.Fatalf("origin copyable map = %+v, %v", copyable, err)
	}
}
