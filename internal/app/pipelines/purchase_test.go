package pipelines

import (
	"context"
	"html/template"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func purchaseTestLayoutsAndProjection() (pipeline.Layout, pipeline.Layout, *pipeline.JobProjection) {
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Runs: 10, Output: 10, Need: 10, Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	scienceReq := pipeline.ScienceRequirement{
		StepKey: "target:1", Mode: "invent", ProductID: 587, RecipeID: 691,
		OriginID: 691, Probability: 0.3, Attempts: 4, SourceRuns: 3,
		Materials: []pipeline.ScienceMaterial{
			{TypeID: 20172, PerAttempt: 2, Quantity: 8, Expected: 6.67},
		},
	}
	mixedScience := pipeline.ScienceRequirement{
		StepKey: "target:1", Mode: "invent", ProductID: 587, RecipeID: 691,
		OriginID: 691, Probability: 0.3, Attempts: 3, SourceRuns: 3,
		Materials: []pipeline.ScienceMaterial{
			{TypeID: 20424, PerAttempt: 2, Quantity: 6, Expected: 5},
		},
	}
	gross := pipeline.Layout{
		Steps:   []pipeline.Step{step},
		Science: []pipeline.ScienceRequirement{scienceReq, mixedScience},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 100, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 35, Quantity: 50, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 36, Quantity: 40, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 20172, Quantity: 8, Science: true},
			{ConsumerKey: "target:1", ProductID: 20424, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 20424, Quantity: 6, Science: true},
			// Source blueprint copies are non-market and never purchase rows.
			{ConsumerKey: "target:1", ProductID: 691, Quantity: 3, Science: true},
		},
	}
	live := pipeline.Layout{
		Steps:   []pipeline.Step{step},
		Science: []pipeline.ScienceRequirement{scienceReq, mixedScience},
		Edges: []pipeline.Edge{
			// Type 35 is fully covered through the consumer's reduced work.
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 100, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 36, Quantity: 25, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 20172, Quantity: 8, Science: true},
			{ConsumerKey: "target:1", ProductID: 20424, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 20424, Quantity: 6, Science: true},
		},
	}
	projection := &pipeline.JobProjection{
		JobID: 1, Mode: pipeline.ProjectionModeStockTarget,
		Gross: gross, Live: live,
		Bought: []pipeline.BoughtQuantities{
			{
				TypeID: 34, Requested: 100, AllocatedHangar: 20, AllocatedIncoming: 10,
				Allocated: 30, Remaining: 70,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 100, AllocatedHangar: 20, AllocatedIncoming: 10, Remaining: 70,
				}},
			},
			{
				TypeID: 36, Requested: 25, AllocatedHangar: 10, AllocatedIncoming: 5,
				Allocated: 15, Remaining: 10,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 25, AllocatedHangar: 10, AllocatedIncoming: 5, Remaining: 10,
				}},
			},
			{
				TypeID: 20172, Requested: 8, AllocatedHangar: 2, Allocated: 2, Remaining: 6,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 8, AllocatedHangar: 2, Remaining: 6, Science: true,
				}},
			},
			{
				TypeID: 20424, Requested: 11, Remaining: 11,
				Consumers: []pipeline.StepDemandQuantities{
					{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, Remaining: 5},
					{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 6, Remaining: 6, Science: true},
				},
			},
		},
	}
	return gross, live, projection
}

func purchaseTestScience(now time.Time) scienceView {
	return scienceView{
		QuoteAsOf: scienceQuoteAsOf(now.Add(-4*time.Hour), now),
		quotes: map[int64]scienceQuote{
			34:    {price: 5, updated: now.Add(-30 * time.Minute)},
			35:    {price: 2, updated: now.Add(-2 * time.Hour)},
			36:    {price: 10, updated: now.Add(-time.Hour)},
			20172: {price: 1000, updated: now.Add(-3 * time.Hour)},
			20424: {price: 500, updated: now.Add(-4 * time.Hour)},
		},
		volumes: map[int64]float64{
			34: 0.01, 35: 0.01, 36: 0.01, 20172: 0.1, 20424: 0.1,
		},
	}
}

func TestBuildPurchaseViewRowsConsumerDrilldownCostsAndCopy(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	gross, live, projection := purchaseTestLayoutsAndProjection()
	names := map[int64]string{
		587: "Rifter", 34: "Tritanium", 35: "Pyerite", 36: "Mexallon",
		20172: "Datacore A", 20424: "Datacore B", 691: "Rifter Blueprint",
	}
	locations := map[int64]string{777: "Raitaru One"}
	view := buildPurchaseViewAt(now, gross, live, projection, names, locations, purchaseTestScience(now))

	if !view.LiveKnown || view.LiveNote != "" || view.Incomplete {
		t.Fatalf("purchase metadata = live %v note %q incomplete %v", view.LiveKnown, view.LiveNote, view.Incomplete)
	}
	if len(view.Rows) != 5 {
		t.Fatalf("purchase rows = %+v", view.Rows)
	}
	byID := map[int64]purchaseItemView{}
	for _, row := range view.Rows {
		byID[row.TypeID] = row
		if row.Reduced {
			var sum int64
			for _, reason := range row.Reductions {
				sum += reason.Quantity
			}
			if sum != row.GrossNoStock-row.Net {
				t.Fatalf("reasons for %d sum %d, want gross-net %d (%+v)", row.TypeID, sum, row.GrossNoStock-row.Net, row.Reductions)
			}
		}
	}
	if _, exists := byID[691]; exists {
		t.Fatal("non-market source copy became a purchase row")
	}

	tri := byID[34]
	if tri.GrossNoStock != 100 || tri.LiveRequested != 100 || tri.OnHand != 20 || tri.Incoming != 10 || tri.Net != 70 {
		t.Fatalf("tritanium quantities = %+v", tri)
	}
	if tri.UnitPrice != "5.00 ISK" || tri.TotalPrice != "350.00 ISK" || tri.CostShare != "2.9%" {
		t.Fatalf("tritanium cost = unit %q total %q share %q", tri.UnitPrice, tri.TotalPrice, tri.CostShare)
	}
	if tri.Volume != "0.7 m³" || tri.QuoteAge != "30 minutes ago" ||
		tri.QuoteTitle != "Jita IV-4 best sell · 2026-12-21 11:30 UTC" {
		t.Fatalf("tritanium volume/quote = %q %q %q", tri.Volume, tri.QuoteAge, tri.QuoteTitle)
	}
	wantShare := "2.92887"
	if tri.UnitPriceSort != "5" || tri.TotalPriceSort != "350" || tri.VolumeSort != "0.7" ||
		tri.CostShareSort != wantShare || tri.QuoteAgeSort != "1800" {
		t.Fatalf("tritanium sort values = unit %q total %q volume %q share %q age %q",
			tri.UnitPriceSort, tri.TotalPriceSort, tri.VolumeSort, tri.CostShareSort, tri.QuoteAgeSort)
	}
	if len(tri.Reductions) != 2 || tri.Reductions[0].Label != "Stock applied" || tri.Reductions[0].Quantity != 20 ||
		tri.Reductions[1].Label != "Incoming applied" || tri.Reductions[1].Quantity != 10 {
		t.Fatalf("tritanium reductions = %+v", tri.Reductions)
	}
	if len(tri.Consumers) != 1 || tri.Consumers[0] != (purchaseConsumerView{
		Consumer: "Rifter", Destination: "Raitaru One",
		Gross: 100, Live: 100, OnHand: 20, Incoming: 10, Net: 70,
	}) {
		t.Fatalf("tritanium consumers = %+v", tri.Consumers)
	}
	if !strings.Contains(tri.SearchText, "Rifter") || !strings.Contains(tri.SearchText, "Raitaru One") {
		t.Fatalf("tritanium search text = %q", tri.SearchText)
	}

	// Pyerite has no live demand because the consumer's work is covered; the
	// gross row stays visible with its reduction explained.
	pyerite := byID[35]
	if !pyerite.Covered || !pyerite.Reduced || pyerite.GrossNoStock != 50 || pyerite.LiveRequested != 0 || pyerite.Net != 0 {
		t.Fatalf("covered pyerite = %+v", pyerite)
	}
	if pyerite.TotalPrice != "0.00 ISK" || pyerite.CostShare != "0.0%" || pyerite.Volume != "0 m³" {
		t.Fatalf("covered row cost/volume = %q %q %q", pyerite.TotalPrice, pyerite.CostShare, pyerite.Volume)
	}
	if pyerite.UnitPriceSort != "2" || pyerite.TotalPriceSort != "0" || pyerite.VolumeSort != "0" ||
		pyerite.CostShareSort != "0" || pyerite.QuoteAgeSort != "7200" {
		t.Fatalf("covered row sort values = %+v", pyerite)
	}
	if len(pyerite.Reductions) != 1 || pyerite.Reductions[0].Label != "Rifter production covered" ||
		pyerite.Reductions[0].Quantity != 50 || pyerite.Reductions[0].Detail != "Raitaru One" {
		t.Fatalf("covered reductions = %+v", pyerite.Reductions)
	}
	if len(pyerite.Consumers) != 1 || pyerite.Consumers[0].Live != 0 || pyerite.Consumers[0].Gross != 50 {
		t.Fatalf("covered consumers = %+v", pyerite.Consumers)
	}

	mex := byID[36]
	if mex.GrossNoStock != 40 || mex.LiveRequested != 25 || mex.OnHand != 10 || mex.Incoming != 5 || mex.Net != 10 {
		t.Fatalf("mexallon quantities = %+v", mex)
	}
	if len(mex.Reductions) != 3 ||
		mex.Reductions[0].Label != "Stock applied" || mex.Reductions[1].Label != "Incoming applied" ||
		mex.Reductions[2].Label != "Rifter production reduced" || mex.Reductions[2].Quantity != 15 {
		t.Fatalf("mexallon reductions = %+v", mex.Reductions)
	}

	// Datacore A is only a science estimate: its row is netted normally but
	// nothing from it enters the copied multibuy list.
	dataA := byID[20172]
	if !dataA.EstimateOnly || !dataA.HasEstimate || dataA.Net != 6 || dataA.MarketNet != 0 || dataA.ScienceNet != 6 {
		t.Fatalf("estimate-only row = %+v", dataA)
	}
	if dataA.TotalPrice != "6,000.00 ISK" || dataA.CostShare != "50.2%" || dataA.Volume != "0.6 m³" {
		t.Fatalf("estimate-only cost/volume = %+v", dataA)
	}
	if len(dataA.Consumers) != 1 || !dataA.Consumers[0].Science {
		t.Fatalf("estimate-only consumer type = %+v", dataA.Consumers)
	}

	// A shared market/science type keeps one row; only its market net is
	// copied as multibuy and the estimate portion is called out separately.
	dataB := byID[20424]
	if dataB.Net != 11 || dataB.MarketNet != 5 || dataB.ScienceNet != 6 || !dataB.HasEstimate || dataB.EstimateOnly {
		t.Fatalf("mixed row = %+v", dataB)
	}
	if len(dataB.Consumers) != 2 || dataB.Consumers[0].Science || !dataB.Consumers[1].Science {
		t.Fatalf("mixed consumer classification = %+v", dataB.Consumers)
	}
	if dataB.UnitPrice != "500.00 ISK" || dataB.TotalPrice != "5,500.00 ISK" || dataB.CostShare != "46.0%" {
		t.Fatalf("mixed cost = %+v", dataB)
	}

	if view.Total != "11,950.00 ISK" {
		t.Fatalf("purchase total = %q", view.Total)
	}
	if view.CopyText != "Tritanium\t70\nMexallon\t10\nDatacore B\t5" {
		t.Fatalf("multibuy copy text = %q", view.CopyText)
	}
	if !view.CopyReady || view.CopyCount != 3 || view.ExcludedEstimate != 12 {
		t.Fatalf("copy metadata = ready %v count %d estimate %d", view.CopyReady, view.CopyCount, view.ExcludedEstimate)
	}
	if len(view.NonMarket) != 1 || view.NonMarket[0].TypeID != 691 || view.NonMarket[0].Name != "Rifter Blueprint" ||
		view.NonMarket[0].Quantity != 6 {
		t.Fatalf("non-market inputs = %+v", view.NonMarket)
	}
	for _, want := range []string{"3 positive market line(s)", "12 science estimate", "1 non-market input"} {
		if !strings.Contains(view.CopyNote, want) {
			t.Fatalf("copy note %q missing %q", view.CopyNote, want)
		}
	}
}

func TestBuildPurchaseViewWithoutProjectionAndPartialQuotes(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	step := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Raitaru One"}}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 35, Quantity: 2, DestinationID: 777},
		},
	}
	science := scienceView{
		quotes:  map[int64]scienceQuote{34: {price: 10, updated: now.Add(-time.Hour)}},
		volumes: map[int64]float64{34: 0.01},
		T2: []scienceRow{{
			ScienceRequirement: pipeline.ScienceRequirement{Warning: "Invention data is unavailable."},
		}},
	}
	view := buildPurchaseViewAt(now, layout, layout, nil, map[int64]string{587: "Rifter", 34: "Tritanium", 35: "Pyerite"}, map[int64]string{777: "Raitaru One"}, science)
	if view.LiveKnown || view.LiveNote == "" {
		t.Fatalf("nil projection must be called out: %+v", view)
	}
	if len(view.Rows) != 2 || view.Rows[0].Net != 5 || view.Rows[1].Net != 2 || view.Rows[0].OnHand != 0 || view.Rows[0].Incoming != 0 {
		t.Fatalf("nil projection rows = %+v", view.Rows)
	}
	if view.Rows[0].UnitPrice != "10.00 ISK" || view.Rows[1].UnitPrice != "Unavailable" ||
		view.Rows[1].TotalPrice != "Unavailable" || view.Rows[1].CostShare != "—" || view.Rows[1].Volume != "—" {
		t.Fatalf("partial quote rows = %+v", view.Rows)
	}
	if view.Rows[0].QuoteAgeSort != "3600" || view.Rows[0].UnitPriceSort != "10" ||
		view.Rows[0].TotalPriceSort != "50" || view.Rows[0].CostShareSort != "100" || view.Rows[0].VolumeSort != "0.05" {
		t.Fatalf("partial quote sort values = %+v", view.Rows[0])
	}
	if view.Rows[1].UnitPriceSort != "" || view.Rows[1].TotalPriceSort != "" ||
		view.Rows[1].CostShareSort != "" || view.Rows[1].VolumeSort != "" || view.Rows[1].QuoteAgeSort != "" {
		t.Fatalf("missing quote sort values must be empty for last placement: %+v", view.Rows[1])
	}
	if view.Total != "Partial: 50.00 ISK" || !view.Incomplete || view.Rows[1].Reduced {
		t.Fatalf("partial total = %q incomplete %v", view.Total, view.Incomplete)
	}
	// A missing price still allows copying the positive whole quantity.
	if view.CopyText != "Tritanium\t5\nPyerite\t2" || !view.CopyReady {
		t.Fatalf("partial copy = %q ready %v", view.CopyText, view.CopyReady)
	}
}

func TestBuildPurchaseViewNoItemsAndOnlyEstimates(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	empty := buildPurchaseViewAt(now, pipeline.Layout{}, pipeline.Layout{}, &pipeline.JobProjection{}, nil, nil, scienceView{})
	if len(empty.Rows) != 0 || empty.Total != "0.00 ISK" || empty.Incomplete || empty.CopyReady || empty.CopyText != "" {
		t.Fatalf("empty purchase view = %+v", empty)
	}
	step := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 11400, Root: true, Kind: "blueprint"}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: 20172, Quantity: 8, Science: true}},
	}
	projection := &pipeline.JobProjection{Bought: []pipeline.BoughtQuantities{{
		TypeID: 20172, Requested: 8, Remaining: 8,
		Consumers: []pipeline.StepDemandQuantities{{ConsumerKey: "target:1", Requested: 8, Remaining: 8, Science: true}},
	}}}
	view := buildPurchaseViewAt(now, layout, layout, projection,
		map[int64]string{11400: "Jaguar", 20172: "Datacore A"},
		nil, scienceView{quotes: map[int64]scienceQuote{20172: {price: 1000, updated: now}}})
	if len(view.Rows) != 1 || !view.Rows[0].EstimateOnly || view.Rows[0].MarketNet != 0 {
		t.Fatalf("estimate-only view rows = %+v", view.Rows)
	}
	if view.CopyReady || view.CopyText != "" || !strings.Contains(view.CopyNote, "Nothing to copy") ||
		!strings.Contains(view.CopyNote, "8 science estimate") {
		t.Fatalf("estimate-only copy = ready %v text %q note %q", view.CopyReady, view.CopyText, view.CopyNote)
	}
}

func TestBuildPurchaseViewLoadsQuotesForCoveredGrossRowsAndMatchesScienceTotal(t *testing.T) {
	pool := openPipelinesTestDB(t)
	tx := scienceTestTx(t, pool)
	ctx := context.Background()
	now := time.Now().UTC()
	seedScienceT2SDE(t, tx)
	seedScienceQuotes(t, tx, now)
	if _, err := tx.Exec(ctx, `INSERT INTO sde_type_physics(type_id,mass,volume,capacity,portion_size) VALUES
		(20172,0,0.1,0,1),(93001,0,0.01,0,1)`); err != nil {
		t.Fatal(err)
	}
	req := pipeline.ScienceRequirement{
		StepKey: "target:7", Mode: "invent", ProductID: 11400, RecipeID: 11401,
		OriginID: 691, Probability: 0.3, BaseProbability: 0.3, ProbabilityMultiplier: 1,
		Attempts: 3, RunsPerCopy: 1, RequiredCopies: 1, ME: 2, TE: 4,
		Materials: []pipeline.ScienceMaterial{
			{TypeID: 20172, PerAttempt: 2, Quantity: 6, Expected: 4.2},
		},
	}
	step := pipeline.Step{Key: "target:7", TargetID: 7, ProductID: 11400, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Raitaru One"}}
	gross := pipeline.Layout{
		Steps:   []pipeline.Step{step},
		Science: []pipeline.ScienceRequirement{req},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:7", ProductID: 93001, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:7", ProductID: 20172, Quantity: 6, Science: true},
		},
	}
	live := pipeline.Layout{
		Steps:   []pipeline.Step{step},
		Science: []pipeline.ScienceRequirement{req},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:7", ProductID: 93001, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:7", ProductID: 20172, Quantity: 6, Science: true},
		},
	}
	projection := &pipeline.JobProjection{
		Gross: gross, Live: live,
		Bought: []pipeline.BoughtQuantities{
			{
				TypeID: 93001, Requested: 5, AllocatedHangar: 5, Allocated: 5, Remaining: 0,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:7", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 5, AllocatedHangar: 5,
				}},
			},
			{
				TypeID: 20172, Requested: 6, AllocatedHangar: 2, Allocated: 2, Remaining: 4,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:7", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 6, AllocatedHangar: 2, Remaining: 4, Science: true,
				}},
			},
		},
	}
	scienceView, err := loadScienceViewForQueue(ctx, tx, gross, residualBuyLayout(projection, live))
	if err != nil {
		t.Fatal(err)
	}
	names, _, err := loadLayoutNames(ctx, tx, gross)
	if err != nil {
		t.Fatal(err)
	}
	view := buildPurchaseViewAt(time.Now().UTC(), gross, live, projection, names, map[int64]string{777: "Raitaru One"}, scienceView)
	if len(view.Rows) != 2 {
		t.Fatalf("covered purchase rows = %+v", view.Rows)
	}
	rows := map[int64]purchaseItemView{}
	for _, row := range view.Rows {
		rows[row.TypeID] = row
	}
	coveredRow := rows[93001]
	if !coveredRow.Covered || coveredRow.GrossNoStock != 5 || coveredRow.Net != 0 ||
		coveredRow.UnitPrice != "10.00 ISK" || coveredRow.QuoteAge == "—" || coveredRow.Volume != "0 m³" {
		t.Fatalf("covered gross row missing quote or volume = %+v", coveredRow)
	}
	scienceRow := rows[20172]
	if scienceRow.Net != 4 || scienceRow.ScienceNet != 4 || scienceRow.MarketNet != 0 ||
		scienceRow.TotalPrice != "4,000.00 ISK" || scienceRow.Volume != "0.4 m³" {
		t.Fatalf("science covered row = %+v", scienceRow)
	}
	if view.Total != scienceView.PurchaseTotal || view.Total != "4,000.00 ISK" {
		t.Fatalf("purchase total %q, science purchase total %q", view.Total, scienceView.PurchaseTotal)
	}
}

func TestBuildPurchaseViewUsesExplicitScienceFlagForEqualReorderedConsumers(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	gross := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{
			// Same consumer, same destination, equal quantity: only the
			// explicit Science flags distinguish normal from estimate demand.
			{ConsumerKey: "target:1", ProductID: 20425, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 20425, Quantity: 5, Science: true},
			// A market buy whose SDE name is missing must not enter copy text.
			{ConsumerKey: "target:1", ProductID: 20426, Quantity: 4, DestinationID: 777},
		},
	}
	live := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 20425, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 20425, Quantity: 5, Science: true},
			{ConsumerKey: "target:1", ProductID: 20426, Quantity: 4, DestinationID: 777},
		},
	}
	projection := &pipeline.JobProjection{
		Gross: gross, Live: live,
		Bought: []pipeline.BoughtQuantities{
			{
				TypeID: 20425, Requested: 10, AllocatedHangar: 3, Allocated: 3, Remaining: 7,
				// Reordered: the science slice comes first and has a different
				// remainder from the normal slice with the same Requested qty.
				Consumers: []pipeline.StepDemandQuantities{
					{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, AllocatedHangar: 3, Remaining: 2, Science: true},
					{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, Remaining: 5},
				},
			},
			{
				TypeID: 20426, Requested: 4, Remaining: 4,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 4, Remaining: 4,
				}},
			},
		},
	}
	names := map[int64]string{587: "Rifter", 20425: "Equal Part"}
	science := scienceView{
		quotes: map[int64]scienceQuote{
			20425: {price: 10, updated: now.Add(-time.Hour)},
			20426: {price: 1, updated: now.Add(-time.Hour)},
		},
		volumes: map[int64]float64{20425: 0.5, 20426: 0.1},
	}
	view := buildPurchaseViewAt(now, gross, live, projection, names, map[int64]string{777: "Raitaru One"}, science)
	if len(view.Rows) != 2 {
		t.Fatalf("rows = %+v", view.Rows)
	}
	rows := map[int64]purchaseItemView{}
	for _, row := range view.Rows {
		rows[row.TypeID] = row
	}
	equal := rows[20425]
	if equal.Net != 7 || equal.MarketNet != 5 || equal.ScienceNet != 2 || !equal.HasEstimate || equal.EstimateOnly {
		t.Fatalf("equal consumer row = %+v", equal)
	}
	if len(equal.Consumers) != 2 {
		t.Fatalf("equal consumers = %+v", equal.Consumers)
	}
	// Sorted normal first, science second, both grouped at the same destination.
	if equal.Consumers[0].Science || equal.Consumers[0].Net != 5 || equal.Consumers[0].Destination != "Raitaru One" ||
		!equal.Consumers[1].Science || equal.Consumers[1].Net != 2 || equal.Consumers[1].Destination != "Raitaru One" ||
		equal.Consumers[1].OnHand != 3 {
		t.Fatalf("explicit science consumer grouping = %+v", equal.Consumers)
	}
	if view.CopyText != "Equal Part\t5" {
		t.Fatalf("copy text = %q, want only the normal market slice", view.CopyText)
	}
	if view.CopyCount != 1 || view.ExcludedEstimate != 2 {
		t.Fatalf("copy metadata = count %d estimate %d", view.CopyCount, view.ExcludedEstimate)
	}
	unnamed := rows[20426]
	if unnamed.Name != "Type #20426" || unnamed.Net != 4 {
		t.Fatalf("missing-name row = %+v", unnamed)
	}
	if strings.Contains(view.CopyText, "20426") || strings.Contains(view.CopyText, "Type #") {
		t.Fatalf("unresolved name entered copy text: %q", view.CopyText)
	}
	if !strings.Contains(view.CopyNote, "2 science estimate") || strings.Contains(view.CopyNote, "20426") ||
		strings.Contains(view.CopyNote, "Type #") {
		t.Fatalf("copy note = %q", view.CopyNote)
	}
}

func TestPurchaseTemplateRendersRowsExpansionCopyAndNonMarket(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	gross, live, projection := purchaseTestLayoutsAndProjection()
	names := map[int64]string{
		587: "Rifter", 34: "Tritanium", 35: "Pyerite", 36: "Mexallon",
		20172: "Datacore A", 20424: "Datacore B", 691: "Rifter Blueprint",
	}
	science := purchaseTestScience(now)
	science.Purchase = buildPurchaseViewAt(now, gross, live, projection, names, map[int64]string{777: "Raitaru One"}, science)
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Purchase job", Mode: "stock_target"}}
	v := &view{View: "purchase", Revision: 3, Selected: job, Science: science}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"Total to buy: <strong>11,950.00 ISK</strong>",
		"Gross no-stock", "On hand", "Incoming", "Net purchase", "Unit ISK", "Total ISK",
		"Volume", "Cost share", "Quote age",
		`role="columnheader"`, `data-pipeline-purchase-sort="item"`, `data-pipeline-purchase-sort="age"`,
		`data-pipeline-purchase-cell="net"`, `data-sort="350"`, `data-sort="1800"`,
		"Tritanium", "Pyerite", "Mexallon", "Datacore A", "Datacore B",
		"Covered", "Estimate", "Includes estimate",
		"Raitaru One", "Rifter production covered", "Stock applied", "Incoming applied",
		`class="pipeline-purchase-net" data-pipeline-plan-tip-trigger`,
		`aria-describedby="pipeline-purchase-tip-34"`, `id="pipeline-purchase-tip-34"`,
		`class="pipeline-plan-tip-content"`, "Gross 100 → net 70", "pipeline-purchase-tip-reasons",
		`data-copy data-copy-from="pipeline-purchase-multibuy"`,
		"Tritanium\t70", "Mexallon\t10", "Datacore B\t5",
		"Non-market inputs", "Rifter Blueprint", "source blueprint copies",
		"12 science estimate unit(s) excluded", "1 non-market input(s) excluded",
		"50.2%", "46.0%", "0.7 m³", "30 minutes ago",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("purchase template missing %q", want)
		}
	}
	for _, unwanted := range []string{
		"Pyerite\t", "Datacore A\t", "Rifter Blueprint\t",
		"Type #", "as of", "Why reduced", "pipeline-purchase-why",
	} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("purchase template contains unwanted %q", unwanted)
		}
	}
}
