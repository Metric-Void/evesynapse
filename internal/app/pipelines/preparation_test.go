package pipelines

import (
	"html/template"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func preparationTestSteps() []stepView {
	return []stepView{
		{Step: pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Factory"}}, Name: "Rifter", DisplayName: "Rifter"},
		{Step: pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Factory"}}, Name: "Jaguar", DisplayName: "Jaguar"},
	}
}

func TestPreparationTwoConsumersShareRemoteLotAsOneShipment(t *testing.T) {
	steps := preparationTestSteps()
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 100, AllocatedHangar: 100, Allocated: 100,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 40, AllocatedHangar: 40},
				{ConsumerKey: "target:2", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 60, AllocatedHangar: 60},
			},
		}},
		Reservations: []pipeline.QueueReservation{
			{StepKey: "", ConsumerKey: "target:1", TypeID: 34, Quantity: 40, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 5, DivisionID: 2, PriorJobID: 9},
			{StepKey: "", ConsumerKey: "target:2", TypeID: 34, Quantity: 60, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 6, DivisionID: 3},
		},
		PoolBalances: []pipeline.QueuePoolBalance{{
			TypeID: 34, LocationID: 888, Kind: pipeline.Hangar,
			InitialQuantity: 100, UsedByJob: 100, RemainingQuantity: 0,
		}},
	}
	names := map[int64]string{34: "Tritanium", 587: "Rifter", 11400: "Jaguar"}
	locations := map[int64]string{777: "Factory", 888: "Station X"}
	view := buildPreparationView(steps, projection, names, locations, map[int64]string{9: "Earlier Smelting"})
	if len(view.Items) != 1 {
		t.Fatalf("preparation items = %+v", view.Items)
	}
	item := view.Items[0]
	if item.TypeID != 34 || item.Requested != 100 || item.AllocatedHangar != 100 ||
		item.ToBuy != 0 || item.ToMake != 0 || item.TransferQuantity != 100 {
		t.Fatalf("shared-lot item totals = %+v", item)
	}
	if len(item.Sites) != 1 {
		t.Fatalf("shared-lot sites = %+v", item.Sites)
	}
	site := item.Sites[0]
	if site.SiteName != "Factory" || site.Requested != 100 || site.StockHere != 0 ||
		site.StockElsewhere != 100 || len(site.StockElsewhereAt) != 1 ||
		site.StockElsewhereAt[0] != (stockLocationView{Location: "Station X", Quantity: 100}) {
		t.Fatalf("shared-lot stock/site = %+v", site)
	}
	// One physical route and type for both consumers: the shipment quantity is
	// the shared lot's 100 units, not 40+60 counted or rendered twice.
	if len(site.Transfers) != 1 {
		t.Fatalf("shared-lot transfers repeated = %+v", site.Transfers)
	}
	transfer := site.Transfers[0]
	if transfer.Quantity != 100 || transfer.From != "Station X" || transfer.To != "Factory" ||
		transfer.Status != "pending" || transfer.Timing != "available now" {
		t.Fatalf("shared-lot transfer = %+v", transfer)
	}
	if len(transfer.Consumers) != 2 || transfer.Consumers[0] != "Jaguar" || transfer.Consumers[1] != "Rifter" {
		t.Fatalf("shared-lot transfer consumers = %+v", transfer.Consumers)
	}
	if !strings.Contains(transfer.Detail, "division 2") || !strings.Contains(transfer.Detail, "division 3") ||
		strings.Contains(transfer.Detail, "job #") || strings.Contains(transfer.Detail, "installer") {
		t.Fatalf("shared-lot transfer detail = %q", transfer.Detail)
	}
	if len(site.EarlierJobs) != 1 || site.EarlierJobs[0].Name != "Earlier Smelting" || site.EarlierJobs[0].ID != 9 {
		t.Fatalf("shared-lot earlier jobs = %+v", site.EarlierJobs)
	}
	if !strings.Contains(site.Status, "Transfer 100") || strings.Contains(site.Status, "Ready") {
		t.Fatalf("shared-lot status = %q", site.Status)
	}
}

func TestPreparationSiteMoveRemovesTransferButKeepsRequirement(t *testing.T) {
	steps := preparationTestSteps()[:1]
	names := map[int64]string{34: "Tritanium", 587: "Rifter"}
	locations := map[int64]string{777: "Factory", 888: "Station X"}
	base := func() *pipeline.JobProjection {
		return &pipeline.JobProjection{
			Bought: []pipeline.BoughtQuantities{{
				TypeID: 34, Requested: 40, AllocatedHangar: 40, Allocated: 40,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 40, AllocatedHangar: 40,
				}},
			}},
		}
	}

	remote := base()
	remote.Reservations = []pipeline.QueueReservation{{
		ConsumerKey: "target:1", TypeID: 34, Quantity: 40, SourceKind: pipeline.Hangar,
		SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
		NeedsShipping: true, OwnerKind: "character", OwnerID: 1,
	}}
	remote.PoolBalances = []pipeline.QueuePoolBalance{{
		TypeID: 34, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 40,
		UsedByJob: 40, RemainingQuantity: 0,
	}}
	before := buildPreparationView(steps, remote, names, locations)
	if len(before.Items) != 1 || len(before.Items[0].Sites) != 1 {
		t.Fatalf("remote preparation = %+v", before.Items)
	}
	beforeSite := before.Items[0].Sites[0]
	if beforeSite.Requested != 40 || beforeSite.StockHere != 0 || beforeSite.StockElsewhere != 40 ||
		len(beforeSite.Transfers) != 1 || beforeSite.Transfers[0].Quantity != 40 {
		t.Fatalf("remote site before move = %+v", beforeSite)
	}

	moved := base()
	moved.Reservations = []pipeline.QueueReservation{{
		ConsumerKey: "target:1", TypeID: 34, Quantity: 40, SourceKind: pipeline.Hangar,
		SourceLocationID: 777, SourceSiteID: 777, DestinationSiteID: 777, DestinationLocationID: 777,
		NeedsShipping: false, OwnerKind: "character", OwnerID: 1,
	}}
	moved.PoolBalances = []pipeline.QueuePoolBalance{{
		TypeID: 34, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 40,
		UsedByJob: 40, RemainingQuantity: 0,
	}}
	after := buildPreparationView(steps, moved, names, locations)
	if len(after.Items) != 1 || len(after.Items[0].Sites) != 1 {
		t.Fatalf("moved preparation = %+v", after.Items)
	}
	afterSite := after.Items[0].Sites[0]
	if afterSite.Requested != 40 || afterSite.ToBuy != 0 || afterSite.ToMake != 0 {
		t.Fatalf("moved requirement changed: %+v", afterSite)
	}
	if afterSite.StockHere != 40 || afterSite.StockElsewhere != 0 ||
		len(afterSite.Transfers) != 0 || after.Items[0].TransferQuantity != 0 {
		t.Fatalf("moved stock still requests shipment: %+v", afterSite)
	}
	if !strings.Contains(afterSite.Status, "Ready") || strings.Contains(afterSite.Status, "Transfer") ||
		strings.Contains(afterSite.Status, "Shortage") {
		t.Fatalf("moved site status = %q", afterSite.Status)
	}
}

func TestStep10PreparationTemplateItemSiteDrillDownConcurrentAndConversion(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	steps := preparationTestSteps()[:1]
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 100, AllocatedHangar: 25, AllocatedIncoming: 30, Allocated: 55, Remaining: 45,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 100, AllocatedHangar: 25, AllocatedIncoming: 30, Remaining: 45,
			}},
		}},
		Reservations: []pipeline.QueueReservation{
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 25, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 2,
				Converted: true, Category: pipeline.ReprocessingScrap,
				SourceLots: []pipeline.StockConversionSource{{LotID: 1, Quantity: 50}}, PriorJobID: 9},
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 30, SourceKind: pipeline.Production,
				SourceLocationID: 777, DestinationSiteID: 777, DestinationLocationID: 777,
				Evidence: []pipeline.SupplyEvidence{{JobID: 55, InstallerID: 7, Status: "active", EndDate: t1}},
				ETA:      t1},
		},
		PoolBalances: []pipeline.QueuePoolBalance{{
			TypeID: 34, LocationID: 888, Kind: pipeline.Hangar,
			InitialQuantity: 25, UsedByJob: 25, RemainingQuantity: 0,
		}},
	}
	names := map[int64]string{34: "Tritanium", 587: "Rifter"}
	locations := map[int64]string{777: "Factory", 888: "Station X"}
	prep := buildPreparationView(steps, projection, names, locations, map[int64]string{9: "Earlier Smelting"})
	if len(prep.Items) != 1 || len(prep.Items[0].Sites) != 1 {
		t.Fatalf("template preparation model = %+v", prep.Items)
	}
	site := prep.Items[0].Sites[0]
	for _, want := range []string{"Shortage: buy 45", "Future delivery 30", "Transfer 25"} {
		if !strings.Contains(site.Status, want) {
			t.Fatalf("concurrent site status %q missing %q", site.Status, want)
		}
	}
	if len(site.Inbound) != 1 || site.Inbound[0].Quantity != 30 || site.Inbound[0].Reason != "future delivery" ||
		site.Inbound[0].Status != "active" || !strings.Contains(site.Inbound[0].Timing, "2026-12-21 10:00") {
		t.Fatalf("future inbound = %+v", site.Inbound)
	}
	if len(site.Transfers) != 1 || site.Transfers[0].Quantity != 25 ||
		!strings.Contains(site.Transfers[0].Conversion, "processed stock") ||
		!strings.Contains(site.Transfers[0].Conversion, "scrap") ||
		!strings.Contains(site.Transfers[0].Conversion, "50 raw") {
		t.Fatalf("converted transfer = %+v", site.Transfers)
	}
	if len(site.EarlierJobs) != 1 || site.EarlierJobs[0].Name != "Earlier Smelting" {
		t.Fatalf("earlier jobs = %+v", site.EarlierJobs)
	}

	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	v := &view{
		View: "preparation", Revision: 4,
		Selected:    pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}},
		Preparation: prep,
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`id="pipeline-preparation"`, `class="mk-table pipeline-preparation-table"`,
		`data-pipeline-prep-sort="item"`, `data-pipeline-prep-sort="site"`,
		`data-pipeline-prep-sort="needed"`, `data-pipeline-prep-sort="stockhere"`,
		`data-pipeline-prep-sort="stockelsewhere"`, `data-pipeline-prep-sort="tobuy"`,
		`data-pipeline-prep-sort="tomake"`, `data-pipeline-prep-sort="transfers"`,
		`data-pipeline-prep-sort="status"`,
		"Tritanium", "Factory", "Station X", "Stock here", "Stock elsewhere / inbound",
		"25 / 30", "Stock elsewhere · 25", "Inbound · 30",
		`data-pipeline-plan-tip-trigger`, `pipeline-plan-tip-content`,
		"Shortage: buy 45", "Transfer 25", "Future delivery 30",
		"processed stock", "scrap", "50 raw", "2026-12-21 10:00 UTC", "active",
		`data-sort-source="Station X"`, `data-sort-destination="Factory"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("preparation template missing %q", want)
		}
	}
	for _, gone := range []string{
		"#55", "installer 7", "job #9", "JobID",
		"pipeline-prep-item", "pipeline-prep-items",
		"Earlier jobs", "Earlier Smelting", `href="/industry/pipelines/?job=9&amp;view=preparation"`,
	} {
		if strings.Contains(html, gone) {
			t.Fatalf("preparation template still renders %q", gone)
		}
	}
	// The filter works from data-search on the flat row, so matching
	// transfer/future/conversion fields keep that row visible.
	for _, marker := range []string{`<tr class="pipeline-preparation-row`} {
		_, after, ok := strings.Cut(html, marker)
		if !ok {
			t.Fatalf("preparation template missing search marker %q", marker)
		}
		_, after, ok = strings.Cut(after, `data-search="`)
		if !ok {
			t.Fatalf("preparation template missing data-search after %q", marker)
		}
		search, _, _ := strings.Cut(after, `"`)
		for _, want := range []string{
			"Tritanium", "Factory", "Station X", "processed stock", "scrap",
			"2026-12-21 10:00", "Shortage: buy 45", "Transfer 25",
		} {
			if !strings.Contains(search, want) {
				t.Fatalf("preparation data-search %q missing %q", search, want)
			}
		}
	}
}

func TestPreparationRowsSplitMultiSourceDestinationWithoutRepeatingNeeds(t *testing.T) {
	steps := []stepView{
		{Step: pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Factory"}}, Name: "Rifter", DisplayName: "Rifter"},
		{Step: pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint", Site: pipeline.Site{ID: 777, Name: "Factory"}}, Name: "Jaguar", DisplayName: "Jaguar"},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{
			{TypeID: 34, Requested: 100, AllocatedHangar: 100, Allocated: 100,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 100, AllocatedHangar: 100,
				}}},
			{TypeID: 35, Requested: 20, AllocatedHangar: 20, Allocated: 20,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:2", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 20, AllocatedHangar: 20,
				}}},
		},
		Reservations: []pipeline.QueueReservation{
			// Two physical origins feed the same Tritanium site.
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 30, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 2},
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 70, SourceKind: pipeline.Hangar,
				SourceLocationID: 999, SourceSiteID: 999, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 2},
			// Pyerite shares the Station X -> Factory route.
			{ConsumerKey: "target:2", TypeID: 35, Quantity: 20, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 2},
		},
		PoolBalances: []pipeline.QueuePoolBalance{
			{TypeID: 34, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 30, UsedByJob: 30},
			{TypeID: 34, LocationID: 999, Kind: pipeline.Hangar, InitialQuantity: 70, UsedByJob: 70},
			{TypeID: 35, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 20, UsedByJob: 20},
		},
	}
	names := map[int64]string{34: "Tritanium", 35: "Pyerite", 587: "Rifter", 11400: "Jaguar"}
	locations := map[int64]string{777: "Factory", 888: "Station X", 999: "Station Y"}
	prep := buildPreparationView(steps, projection, names, locations)
	if len(prep.Rows) != 3 {
		t.Fatalf("synthetic multi-source preparation rows = %+v, want 3", prep.Rows)
	}
	var tritRows, pyeriteRows []preparationRowView
	for _, row := range prep.Rows {
		switch row.TypeID {
		case 34:
			tritRows = append(tritRows, row)
		case 35:
			pyeriteRows = append(pyeriteRows, row)
		}
	}
	if len(tritRows) != 2 || len(pyeriteRows) != 1 {
		t.Fatalf("synthetic rows by item: Tritanium=%d Pyerite=%d", len(tritRows), len(pyeriteRows))
	}
	tritPrimary, tritContinuation := tritRows[0], tritRows[1]
	if !tritPrimary.Primary || tritContinuation.Primary {
		t.Fatalf("multi-source primary flags = %v / %v", tritPrimary.Primary, tritContinuation.Primary)
	}
	if tritPrimary.Transfer.From != "Station X" || tritPrimary.Transfer.Quantity != 30 ||
		tritContinuation.Transfer.From != "Station Y" || tritContinuation.Transfer.Quantity != 70 {
		t.Fatalf("multi-source routes = %+v / %+v", tritPrimary.Transfer, tritContinuation.Transfer)
	}
	if strings.Join(tritPrimary.Conditions, "|") != "Transfer 30" || tritPrimary.Status != "Transfer 30" ||
		strings.Join(tritContinuation.Conditions, "|") != "Transfer 70" || tritContinuation.Status != "Transfer 70" {
		t.Fatalf("multi-source chips = %q / %q", tritPrimary.Status, tritContinuation.Status)
	}
	// The site demand is carried once, not repeated on each source route, and
	// the physical transfer quantities still total the full remote lot.
	if tritPrimary.Requested != 100 || tritPrimary.StockElsewhere != 100 ||
		tritPrimary.Combined != 100 || tritPrimary.InboundTotal != 0 ||
		tritPrimary.ToBuy != 0 || tritPrimary.ToMake != 0 {
		t.Fatalf("multi-source primary demand/stock = %+v", tritPrimary)
	}
	if tritContinuation.Requested != 0 || tritContinuation.StockHere != 0 ||
		tritContinuation.StockElsewhere != 0 || tritContinuation.Combined != 0 ||
		tritContinuation.ToBuy != 0 || tritContinuation.ToMake != 0 ||
		len(tritContinuation.StockElsewhereAt) != 0 || len(tritContinuation.Inbound) != 0 ||
		tritContinuation.Search == "" {
		t.Fatalf("multi-source continuation repeated site demand: %+v", tritContinuation)
	}
	if tritContinuation.SortRequested != 100 || tritContinuation.SortCombined != 100 {
		t.Fatalf("multi-source continuation sort keys = %+v", tritContinuation)
	}
	if len(tritPrimary.StockElsewhereAt) != 2 ||
		tritPrimary.StockElsewhereAt[0] != (stockLocationView{Location: "Station X", Quantity: 30}) ||
		tritPrimary.StockElsewhereAt[1] != (stockLocationView{Location: "Station Y", Quantity: 70}) {
		t.Fatalf("multi-source elsewhere locations = %+v", tritPrimary.StockElsewhereAt)
	}
	var summedNeeds int64
	for _, row := range prep.Rows {
		summedNeeds += row.Requested
	}
	if summedNeeds != 120 {
		t.Fatalf("Preparation row needs sum = %d, want 120 (Tritanium 100 once + Pyerite 20)", summedNeeds)
	}
	if tritPrimary.Transfer.Quantity+tritContinuation.Transfer.Quantity != 100 {
		t.Fatalf("multi-source transfer total = %d, want 100", tritPrimary.Transfer.Quantity+tritContinuation.Transfer.Quantity)
	}
	if pyeriteRows[0].Transfer.From != "Station X" || pyeriteRows[0].Transfer.To != "Factory" ||
		pyeriteRows[0].Transfer.Quantity != 20 || pyeriteRows[0].Requested != 20 {
		t.Fatalf("shared-route Pyerite row = %+v", pyeriteRows[0])
	}
	for _, item := range prep.Items {
		if item.TypeID == 34 && (item.Requested != 100 || item.TransferQuantity != 100) {
			t.Fatalf("multi-source item totals inflated = %+v", item)
		}
	}

	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	v := &view{
		View: "preparation", Revision: 4,
		Selected:    pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}},
		Preparation: prep,
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	// The continuation route row leaves the site demand cells blank, so the
	// rendered table totals each need once, while retaining its own route.
	if got := strings.Count(html, `data-pipeline-prep-cell="needed" data-sort="100">100<`); got != 1 {
		t.Fatalf("Tritanium need 100 rendered %d times, want once", got)
	}
	for _, fragment := range []string{
		`class="pipeline-preparation-row is-continuation"`,
		`data-sort-source="Station Y" data-sort-destination="Factory"`,
		`data-sort-source="Station X" data-sort-destination="Factory"`,
	} {
		if !strings.Contains(html, fragment) {
			t.Fatalf("multi-source template missing %q", fragment)
		}
	}
	// Station X -> Factory appears for both Tritanium and Pyerite.
	if got := strings.Count(html, `data-sort-source="Station X" data-sort-destination="Factory"`); got != 2 {
		t.Fatalf("shared route rows = %d, want 2 (Tritanium and Pyerite)", got)
	}
}

func TestPreparationMultiSourceRowsKeepOnlyOwnTransferChip(t *testing.T) {
	steps := preparationTestSteps()[:1]
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 11399, Requested: 456, AllocatedHangar: 455, Allocated: 455, Remaining: 1,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 456, AllocatedHangar: 455, Remaining: 1,
			}},
		}},
		Reservations: []pipeline.QueueReservation{
			{ConsumerKey: "target:1", TypeID: 11399, Quantity: 1, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 1},
			{ConsumerKey: "target:1", TypeID: 11399, Quantity: 454, SourceKind: pipeline.Hangar,
				SourceLocationID: 999, SourceSiteID: 999, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 1},
		},
		PoolBalances: []pipeline.QueuePoolBalance{
			{TypeID: 11399, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 1, UsedByJob: 1},
			{TypeID: 11399, LocationID: 999, Kind: pipeline.Hangar, InitialQuantity: 454, UsedByJob: 454},
		},
	}
	names := map[int64]string{11399: "Morphite", 587: "Rifter"}
	locations := map[int64]string{777: "Factory", 888: "Station X", 999: "Station Y"}
	prep := buildPreparationView(steps, projection, names, locations)
	if len(prep.Rows) != 2 {
		t.Fatalf("multi-source preparation rows = %+v, want 2", prep.Rows)
	}
	first, second := prep.Rows[0], prep.Rows[1]
	if first.Transfer.Quantity != 1 || first.Transfer.From != "Station X" ||
		second.Transfer.Quantity != 454 || second.Transfer.From != "Station Y" {
		t.Fatalf("multi-source routes = %+v / %+v", first.Transfer, second.Transfer)
	}
	// Group totals remain on the primary row while each source route owns
	// only its own transfer chip; site-wide shortage text stays primary.
	if first.Requested != 456 || first.ToBuy != 1 || !first.Primary ||
		second.Requested != 0 || second.ToBuy != 0 || second.Primary {
		t.Fatalf("multi-source totals = %+v / %+v", first, second)
	}
	if strings.Join(first.Conditions, "|") != "Shortage: buy 1|Transfer 1" ||
		first.Status != "Shortage: buy 1 · Transfer 1" {
		t.Fatalf("primary row status = %q conditions=%q", first.Status, first.Conditions)
	}
	if strings.Join(second.Conditions, "|") != "Transfer 454" || second.Status != "Transfer 454" {
		t.Fatalf("continuation row status = %q conditions=%q", second.Status, second.Conditions)
	}

	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	v := &view{
		View: "preparation", Revision: 4,
		Selected:    pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Laser Ammo", Mode: "build_new"}},
		Preparation: prep,
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	parts := strings.Split(html, `data-pipeline-prep-cell="status"`)
	if len(parts) != 3 {
		t.Fatalf("rendered status cells = %d, want 2", len(parts)-1)
	}
	firstCell := parts[1][:strings.Index(parts[1], "</td>")]
	secondCell := parts[2][:strings.Index(parts[2], "</td>")]
	firstChips := firstCell[strings.Index(firstCell, ">")+1:]
	secondChips := secondCell[strings.Index(secondCell, ">")+1:]
	if !strings.Contains(firstChips, `pipeline-badge is-transfer">Transfer 1<`) ||
		!strings.Contains(firstChips, `pipeline-badge is-shortage">Shortage: buy 1<`) ||
		strings.Contains(firstChips, "Transfer 454") {
		t.Fatalf("primary status cell = %s", firstCell)
	}
	if !strings.Contains(secondChips, `pipeline-badge is-transfer">Transfer 454<`) ||
		strings.Contains(secondChips, "Transfer 1<") || strings.Contains(secondChips, "Shortage") {
		t.Fatalf("continuation status cell = %s", secondCell)
	}
}

func TestPreparationInventionInputsConsumeAtInventionSiteWithoutTransfer(t *testing.T) {
	steps := []stepView{{
		Step: pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
			Site: pipeline.Site{ID: 888, Name: "1DH-SX - 888 Equip Drone Ammo"}},
		Name: "Rifter", DisplayName: "Rifter",
	}}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 20172, Requested: 100, AllocatedHangar: 100, Allocated: 100,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 555, DestinationLocationID: 5550,
				Requested: 100, AllocatedHangar: 100, Science: true,
			}},
		}},
		Reservations: []pipeline.QueueReservation{{
			ConsumerKey: "target:1", TypeID: 20172, Quantity: 100, SourceKind: pipeline.Hangar,
			SourceLocationID: 5550, SourceSiteID: 5550, DestinationSiteID: 555, DestinationLocationID: 5550,
			NeedsShipping: false, OwnerKind: "character", OwnerID: 1, DivisionID: 1,
		}},
		PoolBalances: []pipeline.QueuePoolBalance{{
			TypeID: 20172, LocationID: 5550, Kind: pipeline.Hangar, InitialQuantity: 100, UsedByJob: 100,
		}},
	}
	names := map[int64]string{587: "Rifter", 20172: "Datacore A"}
	locations := map[int64]string{
		777: "1DH-SX - 888 Equip Drone Ammo", 555: "F2OY-X - Copy Invention",
		5550: "F2OY-X - Copy Invention",
	}
	prep := buildPreparationView(steps, projection, names, locations)
	if len(prep.Rows) != 1 {
		t.Fatalf("invention preparation rows = %+v, want 1", prep.Rows)
	}
	row := prep.Rows[0]
	if row.SiteName != "F2OY-X - Copy Invention" || row.HasTransfer ||
		row.Transfer.Quantity != 0 || len(row.StockElsewhereAt) != 0 || row.StockHere != 100 {
		t.Fatalf("invention input preparation = %+v, want local stock at invention site without transfer", row)
	}
	if strings.Join(row.Conditions, "|") != "Ready" || row.Status != "Ready" {
		t.Fatalf("invention input status = %q conditions=%q, want Ready", row.Status, row.Conditions)
	}
}
