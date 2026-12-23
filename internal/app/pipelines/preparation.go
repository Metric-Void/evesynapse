package pipelines

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"evesynapse/internal/pipeline"
)

// preparationJobView is an earlier queue job link shown by name only. The
// numeric ID is kept solely for the href; templates never print it.
type preparationJobView struct {
	ID   int64
	Name string
	Href string
}

// preparationTransferView is one grouped physical shipment route
// (type + source location + destination location). Quantity is the sum of the
// distinct positive reservations on that route, so a lot shared by several
// consumers is still one shipment.
type preparationTransferView struct {
	TypeID             int64
	Name               string
	Quantity           int64
	HangarQuantity     int64
	ProductionQuantity int64
	From, To           string
	Timing             string
	Conversion         string
	Detail             string
	Status             string
	Consumers          []string
	Unknown            bool
}

// Title carries route timing (including a future production ETA) without
// showing a gray explanation line under the origin.
func (t preparationTransferView) Title() string {
	return strings.TrimSpace(t.Timing)
}

// preparationInboundView is allocated incoming production at one consuming
// site. A pending job output is always a future delivery or future shipment,
// never immediately shippable stock.
type preparationInboundView struct {
	Quantity   int64
	Source     string
	Status     string
	Timing     string
	Reason     string
	Detail     string
	Conversion string
	Transfer   bool
	Unknown    bool
}

// preparationSiteView is one item's demand at one consuming site, together
// with the live stock, earlier links, inbound production, remaining buy/make
// and site-wide shortage/delivery conditions. Per-route shipment chips live on
// each row's Transfer instead of leaking onto the primary row.
type preparationSiteView struct {
	SiteID, LocationID                                                      int64
	SiteName                                                                string
	Consumers                                                               []string
	Consumer                                                                string
	Requested, AllocatedHangar, AllocatedIncoming, Remaining, ToBuy, ToMake int64
	StockHere, StockElsewhere                                               int64
	StockElsewhereAt                                                        []stockLocationView
	Inbound                                                                 []preparationInboundView
	Transfers                                                               []preparationTransferView
	EarlierJobs                                                             []preparationJobView
	Conditions                                                              []string
	Status                                                                  string
	Conversion                                                              string
	Unknown                                                                 bool
}

// preparationItemView is one needed item and its consuming-site breakdown.
type preparationItemView struct {
	TypeID                                                       int64
	Name                                                         string
	Requested, AllocatedHangar, AllocatedIncoming, ToBuy, ToMake int64
	TransferQuantity                                             int64
	Sites                                                        []preparationSiteView
	EarlierJobs                                                  []preparationJobView
	Conditions                                                   []string
	Status                                                       string
	HasShortage, HasTransfer, HasUnknown                         bool
}

// preparationRowView is one row of the consolidated Preparation table. A
// consuming site with one physical route is one row; a multi-source
// destination is one row per source route so each route can sort on its own.
// Only the first row for a site (Primary) shows the site's demand and stock
// figures, so a split destination never repeats or inflates its needs.
type preparationRowView struct {
	TypeID                                             int64
	Name                                               string
	SiteName, Consumer, Conversion                     string
	Requested, StockHere, StockElsewhere, InboundTotal int64
	Combined                                           int64
	AllocatedIncoming, ToBuy, ToMake                   int64
	StockElsewhereAt                                   []stockLocationView
	Inbound                                            []preparationInboundView
	HasTransfer                                        bool
	Transfer                                           preparationTransferView
	Conditions                                         []string
	Status                                             string
	Unknown                                            bool
	Primary                                            bool
	Search                                             string
	// Sort keys mirror the consuming site on every route row so split
	// destinations stay together when sorting by a site-level column,
	// while the demand fields above are only populated on the Primary row.
	SortRequested, SortStockHere, SortCombined int64
	SortToBuy, SortToMake                      int64
	SortStatus                                 string
}

type preparationDemandKey struct {
	stepKey, consumerKey string
	typeID               int64
}

type preparationDemand struct {
	key                          preparationDemandKey
	kind, consumerName           string
	consumerKey                  string
	typeID                       int64
	siteID, locationID           int64
	fallbackSite                 string
	requested, allocatedHangar   int64
	allocatedIncoming, remaining int64
	reservations                 []pipeline.QueueReservation
	conversion                   string
	producerUnknown              bool
	producerName                 string
}

type preparationSiteBuild struct {
	key               string
	view              preparationSiteView
	consumers         map[string]bool
	inbound           map[string]*preparationInboundView
	inboundOrder      []string
	transfers         map[string]*preparationTransferBuild
	transferOrder     []string
	earlier           map[int64]bool
	conversions       map[string]bool
	unknownProduction map[string]bool
}

type preparationTransferBuild struct {
	view        preparationTransferView
	consumers   map[string]bool
	statuses    map[string]bool
	timings     map[string]bool
	conversions map[string]bool
	details     map[string]bool
}

type preparationItemBuild struct {
	view         preparationItemView
	sites        map[string]*preparationSiteBuild
	siteOrder    []string
	earlier      map[int64]bool
	conditions   map[string]bool
	conditionSeq []string
}

func preparationJoinSorted(set map[string]bool) string {
	if len(set) == 0 {
		return ""
	}
	out := make([]string, 0, len(set))
	for value := range set {
		if strings.TrimSpace(value) != "" {
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

func preparationSortedConsumers(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for value := range set {
		if strings.TrimSpace(value) != "" {
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

func preparationAddCondition(seq *[]string, seen map[string]bool, condition string) {
	condition = strings.TrimSpace(condition)
	if condition == "" || seen[condition] {
		return
	}
	seen[condition] = true
	*seq = append(*seq, condition)
}

func preparationJobName(jobID int64, jobNames map[int64]string) string {
	if name := strings.TrimSpace(jobNames[jobID]); name != "" {
		return name
	}
	return "Earlier job"
}

func preparationAddJob(target *[]preparationJobView, seen map[int64]bool, jobID int64, jobNames map[int64]string) {
	if jobID <= 0 || seen[jobID] {
		return
	}
	seen[jobID] = true
	*target = append(*target, preparationJobView{
		ID: jobID, Name: preparationJobName(jobID, jobNames),
		Href: "/industry/pipelines/?job=" + strconv.FormatInt(jobID, 10) + "&view=preparation",
	})
}

func preparationSortJobs(jobs []preparationJobView) {
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].Name != jobs[j].Name {
			return jobs[i].Name < jobs[j].Name
		}
		return jobs[i].ID < jobs[j].ID
	})
}

func preparationStepKeys(projection *pipeline.JobProjection) []string {
	if projection == nil {
		return nil
	}
	out := make([]string, 0, len(projection.Steps))
	seen := map[string]bool{}
	for _, key := range projection.StepOrder {
		if _, ok := projection.Steps[key]; ok && !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	var rest []string
	for key := range projection.Steps {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func preparationConsumerName(key string, stepViews map[string]stepView,
	projection *pipeline.JobProjection, names map[int64]string) string {
	if step, ok := stepViews[key]; ok {
		if name := strings.TrimSpace(step.DisplayName); name != "" {
			return name
		}
		if name := strings.TrimSpace(step.Name); name != "" {
			return name
		}
	}
	if sp, ok := projection.Steps[key]; ok && sp.ProductID > 0 {
		return displayName(names, sp.ProductID)
	}
	for _, layout := range []pipeline.Layout{projection.Gross, projection.Live} {
		for _, step := range layout.Steps {
			if step.Key == key && step.ProductID > 0 {
				return displayName(names, step.ProductID)
			}
		}
	}
	return "Unknown consumer"
}

func preparationConsumerSite(consumerKey string, destinationSiteID, destinationLocationID int64,
	stepViews map[string]stepView, stepSites map[string]string,
	projection *pipeline.JobProjection) (siteID, locationID int64, fallback string) {
	siteID, locationID = destinationSiteID, destinationLocationID
	fallback = strings.TrimSpace(stepSites[consumerKey])
	if projection != nil {
		if sp, ok := projection.Steps[consumerKey]; ok {
			if siteID <= 0 {
				siteID = sp.SiteID
			}
			if locationID <= 0 && sp.SiteID == siteID {
				locationID = sp.LocationID
			}
		}
	}
	if step, ok := stepViews[consumerKey]; ok {
		if siteID <= 0 {
			siteID = step.Site.ID
		}
		if fallback == "" {
			fallback = strings.TrimSpace(step.Site.Name)
		}
	}
	return siteID, locationID, fallback
}

func preparationSiteKey(siteID, locationID int64, fallback string) string {
	if locationID > 0 {
		return "loc:" + strconv.FormatInt(locationID, 10)
	}
	if siteID > 0 {
		return "site:" + strconv.FormatInt(siteID, 10)
	}
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		return "name:" + fallback
	}
	return "unknown"
}

func preparationSiteName(siteID, locationID int64, fallback string, locations map[int64]string) (string, bool) {
	if locationID <= 0 {
		name := "location unknown"
		if fallback = strings.TrimSpace(fallback); fallback != "" {
			name += " (" + fallback + ")"
		}
		return name, true
	}
	if name := strings.TrimSpace(locations[locationID]); name != "" {
		return name, false
	}
	if name := strings.TrimSpace(locations[siteID]); name != "" {
		return name, false
	}
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		return fallback, false
	}
	return locationLabel(locationID, locations), false
}

func preparationConversionText(conv *conversionView) string {
	if conv == nil {
		return ""
	}
	raw := strings.TrimSpace(conv.RawName)
	if raw == "" {
		raw = fmt.Sprintf("Type #%d", conv.RawProductID)
	}
	text := fmt.Sprintf("%d × %s → %d", conv.RawQuantity, raw, conv.Output)
	if pct := strings.TrimSpace(conv.ScrapPct); pct != "" {
		text += " at " + pct + "% scrap efficiency"
	}
	if conv.Remainder > 0 {
		text += fmt.Sprintf(" · %d raw left", conv.Remainder)
	}
	if len(conv.Byproducts) > 0 {
		parts := make([]string, 0, len(conv.Byproducts))
		for _, item := range conv.Byproducts {
			parts = append(parts, fmt.Sprintf("%d %s", item.Quantity, item.Name))
		}
		text += " · recoveries: " + strings.Join(parts, ", ")
	}
	return text
}

func preparationStepConversion(stepKey string, liveSteps map[string]pipeline.Step,
	names map[int64]string, runs int64) string {
	if runs <= 0 {
		return ""
	}
	step, ok := liveSteps[stepKey]
	if !ok {
		return ""
	}
	return preparationConversionText(conversionViewForStep(step, names))
}

func preparationReservationConversion(r pipeline.QueueReservation) string {
	if !r.Converted {
		return ""
	}
	source := "stock"
	if r.SourceKind == pipeline.Production {
		source = "incoming"
	}
	parts := []string{"processed " + source}
	if category := strings.TrimSpace(string(r.Category)); category != "" {
		parts = append(parts, category)
	}
	var raw int64
	for _, lot := range r.SourceLots {
		raw += lot.Quantity
	}
	for _, job := range r.SourceJobs {
		raw += job.Quantity
	}
	if raw > 0 {
		parts = append(parts, fmt.Sprintf("%d raw", raw))
	}
	return strings.Join(parts, " · ")
}

func preparationReservationSourceKey(r pipeline.QueueReservation) string {
	if r.SourceLocationID > 0 {
		return "loc:" + strconv.FormatInt(r.SourceLocationID, 10)
	}
	if r.SourceSiteID > 0 {
		return "site:" + strconv.FormatInt(r.SourceSiteID, 10)
	}
	return "unknown"
}

func preparationReservationSourceLabel(r pipeline.QueueReservation, locations map[int64]string) string {
	if r.SourceLocationID > 0 {
		return locationLabel(r.SourceLocationID, locations)
	}
	if r.SourceSiteID > 0 {
		return locationLabel(r.SourceSiteID, locations)
	}
	return "location unknown"
}

func preparationReservationDetail(r pipeline.QueueReservation) string {
	parts := []string{}
	switch strings.TrimSpace(r.OwnerKind) {
	case "character":
		parts = append(parts, "pilot")
	case "corporation":
		parts = append(parts, "corp")
	case "":
	default:
		parts = append(parts, strings.TrimSpace(r.OwnerKind))
	}
	if r.HangarID > 0 {
		parts = append(parts, "hangar")
	}
	if r.DivisionID > 0 {
		parts = append(parts, fmt.Sprintf("division %d", r.DivisionID))
	}
	return strings.Join(parts, " · ")
}

func preparationReservationTiming(r pipeline.QueueReservation) string {
	if latest := reservationLatestETA(r); !latest.IsZero() {
		return latest.UTC().Format("2006-01-02 15:04 UTC")
	}
	if r.SourceKind == pipeline.Production {
		return "completion time unknown"
	}
	return "available now"
}

func preparationReservationStatus(r pipeline.QueueReservation) string {
	if r.SourceKind == pipeline.Production {
		if r.NeedsShipping {
			return "future shipment"
		}
		return "future delivery"
	}
	return "pending"
}

func preparationInboundReason(r pipeline.QueueReservation) string {
	if r.NeedsShipping {
		return "future shipment"
	}
	return "future delivery"
}

func preparationSiteBuildFor(item *preparationItemBuild, siteID, locationID int64,
	fallback string, locations map[int64]string) *preparationSiteBuild {
	key := preparationSiteKey(siteID, locationID, fallback)
	if site, ok := item.sites[key]; ok {
		return site
	}
	name, unknown := preparationSiteName(siteID, locationID, fallback, locations)
	site := &preparationSiteBuild{
		key: key,
		view: preparationSiteView{
			SiteID: siteID, LocationID: locationID, SiteName: name, Unknown: unknown,
		},
		consumers:         map[string]bool{},
		inbound:           map[string]*preparationInboundView{},
		transfers:         map[string]*preparationTransferBuild{},
		earlier:           map[int64]bool{},
		conversions:       map[string]bool{},
		unknownProduction: map[string]bool{},
	}
	item.sites[key] = site
	item.siteOrder = append(item.siteOrder, key)
	return site
}

func preparationAddTransfer(site *preparationSiteBuild, itemName string,
	r pipeline.QueueReservation, sourceKey, sourceLabel string,
	consumer string, locations map[int64]string) {
	key := fmt.Sprintf("%d|%s|%s", r.TypeID, sourceKey, site.key)
	transfer := site.transfers[key]
	if transfer == nil {
		transfer = &preparationTransferBuild{
			view: preparationTransferView{
				TypeID: r.TypeID, Name: itemName,
				From: sourceLabel, To: site.view.SiteName,
			},
			consumers:   map[string]bool{},
			statuses:    map[string]bool{},
			timings:     map[string]bool{},
			conversions: map[string]bool{},
			details:     map[string]bool{},
		}
		site.transfers[key] = transfer
		site.transferOrder = append(site.transferOrder, key)
	}
	transfer.view.Quantity += r.Quantity
	if r.SourceKind == pipeline.Hangar {
		transfer.view.HangarQuantity += r.Quantity
	} else {
		transfer.view.ProductionQuantity += r.Quantity
	}
	if strings.TrimSpace(consumer) != "" {
		transfer.consumers[consumer] = true
	}
	if status := preparationReservationStatus(r); status != "" {
		transfer.statuses[status] = true
	}
	if timing := preparationReservationTiming(r); timing != "" {
		transfer.timings[timing] = true
	}
	if conversion := preparationReservationConversion(r); conversion != "" {
		transfer.conversions[conversion] = true
	}
	if detail := preparationReservationDetail(r); detail != "" {
		transfer.details[detail] = true
	}
	_ = locations
}

// buildPreparationItems turns the actual live queue projection into an
// item -> consuming site model. Quantities come from the live consumer
// demand records; transfers and inbound jobs come from the same positive
// reservations exactly once. Gross totals and unallocated supply are never
// invented as assigned.
func buildPreparationItems(steps []stepView, projection *pipeline.JobProjection,
	names map[int64]string, locations map[int64]string, jobNames map[int64]string) []preparationItemView {
	if projection == nil {
		return nil
	}
	stepViews := make(map[string]stepView, len(steps))
	stepSites := make(map[string]string, len(steps))
	for _, step := range steps {
		stepViews[step.Key] = step
		if name := strings.TrimSpace(step.Site.Name); name != "" {
			stepSites[step.Key] = name
		}
	}
	for _, layout := range []pipeline.Layout{projection.Gross, projection.Live} {
		for _, step := range layout.Steps {
			key := step.Key
			if name := strings.TrimSpace(step.Site.Name); name != "" && strings.TrimSpace(stepSites[key]) == "" {
				stepSites[key] = name
			}
		}
	}
	liveSteps := make(map[string]pipeline.Step, len(projection.Live.Steps))
	for _, step := range projection.Live.Steps {
		liveSteps[step.Key] = step
	}

	demands := map[preparationDemandKey]*preparationDemand{}
	var demandOrder []preparationDemandKey
	addDemand := func(d preparationDemand) *preparationDemand {
		if existing, ok := demands[d.key]; ok {
			existing.requested += d.requested
			existing.allocatedHangar += d.allocatedHangar
			existing.allocatedIncoming += d.allocatedIncoming
			existing.remaining += d.remaining
			if existing.conversion == "" {
				existing.conversion = d.conversion
			}
			if existing.consumerName == "" {
				existing.consumerName = d.consumerName
			}
			return existing
		}
		copyDemand := d
		demands[d.key] = &copyDemand
		demandOrder = append(demandOrder, d.key)
		return &copyDemand
	}

	for _, key := range preparationStepKeys(projection) {
		sp, ok := projection.Steps[key]
		if !ok || sp.ProductID <= 0 {
			continue
		}
		conversion := preparationStepConversion(sp.StepKey, liveSteps, names, sp.Live.Runs)
		producerUnknown := sp.Kind != "planetary" && sp.LocationID <= 0
		producerName := strings.TrimSpace(stepSites[sp.StepKey])
		if producerName == "" && sp.SiteID > 0 {
			producerName = strings.TrimSpace(locations[sp.SiteID])
		}
		for _, consumer := range sp.Live.Consumers {
			if consumer.Requested == 0 && consumer.AllocatedHangar == 0 &&
				consumer.AllocatedIncoming == 0 && consumer.Remaining == 0 {
				continue
			}
			siteID, locationID, fallback := preparationConsumerSite(consumer.ConsumerKey,
				consumer.DestinationSiteID, consumer.DestinationLocationID, stepViews, stepSites, projection)
			addDemand(preparationDemand{
				key:  preparationDemandKey{stepKey: sp.StepKey, consumerKey: consumer.ConsumerKey, typeID: sp.ProductID},
				kind: "made", consumerKey: consumer.ConsumerKey,
				consumerName: preparationConsumerName(consumer.ConsumerKey, stepViews, projection, names),
				typeID:       sp.ProductID, siteID: siteID, locationID: locationID, fallbackSite: fallback,
				requested: consumer.Requested, allocatedHangar: consumer.AllocatedHangar,
				allocatedIncoming: consumer.AllocatedIncoming, remaining: consumer.Remaining,
				conversion: conversion, producerUnknown: producerUnknown, producerName: producerName,
			})
		}
	}

	bought := append([]pipeline.BoughtQuantities(nil), projection.Bought...)
	sort.SliceStable(bought, func(i, j int) bool {
		if bought[i].TypeID != bought[j].TypeID {
			return bought[i].TypeID < bought[j].TypeID
		}
		return bought[i].Requested < bought[j].Requested
	})
	for _, row := range bought {
		if row.TypeID <= 0 {
			continue
		}
		if len(row.Consumers) == 0 && (row.Requested > 0 || row.Remaining > 0) {
			addDemand(preparationDemand{
				key:  preparationDemandKey{consumerKey: "", typeID: row.TypeID},
				kind: "bought", consumerName: "Unknown consumer", typeID: row.TypeID,
				requested: row.Requested, allocatedHangar: row.AllocatedHangar,
				allocatedIncoming: row.AllocatedIncoming, remaining: row.Remaining,
			})
		}
		for _, consumer := range row.Consumers {
			if consumer.Requested == 0 && consumer.AllocatedHangar == 0 &&
				consumer.AllocatedIncoming == 0 && consumer.Remaining == 0 {
				continue
			}
			siteID, locationID, fallback := preparationConsumerSite(consumer.ConsumerKey,
				consumer.DestinationSiteID, consumer.DestinationLocationID, stepViews, stepSites, projection)
			addDemand(preparationDemand{
				key:  preparationDemandKey{stepKey: "", consumerKey: consumer.ConsumerKey, typeID: row.TypeID},
				kind: "bought", consumerKey: consumer.ConsumerKey,
				consumerName: preparationConsumerName(consumer.ConsumerKey, stepViews, projection, names),
				typeID:       row.TypeID, siteID: siteID, locationID: locationID, fallbackSite: fallback,
				requested: consumer.Requested, allocatedHangar: consumer.AllocatedHangar,
				allocatedIncoming: consumer.AllocatedIncoming, remaining: consumer.Remaining,
			})
		}
	}

	for _, reservation := range projection.Reservations {
		key := preparationDemandKey{stepKey: reservation.StepKey, consumerKey: reservation.ConsumerKey, typeID: reservation.TypeID}
		demand, ok := demands[key]
		if !ok {
			kind := "bought"
			if reservation.StepKey != "" {
				kind = "made"
			}
			siteID, locationID, fallback := preparationConsumerSite(reservation.ConsumerKey,
				reservation.DestinationSiteID, reservation.DestinationLocationID, stepViews, stepSites, projection)
			if reservation.LocationUnknown {
				locationID = 0
			}
			var allocatedHangar, allocatedIncoming int64
			if reservation.SourceKind == pipeline.Hangar {
				allocatedHangar = reservation.Quantity
			} else {
				allocatedIncoming = reservation.Quantity
			}
			demand = addDemand(preparationDemand{
				key: key, kind: kind, consumerKey: reservation.ConsumerKey,
				consumerName: preparationConsumerName(reservation.ConsumerKey, stepViews, projection, names),
				typeID:       reservation.TypeID, siteID: siteID, locationID: locationID, fallbackSite: fallback,
				requested: reservation.Quantity, allocatedHangar: allocatedHangar,
				allocatedIncoming: allocatedIncoming,
			})
		}
		demand.reservations = append(demand.reservations, reservation)
	}

	items := map[int64]*preparationItemBuild{}
	var itemOrder []int64
	itemFor := func(typeID int64) *preparationItemBuild {
		if item, ok := items[typeID]; ok {
			return item
		}
		item := &preparationItemBuild{
			view:       preparationItemView{TypeID: typeID, Name: displayName(names, typeID)},
			sites:      map[string]*preparationSiteBuild{},
			earlier:    map[int64]bool{},
			conditions: map[string]bool{},
		}
		items[typeID] = item
		itemOrder = append(itemOrder, typeID)
		return item
	}

	for _, key := range demandOrder {
		demand := demands[key]
		item := itemFor(demand.typeID)
		site := preparationSiteBuildFor(item, demand.siteID, demand.locationID, demand.fallbackSite, locations)
		if strings.TrimSpace(demand.consumerName) != "" {
			site.consumers[demand.consumerName] = true
		}
		site.view.Requested += demand.requested
		site.view.AllocatedHangar += demand.allocatedHangar
		site.view.AllocatedIncoming += demand.allocatedIncoming
		site.view.Remaining += demand.remaining
		if demand.kind == "bought" {
			site.view.ToBuy += demand.remaining
		} else {
			site.view.ToMake += demand.remaining
		}
		if conversion := strings.TrimSpace(demand.conversion); conversion != "" {
			site.conversions[conversion] = true
		}
		if demand.producerUnknown {
			site.unknownProduction[demand.producerName] = true
		}
		for _, reservation := range demand.reservations {
			if reservation.PriorJobID > 0 {
				preparationAddJob(&site.view.EarlierJobs, site.earlier, reservation.PriorJobID, jobNames)
				preparationAddJob(&item.view.EarlierJobs, item.earlier, reservation.PriorJobID, jobNames)
			}
			destUnknown := site.view.Unknown || reservation.LocationUnknown
			if conversion := preparationReservationConversion(reservation); conversion != "" {
				site.conversions[conversion] = true
			}
			sourceKey := preparationReservationSourceKey(reservation)
			sourceLabel := preparationReservationSourceLabel(reservation, locations)
			if reservation.SourceKind == pipeline.Hangar {
				if reservation.NeedsShipping && !destUnknown {
					preparationAddTransfer(site, item.view.Name, reservation, sourceKey, sourceLabel, demand.consumerName, locations)
				}
				continue
			}
			inbound := preparationInboundView{
				Quantity:   reservation.Quantity,
				Source:     sourceLabel,
				Status:     reservationStatuses(reservationJobs(reservation)),
				Timing:     preparationReservationTiming(reservation),
				Reason:     preparationInboundReason(reservation),
				Detail:     preparationReservationDetail(reservation),
				Conversion: preparationReservationConversion(reservation),
				Transfer:   reservation.NeedsShipping,
				Unknown:    destUnknown,
			}
			inboundKey := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%t", sourceKey, inbound.Reason,
				inbound.Status, inbound.Timing, inbound.Conversion, inbound.Detail, inbound.Unknown)
			if existing := site.inbound[inboundKey]; existing != nil {
				existing.Quantity += inbound.Quantity
			} else {
				copyInbound := inbound
				site.inbound[inboundKey] = &copyInbound
				site.inboundOrder = append(site.inboundOrder, inboundKey)
			}
			if reservation.NeedsShipping && !destUnknown {
				preparationAddTransfer(site, item.view.Name, reservation, sourceKey, sourceLabel, demand.consumerName, locations)
			}
		}
	}

	// Earlier queue jobs that consumed the same item pools are linked by name
	// on the item and on the consuming site whose physical location matches.
	for _, typeID := range itemOrder {
		item := items[typeID]
		for _, usage := range projection.PriorUsage {
			if usage.TypeID != item.view.TypeID || usage.JobID <= 0 {
				continue
			}
			preparationAddJob(&item.view.EarlierJobs, item.earlier, usage.JobID, jobNames)
			for _, siteKey := range item.siteOrder {
				site := item.sites[siteKey]
				if site.view.LocationID > 0 && usage.LocationID == site.view.LocationID {
					preparationAddJob(&site.view.EarlierJobs, site.earlier, usage.JobID, jobNames)
				}
			}
		}
	}

	for _, typeID := range itemOrder {
		item := items[typeID]
		availableByLocation := map[int64]int64{}
		var availableLocations []int64
		for _, balance := range projection.PoolBalances {
			if balance.TypeID != item.view.TypeID || balance.Kind != pipeline.Hangar {
				continue
			}
			available := balance.InitialQuantity - balance.PriorUsed
			if available <= 0 {
				continue
			}
			if _, exists := availableByLocation[balance.LocationID]; !exists {
				availableLocations = append(availableLocations, balance.LocationID)
			}
			availableByLocation[balance.LocationID] += available
		}
		var totalAvailable int64
		for _, quantity := range availableByLocation {
			totalAvailable += quantity
		}

		var sites []preparationSiteView
		for _, siteKey := range item.siteOrder {
			site := item.sites[siteKey]
			site.view.Consumer = preparationJoinSorted(site.consumers)
			site.view.Consumers = preparationSortedConsumers(site.consumers)
			site.view.Conversion = preparationJoinSorted(site.conversions)
			site.view.Inbound = nil
			for _, inboundKey := range site.inboundOrder {
				site.view.Inbound = append(site.view.Inbound, *site.inbound[inboundKey])
			}
			site.view.Transfers = nil
			for _, transferKey := range site.transferOrder {
				transfer := site.transfers[transferKey]
				transfer.view.Consumers = preparationSortedConsumers(transfer.consumers)
				transfer.view.Status = preparationJoinSorted(transfer.statuses)
				transfer.view.Timing = preparationJoinSorted(transfer.timings)
				transfer.view.Conversion = preparationJoinSorted(transfer.conversions)
				transfer.view.Detail = preparationJoinSorted(transfer.details)
				site.view.Transfers = append(site.view.Transfers, transfer.view)
				item.view.TransferQuantity += transfer.view.Quantity
			}
			preparationSortJobs(site.view.EarlierJobs)

			site.view.StockHere = 0
			if site.view.LocationID > 0 {
				site.view.StockHere = availableByLocation[site.view.LocationID]
			}
			site.view.StockElsewhere = totalAvailable - site.view.StockHere
			var elsewhere []stockLocationView
			for _, locationID := range availableLocations {
				if site.view.LocationID > 0 && locationID == site.view.LocationID {
					continue
				}
				if availableByLocation[locationID] <= 0 {
					continue
				}
				elsewhere = append(elsewhere, stockLocationView{
					Location: locationLabel(locationID, locations),
					Quantity: availableByLocation[locationID],
				})
			}
			sort.SliceStable(elsewhere, func(i, j int) bool {
				if elsewhere[i].Location != elsewhere[j].Location {
					return elsewhere[i].Location < elsewhere[j].Location
				}
				return elsewhere[i].Quantity > elsewhere[j].Quantity
			})
			site.view.StockElsewhereAt = elsewhere

			// Site-level conditions never include a per-route shipment chip:
			// that quantity is shown only on the route row itself. A pending
			// production output that needs shipping (Transfer && !Unknown) has a
			// transfer route by construction, so skip its Future shipment here;
			// future deliveries, shortages and unknown-destination shipments stay.
			siteConditions := make([]string, 0, len(site.view.Inbound)+5)
			seenConditions := map[string]bool{}
			addSiteCondition := func(condition string) {
				preparationAddCondition(&siteConditions, seenConditions, condition)
			}
			if site.view.Unknown {
				addSiteCondition("Location unknown")
			}
			if len(site.unknownProduction) > 0 {
				names := make([]string, 0, len(site.unknownProduction))
				for name := range site.unknownProduction {
					names = append(names, name)
				}
				sort.Strings(names)
				for _, name := range names {
					if strings.TrimSpace(name) != "" {
						addSiteCondition("Production location unknown for " + name)
					} else {
						addSiteCondition("Production location unknown")
					}
				}
			}
			if site.view.ToBuy > 0 {
				addSiteCondition(fmt.Sprintf("Shortage: buy %d", site.view.ToBuy))
			}
			if site.view.ToMake > 0 {
				addSiteCondition(fmt.Sprintf("Shortage: make %d", site.view.ToMake))
			}
			for _, inbound := range site.view.Inbound {
				if inbound.Transfer && !inbound.Unknown {
					continue
				}
				if inbound.Reason == "future shipment" {
					addSiteCondition(fmt.Sprintf("Future shipment %d", inbound.Quantity))
				} else {
					addSiteCondition(fmt.Sprintf("Future delivery %d", inbound.Quantity))
				}
			}
			if site.view.AllocatedIncoming > 0 && len(site.view.Inbound) == 0 {
				addSiteCondition(fmt.Sprintf("Future delivery %d", site.view.AllocatedIncoming))
			}
			if len(siteConditions) == 0 && len(site.view.Transfers) == 0 &&
				site.view.Requested > 0 && site.view.Remaining == 0 {
				addSiteCondition("Ready")
			}
			// site.view.Conditions keeps site-wide chips for row building; the
			// aggregate Status also names each route's own supply kind and amount.
			site.view.Conditions = siteConditions
			conditions := make([]string, 0, len(siteConditions)+len(site.view.Transfers))
			seenAll := map[string]bool{}
			for _, condition := range siteConditions {
				preparationAddCondition(&conditions, seenAll, condition)
			}
			for _, transfer := range site.view.Transfers {
				for _, condition := range preparationTransferConditions(transfer) {
					preparationAddCondition(&conditions, seenAll, condition)
				}
			}
			site.view.Status = strings.Join(conditions, " · ")

			sites = append(sites, site.view)
			item.view.Requested += site.view.Requested
			item.view.AllocatedHangar += site.view.AllocatedHangar
			item.view.AllocatedIncoming += site.view.AllocatedIncoming
			item.view.ToBuy += site.view.ToBuy
			item.view.ToMake += site.view.ToMake
			for _, condition := range conditions {
				if !item.conditions[condition] {
					item.conditions[condition] = true
					item.conditionSeq = append(item.conditionSeq, condition)
				}
			}
		}
		sort.SliceStable(sites, func(i, j int) bool {
			if sites[i].SiteName != sites[j].SiteName {
				return sites[i].SiteName < sites[j].SiteName
			}
			return sites[i].Consumer < sites[j].Consumer
		})
		item.view.Sites = sites
		preparationSortJobs(item.view.EarlierJobs)
		item.view.Conditions = item.conditionSeq
		item.view.Status = strings.Join(item.conditionSeq, " · ")
		item.view.HasShortage = item.view.ToBuy > 0 || item.view.ToMake > 0
		item.view.HasTransfer = item.view.TransferQuantity > 0
		for _, site := range sites {
			if site.Unknown {
				item.view.HasUnknown = true
				break
			}
			for _, condition := range site.Conditions {
				if strings.Contains(strings.ToLower(condition), "location unknown") {
					item.view.HasUnknown = true
					break
				}
			}
			if item.view.HasUnknown {
				break
			}
		}
		items[typeID] = item
	}

	out := make([]preparationItemView, 0, len(itemOrder))
	for _, typeID := range itemOrder {
		out = append(out, items[typeID].view)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].TypeID < out[j].TypeID
	})
	return out
}

// preparationRowSearchText is the filter text for one preparation row. It
// carries every visible and tooltip value so a filter can match a location,
// inbound ETA or conversion as well as the item and destination.
func preparationRowSearchText(row preparationRowView) string {
	parts := []string{row.Name, row.SiteName, row.Consumer, row.Status, row.Conversion}
	for _, location := range row.StockElsewhereAt {
		parts = append(parts, location.Location, strconv.FormatInt(location.Quantity, 10))
	}
	for _, inbound := range row.Inbound {
		parts = append(parts, strconv.FormatInt(inbound.Quantity, 10), inbound.Source, inbound.Reason,
			inbound.Status, inbound.Timing, inbound.Conversion, inbound.Detail)
	}
	if row.HasTransfer {
		transfer := row.Transfer
		parts = append(parts, strconv.FormatInt(transfer.Quantity, 10), transfer.From, transfer.To,
			transfer.Status, transfer.Timing, transfer.Conversion, transfer.Detail)
		parts = append(parts, transfer.Consumers...)
	}
	parts = append(parts, row.Conditions...)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, " ")
}

func preparationTransferCondition(quantity int64) string {
	return fmt.Sprintf("Transfer %d", quantity)
}

// preparationTransferConditions names only the supply kinds actually on this
// route: stored hangar stock is a Transfer, pending production output that
// still needs shipping is a Future shipment. A route that mixes both shows both
// of its own amounts instead of repeating the grouped total or another route's
// site-level chip.
func preparationTransferConditions(transfer preparationTransferView) []string {
	var conditions []string
	if transfer.HangarQuantity > 0 {
		conditions = append(conditions, preparationTransferCondition(transfer.HangarQuantity))
	}
	if transfer.ProductionQuantity > 0 {
		conditions = append(conditions, fmt.Sprintf("Future shipment %d", transfer.ProductionQuantity))
	}
	if len(conditions) == 0 && transfer.Quantity > 0 {
		conditions = append(conditions, preparationTransferCondition(transfer.Quantity))
	}
	return conditions
}

func preparationIsTransferCondition(condition string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(condition)), "transfer")
}

// ConditionTone maps a Preparation status condition to its semantic chip
// tone. The meaning is read from the server-built condition text so rows
// built directly in tests and live views share the same classes.
func (r preparationRowView) ConditionTone(condition string) string {
	text := strings.ToLower(strings.TrimSpace(condition))
	switch {
	case text == "ready":
		return "is-ready"
	case strings.HasPrefix(text, "shortage"):
		return "is-shortage"
	case preparationIsTransferCondition(condition):
		return "is-transfer"
	case strings.HasPrefix(text, "future "):
		return "is-inbound"
	case strings.Contains(text, "location unknown"):
		return "is-unknown"
	default:
		return "is-neutral"
	}
}

// preparationRowViews flattens the item -> consuming-site model into the
// single Preparation table. Each physical transfer route is its own row.
// The first route row for a site owns the site-level demand, stock, buy/make
// and non-transfer status figures; later source rows reuse the same sort keys
// and show only their own transfer chip, so multi-source destinations sort
// independently without repeating an inflated need or grouping quantities.
func preparationRowViews(items []preparationItemView) []preparationRowView {
	var rows []preparationRowView
	for _, item := range items {
		for _, site := range item.Sites {
			inboundTotal := int64(0)
			for _, inbound := range site.Inbound {
				inboundTotal += inbound.Quantity
			}
			if inboundTotal == 0 && site.AllocatedIncoming > 0 {
				inboundTotal = site.AllocatedIncoming
			}
			base := preparationRowView{
				TypeID: item.TypeID, Name: item.Name,
				SiteName: site.SiteName, Consumer: site.Consumer, Conversion: site.Conversion,
				Requested: site.Requested, StockHere: site.StockHere, StockElsewhere: site.StockElsewhere,
				InboundTotal: inboundTotal, Combined: site.StockElsewhere + inboundTotal,
				AllocatedIncoming: site.AllocatedIncoming, ToBuy: site.ToBuy, ToMake: site.ToMake,
				StockElsewhereAt: site.StockElsewhereAt, Inbound: site.Inbound,
				Conditions: site.Conditions, Status: site.Status, Unknown: site.Unknown,
				SortRequested: site.Requested, SortStockHere: site.StockHere,
				SortCombined: site.StockElsewhere + inboundTotal,
				SortToBuy:    site.ToBuy, SortToMake: site.ToMake, SortStatus: site.Status,
			}
			transfers := site.Transfers
			sort.SliceStable(transfers, func(i, j int) bool {
				fromI, fromJ := strings.ToLower(strings.TrimSpace(transfers[i].From)), strings.ToLower(strings.TrimSpace(transfers[j].From))
				if fromI != fromJ {
					return fromI < fromJ
				}
				toI, toJ := strings.ToLower(strings.TrimSpace(transfers[i].To)), strings.ToLower(strings.TrimSpace(transfers[j].To))
				if toI != toJ {
					return toI < toJ
				}
				if transfers[i].From != transfers[j].From {
					return transfers[i].From < transfers[j].From
				}
				if transfers[i].To != transfers[j].To {
					return transfers[i].To < transfers[j].To
				}
				return transfers[i].TypeID < transfers[j].TypeID
			})
			if len(transfers) == 0 {
				row := base
				row.Primary = true
				row.Search = preparationRowSearchText(row)
				rows = append(rows, row)
				continue
			}
			for index, transfer := range transfers {
				row := base
				row.Primary = index == 0
				row.HasTransfer = true
				row.Transfer = transfer
				// Each source route carries only its own supply-kind chips; site-wide
				// conditions stay on the primary row so multi-source quantities
				// are never grouped onto one line.
				ownConditions := preparationTransferConditions(transfer)
				row.Conditions = make([]string, 0, len(site.Conditions)+len(ownConditions))
				seenConditions := map[string]bool{}
				if row.Primary {
					for _, condition := range site.Conditions {
						preparationAddCondition(&row.Conditions, seenConditions, condition)
					}
				}
				for _, condition := range ownConditions {
					preparationAddCondition(&row.Conditions, seenConditions, condition)
				}
				row.Status = strings.Join(row.Conditions, " · ")
				// Every route keeps the site-wide filter terms (and its own
				// supply-kind chips) before continuation rows trim display fields.
				searchRow := row
				searchRow.Conditions = append(append([]string(nil), site.Conditions...), ownConditions...)
				row.Search = preparationRowSearchText(searchRow)
				if !row.Primary {
					// Continuation route rows keep only their own physical route,
					// identifying item/site and transfer chip; site demand, stock
					// and site-wide conditions stay on the primary row once.
					row.Requested, row.StockHere, row.StockElsewhere, row.InboundTotal = 0, 0, 0, 0
					row.Combined, row.AllocatedIncoming, row.ToBuy, row.ToMake = 0, 0, 0, 0
					row.StockElsewhereAt, row.Inbound = nil, nil
				}
				rows = append(rows, row)
			}
		}
	}
	return rows
}
