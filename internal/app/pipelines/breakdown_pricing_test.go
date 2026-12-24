package pipelines

import (
	"os"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func breakdownPricingTestEngine() *materialPricing {
	return &materialPricing{
		settings: pipeline.MaterialSettings{
			Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
			Overrides:  map[int64]pipeline.MaterialRule{},
			Compressed: map[int64]int64{},
		},
		buy:     map[int64]scienceQuote{},
		sell:    map[int64]scienceQuote{},
		names:   map[int64]string{},
		volumes: map[int64]float64{},
		rates:   map[int64]courierRate{},
	}
}

func TestBreakdownPricingUsesDeliveredExternalCostAndKeepsMadeMarketPrice(t *testing.T) {
	pricing := breakdownPricingTestEngine()
	pricing.settings.Default.Courier = true
	pricing.settings.Overrides[302] = pipeline.MaterialRule{Source: "fixed", Fixed: 10, Percent: 100}
	pricing.sell[300] = scienceQuote{price: 100}
	pricing.names[300], pricing.names[200], pricing.names[302] = "Raw", "Made", "Fixed"
	pricing.volumes[300], pricing.volumes[200], pricing.volumes[302] = 1.5, 1, 0.5
	pricing.rates[11] = courierRate{isk: 200, m3: 2, percent: 5}
	steps := []stepView{{
		Step: pipeline.Step{ProductID: 100, Root: true, Site: pipeline.Site{ID: 11}, Need: 1},
		Inputs: []inputView{
			{Name: "Raw", ProductID: 300, Quantity: 2, DestinationID: 11, ProducerIndex: -1},
			{Name: "Fixed", ProductID: 302, Quantity: 3, DestinationID: 11, ProducerIndex: -1},
			{Name: "Made", ProductID: 200, Quantity: 1, ProducerIndex: 0},
		},
	}}
	applyBreakdownMarketFacts(steps, map[int64]breakdownMarketFact{
		100: {price: 50, priceKnown: true, volume: 1.5, volumeKnown: true},
		200: {price: 20, priceKnown: true, volume: 1, volumeKnown: true},
		300: {price: 10, priceKnown: true, volume: 1.5, volumeKnown: true},
		302: {price: 9, priceKnown: true, volume: 0.5, volumeKnown: true},
	})
	v := &view{Science: scienceView{pricing: pricing}}
	if gas := applyBreakdownPricing(v, steps); len(gas) != 0 {
		t.Fatalf("normal materials produced gas batches: %+v", gas)
	}
	step := steps[0]
	if step.Price != "50.00 ISK" || step.Value != "50.00 ISK" {
		t.Fatalf("made output lost market price: price=%q value=%q", step.Price, step.Value)
	}

	// Base 100 + courier (1.5 * (200 / 2) + 100 * 5%) = 255 per unit.
	raw := step.Inputs[0]
	if raw.Price != "255.00 ISK" || raw.Value != "510.00 ISK" || raw.Volume != "3 m³" {
		t.Fatalf("delivered raw input = %+v", raw)
	}
	if !strings.Contains(raw.PriceSource, "courier") || raw.PriceNote != "" {
		t.Fatalf("delivered raw source = %q note=%q", raw.PriceSource, raw.PriceNote)
	}
	if !strings.Contains(raw.PriceTitle, "delivered to Site #11") {
		t.Fatalf("delivered raw title = %q", raw.PriceTitle)
	}
	fixed := step.Inputs[1]
	if fixed.Price != "10.00 ISK" || fixed.Value != "30.00 ISK" || fixed.PriceSource != "Fixed Price" {
		t.Fatalf("fixed override input = %+v", fixed)
	}
	madeInput := step.Inputs[2]
	if madeInput.Price != "20.00 ISK" || madeInput.Value != "20.00 ISK" || madeInput.PriceSource != "" {
		t.Fatalf("made input lost market facts: %+v", madeInput)
	}
}

func TestBreakdownPricingUsesPlanetaryDestinationAndPIFees(t *testing.T) {
	pricing := breakdownPricingTestEngine()
	pricing.settings.Overrides[300] = pipeline.MaterialRule{Source: "fixed", Fixed: 100, Percent: 100, Courier: true}
	pricing.piFees = pipeline.PIFees{CustomsPct: 10, CourierISK: 500, CourierM3: 100}
	pricing.names[300] = "Bacteria"
	pricing.volumes[300] = 2
	steps := []stepView{
		{
			Step: pipeline.Step{Key: "planet:1", ProductID: 94000, Root: true, Kind: "planetary"},
			Inputs: []inputView{{
				Name: "Bacteria", ProductID: 300, Quantity: 5, DestinationID: 0, ProducerIndex: -1,
			}},
		},
		{
			Step: pipeline.Step{Key: "target:2", ProductID: 100, Root: true, Kind: "blueprint"},
			Inputs: []inputView{{
				Name: "Bacteria", ProductID: 300, Quantity: 2, DestinationID: 0, ProducerIndex: -1,
			}},
		},
	}
	applyBreakdownMarketFacts(steps, map[int64]breakdownMarketFact{
		300: {price: 10, priceKnown: true, volume: 2, volumeKnown: true},
	})
	if gas := applyBreakdownPricing(&view{Science: scienceView{pricing: pricing}}, steps); len(gas) != 0 {
		t.Fatalf("planetary materials produced gas batches: %+v", gas)
	}
	// Fixed 100 + P1 import tax 20 + PI courier (2 * 500/100 = 10) = 130.
	pi := steps[0].Inputs[0]
	if pi.Price != "130.00 ISK" || pi.Value != "650.00 ISK" ||
		pi.PriceSource != "Fixed Price + PI import tax + courier" ||
		!strings.Contains(pi.PriceTitle, "delivered to Planetary industry") ||
		!strings.Contains(pi.PriceTitle, "Fixed Price + PI import tax + courier") {
		t.Fatalf("planetary breakdown input = %+v", pi)
	}
	unknown := steps[1].Inputs[0]
	if unknown.Price != "Unavailable" || unknown.Value != "Unavailable" ||
		!strings.Contains(unknown.PriceTitle, "missing or invalid destination courier rates") ||
		!strings.Contains(unknown.PriceTitle, "delivered to Unspecified site") {
		t.Fatalf("non-PI unknown breakdown input = %+v", unknown)
	}
}

func TestBreakdownPricingMarksMissingQuoteUnavailable(t *testing.T) {
	pricing := breakdownPricingTestEngine()
	pricing.names[999] = "Missing"
	steps := []stepView{{
		Step: pipeline.Step{ProductID: 100, Root: true, Site: pipeline.Site{ID: 11}},
		Inputs: []inputView{{
			Name: "Missing", ProductID: 999, Quantity: 1, DestinationID: 11, ProducerIndex: -1,
		}},
	}}
	applyBreakdownMarketFacts(steps, map[int64]breakdownMarketFact{
		999: {price: 10, priceKnown: true, volume: 1, volumeKnown: true},
	})
	applyBreakdownPricing(&view{Science: scienceView{pricing: pricing}}, steps)
	input := steps[0].Inputs[0]
	if input.Price != "Unavailable" || input.Value != "Unavailable" {
		t.Fatalf("missing quote input = %+v", input)
	}
	if !strings.Contains(input.PriceTitle, "missing") || !strings.Contains(input.PriceTitle, "quote") {
		t.Fatalf("missing quote title = %q", input.PriceTitle)
	}
}

func TestBreakdownPricingRoundsCompressedGasOncePerPlanAndSite(t *testing.T) {
	pricing := breakdownPricingTestEngine()
	pricing.settings.Compressed[400] = 401
	pricing.sell[401] = scienceQuote{price: 100}
	pricing.names[400], pricing.names[401] = "Gas", "Compressed Gas"
	pricing.volumes[400], pricing.volumes[401] = 1, 0.5
	steps := []stepView{
		{
			Step: pipeline.Step{ProductID: 100, Root: true, Site: pipeline.Site{ID: 22}},
			Inputs: []inputView{
				{Name: "Gas", ProductID: 400, Quantity: 5, DestinationID: 22, ProducerIndex: -1},
				{Name: "Gas", ProductID: 400, Quantity: 6, DestinationID: 22, ProducerIndex: -1},
			},
		},
		{
			Step: pipeline.Step{ProductID: 101, Root: true, Site: pipeline.Site{ID: 23}},
			Inputs: []inputView{
				{Name: "Gas", ProductID: 400, Quantity: 10, DestinationID: 23, ProducerIndex: -1},
			},
		},
	}
	batches := applyBreakdownPricing(&view{Science: scienceView{pricing: pricing}}, steps)
	if len(batches) != 2 {
		t.Fatalf("gas batches = %+v, want one per plan destination", batches)
	}
	first := batches[0]
	if first.NormalQuantity != 11 || first.CompressedQuantity != 12 || first.Yield != "95%" ||
		first.UnitPrice != "100.00 ISK" || first.Total != "1,200.00 ISK" || first.Volume != "6 m³" {
		t.Fatalf("site 22 gas batch = %+v", first)
	}
	if first.ExactQuantity != "11.58" || !strings.Contains(first.RoundingEffect, "Rounded up from 11.58 by 0.42") ||
		!strings.Contains(first.RoundingEffect, "42.11 ISK") {
		t.Fatalf("site 22 rounding effect = %q exact=%q", first.RoundingEffect, first.ExactQuantity)
	}
	second := batches[1]
	if second.DestinationID != 23 || second.NormalQuantity != 10 || second.CompressedQuantity != 11 {
		t.Fatalf("site 23 gas batch = %+v", second)
	}

	// Each line shows the normal-equivalent share of the single site batch;
	// 5 + 6 normal units are 12 compressed, not 6 + 7 from per-line rounding.
	lineA, lineB := steps[0].Inputs[0], steps[0].Inputs[1]
	for _, input := range []inputView{lineA, lineB} {
		if input.Price != "109.09 ISK" || !strings.Contains(input.PriceSource, "Compressed") ||
			input.PriceNote != "normal-equivalent" ||
			!strings.Contains(input.PriceTitle, "compressed batch 12 for 11 normal, rounded once per plan and destination") {
			t.Fatalf("compressed input line = %+v", input)
		}
	}
	if lineA.Value != "545.45 ISK" || lineB.Value != "654.55 ISK" || lineA.Volume != "5 m³" || lineB.Volume != "6 m³" {
		t.Fatalf("compressed line shares = A %+v B %+v", lineA, lineB)
	}
	lineC := steps[1].Inputs[0]
	if lineC.Price != "110.00 ISK" || lineC.Value != "1,100.00 ISK" || lineC.Volume != "10 m³" {
		t.Fatalf("second destination line = %+v", lineC)
	}
}

func TestBreakdownTemplateShowsPricingSourcesAndGasRounding(t *testing.T) {
	v := &view{
		View: "breakdown", Revision: 4,
		Selected: pipeline.Job{ID: 9, Definition: pipeline.Definition{
			Targets: []pipeline.Target{{ID: 1, ProductID: 100}},
		}},
		Steps: []stepView{{
			Step: pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint", RecipeID: 10, Runs: 1, Output: 1, Need: 1, TargetIDs: []int64{1}},
			Inputs: []inputView{{
				Name: "Gas", ProductID: 400, Quantity: 5, DestinationID: 22, ProducerIndex: -1,
				Price: "109.09 ISK", Value: "545.45 ISK", Volume: "5 m³",
				PriceSource: "Compressed · Jita IV-4 best sell",
				PriceTitle:  "Compressed · Jita IV-4 best sell delivered to Site #22 · compressed batch 12 for 11 normal, rounded once per plan and destination",
				PriceNote:   "normal-equivalent",
			}},
		}},
		Breakdown: breakdownView{GasBatches: []breakdownGasBatch{{
			GasName: "Gas", CompressedName: "Compressed Gas", DestinationName: "Site #22",
			NormalQuantity: 11, CompressedQuantity: 12, Yield: "95%", ExactQuantity: "11.58",
			UnitPrice: "100.00 ISK", Total: "1,200.00 ISK", Volume: "6 m³",
			Source: "Jita IV-4 best sell", RoundingEffect: "Rounded up from 11.58 by 0.42 (42.11 ISK)",
		}}},
	}
	html := renderBreakdownViewForTest(t, v)
	for _, want := range []string{
		"Made outputs keep stored Jita Sell market prices",
		"Compressed · Jita IV-4 best sell · 109.09 ISK · 545.45 ISK total · 5 m³ · normal-equivalent",
		`title="Compressed · Jita IV-4 best sell delivered to Site #22 · compressed batch 12 for 11 normal, rounded once per plan and destination"`,
		`aria-label="Compressed gas batches"`,
		"Normal required", "Compressed bought", "Yield",
		"Compressed Gas", "12", "95%", "1,200.00 ISK", "Rounded up from 11.58 by 0.42 (42.11 ISK)",
		"rounded up once per plan and destination, never per input line",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Breakdown template missing %q", want)
		}
	}
}

func TestReprocessingTemplateLinksGasPreference(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipeline_reprocessing.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		`<a href="/industry/pipelines/gas/">Gas</a>`,
		"only decides whether existing hangar stock converts",
		"Pipeline sourcing and purchase preference for gas",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("reprocessing template missing %q", want)
		}
	}
}
