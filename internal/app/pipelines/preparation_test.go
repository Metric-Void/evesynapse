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
	if len(view.Rows) != 1 {
		t.Fatalf("shared-lot preparation rows = %+v, want one row for item/site", view.Rows)
	}
	row := view.Rows[0]
	if row.TypeID != 34 || row.SiteName != "Factory" || row.Requested != 100 ||
		row.StockElsewhere != 100 || row.Status != "Transfer 100" ||
		strings.Join(row.Conditions, "|") != "Transfer 100" {
		t.Fatalf("shared-lot row = %+v", row)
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
		`data-pipeline-prep-sort="tomake"`,
		`data-pipeline-prep-sort="status"`,
		"Tritanium", "Factory", "Station X", "Stock here", "Stock elsewhere / inbound",
		"25 / 30", "Stock elsewhere · 25", "Inbound · 30",
		`data-pipeline-plan-tip-trigger`, `pipeline-plan-tip-content`,
		"Shortage: buy 45", "Transfer 25", "Future delivery 30",
		"processed stock", "scrap", "50 raw", "2026-12-21 10:00 UTC", "active",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("preparation template missing %q", want)
		}
	}
	for _, gone := range []string{
		"#55", "installer 7", "job #9", "JobID",
		"pipeline-prep-item", "pipeline-prep-items",
		"Earlier jobs", "Earlier Smelting", `href="/industry/pipelines/?job=9&amp;view=preparation"`,
		`data-pipeline-prep-sort="transfers"`, `data-pipeline-prep-sort-col="transfers"`,
		`data-pipeline-prep-cell="transfers"`, `pipeline-prep-route`,
		`data-sort-source=`, `data-sort-destination=`, `>From</button>`,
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

func TestPreparationMultiSourceDestinationSumsTransfersBySupplyKind(t *testing.T) {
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
			// Two physical origins with equal quantities feed the same Tritanium site.
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 50, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 2},
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 50, SourceKind: pipeline.Hangar,
				SourceLocationID: 999, SourceSiteID: 999, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 2},
			// Pyerite shares the Station X source.
			{ConsumerKey: "target:2", TypeID: 35, Quantity: 20, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 2},
		},
		PoolBalances: []pipeline.QueuePoolBalance{
			{TypeID: 34, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 50, UsedByJob: 50},
			{TypeID: 34, LocationID: 999, Kind: pipeline.Hangar, InitialQuantity: 50, UsedByJob: 50},
			{TypeID: 35, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 20, UsedByJob: 20},
		},
	}
	names := map[int64]string{34: "Tritanium", 35: "Pyerite", 587: "Rifter", 11400: "Jaguar"}
	locations := map[int64]string{777: "Factory", 888: "Station X", 999: "Station Y"}
	prep := buildPreparationView(steps, projection, names, locations)
	if len(prep.Rows) != 2 {
		t.Fatalf("synthetic multi-source preparation rows = %+v, want 2 (one per item/site)", prep.Rows)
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
	if len(tritRows) != 1 || len(pyeriteRows) != 1 {
		t.Fatalf("synthetic rows by item: Tritanium=%d Pyerite=%d", len(tritRows), len(pyeriteRows))
	}
	trit, pyerite := tritRows[0], pyeriteRows[0]
	if trit.Requested != 100 || trit.StockElsewhere != 100 ||
		trit.Combined != 100 || trit.InboundTotal != 0 ||
		trit.ToBuy != 0 || trit.ToMake != 0 || len(trit.Inbound) != 0 {
		t.Fatalf("multi-source destination demand/stock = %+v", trit)
	}
	if strings.Join(trit.Conditions, "|") != "Transfer 100" || trit.Status != "Transfer 100" {
		t.Fatalf("multi-source summed chips = %q conditions=%q", trit.Status, trit.Conditions)
	}
	if len(trit.StockElsewhereAt) != 2 ||
		trit.StockElsewhereAt[0] != (stockLocationView{Location: "Station X", Quantity: 50}) ||
		trit.StockElsewhereAt[1] != (stockLocationView{Location: "Station Y", Quantity: 50}) {
		t.Fatalf("multi-source elsewhere locations = %+v", trit.StockElsewhereAt)
	}
	if pyerite.Requested != 20 || pyerite.StockElsewhere != 20 ||
		strings.Join(pyerite.Conditions, "|") != "Transfer 20" || pyerite.Status != "Transfer 20" {
		t.Fatalf("shared-source Pyerite row = %+v", pyerite)
	}
	var summedNeeds int64
	for _, row := range prep.Rows {
		summedNeeds += row.Requested
	}
	if summedNeeds != 120 {
		t.Fatalf("Preparation row needs sum = %d, want 120 (Tritanium 100 + Pyerite 20)", summedNeeds)
	}
	for _, item := range prep.Items {
		if item.TypeID != 34 {
			continue
		}
		if item.Requested != 100 || item.TransferQuantity != 100 || len(item.Sites) != 1 ||
			len(item.Sites[0].Transfers) != 2 {
			t.Fatalf("multi-source item totals/site allocation = %+v", item)
		}
		if strings.Join(item.Sites[0].Conditions, "|") != "Transfer 100" {
			t.Fatalf("multi-source site conditions = %q", item.Sites[0].Conditions)
		}
	}

	html := renderPreparationHTML(t, prep, "Multi-source destination")
	for _, gone := range []string{
		`is-continuation`, `data-pipeline-prep-sort="transfers"`,
		`data-pipeline-prep-sort-col="transfers"`, `data-pipeline-prep-cell="transfers"`,
		`pipeline-prep-route`, `data-sort-source=`, `data-sort-destination=`, `>From</button>`,
	} {
		if strings.Contains(html, gone) {
			t.Fatalf("multi-source template still renders %q", gone)
		}
	}
	rows := preparationRenderedRows(t, html)
	if len(rows) != 2 {
		t.Fatalf("rendered multi-source rows = %d, want 2", len(rows))
	}
	var tritRow, pyeriteRow string
	for _, row := range rows {
		switch {
		case strings.Contains(row, ">Tritanium<"):
			tritRow = row
		case strings.Contains(row, ">Pyerite<"):
			pyeriteRow = row
		}
	}
	if tritRow == "" || pyeriteRow == "" {
		t.Fatalf("rendered multi-source rows missing items: %d rows", len(rows))
	}
	if got := preparationRenderedCell(t, tritRow, "needed"); got != "100" {
		t.Fatalf("Tritanium needed cell = %q, want 100 once", got)
	}
	if got := preparationRenderedCell(t, pyeriteRow, "needed"); got != "20" {
		t.Fatalf("Pyerite needed cell = %q, want 20 once", got)
	}
	if got := preparationRenderedCell(t, tritRow, "status"); got != `<span class="pipeline-badge is-transfer">Transfer 100</span>` {
		t.Fatalf("Tritanium status cell = %q, want summed Transfer 100", got)
	}
	if got := preparationRenderedCell(t, pyeriteRow, "status"); got != `<span class="pipeline-badge is-transfer">Transfer 20</span>` {
		t.Fatalf("Pyerite status cell = %q, want Transfer 20", got)
	}
	if got := preparationRenderedCell(t, tritRow, "stockelsewhere"); !strings.Contains(got, "100 / 0") ||
		!strings.Contains(got, "Stock elsewhere · 100") ||
		!strings.Contains(got, ">Station X<") || !strings.Contains(got, ">Station Y<") {
		t.Fatalf("Tritanium stock elsewhere tooltip = %q, want both origins", got)
	}
	if got := preparationRenderedCell(t, pyeriteRow, "stockelsewhere"); !strings.Contains(got, "Stock elsewhere · 20") ||
		!strings.Contains(got, ">Station X<") {
		t.Fatalf("Pyerite stock elsewhere tooltip = %q", got)
	}
}

func TestPreparationMultiSourceRowsSumTransferBySupplyKind(t *testing.T) {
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
	if len(prep.Rows) != 1 {
		t.Fatalf("multi-source preparation rows = %+v, want 1", prep.Rows)
	}
	row := prep.Rows[0]
	if row.Requested != 456 || row.ToBuy != 1 || row.StockElsewhere != 455 || row.StockHere != 0 {
		t.Fatalf("multi-source destination totals = %+v", row)
	}
	// Site demand and the transfer total each appear once; the two source
	// quantities are summed rather than split across rows.
	if strings.Join(row.Conditions, "|") != "Shortage: buy 1|Transfer 455" ||
		row.Status != "Shortage: buy 1 · Transfer 455" {
		t.Fatalf("multi-source row status = %q conditions=%q", row.Status, row.Conditions)
	}
	if len(row.StockElsewhereAt) != 2 ||
		row.StockElsewhereAt[0] != (stockLocationView{Location: "Station X", Quantity: 1}) ||
		row.StockElsewhereAt[1] != (stockLocationView{Location: "Station Y", Quantity: 454}) {
		t.Fatalf("multi-source elsewhere locations = %+v", row.StockElsewhereAt)
	}
	for _, want := range []string{"Shortage: buy 1", "Transfer 455", "Station X", "Station Y"} {
		if !strings.Contains(row.Search, want) {
			t.Fatalf("multi-source row filter = %q missing %q", row.Search, want)
		}
	}
	// Route-only details such as source/owner text are no longer filter terms.
	for _, gone := range []string{"pending", "pilot", "division 1", "available now"} {
		if strings.Contains(row.Search, gone) {
			t.Fatalf("multi-source row filter %q still contains route-only detail %q", row.Search, gone)
		}
	}
	if len(prep.Items) != 1 || len(prep.Items[0].Sites) != 1 ||
		len(prep.Items[0].Sites[0].Transfers) != 2 {
		t.Fatalf("multi-source internal site allocation = %+v", prep.Items)
	}
	if strings.Join(prep.Items[0].Sites[0].Conditions, "|") != "Shortage: buy 1|Transfer 455" {
		t.Fatalf("multi-source site conditions = %q", prep.Items[0].Sites[0].Conditions)
	}

	html := renderPreparationHTML(t, prep, "Laser Ammo")
	rows := preparationRenderedRows(t, html)
	if len(rows) != 1 {
		t.Fatalf("rendered multi-source rows = %d, want 1", len(rows))
	}
	status := preparationRenderedCell(t, rows[0], "status")
	wantStatus := `<span class="pipeline-badge is-shortage">Shortage: buy 1</span> <span class="pipeline-badge is-transfer">Transfer 455</span>`
	if status != wantStatus {
		t.Fatalf("multi-source status cell = %q, want %q", status, wantStatus)
	}
	if strings.Contains(status, "Transfer 1<") || strings.Contains(status, "Transfer 454") {
		t.Fatalf("multi-source status cell still splits source quantities: %q", status)
	}
	if strings.Contains(html, `is-continuation`) || strings.Contains(html, `data-pipeline-prep-cell="transfers"`) {
		t.Fatal("multi-source template still renders route rows")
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
	if row.SiteName != "F2OY-X - Copy Invention" ||
		len(row.StockElsewhereAt) != 0 || row.StockHere != 100 {
		t.Fatalf("invention input preparation = %+v, want local stock at invention site without transfer", row)
	}
	if len(prep.Items) != 1 || len(prep.Items[0].Sites) != 1 ||
		len(prep.Items[0].Sites[0].Transfers) != 0 {
		t.Fatalf("invention input site allocation = %+v, want no transfer", prep.Items)
	}
	if strings.Join(row.Conditions, "|") != "Ready" || row.Status != "Ready" {
		t.Fatalf("invention input status = %q conditions=%q, want Ready", row.Status, row.Conditions)
	}
	if strings.Join(prep.Items[0].Sites[0].Conditions, "|") != "Ready" {
		t.Fatalf("invention input site conditions = %q, want Ready", prep.Items[0].Sites[0].Conditions)
	}
}

func preparationRenderedRows(t *testing.T, html string) []string {
	t.Helper()
	_, body, ok := strings.Cut(html, "<tbody>")
	if !ok {
		t.Fatal("preparation table tbody missing")
	}
	body, _, ok = strings.Cut(body, "</tbody>")
	if !ok {
		t.Fatal("preparation table tbody unterminated")
	}
	var rows []string
	for {
		_, after, ok := strings.Cut(body, `<tr class="pipeline-preparation-row`)
		if !ok {
			break
		}
		row, rest, ok := strings.Cut(after, "</tr>")
		if !ok {
			t.Fatal("preparation row unterminated")
		}
		rows = append(rows, row)
		body = rest
	}
	return rows
}

func preparationRenderedCell(t *testing.T, row, key string) string {
	t.Helper()
	marker := `data-pipeline-prep-cell="` + key + `"`
	_, after, ok := strings.Cut(row, marker)
	if !ok {
		t.Fatalf("preparation row missing %s cell: %s", key, row)
	}
	_, after, ok = strings.Cut(after, ">")
	if !ok {
		t.Fatalf("preparation %s cell opening tag unterminated", key)
	}
	cell, _, ok := strings.Cut(after, "</td>")
	if !ok {
		t.Fatalf("preparation %s cell unterminated", key)
	}
	return strings.TrimSpace(cell)
}

func renderPreparationHTML(t *testing.T, prep preparationView, jobName string) string {
	t.Helper()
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
		Selected:    pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: jobName, Mode: "build_new"}},
		Preparation: prep,
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestPreparationSiteRowSumsTransferKindsWithoutFromColumn(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	steps := preparationTestSteps()[:1]
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 1401, Requested: 1401, AllocatedHangar: 624, AllocatedIncoming: 777,
			Allocated: 1401, Remaining: 0,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 1401, AllocatedHangar: 624, AllocatedIncoming: 777, Remaining: 0,
			}},
		}},
		Reservations: []pipeline.QueueReservation{
			{ConsumerKey: "target:1", TypeID: 1401, Quantity: 624, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, DivisionID: 1},
			{ConsumerKey: "target:1", TypeID: 1401, Quantity: 777, SourceKind: pipeline.Production,
				SourceLocationID: 999, SourceSiteID: 999, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, ETA: t1,
				Evidence: []pipeline.SupplyEvidence{{JobID: 55, InstallerID: 7, Status: "active", EndDate: t1}}},
		},
		PoolBalances: []pipeline.QueuePoolBalance{{
			TypeID: 1401, LocationID: 888, Kind: pipeline.Hangar,
			InitialQuantity: 624, UsedByJob: 624, RemainingQuantity: 0,
		}},
	}
	names := map[int64]string{1401: "Auto-Integrity Preservation Seal", 587: "Rifter"}
	locations := map[int64]string{777: "Caps", 888: "A Station", 999: "Z Factory"}
	prep := buildPreparationView(steps, projection, names, locations)
	if len(prep.Items) != 1 || len(prep.Items[0].Sites) != 1 || len(prep.Rows) != 1 {
		t.Fatalf("preparation model = %+v rows = %+v, want one item/site row", prep.Items, prep.Rows)
	}
	site := prep.Items[0].Sites[0]
	wantConditions := "Transfer 624|Future shipment 777"
	if strings.Join(site.Conditions, "|") != wantConditions ||
		site.Status != "Transfer 624 · Future shipment 777" {
		t.Fatalf("site status = %q conditions=%q, want each supply kind once", site.Status, site.Conditions)
	}
	if len(site.Transfers) != 2 {
		t.Fatalf("site internal transfers = %+v, want two allocated routes", site.Transfers)
	}
	var hangarQty, productionQty int64
	for _, transfer := range site.Transfers {
		hangarQty += transfer.HangarQuantity
		productionQty += transfer.ProductionQuantity
	}
	if hangarQty != 624 || productionQty != 777 {
		t.Fatalf("site internal transfer supply quantities = hangar %d production %d", hangarQty, productionQty)
	}
	row := prep.Rows[0]
	if row.Requested != 1401 || row.StockElsewhere != 624 || row.InboundTotal != 777 ||
		row.Combined != 1401 || row.ToBuy != 0 || row.ToMake != 0 || row.Unknown {
		t.Fatalf("destination row totals = %+v", row)
	}
	if strings.Join(row.Conditions, "|") != wantConditions ||
		row.Status != "Transfer 624 · Future shipment 777" {
		t.Fatalf("destination row status = %q conditions=%q", row.Status, row.Conditions)
	}
	for _, want := range []string{
		"Transfer 624", "Future shipment 777", "A Station", "Z Factory", "2026-12-21 10:00",
	} {
		if !strings.Contains(row.Search, want) {
			t.Fatalf("destination row filter = %q missing %q", row.Search, want)
		}
	}
	for _, gone := range []string{"available now", "pilot", "division 1"} {
		if strings.Contains(row.Search, gone) {
			t.Fatalf("destination row filter %q still contains route-only detail %q", row.Search, gone)
		}
	}

	html := renderPreparationHTML(t, prep, "Auto-Integrity Seal")
	for _, gone := range []string{
		`data-pipeline-prep-sort="transfers"`, `data-pipeline-prep-sort-col="transfers"`,
		`data-pipeline-prep-cell="transfers"`, `pipeline-prep-route`,
		`data-sort-source=`, `data-sort-destination=`, `>From</button>`,
		">Transfers</button>", "→",
	} {
		if strings.Contains(html, gone) {
			t.Fatalf("preparation template still renders %q, want no From/source column", gone)
		}
	}
	rows := preparationRenderedRows(t, html)
	if len(rows) != 1 {
		t.Fatalf("rendered preparation rows = %d, want 1 item/site row", len(rows))
	}
	if got := preparationRenderedCell(t, rows[0], "site"); got != "<strong>Caps</strong>" {
		t.Fatalf("Consuming site cell = %q, want destination only", got)
	}
	wantStatus := `<span class="pipeline-badge is-transfer">Transfer 624</span> <span class="pipeline-badge is-inbound">Future shipment 777</span>`
	if got := preparationRenderedCell(t, rows[0], "status"); got != wantStatus {
		t.Fatalf("status cell = %q, want %q", got, wantStatus)
	}
	stockCell := preparationRenderedCell(t, rows[0], "stockelsewhere")
	for _, want := range []string{
		"624 / 777", "Stock elsewhere · 624", "Inbound · 777",
		"A Station", "Z Factory", "2026-12-21 10:00 UTC", "active",
	} {
		if !strings.Contains(stockCell, want) {
			t.Fatalf("stock elsewhere / inbound tooltip = %q missing %q", stockCell, want)
		}
	}
}

func TestPreparationMixedSourceRowShowsAggregatedSupplyKinds(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	steps := preparationTestSteps()[:1]
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 50, AllocatedHangar: 20, AllocatedIncoming: 30,
			Allocated: 50, Remaining: 0,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 50, AllocatedHangar: 20, AllocatedIncoming: 30, Remaining: 0,
			}},
		}},
		Reservations: []pipeline.QueueReservation{
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 20, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1},
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 30, SourceKind: pipeline.Production,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, ETA: t1,
				Evidence: []pipeline.SupplyEvidence{{JobID: 56, Status: "active", EndDate: t1}}},
		},
		PoolBalances: []pipeline.QueuePoolBalance{{
			TypeID: 34, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 20, UsedByJob: 20,
		}},
	}
	names := map[int64]string{34: "Tritanium", 587: "Rifter"}
	locations := map[int64]string{777: "Factory", 888: "Station X"}
	prep := buildPreparationView(steps, projection, names, locations)
	if len(prep.Rows) != 1 {
		t.Fatalf("mixed-source rows = %+v, want one destination row", prep.Rows)
	}
	row := prep.Rows[0]
	if row.Requested != 50 || row.StockElsewhere != 20 || row.InboundTotal != 30 ||
		row.Combined != 50 || row.ToBuy != 0 || row.ToMake != 0 {
		t.Fatalf("mixed destination totals = %+v", row)
	}
	if got := strings.Join(row.Conditions, "|"); got != "Transfer 20|Future shipment 30" ||
		row.Status != "Transfer 20 · Future shipment 30" {
		t.Fatalf("mixed row status = %q conditions=%q, want both supply kinds once", row.Status, got)
	}
	if strings.Join(prep.Items[0].Sites[0].Conditions, "|") != "Transfer 20|Future shipment 30" {
		t.Fatalf("mixed site conditions = %q", prep.Items[0].Sites[0].Conditions)
	}
	html := renderPreparationHTML(t, prep, "Mixed route")
	rows := preparationRenderedRows(t, html)
	if len(rows) != 1 {
		t.Fatalf("rendered mixed rows = %d, want 1", len(rows))
	}
	if strings.Contains(rows[0], `data-pipeline-prep-cell="transfers"`) ||
		strings.Contains(rows[0], `data-sort-source=`) {
		t.Fatal("mixed rendered row still has From/source route cells")
	}
	status := preparationRenderedCell(t, rows[0], "status")
	if status != `<span class="pipeline-badge is-transfer">Transfer 20</span> <span class="pipeline-badge is-inbound">Future shipment 30</span>` {
		t.Fatalf("mixed status cell = %q, want Transfer 20 and Future shipment 30 only", status)
	}
	stockCell := preparationRenderedCell(t, rows[0], "stockelsewhere")
	for _, want := range []string{
		"20 / 30", "Stock elsewhere · 20", "Inbound · 30",
		"Station X", "2026-12-21 10:00 UTC",
	} {
		if !strings.Contains(stockCell, want) {
			t.Fatalf("mixed stock elsewhere / inbound tooltip = %q missing %q", stockCell, want)
		}
	}
}

func TestPreparationMultipleProductionSourcesSumFutureShipment(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	steps := preparationTestSteps()[:1]
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 34, Requested: 80, AllocatedIncoming: 80, Allocated: 80,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
				Requested: 80, AllocatedIncoming: 80,
			}},
		}},
		Reservations: []pipeline.QueueReservation{
			// Equal production lots from two sources both need shipping to Factory.
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 40, SourceKind: pipeline.Production,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, ETA: t1,
				Evidence: []pipeline.SupplyEvidence{{JobID: 55, InstallerID: 7, Status: "active", EndDate: t1}}},
			{ConsumerKey: "target:1", TypeID: 34, Quantity: 40, SourceKind: pipeline.Production,
				SourceLocationID: 999, SourceSiteID: 999, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, ETA: t1,
				Evidence: []pipeline.SupplyEvidence{{JobID: 56, InstallerID: 7, Status: "active", EndDate: t1}}},
		},
	}
	names := map[int64]string{34: "Tritanium", 587: "Rifter"}
	locations := map[int64]string{777: "Factory", 888: "Station X", 999: "Station Y"}
	prep := buildPreparationView(steps, projection, names, locations)
	if len(prep.Rows) != 1 {
		t.Fatalf("production-source rows = %+v, want one destination row", prep.Rows)
	}
	row := prep.Rows[0]
	if row.Requested != 80 || row.StockElsewhere != 0 || row.InboundTotal != 80 ||
		row.Combined != 80 || row.ToBuy != 0 || row.ToMake != 0 {
		t.Fatalf("production-source totals = %+v", row)
	}
	if strings.Join(row.Conditions, "|") != "Future shipment 80" || row.Status != "Future shipment 80" {
		t.Fatalf("production-source status = %q conditions=%q, want summed Future shipment 80", row.Status, row.Conditions)
	}
	if len(row.Inbound) != 2 {
		t.Fatalf("production-source inbound tooltip entries = %+v, want both sources", row.Inbound)
	}
	bySource := map[string]int64{}
	for _, inbound := range row.Inbound {
		bySource[inbound.Source] += inbound.Quantity
		if inbound.Reason != "future shipment" {
			t.Fatalf("production-source inbound reason = %q", inbound.Reason)
		}
	}
	if bySource["Station X"] != 40 || bySource["Station Y"] != 40 {
		t.Fatalf("production-source inbound by source = %+v", bySource)
	}
	if len(prep.Items) != 1 || len(prep.Items[0].Sites) != 1 ||
		len(prep.Items[0].Sites[0].Transfers) != 2 ||
		prep.Items[0].Sites[0].Status != "Future shipment 80" {
		t.Fatalf("production-source internal site allocation = %+v", prep.Items)
	}
	html := renderPreparationHTML(t, prep, "Production sources")
	rows := preparationRenderedRows(t, html)
	if len(rows) != 1 {
		t.Fatalf("rendered production-source rows = %d, want 1", len(rows))
	}
	if got := preparationRenderedCell(t, rows[0], "status"); got != `<span class="pipeline-badge is-inbound">Future shipment 80</span>` {
		t.Fatalf("production-source status cell = %q, want summed Future shipment 80", got)
	}
	stockCell := preparationRenderedCell(t, rows[0], "stockelsewhere")
	for _, want := range []string{"0 / 80", "Inbound · 80", "Station X", "Station Y", "future shipment"} {
		if !strings.Contains(stockCell, want) {
			t.Fatalf("production-source inbound tooltip = %q missing %q", stockCell, want)
		}
	}
	if got := strings.Count(stockCell, ">40<"); got != 2 {
		t.Fatalf("production-source inbound tooltip quantities >40< = %d, want 2", got)
	}
}

func TestPreparationUnknownDestinationShipmentKeepsFutureShipmentChip(t *testing.T) {
	steps := []stepView{
		{Step: pipeline.Step{Key: "target:1", ProductID: 587, Site: pipeline.Site{ID: 0, Name: "Unbound Site"}}, Name: "Rifter", DisplayName: "Rifter"},
	}
	projection := &pipeline.JobProjection{
		Bought: []pipeline.BoughtQuantities{{
			TypeID: 35, Requested: 3, AllocatedIncoming: 3, Allocated: 3,
			Consumers: []pipeline.StepDemandQuantities{{
				ConsumerKey: "target:1", Requested: 3, AllocatedIncoming: 3,
			}},
		}},
		Reservations: []pipeline.QueueReservation{{
			ConsumerKey: "target:1", TypeID: 35, Quantity: 3, SourceKind: pipeline.Production,
			LocationUnknown: true, NeedsShipping: true,
			Evidence: []pipeline.SupplyEvidence{{JobID: 57, Status: "ready"}},
		}},
	}
	names := map[int64]string{587: "Rifter", 35: "Pyerite"}
	prep := buildPreparationView(steps, projection, names, map[int64]string{})
	if len(prep.Rows) != 1 {
		t.Fatalf("unknown-destination rows = %+v, want one", prep.Rows)
	}
	row := prep.Rows[0]
	if !row.Unknown || row.Requested != 3 || row.InboundTotal != 3 ||
		row.StockHere != 0 || row.StockElsewhere != 0 {
		t.Fatalf("unknown-destination row = %+v", row)
	}
	if len(prep.Items) != 1 || len(prep.Items[0].Sites) != 1 ||
		len(prep.Items[0].Sites[0].Transfers) != 0 {
		t.Fatalf("unknown-destination internal allocation = %+v, want no transfer", prep.Items)
	}
	if strings.Join(row.Conditions, "|") != "Location unknown|Future shipment 3" ||
		row.Status != "Location unknown · Future shipment 3" {
		t.Fatalf("unknown-destination status = %q conditions=%q", row.Status, row.Conditions)
	}
	html := renderPreparationHTML(t, prep, "Unknown destination")
	rows := preparationRenderedRows(t, html)
	if len(rows) != 1 {
		t.Fatalf("rendered unknown-destination rows = %d, want 1", len(rows))
	}
	wantStatus := `<span class="pipeline-badge is-unknown">Location unknown</span> <span class="pipeline-badge is-inbound">Future shipment 3</span>`
	if got := preparationRenderedCell(t, rows[0], "status"); got != wantStatus {
		t.Fatalf("unknown-destination status cell = %q, want %q", got, wantStatus)
	}
}
