package pipelines

import (
	"context"
	stdhtml "html"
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
	if tri.UnitPrice != "5.00 ISK" || tri.TotalPrice != "500.00 ISK" ||
		tri.RemainingPrice != "350.00 ISK" || tri.CostShare != "3.4%" {
		t.Fatalf("tritanium cost = unit %q total %q remaining %q share %q",
			tri.UnitPrice, tri.TotalPrice, tri.RemainingPrice, tri.CostShare)
	}
	if tri.Volume != "0.7 m³" || tri.QuoteAge != "30 minutes ago" ||
		tri.QuoteTitle != "Jita IV-4 best sell · 2026-12-21 11:30 UTC" {
		t.Fatalf("tritanium volume/quote = %q %q %q", tri.Volume, tri.QuoteAge, tri.QuoteTitle)
	}
	wantShare := "3.448276"
	if tri.UnitPriceSort != "5" || tri.TotalPriceSort != "500" || tri.RemainingPriceSort != "350" ||
		tri.VolumeSort != "0.7" || tri.CostShareSort != wantShare || tri.QuoteAgeSort != "1800" {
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
	if pyerite.TotalPrice != "100.00 ISK" || pyerite.RemainingPrice != "0.00 ISK" ||
		pyerite.CostShare != "0.7%" || pyerite.Volume != "0 m³" {
		t.Fatalf("covered row cost/volume = %q %q %q %q",
			pyerite.TotalPrice, pyerite.RemainingPrice, pyerite.CostShare, pyerite.Volume)
	}
	if pyerite.UnitPriceSort != "2" || pyerite.TotalPriceSort != "100" || pyerite.RemainingPriceSort != "0" ||
		pyerite.VolumeSort != "0" || pyerite.CostShareSort != "0.689655" || pyerite.QuoteAgeSort != "7200" {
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
	if dataA.TotalPrice != "8,000.00 ISK" || dataA.RemainingPrice != "6,000.00 ISK" ||
		dataA.CostShare != "55.2%" || dataA.Volume != "0.6 m³" {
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
	if dataB.UnitPrice != "500.00 ISK" || dataB.TotalPrice != "5,500.00 ISK" ||
		dataB.RemainingPrice != "5,500.00 ISK" || dataB.CostShare != "37.9%" {
		t.Fatalf("mixed cost = %+v", dataB)
	}

	if view.Total != "14,500.00 ISK" || view.RemainingTotal != "11,950.00 ISK" {
		t.Fatalf("purchase totals = gross %q remaining %q", view.Total, view.RemainingTotal)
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
	if view.Rows[0].RemainingPrice != "50.00 ISK" || view.Rows[0].RemainingPriceSort != "50" ||
		view.Rows[1].RemainingPrice != scienceUnavailable || view.Rows[1].RemainingPriceSort != "" {
		t.Fatalf("partial remaining prices = %+v", view.Rows)
	}
	if view.Total != "Partial: 50.00 ISK" || view.RemainingTotal != "Partial: 50.00 ISK" ||
		!view.Incomplete || view.Rows[1].Reduced {
		t.Fatalf("partial totals = gross %q remaining %q incomplete %v", view.Total, view.RemainingTotal, view.Incomplete)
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
		coveredRow.UnitPrice != "10.00 ISK" || coveredRow.TotalPrice != "50.00 ISK" ||
		coveredRow.RemainingPrice != "0.00 ISK" ||
		coveredRow.QuoteAge == "—" || coveredRow.Volume != "0 m³" {
		t.Fatalf("covered gross row missing quote or volume = %+v", coveredRow)
	}
	scienceRow := rows[20172]
	if scienceRow.Net != 4 || scienceRow.ScienceNet != 4 || scienceRow.MarketNet != 0 ||
		scienceRow.TotalPrice != "6,000.00 ISK" || scienceRow.RemainingPrice != "4,000.00 ISK" ||
		scienceRow.Volume != "0.4 m³" {
		t.Fatalf("science covered row = %+v", scienceRow)
	}
	if view.Total != "6,050.00 ISK" || view.RemainingTotal != scienceView.PurchaseTotal ||
		view.RemainingTotal != "4,000.00 ISK" {
		t.Fatalf("purchase gross total %q, remaining total %q, science purchase total %q",
			view.Total, view.RemainingTotal, scienceView.PurchaseTotal)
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
		"Gross total (includes stock): <strong>14,500.00 ISK</strong>",
		"Remaining spend: <strong>11,950.00 ISK</strong>",
		"Gross no-stock", "On hand", "Net / buy", "Unit cost", "Total cost (gross)", "Remaining spend",
		"Volume", "Cost share", "Gross cost by destination", "Remaining cost by destination",
		"Buy type", "Buy qty", "Source",
		`<table class="mk-table pipeline-purchase-table" data-nosort data-cards="off">`,
		`<th scope="col" data-pipeline-purchase-sort-col="item">`,
		`data-pipeline-purchase-sort="item"`, `data-pipeline-purchase-sort="remaining"`,
		`<tr class="pipeline-purchase-row" data-pipeline-purchase-type="34"`,
		`data-pipeline-purchase-cell="net"`, `data-pipeline-purchase-cell="total"`, `data-sort="500"`,
		`data-pipeline-purchase-cell="remaining"`, `data-sort="350"`,
		`data-pipeline-purchase-cell="onhand" data-sort="20"`,
		`<span class="pipeline-purchase-incoming" title="Incoming production" aria-label="Incoming production +10">+10</span>`,
		"Tritanium", "Pyerite", "Mexallon", "Datacore A", "Datacore B",
		"Covered", "Estimate", "Includes estimate",
		"Raitaru One", "Rifter production covered", "Stock applied", "Incoming applied",
		`class="pipeline-plan-product pipeline-purchase-name-trigger" data-pipeline-plan-tip-trigger aria-describedby="pipeline-purchase-tip-34" aria-label="Tritanium · show consumers, destinations and reductions"`,
		`class="pipeline-purchase-net" data-pipeline-plan-tip-trigger`,
		`class="pipeline-purchase-unit" data-pipeline-plan-tip-trigger aria-describedby="pipeline-purchase-cost-tip-34" aria-label="Unit cost 5.00 ISK for Tritanium · show price age, sources, courier and cost breakdown">5.00 ISK</button>`,
		`aria-describedby="pipeline-purchase-tip-34"`, `id="pipeline-purchase-tip-34"`,
		`id="pipeline-purchase-cost-tip-34"`,
		`class="pipeline-plan-tip-content pipeline-purchase-tip-content"`,
		`class="pipeline-plan-tip-content pipeline-purchase-cost-tip"`,
		"Gross 100 → net 70", "pipeline-purchase-tip-reasons",
		"Price age", "Price source", "Jita IV-4 best sell", "Courier off",
		`data-copy data-copy-from="pipeline-purchase-multibuy"`,
		"Tritanium\t70", "Mexallon\t10", "Datacore B\t5",
		"Non-market inputs", "Rifter Blueprint", "source blueprint copies",
		"12 science estimate unit(s) excluded", "1 non-market input(s) excluded",
		"55.2%", "37.9%", "0.7 m³", "30 minutes ago",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("purchase template missing %q", want)
		}
	}
	for _, unwanted := range []string{
		"Pyerite\t", "Datacore A\t", "Rifter Blueprint\t",
		"<details class=\"pipeline-purchase-item\"", "<summary class=\"pipeline-purchase-row\">",
		"Type #", "as of", "Why reduced", "pipeline-purchase-why",
		`data-pipeline-purchase-sort-col="incoming"`, `data-pipeline-purchase-sort-col="age"`,
		`data-pipeline-purchase-sort="incoming"`, `data-pipeline-purchase-sort="age"`,
		`data-pipeline-purchase-cell="incoming"`, `data-pipeline-purchase-cell="age"`,
		"Price age</button>", "Incoming</button>",
	} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("purchase template contains unwanted %q", unwanted)
		}
	}
	nameTipStart := strings.Index(html, `id="pipeline-purchase-tip-34"`)
	costTipStart := strings.Index(html, `id="pipeline-purchase-cost-tip-34"`)
	if nameTipStart < 0 || costTipStart <= nameTipStart {
		t.Fatalf("purchase tooltip sources out of order: name=%d cost=%d", nameTipStart, costTipStart)
	}
	nameTip := html[nameTipStart:costTipStart]
	for _, unwanted := range []string{"Science estimate", "Price age", "Price source", "Gross cost by destination", "Remaining cost by destination", "Courier off"} {
		if strings.Contains(nameTip, unwanted) {
			t.Fatalf("name tooltip still contains pricing detail %q", unwanted)
		}
	}
	costTip := html[costTipStart:]
	for _, want := range []string{"Science estimate", "Price age", "Price source", "Gross cost by destination", "Remaining cost by destination", "Courier off"} {
		if !strings.Contains(costTip, want) {
			t.Fatalf("unit cost tooltip missing pricing detail %q", want)
		}
	}
	if got := strings.Count(html, `class="pipeline-purchase-incoming"`); got != 2 {
		t.Fatalf("incoming second-line spans = %d, want positive incoming rows only", got)
	}
	if got := strings.Count(html, "Gross cost by destination"); got != 5 {
		t.Fatalf("gross breakdown headings = %d, want one for each of 5 rows", got)
	}
	if got := strings.Count(html, "Remaining cost by destination"); got != 3 {
		t.Fatalf("remaining breakdown headings = %d, want only rows whose remaining differs from gross", got)
	}
}

func purchaseTestPricing(settings pipeline.MaterialSettings,
	sell, buy map[int64]scienceQuote,
	names map[int64]string, volumes map[int64]float64,
	rates map[int64]courierRate, inventionID int64) *materialPricing {
	if settings.Default.Source == "" {
		settings.Default = pipeline.MaterialRule{Source: "sell", Percent: 100}
	}
	if settings.Overrides == nil {
		settings.Overrides = map[int64]pipeline.MaterialRule{}
	}
	if settings.Compressed == nil {
		settings.Compressed = map[int64]int64{}
	}
	if sell == nil {
		sell = map[int64]scienceQuote{}
	}
	if buy == nil {
		buy = map[int64]scienceQuote{}
	}
	return &materialPricing{
		settings: settings, buy: buy, sell: sell,
		names: names, volumes: volumes, rates: rates, inventionID: inventionID,
	}
}

func purchaseTestSingleSite(qty int64, siteID int64, siteName string) (pipeline.Layout, *pipeline.JobProjection) {
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: siteID, Name: siteName},
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: 34, Quantity: qty, DestinationID: siteID}},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: qty, Remaining: qty,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: siteID, DestinationLocationID: siteID,
				Requested: qty, Remaining: qty,
			}},
		}},
	}
	return layout, projection
}

func TestBuildPurchaseViewPricesPerSiteWithMaterialSettings(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	stepOne := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	stepTwo := pipeline.Step{
		Key: "target:2", TargetID: 2, ProductID: 588, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 778, Name: "Raitaru Two"},
	}
	gross := pipeline.Layout{
		Steps: []pipeline.Step{stepOne, stepTwo},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 3, DestinationID: 777},
			{ConsumerKey: "target:2", ProductID: 34, Quantity: 2, DestinationID: 778},
		},
	}
	projection := &pipeline.JobProjection{
		Gross: gross, Live: gross,
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 5, Remaining: 5,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 3, Remaining: 3},
				{ConsumerKey: "target:2", DestinationSiteID: 778, DestinationLocationID: 778, Requested: 2, Remaining: 2},
			},
		}},
	}
	names := map[int64]string{587: "Rifter", 588: "Rifter Two"}
	locations := map[int64]string{777: "Raitaru One", 778: "Raitaru Two"}
	settings := pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			34: {Source: "buy", Percent: 105, Courier: true},
		},
	}
	pricing := purchaseTestPricing(settings,
		map[int64]scienceQuote{34: {price: 150, updated: now.Add(-time.Hour)}},
		map[int64]scienceQuote{34: {price: 100, updated: now.Add(-3 * time.Hour)}},
		map[int64]string{34: "Tritanium"},
		map[int64]float64{34: 2},
		map[int64]courierRate{
			777: {isk: 500, m3: 100, percent: 2},
			778: {isk: 0, m3: 0, percent: 0},
		}, 123)
	science := scienceView{pricing: pricing}
	view := buildPurchaseViewAt(now, gross, gross, projection, names, locations, science)
	if view.Incomplete || view.Total != "564.00 ISK" || view.LiveNote != "" {
		t.Fatalf("priced purchase total = %q incomplete %v note %q", view.Total, view.Incomplete, view.LiveNote)
	}
	if len(view.Rows) != 1 {
		t.Fatalf("rows = %+v", view.Rows)
	}
	row := view.Rows[0]
	if row.TypeID != 34 || row.Name != "Tritanium" || row.RequiredQuantity != 5 || row.Net != 5 {
		t.Fatalf("original demand fields = %+v", row)
	}
	if row.PurchasableTypeID != 34 || row.PurchasableQuantity != 5 || row.Converted {
		t.Fatalf("unchanged purchasable fields = %+v", row)
	}
	// 3 * (100 * 105% + 2 * 500/100 + 150 * 2%) = 354 and
	// 2 * (100 * 105% + zero-rate courier) = 210, total 564.
	if row.UnitPrice != "112.80 ISK" || row.TotalPrice != "564.00 ISK" ||
		row.CostShare != "100.0%" || row.Volume != "10 m³" {
		t.Fatalf("priced row = unit %q total %q share %q volume %q", row.UnitPrice, row.TotalPrice, row.CostShare, row.Volume)
	}
	if row.UnitPriceSort != "112.8" || row.TotalPriceSort != "564" || row.VolumeSort != "10" ||
		row.CostShareSort != "100" || row.QuoteAgeSort != "10800" {
		t.Fatalf("priced sort values = unit %q total %q volume %q share %q age %q",
			row.UnitPriceSort, row.TotalPriceSort, row.VolumeSort, row.CostShareSort, row.QuoteAgeSort)
	}
	wantSource := "Jita IV-4 best buy × 105% + courier"
	if row.PriceSource != wantSource || row.QuoteAge != "3 hours ago" ||
		row.QuoteTitle != wantSource+" · 2026-12-22 09:00 UTC" || row.PriceIssue != "" {
		t.Fatalf("price source/age = source %q age %q title %q issue %q",
			row.PriceSource, row.QuoteAge, row.QuoteTitle, row.PriceIssue)
	}
	if len(row.Breakdown) != 2 {
		t.Fatalf("breakdown = %+v", row.Breakdown)
	}
	first, second := row.Breakdown[0], row.Breakdown[1]
	if first.SiteID != 777 || first.Destination != "Raitaru One" || first.Required != 3 ||
		first.RequiredMarket != 3 || first.RequiredScience != 0 || first.Quantity != 3 ||
		first.UnitPrice != "118.00 ISK" || first.BaseUnitPrice != "105.00 ISK" ||
		first.CourierUnitPrice != "13.00 ISK" || !first.CourierIncluded ||
		first.TotalPrice != "354.00 ISK" ||
		first.Volume != "6 m³" || first.QuoteAge != "3 hours ago" || first.Issue != "" {
		t.Fatalf("first site breakdown = %+v", first)
	}
	if second.SiteID != 778 || second.Destination != "Raitaru Two" || second.Required != 2 ||
		second.RequiredMarket != 2 || second.Quantity != 2 || second.UnitPrice != "105.00 ISK" ||
		second.BaseUnitPrice != "105.00 ISK" || second.CourierUnitPrice != "0.00 ISK" || !second.CourierIncluded ||
		second.TotalPrice != "210.00 ISK" ||
		second.Volume != "4 m³" || second.QuoteAge != "3 hours ago" || second.QuoteAgeSort != "10800" {
		t.Fatalf("second site breakdown = %+v", second)
	}
	if row.ExportTypeID != 34 || row.ExportName != "Tritanium" || row.ExportQuantity != 5 ||
		view.CopyText != "Tritanium\t5" || !view.CopyReady {
		t.Fatalf("export = text %q ready %v", view.CopyText, view.CopyReady)
	}

	// Courier off removes both courier terms: the override costs 105/unit.
	settings.Overrides[34] = pipeline.MaterialRule{Source: "buy", Percent: 105}
	pricingOff := purchaseTestPricing(settings,
		map[int64]scienceQuote{34: {price: 150, updated: now.Add(-time.Hour)}},
		map[int64]scienceQuote{34: {price: 100, updated: now.Add(-3 * time.Hour)}},
		map[int64]string{34: "Tritanium"}, map[int64]float64{34: 2},
		map[int64]courierRate{777: {isk: 500, m3: 100, percent: 2}, 778: {}}, 123)
	offView := buildPurchaseViewAt(now, gross, gross, projection, names, locations, scienceView{pricing: pricingOff})
	off := offView.Rows[0]
	if off.UnitPrice != "105.00 ISK" || off.TotalPrice != "525.00 ISK" || offView.Total != "525.00 ISK" ||
		off.PriceSource != "Jita IV-4 best buy × 105%" ||
		off.Breakdown[0].BaseUnitPrice != "105.00 ISK" ||
		off.Breakdown[0].CourierUnitPrice != "0.00 ISK" || off.Breakdown[0].CourierIncluded {
		t.Fatalf("courier off row = %+v total %q breakdown %+v", off, offView.Total, off.Breakdown[0])
	}
}

func TestBuildPurchaseViewPlanetaryDestinationPricesWithPIFees(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	step := pipeline.Step{
		Key: "planet:1", TargetID: 1, ProductID: 94000, Root: true, Kind: "planetary",
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{{ConsumerKey: "planet:1", ProductID: 34, Quantity: 4}},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 4, Remaining: 4,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "planet:1", Requested: 4, Remaining: 4,
			}},
		}},
	}
	names := map[int64]string{94000: "Bacteria", 34: "Bacteria"}
	settings := pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "fixed", Fixed: 100, Percent: 100, Courier: true},
	}
	pricing := purchaseTestPricing(settings,
		map[int64]scienceQuote{34: {price: 150, updated: now.Add(-time.Hour)}},
		nil, map[int64]string{34: "Bacteria"}, map[int64]float64{34: 2},
		map[int64]courierRate{}, 123)
	pricing.piFees = pipeline.PIFees{CustomsPct: 10, CourierISK: 500, CourierM3: 100, CourierPct: 2}
	view := buildPurchaseViewAt(now, layout, layout, projection, names, map[int64]string{},
		scienceView{pricing: pricing})
	if len(view.Rows) != 1 || view.Incomplete {
		t.Fatalf("planetary purchase = rows %+v incomplete %v total %q", view.Rows, view.Incomplete, view.Total)
	}
	row := view.Rows[0]
	// Fixed 100 + P1 import tax (400 * 10% * 50% = 20) +
	// PI courier (2 * 500/100 + 150 * 2% = 13) = 133 per unit.
	if row.UnitPrice != "133.00 ISK" || row.TotalPrice != "532.00 ISK" ||
		row.PriceSource != "Fixed Price + PI import tax + courier" ||
		view.Total != "532.00 ISK" {
		t.Fatalf("planetary row = unit %q total %q source %q view total %q issue %q",
			row.UnitPrice, row.TotalPrice, row.PriceSource, view.Total, row.PriceIssue)
	}
	if len(row.Consumers) != 1 || row.Consumers[0].Destination != "Planetary industry" {
		t.Fatalf("planetary consumers = %+v", row.Consumers)
	}
	if len(row.Breakdown) != 1 {
		t.Fatalf("planetary breakdown = %+v", row.Breakdown)
	}
	bd := row.Breakdown[0]
	if bd.SiteID != planetaryPricingSiteID || bd.Destination != "Planetary industry" ||
		bd.UnitPrice != "133.00 ISK" || bd.TotalPrice != "532.00 ISK" ||
		bd.BaseUnitPrice != "100.00 ISK" || bd.CustomsUnitPrice != "20.00 ISK" ||
		bd.CourierUnitPrice != "13.00 ISK" || !bd.CourierIncluded ||
		bd.Source != "Fixed Price + PI import tax + courier" ||
		bd.QuoteTitle != "Fixed Price + PI import tax + courier · 2026-12-22 11:00 UTC" {
		t.Fatalf("planetary breakdown = %+v", bd)
	}
	if !strings.Contains(row.SearchText, "Planetary industry") {
		t.Fatalf("planetary search text = %q", row.SearchText)
	}
}

func TestBuildPurchaseViewPlanetaryDestinationSeparatesFromUnknownSite(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	planetary := pipeline.Step{
		Key: "planet:1", TargetID: 1, ProductID: 94000, Root: true, Kind: "planetary",
	}
	unknown := pipeline.Step{
		Key: "target:2", TargetID: 2, ProductID: 588, Root: true, Kind: "blueprint",
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{planetary, unknown},
		Edges: []pipeline.Edge{
			{ConsumerKey: "planet:1", ProductID: 34, Quantity: 4},
			{ConsumerKey: "target:2", ProductID: 34, Quantity: 2},
		},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 6, Remaining: 6,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "planet:1", Requested: 4, Remaining: 4},
				{ConsumerKey: "target:2", Requested: 2, Remaining: 2},
			},
		}},
	}
	names := map[int64]string{94000: "Bacteria", 588: "Rifter", 34: "Bacteria"}
	pricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "fixed", Fixed: 100, Percent: 100, Courier: true},
	}, nil, nil, map[int64]string{34: "Bacteria"}, map[int64]float64{34: 2},
		map[int64]courierRate{}, 123)
	pricing.piFees = pipeline.PIFees{CustomsPct: 10, CourierISK: 500, CourierM3: 100}
	view := buildPurchaseViewAt(now, layout, layout, projection, names, map[int64]string{},
		scienceView{pricing: pricing})
	if !view.Incomplete || len(view.Rows) != 1 {
		t.Fatalf("planetary/unknown purchase = incomplete %v rows %+v", view.Incomplete, view.Rows)
	}
	row := view.Rows[0]
	if len(row.Consumers) != 2 ||
		row.Consumers[0].Destination != "Planetary industry" ||
		row.Consumers[1].Destination != "location unknown" {
		t.Fatalf("planetary/unknown consumers = %+v", row.Consumers)
	}
	if len(row.Breakdown) != 2 {
		t.Fatalf("planetary/unknown breakdown = %+v", row.Breakdown)
	}
	pi, missing := row.Breakdown[0], row.Breakdown[1]
	if pi.SiteID != planetaryPricingSiteID || pi.Destination != "Planetary industry" ||
		pi.Required != 4 || pi.UnitPrice != "130.00 ISK" ||
		pi.CustomsUnitPrice != "20.00 ISK" || pi.Issue != "" {
		t.Fatalf("planetary breakdown = %+v", pi)
	}
	if missing.SiteID != 0 || missing.Destination != "location unknown" ||
		missing.Required != 2 || missing.UnitPrice != scienceUnavailable ||
		missing.Issue != "missing or invalid destination courier rates" ||
		missing.CustomsUnitPrice != "" {
		t.Fatalf("non-PI unknown breakdown = %+v", missing)
	}
}

func TestBuildPurchaseViewFixedPriceAndMissingCourierQuote(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	layout, projection := purchaseTestSingleSite(2, 777, "Raitaru One")
	names := map[int64]string{587: "Rifter", 34: "Tritanium"}
	locations := map[int64]string{777: "Raitaru One"}

	fixedPricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "fixed", Fixed: 50, Percent: 100},
	}, nil, nil, map[int64]string{34: "Tritanium"}, map[int64]float64{34: 1},
		map[int64]courierRate{}, 123)
	fixedView := buildPurchaseViewAt(now, layout, layout, projection, names, locations, scienceView{pricing: fixedPricing})
	if fixedView.Incomplete || fixedView.Total != "100.00 ISK" {
		t.Fatalf("fixed price total = %q incomplete %v", fixedView.Total, fixedView.Incomplete)
	}
	fixed := fixedView.Rows[0]
	if fixed.UnitPrice != "50.00 ISK" || fixed.TotalPrice != "100.00 ISK" ||
		fixed.QuoteAge != "—" || fixed.QuoteTitle != "Fixed Price" || fixed.PriceSource != "Fixed Price" ||
		fixed.UnitPriceSort != "50" || fixed.TotalPriceSort != "100" || fixed.QuoteAgeSort != "" {
		t.Fatalf("fixed price row = %+v", fixed)
	}
	if fixed.Volume != "2 m³" || fixed.VolumeSort != "2" {
		t.Fatalf("fixed price volume = %q sort %q", fixed.Volume, fixed.VolumeSort)
	}
	if fixed.Breakdown[0].BaseUnitPrice != "50.00 ISK" ||
		fixed.Breakdown[0].CourierUnitPrice != "0.00 ISK" || fixed.Breakdown[0].CourierIncluded {
		t.Fatalf("fixed price base/courier = %+v", fixed.Breakdown[0])
	}

	missingPricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "fixed", Fixed: 50, Percent: 100, Courier: true},
	}, map[int64]scienceQuote{}, nil,
		map[int64]string{34: "Tritanium"}, map[int64]float64{34: 1},
		map[int64]courierRate{777: {isk: 0, m3: 0, percent: 2}}, 123)
	missingView := buildPurchaseViewAt(now, layout, layout, projection, names, locations, scienceView{pricing: missingPricing})
	if !missingView.Incomplete || missingView.Total != scienceUnavailable {
		t.Fatalf("missing courier quote total = %q incomplete %v", missingView.Total, missingView.Incomplete)
	}
	missing := missingView.Rows[0]
	if missing.UnitPrice != scienceUnavailable || missing.TotalPrice != scienceUnavailable ||
		missing.CostShare != "—" || missing.PriceIssue != "missing Jita IV-4 best sell quote for courier" ||
		missing.QuoteTitle != missing.PriceIssue || missing.QuoteAge != "—" ||
		missing.UnitPriceSort != "" || missing.TotalPriceSort != "" || missing.CostShareSort != "" {
		t.Fatalf("missing courier quote row = %+v", missing)
	}
	if len(missing.Breakdown) != 1 || missing.Breakdown[0].Issue != missing.PriceIssue ||
		missing.Breakdown[0].UnitPrice != scienceUnavailable || missing.Breakdown[0].TotalPrice != scienceUnavailable ||
		missing.Breakdown[0].BaseUnitPrice != "" || missing.Breakdown[0].CourierUnitPrice != "" ||
		missing.Breakdown[0].CourierIncluded {
		t.Fatalf("missing courier breakdown = %+v", missing.Breakdown)
	}
	// An unpriced row still exports its positive market quantity.
	if missingView.CopyText != "Tritanium\t2" || !missingView.CopyReady {
		t.Fatalf("missing quote copy = %q ready %v", missingView.CopyText, missingView.CopyReady)
	}
}

func TestBuildPurchaseViewCompressedGasOverridesAndBatchRoundingTable(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const normalID, compressedID = int64(30375), int64(30376)
	names := map[int64]string{587: "Rifter", normalID: "Fullerite-C50", compressedID: "Compressed Fullerite-C50"}
	locations := map[int64]string{777: "Raitaru One"}

	compressedSettings := pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			compressedID: {Source: "buy", Percent: 120, Courier: true},
			normalID:     {Source: "sell", Percent: 100},
		},
		Compressed: map[int64]int64{normalID: compressedID},
	}
	pricing := purchaseTestPricing(compressedSettings,
		map[int64]scienceQuote{
			normalID:     {price: 100, updated: now.Add(-5 * time.Hour)},
			compressedID: {price: 200, updated: now.Add(-time.Hour)},
		},
		map[int64]scienceQuote{compressedID: {price: 150, updated: now.Add(-2 * time.Hour)}},
		names,
		map[int64]float64{normalID: 1, compressedID: 0.1},
		map[int64]courierRate{777: {isk: 500, m3: 100, percent: 2}}, 123)

	gasLayout := func(quantity int64) (pipeline.Layout, *pipeline.JobProjection) {
		step := pipeline.Step{
			Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
			Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
		}
		layout := pipeline.Layout{
			Steps: []pipeline.Step{step},
			Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: normalID, Quantity: quantity, DestinationID: 777}},
		}
		projection := &pipeline.JobProjection{
			Bought: []pipeline.BoughtQuantities{{
				TypeID: normalID, Requested: quantity, Remaining: quantity,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: quantity, Remaining: quantity,
				}},
			}},
		}
		return layout, projection
	}
	gasView := func(p *materialPricing, quantity int64) purchaseView {
		layout, projection := gasLayout(quantity)
		return buildPurchaseViewAt(now, layout, layout, projection, names, locations, scienceView{pricing: p})
	}

	// 10 normal units require ceil(10 * 100 / 95) = 11 compressed units.
	view := gasView(pricing, 10)
	if view.Incomplete || view.Total != "2,029.50 ISK" {
		t.Fatalf("compressed gas total = %q incomplete %v", view.Total, view.Incomplete)
	}
	row := view.Rows[0]
	if row.TypeID != normalID || row.Name != "Fullerite-C50" ||
		row.Net != 10 || row.RequiredQuantity != 10 {
		t.Fatalf("compressed gas original demand = %+v", row)
	}
	if !row.Converted || row.PurchasableTypeID != compressedID ||
		row.PurchasableName != "Compressed Fullerite-C50" || row.PurchasableQuantity != 11 {
		t.Fatalf("compressed gas purchasable = %+v", row)
	}
	// Compressed override: 150 * 120% + 0.1 * 500/100 + 200 * 2% = 184.5.
	if row.UnitPrice != "184.50 ISK" || row.TotalPrice != "2,029.50 ISK" ||
		row.Volume != "1.1 m³" || row.VolumeSort != "1.1" ||
		row.UnitPriceSort != "184.5" || row.TotalPriceSort != "2029.5" {
		t.Fatalf("compressed gas cost = unit %q total %q volume %q", row.UnitPrice, row.TotalPrice, row.Volume)
	}
	wantSource := "Jita IV-4 best buy × 120% + courier"
	if row.PriceSource != wantSource || row.QuoteAge != "2 hours ago" ||
		row.QuoteTitle != wantSource+" · 2026-12-22 10:00 UTC" {
		t.Fatalf("compressed gas source = %q %q %q", row.PriceSource, row.QuoteAge, row.QuoteTitle)
	}
	if row.ExportTypeID != compressedID || row.ExportName != "Compressed Fullerite-C50" || row.ExportQuantity != 11 {
		t.Fatalf("compressed gas export = %d %q %d", row.ExportTypeID, row.ExportName, row.ExportQuantity)
	}
	if view.CopyText != "Compressed Fullerite-C50\t11" || !view.CopyReady {
		t.Fatalf("compressed gas copy = %q ready %v", view.CopyText, view.CopyReady)
	}
	if len(row.Breakdown) != 1 {
		t.Fatalf("compressed gas breakdown = %+v", row.Breakdown)
	}
	bd := row.Breakdown[0]
	if bd.Required != 10 || bd.Quantity != 11 || bd.TypeID != compressedID ||
		bd.Name != "Compressed Fullerite-C50" || bd.UnitPrice != "184.50 ISK" ||
		bd.BaseUnitPrice != "180.00 ISK" || bd.CourierUnitPrice != "4.50 ISK" || !bd.CourierIncluded ||
		bd.TotalPrice != "2,029.50 ISK" || bd.Volume != "1.1 m³" || bd.Source != wantSource {
		t.Fatalf("compressed gas breakdown row = %+v", bd)
	}

	// Uncompressed mode uses the normal gas override, quantity and volume.
	uncompressedSettings := compressedSettings
	uncompressedSettings.Compressed = map[int64]int64{}
	uncompressedSettings.Overrides = map[int64]pipeline.MaterialRule{
		normalID: {Source: "sell", Percent: 100},
	}
	uncompressed := purchaseTestPricing(uncompressedSettings,
		map[int64]scienceQuote{normalID: {price: 100, updated: now.Add(-5 * time.Hour)}},
		nil, names, map[int64]float64{normalID: 1},
		map[int64]courierRate{777: {isk: 500, m3: 100, percent: 2}}, 123)
	plainView := gasView(uncompressed, 10)
	plain := plainView.Rows[0]
	if plain.Converted || plain.PurchasableTypeID != normalID || plain.PurchasableQuantity != 10 ||
		plain.UnitPrice != "100.00 ISK" || plain.TotalPrice != "1,000.00 ISK" ||
		plain.Volume != "10 m³" || plain.ExportName != "Fullerite-C50" || plain.ExportQuantity != 10 {
		t.Fatalf("uncompressed gas row = %+v", plain)
	}
	if plainView.CopyText != "Fullerite-C50\t10" || plainView.Total != "1,000.00 ISK" {
		t.Fatalf("uncompressed gas copy/total = %q %q", plainView.CopyText, plainView.Total)
	}

	// Table of per-destination batch rounding: 1, 10, 95 and 96 normal units.
	for _, tc := range []struct {
		normal, compressed int64
	}{
		{1, 2}, {10, 11}, {95, 100}, {96, 102},
	} {
		tableView := gasView(pricing, tc.normal)
		got := tableView.Rows[0]
		if got.PurchasableQuantity != tc.compressed || got.ExportQuantity != tc.compressed {
			t.Fatalf("%d normal units = %d compressed (export %d), want %d",
				tc.normal, got.PurchasableQuantity, got.ExportQuantity, tc.compressed)
		}
		if got.TotalPrice != scienceISK(184.5*float64(tc.compressed)) {
			t.Fatalf("%d normal units total = %q", tc.normal, got.TotalPrice)
		}
	}

	// A covered row still prices its gross demand and gross gas batch while
	// its stock-adjusted remaining purchase is zero.
	coveredStep := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	coveredLayout := pipeline.Layout{
		Steps: []pipeline.Step{coveredStep},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: normalID, Quantity: 5, DestinationID: 777}},
	}
	coveredProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: normalID, Requested: 5, AllocatedHangar: 5, Allocated: 5, Remaining: 0,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 5, AllocatedHangar: 5,
			}},
		}},
	}
	coveredView := buildPurchaseViewAt(now, coveredLayout, coveredLayout, coveredProjection, names, locations, scienceView{pricing: pricing})
	covered := coveredView.Rows[0]
	if !covered.Covered || covered.PurchasableQuantity != 0 || covered.GrossPurchasableQuantity != 6 ||
		covered.ExportQuantity != 0 || covered.TotalPrice != "1,107.00 ISK" ||
		covered.RemainingPrice != "0.00 ISK" || covered.Volume != "0 m³" ||
		coveredView.Total != "1,107.00 ISK" || coveredView.RemainingTotal != "0.00 ISK" ||
		coveredView.CopyReady {
		t.Fatalf("covered compressed gas row = %+v copy ready %v totals %q/%q",
			covered, coveredView.CopyReady, coveredView.Total, coveredView.RemainingTotal)
	}
	if len(covered.GrossBreakdown) != 1 || covered.GrossBreakdown[0].Required != 5 ||
		covered.GrossBreakdown[0].Quantity != 6 || covered.GrossBreakdown[0].TotalPrice != "1,107.00 ISK" ||
		len(covered.Breakdown) != 1 || covered.Breakdown[0].Quantity != 0 {
		t.Fatalf("covered compressed gas breakdowns = gross %+v net %+v",
			covered.GrossBreakdown, covered.Breakdown)
	}
}

func TestBuildPurchaseViewCompressedGasGroupsLinesByDestination(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const normalID, compressedID = int64(30375), int64(30376)
	names := map[int64]string{normalID: "Fullerite-C50", compressedID: "Compressed Fullerite-C50"}
	pricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
		Compressed: map[int64]int64{normalID: compressedID},
	}, map[int64]scienceQuote{compressedID: {price: 200, updated: now.Add(-time.Hour)}},
		nil, names, map[int64]float64{compressedID: 0.1}, map[int64]courierRate{}, 123)

	build := func(edges []pipeline.Edge, consumers []pipeline.StepDemandQuantities, steps []pipeline.Step) purchaseView {
		layout := pipeline.Layout{Steps: steps, Edges: edges}
		projection := &pipeline.JobProjection{
			Gross: layout, Live: layout,
			Bought: []pipeline.BoughtQuantities{{TypeID: normalID, Requested: 10, Remaining: 10, Consumers: consumers}},
		}
		return buildPurchaseViewAt(now, layout, layout, projection, names,
			map[int64]string{777: "Raitaru One", 778: "Raitaru Two"}, scienceView{pricing: pricing})
	}
	stepOne := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Raitaru One"}}
	stepTwo := pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 588, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Raitaru One"}}

	// Two lines of 5 at one destination round once to 11 compressed.
	sameSite := build([]pipeline.Edge{
		{ConsumerKey: "target:1", ProductID: normalID, Quantity: 5, DestinationID: 777},
		{ConsumerKey: "target:2", ProductID: normalID, Quantity: 5, DestinationID: 777},
	}, []pipeline.StepDemandQuantities{
		{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, Remaining: 5},
		{ConsumerKey: "target:2", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, Remaining: 5},
	}, []pipeline.Step{stepOne, stepTwo})
	row := sameSite.Rows[0]
	if row.PurchasableQuantity != 11 || row.ExportQuantity != 11 || len(row.Breakdown) != 1 ||
		row.Breakdown[0].Required != 10 || row.Breakdown[0].Quantity != 11 {
		t.Fatalf("same-site batch rounding row = %+v", row)
	}
	if sameSite.CopyText != "Compressed Fullerite-C50\t11" {
		t.Fatalf("same-site copy = %q", sameSite.CopyText)
	}

	// Separate destinations round separately: ceil(5) + ceil(5) = 6 + 6.
	otherSiteStep := pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 588, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 778, Name: "Raitaru Two"}}
	differentSites := build([]pipeline.Edge{
		{ConsumerKey: "target:1", ProductID: normalID, Quantity: 5, DestinationID: 777},
		{ConsumerKey: "target:2", ProductID: normalID, Quantity: 5, DestinationID: 778},
	}, []pipeline.StepDemandQuantities{
		{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, Remaining: 5},
		{ConsumerKey: "target:2", DestinationSiteID: 778, DestinationLocationID: 778, Requested: 5, Remaining: 5},
	}, []pipeline.Step{stepOne, otherSiteStep})
	split := differentSites.Rows[0]
	if split.PurchasableQuantity != 12 || len(split.Breakdown) != 2 ||
		split.Breakdown[0].Quantity != 6 || split.Breakdown[1].Quantity != 6 {
		t.Fatalf("separate-destination batch rounding row = %+v", split)
	}
}

func TestBuildPurchaseViewCompressedGasUsesInventionSiteAndExcludesEstimatesFromExport(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const normalID, compressedID = int64(30375), int64(30376)
	names := map[int64]string{
		587: "Rifter", 30375: "Fullerite-C50", 30376: "Compressed Fullerite-C50",
		20172: "Datacore A",
	}
	locations := map[int64]string{777: "Raitaru One", 123: "Invention Lab"}

	// Science consumables are consumed and priced at pricing.inventionID even
	// when a legacy consumer edge still carries the manufacturing destination.
	sciencePricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			20172: {Source: "sell", Percent: 100, Courier: true},
		},
	}, map[int64]scienceQuote{20172: {price: 100, updated: now.Add(-2 * time.Hour)}},
		nil, names, map[int64]float64{20172: 1},
		map[int64]courierRate{123: {isk: 500, m3: 100, percent: 2}}, 123)
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	scienceLayout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 20172, Quantity: 5, Science: true, DestinationID: 777},
		},
	}
	scienceProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 20172, Requested: 5, Remaining: 5,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 5, Remaining: 5, Science: true,
			}},
		}},
	}
	inventionView := buildPurchaseViewAt(now, scienceLayout, scienceLayout, scienceProjection,
		names, locations, scienceView{pricing: sciencePricing})
	if inventionView.Incomplete || inventionView.Total != "535.00 ISK" {
		t.Fatalf("invention site total = %q incomplete %v rows %+v", inventionView.Total, inventionView.Incomplete, inventionView.Rows)
	}
	row := inventionView.Rows[0]
	if len(row.Breakdown) != 1 || row.Breakdown[0].SiteID != 123 ||
		row.Breakdown[0].Destination != "Invention Lab" || row.Breakdown[0].UnitPrice != "107.00 ISK" ||
		row.Breakdown[0].TotalPrice != "535.00 ISK" {
		t.Fatalf("invention site breakdown = %+v", row.Breakdown)
	}
	if len(row.Consumers) != 1 || row.Consumers[0].Destination != "Invention Lab" {
		t.Fatalf("science consumer destination = %+v, want invention site", row.Consumers)
	}

	// Mixed market and science lines at one pricing site aggregate before the
	// batch ceil for cost/volume, but the export keeps only the market batch.
	mixedPricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
		Compressed: map[int64]int64{normalID: compressedID},
	}, map[int64]scienceQuote{compressedID: {price: 200, updated: now.Add(-time.Hour)}},
		nil, names, map[int64]float64{normalID: 1, compressedID: 0.1},
		map[int64]courierRate{}, 777)
	mixedLayout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: normalID, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: normalID, Quantity: 5, Science: true, DestinationID: 777},
		},
	}
	mixedProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: normalID, Requested: 10, Remaining: 10,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, Remaining: 5},
				{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 5, Remaining: 5, Science: true},
			},
		}},
	}
	mixed := buildPurchaseViewAt(now, mixedLayout, mixedLayout, mixedProjection,
		names, locations, scienceView{pricing: mixedPricing})
	mixedRow := mixed.Rows[0]
	if mixedRow.MarketNet != 5 || mixedRow.ScienceNet != 5 || mixedRow.PurchasableQuantity != 11 ||
		mixedRow.ExportQuantity != 6 || mixedRow.ExportName != "Compressed Fullerite-C50" {
		t.Fatalf("mixed gas row = market %d science %d buy %d export %d %q",
			mixedRow.MarketNet, mixedRow.ScienceNet, mixedRow.PurchasableQuantity,
			mixedRow.ExportQuantity, mixedRow.ExportName)
	}
	if mixed.CopyText != "Compressed Fullerite-C50\t6" || mixed.ExcludedEstimate != 5 ||
		mixedRow.TotalPrice != "2,200.00 ISK" {
		t.Fatalf("mixed gas export = copy %q estimate %d total %q",
			mixed.CopyText, mixed.ExcludedEstimate, mixedRow.TotalPrice)
	}
}

func TestBuildPurchaseViewUsesSelectedSourceAndReportsGasMappingIssue(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	layout, projection := purchaseTestSingleSite(2, 777, "Raitaru One")
	names := map[int64]string{587: "Rifter", 34: "Tritanium"}
	locations := map[int64]string{777: "Raitaru One"}

	// The row quote and age follow the configured buy source, not the
	// stored sell quote that the legacy path used.
	buyPricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			34: {Source: "buy", Percent: 100},
		},
	}, map[int64]scienceQuote{34: {price: 20, updated: now.Add(-10 * time.Minute)}},
		map[int64]scienceQuote{34: {price: 10, updated: now.Add(-45 * time.Minute)}},
		map[int64]string{34: "Tritanium"}, map[int64]float64{34: 0.5},
		map[int64]courierRate{}, 123)
	legacyQuotes := scienceView{
		pricing: buyPricing,
		quotes:  map[int64]scienceQuote{34: {price: 999, updated: now.Add(-time.Second)}},
	}
	buyView := buildPurchaseViewAt(now, layout, layout, projection, names, locations, legacyQuotes)
	row := buyView.Rows[0]
	if row.UnitPrice != "10.00 ISK" || row.TotalPrice != "20.00 ISK" ||
		row.QuoteAge != "45 minutes ago" || row.QuoteAgeSort != "2700" ||
		row.PriceSource != "Jita IV-4 best buy" ||
		row.QuoteTitle != "Jita IV-4 best buy · 2026-12-22 11:15 UTC" ||
		row.Volume != "1 m³" || row.VolumeSort != "1" {
		t.Fatalf("selected source row = %+v", row)
	}
	if len(row.Breakdown) != 1 || row.Breakdown[0].Source != "Jita IV-4 best buy" ||
		row.Breakdown[0].QuoteAge != "45 minutes ago" {
		t.Fatalf("selected source breakdown = %+v", row.Breakdown)
	}

	// A stale gas mapping is unavailable with its reason, never zero cost.
	const normalID, compressedID = int64(30375), int64(30376)
	gasNames := map[int64]string{587: "Rifter", normalID: "Fullerite-C50", compressedID: "Compressed Fullerite-C50"}
	stalePricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
		Compressed: map[int64]int64{normalID: -compressedID},
	}, map[int64]scienceQuote{compressedID: {price: 200, updated: now.Add(-time.Hour)}},
		nil, gasNames, map[int64]float64{compressedID: 0.1}, map[int64]courierRate{}, 123)
	gasStep := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	gasLayout := pipeline.Layout{
		Steps: []pipeline.Step{gasStep},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: normalID, Quantity: 2, DestinationID: 777}},
	}
	gasProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: normalID, Requested: 2, Remaining: 2,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 2, Remaining: 2,
			}},
		}},
	}
	staleView := buildPurchaseViewAt(now, gasLayout, gasLayout, gasProjection,
		gasNames, locations, scienceView{pricing: stalePricing})
	if !staleView.Incomplete || staleView.Total != scienceUnavailable {
		t.Fatalf("stale gas mapping total = %q incomplete %v", staleView.Total, staleView.Incomplete)
	}
	gasRow := staleView.Rows[0]
	wantIssue := "gas mapping unavailable; review Gas settings"
	if gasRow.UnitPrice != scienceUnavailable || gasRow.TotalPrice != scienceUnavailable ||
		gasRow.CostShare != "—" || gasRow.PriceIssue != wantIssue ||
		gasRow.QuoteTitle != wantIssue || gasRow.QuoteAge != "—" || gasRow.QuoteAgeSort != "" {
		t.Fatalf("stale gas mapping row = %+v", gasRow)
	}
	if len(gasRow.Breakdown) != 1 || gasRow.Breakdown[0].Issue != wantIssue ||
		gasRow.Breakdown[0].UnitPrice != scienceUnavailable ||
		gasRow.Breakdown[0].BaseUnitPrice != "" || gasRow.Breakdown[0].CourierUnitPrice != "" ||
		gasRow.Breakdown[0].CourierIncluded {
		t.Fatalf("stale gas mapping breakdown = %+v", gasRow.Breakdown)
	}
	// An unmapped compressed type never falls back to exporting the normal gas.
	if staleView.CopyText != "" || staleView.CopyReady || gasRow.ExportQuantity != 0 || gasRow.ExportTypeID != 0 {
		t.Fatalf("stale gas mapping export = copy %q ready %v export %d type %d",
			staleView.CopyText, staleView.CopyReady, gasRow.ExportQuantity, gasRow.ExportTypeID)
	}

	// A valid compressed mapping with only a missing quote still exports its
	// valid purchasable quantity.
	missingQuotePricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
		Compressed: map[int64]int64{normalID: compressedID},
	}, map[int64]scienceQuote{}, nil, gasNames,
		map[int64]float64{normalID: 1, compressedID: 0.1}, map[int64]courierRate{}, 123)
	missingQuoteView := buildPurchaseViewAt(now, gasLayout, gasLayout, gasProjection,
		gasNames, locations, scienceView{pricing: missingQuotePricing})
	if !missingQuoteView.Incomplete || missingQuoteView.Total != scienceUnavailable {
		t.Fatalf("gas missing quote total = %q incomplete %v", missingQuoteView.Total, missingQuoteView.Incomplete)
	}
	missingGas := missingQuoteView.Rows[0]
	if missingGas.UnitPrice != scienceUnavailable || missingGas.PriceIssue != "missing Jita IV-4 best sell quote" ||
		len(missingGas.Breakdown) != 1 || missingGas.Breakdown[0].Quantity != 3 ||
		missingGas.Breakdown[0].Issue != "missing Jita IV-4 best sell quote" {
		t.Fatalf("gas missing quote row = %+v", missingGas)
	}
	if missingQuoteView.CopyText != "Compressed Fullerite-C50\t3" || !missingQuoteView.CopyReady ||
		missingGas.ExportTypeID != compressedID || missingGas.ExportQuantity != 3 {
		t.Fatalf("gas missing quote export = copy %q ready %v type %d qty %d",
			missingQuoteView.CopyText, missingQuoteView.CopyReady, missingGas.ExportTypeID, missingGas.ExportQuantity)
	}

	// Overflowing compressed quantity is unavailable and never exports normal gas.
	overflowStep := gasStep
	overflowLayout := pipeline.Layout{
		Steps: []pipeline.Step{overflowStep},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: normalID, Quantity: 9_000_000_000_000_000_000, DestinationID: 777}},
	}
	overflowProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: normalID, Requested: 9_000_000_000_000_000_000, Remaining: 9_000_000_000_000_000_000,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 9_000_000_000_000_000_000, Remaining: 9_000_000_000_000_000_000,
			}},
		}},
	}
	overflowPricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
		Compressed: map[int64]int64{normalID: compressedID},
	}, map[int64]scienceQuote{compressedID: {price: 200, updated: now.Add(-time.Hour)}},
		nil, gasNames, map[int64]float64{compressedID: 0.1}, map[int64]courierRate{}, 123)
	overflowView := buildPurchaseViewAt(now, overflowLayout, overflowLayout, overflowProjection,
		gasNames, locations, scienceView{pricing: overflowPricing})
	overflowRow := overflowView.Rows[0]
	if !overflowView.Incomplete || overflowView.Total != scienceUnavailable ||
		overflowView.RemainingTotal != scienceUnavailable || overflowRow.RemainingPrice != scienceUnavailable ||
		overflowRow.UnitPrice != scienceUnavailable || overflowRow.PriceIssue == "" ||
		overflowRow.PriceIssue != overflowRow.Breakdown[0].Issue ||
		overflowRow.PriceIssue != overflowRow.GrossBreakdown[0].Issue {
		t.Fatalf("overflow row = total %q incomplete %v row %+v",
			overflowView.Total, overflowView.Incomplete, overflowRow)
	}
	if overflowView.CopyText != "" || overflowView.CopyReady || overflowRow.ExportQuantity != 0 {
		t.Fatalf("gas overflow export = copy %q ready %v qty %d",
			overflowView.CopyText, overflowView.CopyReady, overflowRow.ExportQuantity)
	}
}

func TestBuildPurchaseViewScienceUsesZeroInventionSiteAndGuardsSums(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	names := map[int64]string{587: "Rifter", 20172: "Datacore A", 34: "Tritanium"}
	locations := map[int64]string{777: "Raitaru One"}
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	scienceLayout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: 20172, Quantity: 5, Science: true, DestinationID: 777}},
	}
	scienceProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 20172, Requested: 5, Remaining: 5,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 5, Remaining: 5, Science: true,
			}},
		}},
	}
	// inventionID 0 must price at site 0, never fall back to the manufacturing
	// site 777 even when 777 has valid courier rates.
	zeroInvention := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			20172: {Source: "sell", Percent: 100, Courier: true},
		},
	}, map[int64]scienceQuote{20172: {price: 100, updated: now.Add(-time.Hour)}},
		nil, names, map[int64]float64{20172: 1},
		map[int64]courierRate{777: {isk: 500, m3: 100, percent: 2}}, 0)
	zeroView := buildPurchaseViewAt(now, scienceLayout, scienceLayout, scienceProjection,
		names, locations, scienceView{pricing: zeroInvention})
	zeroRow := zeroView.Rows[0]
	if zeroRow.UnitPrice != scienceUnavailable || zeroRow.PriceIssue != "missing or invalid destination courier rates" ||
		len(zeroRow.Breakdown) != 1 || zeroRow.Breakdown[0].SiteID != 0 ||
		zeroRow.Breakdown[0].Issue != zeroRow.PriceIssue {
		t.Fatalf("zero invention site row = %+v", zeroRow)
	}

	// Summing a finite per-site cost pair that overflows float64 marks the row
	// unavailable instead of leaking an infinite total or share.
	layout := pipeline.Layout{
		Steps: []pipeline.Step{
			step,
			{Key: "target:2", TargetID: 2, ProductID: 588, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 778, Name: "Raitaru Two"}},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 1, DestinationID: 777},
			{ConsumerKey: "target:2", ProductID: 34, Quantity: 1, DestinationID: 778},
		},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 2, Remaining: 2,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 1, Remaining: 1},
				{ConsumerKey: "target:2", DestinationSiteID: 778, DestinationLocationID: 778, Requested: 1, Remaining: 1},
			},
		}},
	}
	hugePricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
	}, map[int64]scienceQuote{34: {price: 1e308, updated: now.Add(-time.Hour)}},
		nil, names, map[int64]float64{34: 1},
		map[int64]courierRate{}, 123)
	hugeView := buildPurchaseViewAt(now, layout, layout, projection,
		names, map[int64]string{777: "Raitaru One", 778: "Raitaru Two"},
		scienceView{pricing: hugePricing})
	hugeRow := hugeView.Rows[0]
	if !hugeView.Incomplete || hugeView.Total != scienceUnavailable ||
		hugeRow.UnitPrice != scienceUnavailable || hugeRow.TotalPrice != scienceUnavailable ||
		hugeRow.PriceIssue != "material cost overflow" {
		t.Fatalf("overflow cost row = total %q incomplete %v row %+v",
			hugeView.Total, hugeView.Incomplete, hugeRow)
	}
}

func TestBuildPurchaseViewScienceConsumersUseInventionSiteDestination(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const datacoreID, decryptorID = int64(20172), int64(20425)
	names := map[int64]string{
		587: "Rifter", datacoreID: "Datacore A", decryptorID: "Augmentation Decryptor",
	}
	locations := map[int64]string{
		888: "1DH-SX - 888 Equip Drone Ammo", 9000: "1DH-SX - 888 Equip Drone Ammo",
		555: "F2OY-X - Copy Invention", 5550: "F2OY-X - Copy Invention",
	}
	pricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
	}, map[int64]scienceQuote{
		datacoreID:  {price: 100, updated: now.Add(-time.Hour)},
		decryptorID: {price: 500, updated: now.Add(-time.Hour)},
	}, nil, names, map[int64]float64{datacoreID: 0.1, decryptorID: 0.1},
		map[int64]courierRate{}, 555)
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 888, Name: "1DH-SX - 888 Equip Drone Ammo"},
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: datacoreID, Quantity: 8, Science: true, DestinationID: 555},
			{ConsumerKey: "target:1", ProductID: decryptorID, Quantity: 3, Science: true, DestinationID: 555},
		},
	}
	projection := &pipeline.JobProjection{
		Gross: layout, Live: layout,
		Steps: map[string]pipeline.StepProjection{
			"target:1": {StepKey: "target:1", ProductID: 587, SiteID: 888, LocationID: 9000},
		},
		Bought: []pipeline.BoughtQuantities{
			{TypeID: datacoreID, Requested: 8, Remaining: 8,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 555, DestinationLocationID: 5550,
					Requested: 8, Remaining: 8, Science: true,
				}}},
			{TypeID: decryptorID, Requested: 3, Remaining: 3,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 555, DestinationLocationID: 5550,
					Requested: 3, Remaining: 3, Science: true,
				}}},
		},
	}
	view := buildPurchaseViewAt(now, layout, layout, projection, names, locations,
		scienceView{pricing: pricing})
	if len(view.Rows) != 2 {
		t.Fatalf("invention purchase rows = %+v, want 2", view.Rows)
	}
	for _, row := range view.Rows {
		if len(row.Consumers) != 1 || row.Consumers[0].Destination != "F2OY-X - Copy Invention" {
			t.Fatalf("%s consumer destination = %+v, want invention site", row.Name, row.Consumers)
		}
		if len(row.Breakdown) != 1 || row.Breakdown[0].SiteID != 555 ||
			row.Breakdown[0].Destination != "F2OY-X - Copy Invention" {
			t.Fatalf("%s pricing destination = %+v, want invention site", row.Name, row.Breakdown)
		}
		if strings.Contains(row.SearchText, "1DH-SX") {
			t.Fatalf("%s science destination leaked manufacturing site: %q", row.Name, row.SearchText)
		}
	}
}

func TestPurchaseTemplateRendersConversionBreakdownAndSource(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const normalID, compressedID = int64(30375), int64(30376)
	names := map[int64]string{587: "Rifter", normalID: "Fullerite-C50", compressedID: "Compressed Fullerite-C50"}
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	gross := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: normalID, Quantity: 10, DestinationID: 777}},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: normalID, Requested: 10, Remaining: 10,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 10, Remaining: 10,
			}},
		}},
	}
	pricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			compressedID: {Source: "buy", Percent: 120, Courier: true},
		},
		Compressed: map[int64]int64{normalID: compressedID},
	}, map[int64]scienceQuote{compressedID: {price: 200, updated: now.Add(-time.Hour)}},
		map[int64]scienceQuote{compressedID: {price: 150, updated: now.Add(-2 * time.Hour)}},
		names, map[int64]float64{normalID: 1, compressedID: 0.1},
		map[int64]courierRate{777: {isk: 500, m3: 100, percent: 2}}, 123)
	science := scienceView{pricing: pricing}
	science.Purchase = buildPurchaseViewAt(now, gross, gross, projection, names,
		map[int64]string{777: "Raitaru One"}, science)
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Gas job", Mode: "stock_target"}}
	v := &view{View: "purchase", Revision: 3, Selected: job, Science: science}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	rendered := stdhtml.UnescapeString(out.String())
	for _, want := range []string{
		"Net / buy", "Buy 11 Compressed Fullerite-C50", "→ Compressed Fullerite-C50",
		"Gross cost by destination", "Buy type", "Buy qty", "Price age",
		"Jita IV-4 best buy × 120% + courier", "184.50 ISK", "180.00 ISK + 4.50 ISK courier", "2,029.50 ISK",
		"1.1 m³", "2 hours ago", "Compressed Fullerite-C50\t11",
		"Gross total (includes stock): <strong>2,029.50 ISK</strong>",
		"Remaining spend: <strong>2,029.50 ISK</strong>",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("converted purchase template missing %q", want)
		}
	}
	if strings.Contains(rendered, "Remaining cost by destination") {
		t.Fatal("identical remaining breakdown should be omitted when remaining matches gross")
	}
}

func TestBuildPurchaseViewGrossCostIncludesStockedUnitsAndCourier(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	names := map[int64]string{587: "Rifter", 588: "Rifter Two", 34: "Tritanium"}
	locations := map[int64]string{777: "Raitaru One", 778: "Raitaru Two"}
	stepOne := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	stepTwo := pipeline.Step{
		Key: "target:2", TargetID: 2, ProductID: 588, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 778, Name: "Raitaru Two"},
	}
	pricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			34: {Source: "buy", Percent: 105, Courier: true},
		},
	}, map[int64]scienceQuote{34: {price: 150, updated: now.Add(-time.Hour)}},
		map[int64]scienceQuote{34: {price: 100, updated: now.Add(-3 * time.Hour)}},
		map[int64]string{34: "Tritanium"}, map[int64]float64{34: 2},
		map[int64]courierRate{
			777: {isk: 500, m3: 100, percent: 2},
			778: {isk: 0, m3: 0, percent: 0},
		}, 123)

	// Fully stocked at one destination: gross still pays base + courier per
	// unit while remaining spend is zero.
	fullLayout := pipeline.Layout{
		Steps: []pipeline.Step{stepOne},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: 34, Quantity: 3, DestinationID: 777}},
	}
	fullProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 3, AllocatedHangar: 3, Allocated: 3, Remaining: 0,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 3, AllocatedHangar: 3,
			}},
		}},
	}
	full := buildPurchaseViewAt(now, fullLayout, fullLayout, fullProjection, names, locations,
		scienceView{pricing: pricing})
	fullRow := full.Rows[0]
	if fullRow.TotalPrice != "354.00 ISK" || fullRow.RemainingPrice != "0.00 ISK" ||
		fullRow.RemainingPriceSort != "0" ||
		fullRow.UnitPrice != "118.00 ISK" || fullRow.CostShare != "100.0%" ||
		fullRow.PurchasableQuantity != 0 || fullRow.GrossPurchasableQuantity != 3 ||
		fullRow.Volume != "0 m³" || full.Total != "354.00 ISK" || full.RemainingTotal != "0.00 ISK" ||
		full.CopyReady {
		t.Fatalf("fully stocked gross row = %+v totals %q/%q copy %v",
			fullRow, full.Total, full.RemainingTotal, full.CopyReady)
	}
	if len(fullRow.GrossBreakdown) != 1 {
		t.Fatalf("fully stocked gross breakdown = %+v", fullRow.GrossBreakdown)
	}
	fullGross := fullRow.GrossBreakdown[0]
	if fullGross.SiteID != 777 || fullGross.Required != 3 || fullGross.Quantity != 3 ||
		fullGross.UnitPrice != "118.00 ISK" || fullGross.BaseUnitPrice != "105.00 ISK" ||
		fullGross.CourierUnitPrice != "13.00 ISK" || !fullGross.CourierIncluded ||
		fullGross.TotalPrice != "354.00 ISK" {
		t.Fatalf("fully stocked gross courier breakdown = %+v", fullGross)
	}
	if len(fullRow.Breakdown) != 1 || fullRow.Breakdown[0].Required != 0 ||
		fullRow.Breakdown[0].TotalPrice != "0.00 ISK" {
		t.Fatalf("fully stocked net breakdown = %+v", fullRow.Breakdown)
	}

	// Partly stocked across two destinations: gross courier runs at each
	// consuming site, remaining spend covers only the shortfall.
	partLayout := pipeline.Layout{
		Steps: []pipeline.Step{stepOne, stepTwo},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 3, DestinationID: 777},
			{ConsumerKey: "target:2", ProductID: 34, Quantity: 2, DestinationID: 778},
		},
	}
	partProjection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 5, AllocatedHangar: 4, Allocated: 4, Remaining: 1,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 3, AllocatedHangar: 3},
				{ConsumerKey: "target:2", DestinationSiteID: 778, DestinationLocationID: 778, Requested: 2, AllocatedHangar: 1, Remaining: 1},
			},
		}},
	}
	part := buildPurchaseViewAt(now, partLayout, partLayout, partProjection, names, locations,
		scienceView{pricing: pricing})
	partRow := part.Rows[0]
	if partRow.TotalPrice != "564.00 ISK" || partRow.RemainingPrice != "105.00 ISK" ||
		partRow.RemainingPriceSort != "105" ||
		partRow.UnitPrice != "112.80 ISK" || part.Total != "564.00 ISK" ||
		part.RemainingTotal != "105.00 ISK" || partRow.PurchasableQuantity != 1 ||
		partRow.GrossPurchasableQuantity != 5 || partRow.Volume != "2 m³" ||
		partRow.ExportQuantity != 1 || part.CopyText != "Tritanium\t1" {
		t.Fatalf("partly stocked gross row = %+v totals %q/%q copy %q",
			partRow, part.Total, part.RemainingTotal, part.CopyText)
	}
	if len(partRow.GrossBreakdown) != 2 || len(partRow.Breakdown) != 2 {
		t.Fatalf("partly stocked breakdowns = gross %+v net %+v",
			partRow.GrossBreakdown, partRow.Breakdown)
	}
	if partRow.GrossBreakdown[0].Required != 3 || partRow.GrossBreakdown[0].Quantity != 3 ||
		partRow.GrossBreakdown[0].CourierUnitPrice != "13.00 ISK" ||
		partRow.GrossBreakdown[0].TotalPrice != "354.00 ISK" ||
		partRow.GrossBreakdown[1].Required != 2 || partRow.GrossBreakdown[1].Quantity != 2 ||
		partRow.GrossBreakdown[1].CourierUnitPrice != "0.00 ISK" ||
		partRow.GrossBreakdown[1].TotalPrice != "210.00 ISK" {
		t.Fatalf("partly stocked gross breakdown = %+v", partRow.GrossBreakdown)
	}
	if partRow.Breakdown[0].Required != 0 || partRow.Breakdown[0].TotalPrice != "0.00 ISK" ||
		partRow.Breakdown[1].Required != 1 || partRow.Breakdown[1].Quantity != 1 ||
		partRow.Breakdown[1].TotalPrice != "105.00 ISK" ||
		partRow.Breakdown[1].CourierUnitPrice != "0.00 ISK" {
		t.Fatalf("partly stocked remaining breakdown = %+v", partRow.Breakdown)
	}
}

func TestBuildPurchaseViewChargesOneCourierAtConsumingSiteWithoutTransferFee(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	names := map[int64]string{587: "Rifter", 34: "Tritanium"}
	locations := map[int64]string{777: "Raitaru One", 778: "Raitaru Two"}
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{step},
		Edges: []pipeline.Edge{{ConsumerKey: "target:1", ProductID: 34, Quantity: 3, DestinationID: 777}},
	}
	// Stock comes from the other configured site 778, but the material is
	// consumed at 777 and pays only that site's courier rate. No transfer cost
	// is added and no second courier is charged.
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 3, AllocatedHangar: 2, Allocated: 2, Remaining: 1,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 3, AllocatedHangar: 2, Remaining: 1,
			}},
		}},
	}
	pricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
		Overrides: map[int64]pipeline.MaterialRule{
			34: {Source: "buy", Percent: 105, Courier: true},
		},
	}, map[int64]scienceQuote{34: {price: 150, updated: now.Add(-time.Hour)}},
		map[int64]scienceQuote{34: {price: 100, updated: now.Add(-3 * time.Hour)}},
		map[int64]string{34: "Tritanium"}, map[int64]float64{34: 2},
		map[int64]courierRate{
			777: {isk: 500, m3: 100, percent: 2},
			778: {isk: 10000, m3: 10, percent: 10},
		}, 123)
	view := buildPurchaseViewAt(now, layout, layout, projection, names, locations, scienceView{pricing: pricing})
	row := view.Rows[0]
	if row.TotalPrice != "354.00 ISK" || row.RemainingPrice != "118.00 ISK" ||
		row.RemainingPriceSort != "118" ||
		view.Total != "354.00 ISK" || view.RemainingTotal != "118.00 ISK" ||
		row.Consumers[0].OnHand != 2 || row.Consumers[0].Net != 1 {
		t.Fatalf("consuming-site courier row = %+v totals %q/%q", row, view.Total, view.RemainingTotal)
	}
	if len(row.GrossBreakdown) != 1 || row.GrossBreakdown[0].SiteID != 777 ||
		row.GrossBreakdown[0].TotalPrice != "354.00 ISK" ||
		row.GrossBreakdown[0].CourierUnitPrice != "13.00 ISK" {
		t.Fatalf("consuming-site gross breakdown = %+v", row.GrossBreakdown)
	}
	if len(row.Breakdown) != 1 || row.Breakdown[0].SiteID != 777 ||
		row.Breakdown[0].Required != 1 || row.Breakdown[0].TotalPrice != "118.00 ISK" {
		t.Fatalf("consuming-site remaining breakdown = %+v", row.Breakdown)
	}
	for _, slice := range append(append([]purchaseBreakdownView{}, row.GrossBreakdown...), row.Breakdown...) {
		if slice.SiteID == 778 {
			t.Fatalf("transfer origin site was charged as a destination: %+v", slice)
		}
	}
}

func TestBuildPurchaseViewGasGrossAndRemainingBatchIndependently(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const normalID, compressedID = int64(30375), int64(30376)
	names := map[int64]string{
		587: "Rifter", 588: "Rifter Two", normalID: "Fullerite-C50",
		compressedID: "Compressed Fullerite-C50",
	}
	locations := map[int64]string{777: "Raitaru One", 778: "Raitaru Two"}
	stepOne := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 777, Name: "Raitaru One"},
	}
	stepTwo := pipeline.Step{
		Key: "target:2", TargetID: 2, ProductID: 588, Root: true, Kind: "blueprint",
		Site: pipeline.Site{ID: 778, Name: "Raitaru Two"},
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{stepOne, stepTwo},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: normalID, Quantity: 10, DestinationID: 777},
			{ConsumerKey: "target:2", ProductID: normalID, Quantity: 96, DestinationID: 778},
		},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: normalID, Requested: 106, AllocatedHangar: 100, Allocated: 100, Remaining: 6,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 10, AllocatedHangar: 5, Remaining: 5},
				{ConsumerKey: "target:2", DestinationSiteID: 778, DestinationLocationID: 778, Requested: 96, AllocatedHangar: 95, Remaining: 1},
			},
		}},
	}
	pricing := purchaseTestPricing(pipeline.MaterialSettings{
		Default:    pipeline.MaterialRule{Source: "sell", Percent: 100, Courier: true},
		Compressed: map[int64]int64{normalID: compressedID},
	}, map[int64]scienceQuote{
		normalID:     {price: 100, updated: now.Add(-2 * time.Hour)},
		compressedID: {price: 200, updated: now.Add(-time.Hour)},
	}, nil, names, map[int64]float64{normalID: 1, compressedID: 0.1},
		map[int64]courierRate{
			777: {isk: 500, m3: 100, percent: 2},
			778: {isk: 0, m3: 0, percent: 0},
		}, 123)
	view := buildPurchaseViewAt(now, layout, layout, projection, names, locations, scienceView{pricing: pricing})
	row := view.Rows[0]
	// Gross rounds independently per destination: 10 -> 11 and 96 -> 102.
	// Remaining rounds independently: 5 -> 6 and 1 -> 2.
	if row.GrossPurchasableQuantity != 113 || row.PurchasableQuantity != 8 ||
		!row.GrossConverted || !row.Converted || row.ExportQuantity != 8 ||
		row.Volume != "0.8 m³" || view.CopyText != "Compressed Fullerite-C50\t8" {
		t.Fatalf("independent gas batches = %+v copy %q", row, view.CopyText)
	}
	// Gross: 11 * 204.5 + 102 * 200 = 22,649.50. Remaining: 6 * 204.5 + 2 * 200 = 1,627.
	if row.TotalPrice != "22,649.50 ISK" || row.RemainingPrice != "1,627.00 ISK" ||
		row.RemainingPriceSort != "1627" ||
		view.Total != "22,649.50 ISK" || view.RemainingTotal != "1,627.00 ISK" ||
		row.UnitPrice != "200.44 ISK" || row.UnitPriceSort != "200.438053" ||
		row.CostShare != "100.0%" {
		t.Fatalf("gas gross/remaining totals = row %+v view %q/%q",
			row, view.Total, view.RemainingTotal)
	}
	if len(row.GrossBreakdown) != 2 || len(row.Breakdown) != 2 {
		t.Fatalf("gas breakdowns = gross %+v net %+v", row.GrossBreakdown, row.Breakdown)
	}
	if row.GrossBreakdown[0].Quantity != 11 || row.GrossBreakdown[0].TotalPrice != "2,249.50 ISK" ||
		row.GrossBreakdown[0].BaseUnitPrice != "200.00 ISK" ||
		row.GrossBreakdown[0].CourierUnitPrice != "4.50 ISK" || !row.GrossBreakdown[0].CourierIncluded ||
		row.GrossBreakdown[1].Quantity != 102 || row.GrossBreakdown[1].TotalPrice != "20,400.00 ISK" {
		t.Fatalf("gas gross breakdown = %+v", row.GrossBreakdown)
	}
	if row.Breakdown[0].Quantity != 6 || row.Breakdown[0].TotalPrice != "1,227.00 ISK" ||
		row.Breakdown[1].Quantity != 2 || row.Breakdown[1].TotalPrice != "400.00 ISK" {
		t.Fatalf("gas remaining breakdown = %+v", row.Breakdown)
	}
}
