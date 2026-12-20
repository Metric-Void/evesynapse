package pipelines

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

func scienceTestTx(t *testing.T, pool interface {
	Begin(context.Context) (pgx.Tx, error)
}) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin test transaction: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func seedScienceQuotes(t *testing.T, tx pgx.Tx, now time.Time) {
	t.Helper()
	old := now.Add(-2 * time.Hour)
	_, err := tx.Exec(context.Background(), `INSERT INTO market_station_stats
		(location_id,region_id,type_id,best_sell,best_buy,updated_at) VALUES
		(60003760,10000002,93001,10,9,$1),
		(60003760,10000002,20172,1000,900,$2),
		(60003760,10000002,20424,500,450,$1),
		(60003760,10000002,34201,250000,200000,$1),
		(60003760,10000002,20412,500,450,$1),
		(60003760,10000002,30752,100000,90000,$1),
		(999,10000002,20172,1,1,$1),
		(999998,999,20424,1,1,$1)`, now, old)
	if err != nil {
		t.Fatalf("seed science quotes: %v", err)
	}
}

func seedScienceT2SDE(t *testing.T, tx pgx.Tx) {
	t.Helper()
	_, err := tx.Exec(context.Background(), `
		INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1,'Blueprint',9),(25,'Frigate',6),(324,'Assault Frigate',6),(1304,'Decryptors',1),
		(997,'Ancient Relics',2)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(11400,'Jaguar',324,1),(11401,'Jaguar Blueprint',1,1),(691,'Rifter Blueprint',1,1),
		(34201,'Accelerant Decryptor',1304,1),
		(20172,'Datacore A',1,1),(20424,'Datacore B',1,1),
		(93001,'Component',25,1),(99999,'Made Part',25,1)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(34201,1113,2),(34201,1114,10),(34201,1124,1)
		ON CONFLICT DO NOTHING;`)
	if err != nil {
		t.Fatalf("seed T2 science SDE: %v", err)
	}
}

func TestLoadScienceViewT2CostsQuotesAndGrossPurchases(t *testing.T) {
	pool := openPipelinesTestDB(t)
	tx := scienceTestTx(t, pool)
	ctx := context.Background()
	now := time.Now().UTC()
	seedScienceT2SDE(t, tx)
	seedScienceQuotes(t, tx, now)

	expectedEach := 2.0 / 0.36
	expectedDecryptor := 1.0 / 0.36
	req := pipeline.ScienceRequirement{
		StepKey: "target:7", Mode: "invent",
		ProductID: 11400, RecipeID: 11401,
		OriginID: 691, DecryptorID: 34201,
		CanCopy: true, SourceRuns: 3,
		Probability: 0.36, BaseProbability: 0.30, ProbabilityMultiplier: 1.2,
		ExpectedAttempts: 1.0 / 0.36, ExpectedSuccesses: 1.08,
		RunsPerCopy: 2, RequiredCopies: 1, SpareRuns: 1, Attempts: 3,
		ME: 4, TE: 14,
		Materials: []pipeline.ScienceMaterial{
			{TypeID: 20172, PerAttempt: 2, Quantity: 6, Expected: expectedEach},
			{TypeID: 20424, PerAttempt: 2, Quantity: 6, Expected: expectedEach},
			{TypeID: 34201, PerAttempt: 1, Quantity: 3, Expected: expectedDecryptor},
		},
	}
	layout := pipeline.Layout{
		Science: []pipeline.ScienceRequirement{req},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:7", ProductID: 93001, Quantity: 5},
			{ConsumerKey: "intermediate:8", ProductID: 93001, Quantity: 2},
			{ConsumerKey: "target:7", ProductID: 20172, Quantity: 6, Science: true},
			{ConsumerKey: "intermediate:8", ProductID: 20172, Quantity: 2, Science: true},
			{ConsumerKey: "target:7", ProductID: 20424, Quantity: 6, Science: true},
			{ConsumerKey: "target:7", ProductID: 34201, Quantity: 3, Science: true},
			// Made inputs and source blueprint copies never become purchases.
			{ConsumerKey: "target:7", ProducerKey: "intermediate:9", ProductID: 99999, Quantity: 100},
			{ConsumerKey: "target:7", ProductID: 691, Quantity: 3, Science: true},
		},
	}

	view, err := loadScienceView(ctx, tx, layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.T2) != 1 || len(view.T3) != 0 {
		t.Fatalf("science sections = %d T2, %d T3", len(view.T2), len(view.T3))
	}
	row := view.T2[0]
	if row.Name != "Jaguar" || row.OriginName != "Rifter Blueprint" || row.DecryptorName != "Accelerant Decryptor" {
		t.Fatalf("science row names = %q / %q / %q", row.Name, row.OriginName, row.DecryptorName)
	}
	if row.ProbabilityPercent != "36%" || row.BaseProbabilityPercent != "30%" {
		t.Fatalf("probability text = %q / %q", row.ProbabilityPercent, row.BaseProbabilityPercent)
	}
	if row.MaterialDelta != 2 || row.TimeDelta != 10 || row.RunsDelta != 1 || row.BaseRuns != 1 {
		t.Fatalf("decryptor deltas = ME %d TE %d runs %d base %d",
			row.MaterialDelta, row.TimeDelta, row.RunsDelta, row.BaseRuns)
	}
	if row.AttemptCost != "253,000.00 ISK" || row.SuggestedCost != "759,000.00 ISK" ||
		row.ExpectedCost != "702,777.78 ISK" || row.PerSuccessCost != "702,777.78 ISK" {
		t.Fatalf("science costs = attempt %q expected %q suggested %q per success %q",
			row.AttemptCost, row.ExpectedCost, row.SuggestedCost, row.PerSuccessCost)
	}
	if len(row.Inputs) != 3 {
		t.Fatalf("science inputs = %+v", row.Inputs)
	}
	if row.Inputs[0].TypeID != 20172 || row.Inputs[0].Name != "Datacore A" ||
		row.Inputs[0].PerAttempt != 2 || row.Inputs[0].Quantity != 6 ||
		row.Inputs[0].UnitPrice != "1,000.00 ISK" || row.Inputs[0].TotalPrice != "6,000.00 ISK" ||
		math.Abs(row.Inputs[0].Expected-expectedEach) > 1e-9 {
		t.Fatalf("first input = %+v", row.Inputs[0])
	}
	if row.Inputs[2].UnitPrice != "250,000.00 ISK" || row.Inputs[2].TotalPrice != "750,000.00 ISK" {
		t.Fatalf("decryptor input = %+v", row.Inputs[2])
	}

	if len(view.Purchases) != 4 {
		t.Fatalf("purchases = %+v", view.Purchases)
	}
	want := []struct {
		id, quantity, perAttempt, scienceQuantity int64
		unit, total                               string
	}{
		{20172, 8, 2, 6, "1,000.00 ISK", "8,000.00 ISK"},
		{20424, 6, 2, 6, "500.00 ISK", "3,000.00 ISK"},
		{34201, 3, 1, 3, "250,000.00 ISK", "750,000.00 ISK"},
		{93001, 7, 0, 0, "10.00 ISK", "70.00 ISK"},
	}
	for i, w := range want {
		got := view.Purchases[i]
		if got.TypeID != w.id || got.Quantity != w.quantity || got.PerAttempt != w.perAttempt ||
			got.ScienceQuantity != w.scienceQuantity || got.UnitPrice != w.unit || got.TotalPrice != w.total {
			t.Fatalf("purchase[%d] = %+v, want %+v", i, got, w)
		}
	}
	if view.Incomplete {
		t.Fatal("fully priced view marked incomplete")
	}
	if view.PurchaseTotal != "761,070.00 ISK" {
		t.Fatalf("purchase total = %q", view.PurchaseTotal)
	}
	oldest := now.Add(-2 * time.Hour).UTC().Format("2006-01-02 15:04 UTC")
	if !strings.Contains(view.QuoteAsOf, oldest) || !strings.Contains(view.QuoteAsOf, "Jita IV-4 best sell") ||
		!strings.Contains(view.QuoteAsOf, "2 hours ago") {
		t.Fatalf("quote as-of = %q, want oldest %q, source and age", view.QuoteAsOf, oldest)
	}
}

func TestLoadScienceViewT3RelicPartialAndUnavailable(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()

	tx := scienceTestTx(t, pool)
	seedScienceT2SDE(t, tx)
	seedScienceQuotes(t, tx, now)
	_, err := tx.Exec(ctx, `
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(29984,'Tengu',324,1),(29985,'Tengu Blueprint',1,1),
		(30752,'Intact Hull Section',997,1),(20412,'Fullerene Intercalated Sheets',1,1),
		(88001,'Missing Relic Material',1,1)
		ON CONFLICT DO NOTHING;`)
	if err != nil {
		t.Fatal(err)
	}
	expectedMaterial := 3.0 * (1.0 / 0.26)
	expectedRelic := 1.0 / 0.26
	req := pipeline.ScienceRequirement{
		StepKey: "target:11", Mode: "invent",
		ProductID: 29984, RecipeID: 29985, OriginID: 30752,
		Relic: true, CanCopy: false, SourceRuns: 12,
		Probability: 0.26, BaseProbability: 0.26, ProbabilityMultiplier: 1,
		ExpectedAttempts: 1.0 / 0.26, ExpectedSuccesses: 1.04,
		RunsPerCopy: 20, RequiredCopies: 1, SpareRuns: 16, Attempts: 4,
		ME: 2, TE: 4,
		Materials: []pipeline.ScienceMaterial{
			{TypeID: 88001, PerAttempt: 3, Quantity: 12, Expected: expectedMaterial},
			{TypeID: 20412, PerAttempt: 3, Quantity: 12, Expected: expectedMaterial},
			{TypeID: 30752, PerAttempt: 1, Quantity: 4, Expected: expectedRelic},
		},
	}
	layout := pipeline.Layout{
		Science: []pipeline.ScienceRequirement{req},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:11", ProductID: 88001, Quantity: 12, Science: true},
			{ConsumerKey: "target:11", ProductID: 20412, Quantity: 12, Science: true},
			{ConsumerKey: "target:11", ProductID: 30752, Quantity: 4, Science: true},
		},
	}
	view, err := loadScienceView(ctx, tx, layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.T3) != 1 || len(view.T2) != 0 || !view.T3[0].Relic || view.T3[0].OriginName != "Intact Hull Section" {
		t.Fatalf("T3 view = %+v", view.T3)
	}
	row := view.T3[0]
	if row.ProbabilityPercent != "26%" || row.BaseProbabilityPercent != "26%" || row.BaseRuns != 20 {
		t.Fatalf("T3 probability/base runs = %q / %q / %d", row.ProbabilityPercent, row.BaseProbabilityPercent, row.BaseRuns)
	}
	if row.AttemptCost != "Unavailable" || row.ExpectedCost != "Unavailable" ||
		row.SuggestedCost != "Unavailable" || row.PerSuccessCost != "Unavailable" {
		t.Fatalf("unpriced T3 costs = %q %q %q %q", row.AttemptCost, row.ExpectedCost, row.SuggestedCost, row.PerSuccessCost)
	}
	if !view.Incomplete || view.PurchaseTotal != "Partial: 406,000.00 ISK" {
		t.Fatalf("partial T3 total = %q incomplete=%v", view.PurchaseTotal, view.Incomplete)
	}
	if len(view.Purchases) != 3 || view.Purchases[0].TypeID != 20412 ||
		view.Purchases[0].UnitPrice != "500.00 ISK" || view.Purchases[0].TotalPrice != "6,000.00 ISK" ||
		view.Purchases[1].TypeID != 30752 || view.Purchases[1].TotalPrice != "400,000.00 ISK" ||
		view.Purchases[2].TypeID != 88001 || view.Purchases[2].UnitPrice != "Unavailable" ||
		view.Purchases[2].TotalPrice != "Unavailable" {
		t.Fatalf("partial purchases = %+v", view.Purchases)
	}

	// A warning is unresolved data: never show a complete-looking total even
	// when every known purchase has a quote.
	warnLayout := pipeline.Layout{
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:12", Mode: "invent", Warning: "Selected invention origin is unavailable.",
			ProductID: 29984, RecipeID: 29985,
		}},
		Edges: []pipeline.Edge{{ConsumerKey: "target:12", ProductID: 93001, Quantity: 2}},
	}
	warn, err := loadScienceView(ctx, tx, warnLayout)
	if err != nil {
		t.Fatal(err)
	}
	if !warn.Incomplete || warn.PurchaseTotal != "Partial: 20.00 ISK" ||
		warn.T2[0].SuggestedCost != "Unavailable" || warn.T2[0].Attempts != 0 {
		t.Fatalf("warning view = %+v", warn)
	}

	missingLayout := pipeline.Layout{Science: warnLayout.Science}
	missing, err := loadScienceView(ctx, tx, missingLayout)
	if err != nil {
		t.Fatal(err)
	}
	if !missing.Incomplete || missing.PurchaseTotal != "Unavailable" ||
		len(missing.Purchases) != 0 || missing.T2[0].SuggestedCost != "Unavailable" {
		t.Fatalf("unresolved empty-purchase view = %+v", missing)
	}
}

func TestLoadScienceViewSharedScienceMaterialPerAttemptUnset(t *testing.T) {
	pool := openPipelinesTestDB(t)
	tx := scienceTestTx(t, pool)
	ctx := context.Background()
	now := time.Now().UTC()
	seedScienceT2SDE(t, tx)
	seedScienceQuotes(t, tx, now)
	if _, err := tx.Exec(ctx, `
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(29984,'Tengu',324,1),(29985,'Tengu Blueprint',1,1),(30752,'Intact Hull Section',997,1)
		ON CONFLICT DO NOTHING;`); err != nil {
		t.Fatal(err)
	}
	layout := pipeline.Layout{
		Science: []pipeline.ScienceRequirement{
			{
				StepKey: "target:1", Mode: "invent", ProductID: 11400, RecipeID: 11401,
				OriginID: 691, Probability: 0.30, BaseProbability: 0.30, ProbabilityMultiplier: 1,
				Attempts: 4, RunsPerCopy: 1, RequiredCopies: 1, ME: 2, TE: 4,
				Materials: []pipeline.ScienceMaterial{
					{TypeID: 20424, PerAttempt: 2, Quantity: 8, Expected: 6.6667},
					{TypeID: 20172, PerAttempt: 2, Quantity: 8, Expected: 6.6667},
				},
			},
			{
				StepKey: "target:2", Mode: "invent", ProductID: 29984, RecipeID: 29985,
				OriginID: 30752, Relic: true, Probability: 0.26, BaseProbability: 0.26, ProbabilityMultiplier: 1,
				Attempts: 4, RunsPerCopy: 20, RequiredCopies: 1, ME: 2, TE: 4,
				Materials: []pipeline.ScienceMaterial{
					{TypeID: 20424, PerAttempt: 3, Quantity: 12, Expected: 11.5385},
				},
			},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 20424, Quantity: 8, Science: true},
			{ConsumerKey: "target:2", ProductID: 20424, Quantity: 12, Science: true},
			// A normal recipe Buy of the same component must stay included and
			// must not change the science annotation.
			{ConsumerKey: "target:1", ProductID: 20424, Quantity: 5},
			{ConsumerKey: "target:1", ProductID: 20172, Quantity: 8, Science: true},
		},
	}
	view, err := loadScienceView(ctx, tx, layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.T2) != 1 || len(view.T3) != 1 {
		t.Fatalf("science rows = %d T2, %d T3", len(view.T2), len(view.T3))
	}
	if len(view.T2[0].Inputs) != 2 || view.T2[0].Inputs[0].TypeID != 20172 ||
		view.T2[0].Inputs[0].PerAttempt != 2 || view.T2[0].Inputs[1].TypeID != 20424 ||
		view.T2[0].Inputs[1].PerAttempt != 2 {
		t.Fatalf("T2 per-step inputs = %+v", view.T2[0].Inputs)
	}
	if len(view.T3[0].Inputs) != 1 || view.T3[0].Inputs[0].TypeID != 20424 ||
		view.T3[0].Inputs[0].PerAttempt != 3 {
		t.Fatalf("T3 per-step inputs = %+v", view.T3[0].Inputs)
	}
	if len(view.Purchases) != 2 {
		t.Fatalf("purchases = %+v", view.Purchases)
	}
	unique, shared := view.Purchases[0], view.Purchases[1]
	if unique.TypeID != 20172 || unique.Quantity != 8 || unique.PerAttempt != 2 ||
		unique.ScienceQuantity != 8 || math.Abs(unique.Expected-6.6667) > 1e-9 {
		t.Fatalf("unique purchase = %+v", unique)
	}
	if shared.TypeID != 20424 || shared.Quantity != 25 || shared.PerAttempt != 0 ||
		shared.ScienceQuantity != 20 || math.Abs(shared.Expected-18.2052) > 1e-9 {
		t.Fatalf("shared purchase = %+v", shared)
	}
	if shared.UnitPrice != "500.00 ISK" || shared.TotalPrice != "12,500.00 ISK" {
		t.Fatalf("shared purchase prices = %q / %q", shared.UnitPrice, shared.TotalPrice)
	}
	if view.Incomplete || view.PurchaseTotal != "20,500.00 ISK" {
		t.Fatalf("complete total = %q incomplete=%v", view.PurchaseTotal, view.Incomplete)
	}
}

func TestLoadScienceViewEmptyLayout(t *testing.T) {
	pool := openPipelinesTestDB(t)
	tx := scienceTestTx(t, pool)
	view, err := loadScienceView(context.Background(), tx, pipeline.Layout{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.T2) != 0 || len(view.T3) != 0 || len(view.Purchases) != 0 ||
		view.PurchaseTotal != "0.00 ISK" || view.QuoteAsOf != "" || view.Incomplete {
		t.Fatalf("empty view = %+v", view)
	}
}
