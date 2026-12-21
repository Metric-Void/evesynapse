package pipeline

import (
	"context"
	"reflect"
	"testing"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func TestInventionOriginsBatchMatchesSingleAndPreservesOrder(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (91001,'Destination A Blueprint',1),(91002,'Destination B Blueprint',1),
		 (91003,'Unpublished Destination Blueprint',0),
		 (91101,'Origin Blueprint A',1),(91102,'Origin Blueprint B',1),
		 (91103,'Unpublished Origin Blueprint',0)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91102,91001,2,0.4),(91101,91001,1,0.5),
		 (91101,91002,1,0.3),(91103,91001,1,0.2),(91101,91003,1,0.1)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed invention SDE: %v", err)
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	ids := []int64{91001, 91002, 91003, 99999}
	batched, err := InventionOriginsBatch(ctx, tx, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(batched) != 2 {
		t.Fatalf("batched recipe count = %d, want 2", len(batched))
	}
	wantA := []InventionOrigin{
		{BlueprintID: 91101, ProductBlueprintID: 91001, Runs: 1, Probability: 0.5},
		{BlueprintID: 91102, ProductBlueprintID: 91001, Runs: 2, Probability: 0.4},
	}
	if !reflect.DeepEqual(batched[91001], wantA) {
		t.Fatalf("recipe A origins = %+v, want %+v", batched[91001], wantA)
	}
	for _, id := range ids {
		single, err := InventionOrigins(ctx, tx, id)
		if err != nil {
			t.Fatalf("single origins for %d: %v", id, err)
		}
		if !reflect.DeepEqual(single, batched[id]) {
			t.Fatalf("recipe %d batch=%+v single=%+v", id, batched[id], single)
		}
	}
	if _, err := InventionOrigins(ctx, tx, 0); err == nil {
		t.Fatal("invalid invented blueprint accepted")
	}
}
