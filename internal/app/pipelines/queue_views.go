package pipelines

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"evesynapse/internal/pipeline"
)

type preparationView struct {
	Items []preparationItemView
	Rows  []preparationRowView
}

func requestedPlanGroup(r *http.Request) string {
	raw := strings.TrimSpace(r.URL.Query().Get("group"))
	if r.PostForm != nil {
		if value := strings.TrimSpace(r.PostForm.Get("group_mode")); value != "" {
			raw = value
		}
	}
	if raw == "merged" {
		return "merged"
	}
	return "grouped"
}

func requestedPlanSort(r *http.Request) string {
	raw := strings.TrimSpace(r.URL.Query().Get("sort"))
	if r.PostForm != nil {
		if value := strings.TrimSpace(r.PostForm.Get("plan_sort")); value != "" {
			raw = value
		}
	}
	switch raw {
	case "actionable", "blocked", "running", "finished":
		return raw
	default:
		return ""
	}
}

func layoutStepMap(layout pipeline.Layout) map[string]pipeline.Step {
	out := make(map[string]pipeline.Step, len(layout.Steps))
	for _, step := range layout.Steps {
		out[step.Key] = step
	}
	if len(layout.Steps) == 0 {
		for _, line := range layout.Lines {
			step, ok := out[line.StepKey]
			if !ok {
				step = pipeline.Step{Key: line.StepKey, ProductID: line.ProductID, Root: line.TargetID > 0}
			}
			step.Runs += line.Runs
			step.Output += line.Output
			step.Seconds += line.Seconds
			out[line.StepKey] = step
		}
	}
	return out
}

func layoutLinesByStep(layout pipeline.Layout) map[string][]pipeline.GrossLine {
	out := map[string][]pipeline.GrossLine{}
	for _, line := range layout.Lines {
		out[line.StepKey] = append(out[line.StepKey], line)
	}
	return out
}

func layoutEdgesByConsumer(layout pipeline.Layout) map[string][]pipeline.Edge {
	out := map[string][]pipeline.Edge{}
	for _, edge := range layout.Edges {
		out[edge.ConsumerKey] = append(out[edge.ConsumerKey], edge)
	}
	return out
}

func stepDisplayName(names map[int64]string, step pipeline.Step) string {
	return displayName(names, step.ProductID)
}

func inputDestinationName(step pipeline.Step, stepSites map[string]string) string {
	if step.Kind == "planetary" {
		return ""
	}
	if name := strings.TrimSpace(stepSites[step.Key]); name != "" {
		return name
	}
	return "location unknown"
}

// queueProductStock reads available selected supply for one logical product
// from the projection's pool balances before this job's own reservations:
// InitialQuantity-PriorUsed, grouped by physical location and kind. Pools are
// included even when this job needs none of them (including Build new jobs),
// and unknown/synthetic locations stay visible as "location unknown".
func queueProductStock(balances []pipeline.QueuePoolBalance, productID int64, locations map[int64]string) stockView {
	view := stockView{Known: true}
	if productID <= 0 {
		return view
	}
	type poolKey struct {
		locationID int64
		kind       pipeline.SupplyKind
	}
	byKey := map[poolKey]int64{}
	var keys []poolKey
	for _, balance := range balances {
		if balance.TypeID != productID || (balance.Kind != pipeline.Hangar && balance.Kind != pipeline.Production) {
			continue
		}
		available := balance.InitialQuantity - balance.PriorUsed
		if available <= 0 {
			continue
		}
		key := poolKey{locationID: balance.LocationID, kind: balance.Kind}
		if _, exists := byKey[key]; !exists {
			keys = append(keys, key)
		}
		byKey[key] += available
	}
	sort.SliceStable(keys, func(i, j int) bool {
		li := locationLabel(keys[i].locationID, locations)
		lj := locationLabel(keys[j].locationID, locations)
		if li != lj {
			return li < lj
		}
		if keys[i].locationID != keys[j].locationID {
			return keys[i].locationID < keys[j].locationID
		}
		return keys[i].kind < keys[j].kind
	})
	for _, key := range keys {
		row := stockLocationView{Location: locationLabel(key.locationID, locations), Quantity: byKey[key]}
		if key.kind == pipeline.Hangar {
			view.OnHand += row.Quantity
			view.OnHandLocations = append(view.OnHandLocations, row)
		} else {
			view.Incoming += row.Quantity
			view.IncomingLocations = append(view.IncomingLocations, row)
		}
	}
	return view
}

// applyQueuePlanData overlays actual queue-projection quantities, eligibility
// and reservations onto gross logical step rows. It never invents allocations
// from the raw supply pool: without a projection the gross rows stay gross.
func applyQueuePlanData(lines []lineView, projection *pipeline.JobProjection,
	names map[int64]string, locations map[int64]string) {
	if len(lines) == 0 || projection == nil {
		return
	}
	gross := projection.Gross
	live := projection.Live
	grossSteps := layoutStepMap(gross)
	liveSteps := layoutStepMap(live)
	grossLines := layoutLinesByStep(gross)
	liveLines := layoutLinesByStep(live)
	grossEdges := layoutEdgesByConsumer(gross)
	liveEdges := layoutEdgesByConsumer(live)

	stepSites := map[string]string{}
	for _, step := range gross.Steps {
		if step.Kind == "planetary" {
			continue
		}
		if strings.TrimSpace(step.Site.Name) != "" {
			stepSites[step.Key] = step.Site.Name
		} else if step.Site.ID > 0 {
			stepSites[step.Key] = locationLabel(step.Site.ID, locations)
		}
	}
	stepNameByKey := map[string]string{}
	for _, step := range gross.Steps {
		stepNameByKey[step.Key] = stepDisplayName(names, step)
	}

	for i := range lines {
		line := &lines[i]
		// Stock follows the logical product, not the raw display identity an
		// unrefined route shows, so converted normal-product pools stay exact.
		line.Stock = queueProductStock(projection.PoolBalances, line.ProductID, locations)
		line.PlanTone = "neutral"
		line.PlanToneText = "Stock or readiness unknown"
		step := grossSteps[line.StepKey]
		if step.Key == "" {
			step = pipeline.Step{Key: line.StepKey, ProductID: line.ProductID, Runs: line.Runs, Output: line.Output, Seconds: line.Seconds}
		}
		stepName := stepDisplayName(names, step)
		line.Need = step.Need
		sp, ok := projection.Steps[line.StepKey]
		if !ok {
			continue
		}
		// Total gross product units needed in the plan, in normal-product
		// units: Gross.Requested and Step.Need are the demand figures; output,
		// batch excess and runs are different quantities and never substitute.
		if sp.Gross.Requested > 0 {
			line.Need = sp.Gross.Requested
		}
		line.StartableRuns = sp.StartableRuns
		line.CanStartSplit = sp.CanStartSplit
		line.CanStartAll = sp.CanStartAll
		line.ResidualRuns = sp.Live.Runs
		line.ResidualOutput = sp.Live.Output
		// The Plan Time cell shows the longest single remaining live line,
		// never the gross aggregate or the sum across parallel lines.
		// Live layout lines carry each physical line's own remaining runs.
		line.ResidualSeconds = 0
		if sp.Live.Runs > 0 {
			for _, liveLine := range liveLines[line.StepKey] {
				if liveLine.Seconds > line.ResidualSeconds {
					line.ResidualSeconds = liveLine.Seconds
				}
			}
			if len(liveLines[line.StepKey]) == 0 {
				if liveStep, exists := liveSteps[line.StepKey]; exists {
					line.ResidualSeconds = liveStep.Seconds
				}
			}
		}
		line.Covered = sp.Live.Runs <= 0
		line.Shortened = !line.Covered && (sp.Live.Runs < sp.Gross.Runs || sp.Live.Output < sp.Gross.Output)
		line.ResidualSplit = residualSplitFor(line, step, sp, liveSteps, grossLines, liveLines)
		line.StockCovered = sp.StockOnlyCovered
		line.FinishEligible = sp.FinishEligible
		line.FinishReason = sp.FinishReason
		line.SupplyFacts = true
		line.Requested = sp.Live.Requested
		line.AllocatedHangar = sp.Live.AllocatedHangar
		line.AllocatedIncoming = sp.Live.AllocatedIncoming
		line.Remaining = sp.Live.Remaining
		line.BatchExcess = sp.Live.BatchExcess
		line.LeftInPool = sp.Live.LeftInPool

		inputAllocated := map[string]int64{}
		for _, reservation := range projection.Reservations {
			if reservation.ConsumerKey != line.StepKey || reservation.TypeID <= 0 {
				continue
			}
			if reservation.StepKey == line.StepKey && reservation.TypeID == step.ProductID {
				continue // the step's own output commitment
			}
			key := fmt.Sprintf("%d|%s", reservation.TypeID, reservation.StepKey)
			inputAllocated[key] += reservation.Quantity
		}
		liveByKey := map[string]int64{}
		for _, edge := range liveEdges[line.StepKey] {
			key := fmt.Sprintf("%d|%s|%d", edge.ProductID, edge.ProducerKey, edge.DestinationID)
			liveByKey[key] += edge.Quantity
		}

		blockers := []string{}
		seenBlocker := map[string]bool{}
		addBlocker := func(text string) {
			text = strings.TrimSpace(text)
			if text == "" || seenBlocker[text] {
				return
			}
			seenBlocker[text] = true
			blockers = append(blockers, text)
		}
		var inputs []inputView
		destination := inputDestinationName(step, stepSites)
		for _, edge := range grossEdges[line.StepKey] {
			if edge.Science {
				continue
			}
			key := fmt.Sprintf("%d|%s|%d", edge.ProductID, edge.ProducerKey, edge.DestinationID)
			liveQty := liveByKey[key]
			remaining := liveQty - inputAllocated[fmt.Sprintf("%d|%s", edge.ProductID, edge.ProducerKey)]
			if remaining < 0 {
				remaining = 0
			}
			producerIndex := -1
			producerName := ""
			for j, grossStep := range gross.Steps {
				if grossStep.Key == edge.ProducerKey {
					producerIndex = j
					producerName = stepDisplayName(names, grossStep)
					break
				}
			}
			blocker := ""
			if edge.ProducerKey != "" {
				if remaining > 0 {
					if pinfo, exists := projection.Steps[edge.ProducerKey]; exists && pinfo.Live.Runs > 0 {
						blocker = fmt.Sprintf("waiting for %s (%d left)", producerName, pinfo.Live.Runs)
					} else if exists {
						blocker = fmt.Sprintf("waiting for %s", producerName)
					} else {
						blocker = "waiting for " + producerName
					}
				}
			} else if remaining > 0 {
				blocker = fmt.Sprintf("buy %d", remaining)
			}
			inputs = append(inputs, inputView{
				Name: displayName(names, edge.ProductID), ProducerKey: edge.ProducerKey,
				ProductID: edge.ProductID, Quantity: edge.Quantity,
				DestinationID: edge.DestinationID, DestinationName: destination,
				ProducerIndex: producerIndex, LiveQuantity: remaining, LiveKnown: true, Blocker: blocker,
			})
			if blocker != "" {
				addBlocker(fmt.Sprintf("%s: %s", displayName(names, edge.ProductID), blocker))
			}
		}

		line.Inputs = inputs
		if len(inputs) > 0 {
			line.NeededAt = destination
		}
		line.Blockers = blockers

		var provenance []provenanceView
		var jobs []jobEvidenceView
		seenJob := map[int64]bool{}
		provIndex := map[string]int{}
		addProvenance := func(prov provenanceView) {
			key := fmt.Sprintf("%s|%d|%s|%s|%s", prov.Kind, prov.TypeID, prov.Source, prov.Consumer, prov.Destination)
			if index, exists := provIndex[key]; exists {
				provenance[index].Quantity += prov.Quantity
				if prov.Transfer {
					provenance[index].Transfer = true
				}
				if prov.PriorJobID > provenance[index].PriorJobID {
					provenance[index].PriorJobID = prov.PriorJobID
				}
				provenance[index].JobList = mergeJobEvidence(provenance[index].JobList, prov.JobList)
				if laterTiming(prov.Timing, provenance[index].Timing) {
					provenance[index].Timing = prov.Timing
				}
			} else {
				provIndex[key] = len(provenance)
				provenance = append(provenance, prov)
			}
			for _, job := range prov.JobList {
				if job.JobID <= 0 || seenJob[job.JobID] {
					continue
				}
				seenJob[job.JobID] = true
				jobs = append(jobs, job)
			}
		}
		for _, reservation := range projection.Reservations {
			if reservation.StepKey != line.StepKey && reservation.ConsumerKey != line.StepKey {
				continue
			}
			consumerLabel := stepName
			if reservation.ConsumerKey == line.StepKey && reservation.TypeID != step.ProductID {
				consumerLabel = stepName + " input"
			} else if reservation.ConsumerKey != "" && reservation.ConsumerKey != line.StepKey {
				if name := stepNameByKey[reservation.ConsumerKey]; name != "" {
					consumerLabel = name
				}
			}
			prov := provenanceFromReservation(reservation, consumerLabel, names, locations)
			addProvenance(prov)
		}
		line.Provenance = provenance
		line.Jobs = jobs
		if line.Covered {
			line.coverageText = planCoverageDescription(sp)
		}
		line.setProgressStyle()
	}
}

type progressVariant struct{ State, Tone, Text string }

// ProgressVariants lets the browser apply a committed manual status without
// reloading the plan or reimplementing the stock and readiness rules in JS.
func (line lineView) ProgressVariants() map[string]progressVariant {
	variants := make(map[string]progressVariant, 3)
	for _, status := range []string{"not_started", "started", "finished"} {
		line.Status = status
		line.setProgressStyle()
		variants[status] = progressVariant{line.State, line.PlanTone, line.PlanToneText}
	}
	return variants
}

func (line *lineView) setProgressStyle() {
	switch {
	case line.Status == "finished":
		line.State = "finished"
	case line.Status == "started":
		line.State = "running"
	case line.Covered:
		line.State = "covered"
	case line.CanStartAll || line.CanStartSplit:
		line.State = "actionable"
	default:
		line.State = "blocked"
	}

	// Row coverage uses the same authoritative live remaining Runs as the
	// Runs column: line.Covered means no live runs remain after selected
	// stock, incoming output and covered parents in queue order. This
	// supersedes the old physical hangar-only fits comparison, including
	// the Build new root physical-on-hand preference: a row with live runs
	// remaining must not look green, and a row with zero runs must not be
	// red only because incoming output or a covered parent supplied it.
	// Manual progress still chooses finished/started styling, physical
	// stock coverage (StockCovered) and Finish eligibility
	// (FinishEligible) stay independent, and startability still uses
	// physical hangar stock.
	if line.Stock.Known && line.Need > 0 {
		switch {
		case line.Status == "finished" && line.Covered:
			line.PlanTone, line.PlanToneText = "finished-fits", "Finished · no remaining runs"
		case line.Status == "finished":
			line.PlanTone, line.PlanToneText = "finished-short", "Finished · runs remaining"
		case line.Status == "started" && line.Covered && line.AllocatedIncoming > 0 && line.AllocatedHangar < line.Requested:
			// A started row whose physical stock is short but whose
			// remaining demand is covered by unfinished incoming output
			// stays blue; it only turns green when stock already covers
			// the whole demand.
			line.PlanTone, line.PlanToneText = "started-short", "Started · supply short"
		case line.Covered:
			line.PlanTone, line.PlanToneText = "fits", "Covered · no remaining runs"
		case line.Status == "started":
			line.PlanTone, line.PlanToneText = "started-short", "Started · runs remaining"
		case line.CanStartAll:
			line.PlanTone, line.PlanToneText = "startable-all", "Runs remaining · can start all runs"
		case line.CanStartSplit:
			line.PlanTone, line.PlanToneText = "startable-split", "Runs remaining · at least one full split can start"
		default:
			line.PlanTone, line.PlanToneText = "neutral", "Runs remaining · no complete split"
		}
		if line.Covered {
			if coverage := line.coverageText; coverage != "" {
				line.PlanToneText += " · " + coverage
			}
		}
		// Only partial live demand still needs a parent-reduction note. A
		// fully covered parent (zero live demand) is already named above,
		// and stock-only quantities must not be shown as live demand.
		if liveRequested := line.Requested; liveRequested > 0 && liveRequested < line.Need {
			line.PlanToneText += fmt.Sprintf(" · effective %d of %d needed after covered parents", liveRequested, line.Need)
		}
	}
}

// planCoverageDescription names what removed the live runs without implying
// physical delivery: parent coverage is reported when gross demand has no
// live demand left, while direct allocations distinguish selected on-hand
// stock from unfinished incoming output.
func planCoverageDescription(sp pipeline.StepProjection) string {
	live := sp.Live
	if sp.Gross.Requested > 0 && live.Requested <= 0 {
		return "parent covers demand"
	}
	hangar := live.AllocatedHangar > 0
	incoming := live.AllocatedIncoming > 0
	switch {
	case hangar && incoming:
		return "covered by selected stock and incoming output"
	case incoming:
		return "covered by incoming output"
	case hangar:
		return "covered by selected stock"
	case sp.Gross.Requested > 0 && live.Requested < sp.Gross.Requested:
		return "parents cover part of demand"
	}
	return ""
}

func residualSplitFor(line *lineView, step pipeline.Step, sp pipeline.StepProjection,
	liveSteps map[string]pipeline.Step, grossLines, liveLines map[string][]pipeline.GrossLine) string {
	if sp.Live.Runs <= 0 {
		return "0"
	}
	if sp.Live.Runs == sp.Gross.Runs && sp.Live.Output == sp.Gross.Output && line.Split != "" {
		return line.Split
	}
	capRuns := int64(0)
	if liveStep, ok := liveSteps[line.StepKey]; ok && !liveStep.Root && liveStep.MaxRunsPerLine > 0 {
		capRuns = liveStep.MaxRunsPerLine
	}
	if capRuns <= 0 && len(grossLines[line.StepKey]) > 0 {
		capRuns = grossLines[line.StepKey][0].Runs
	}
	if capRuns <= 0 && len(liveLines[line.StepKey]) > 0 {
		capRuns = liveLines[line.StepKey][0].Runs
	}
	if capRuns <= 0 {
		capRuns = sp.Live.Runs
	}
	return pipeline.SuggestedSplit(sp.Live.Runs, capRuns)
}

func mergeJobEvidence(existing, incoming []jobEvidenceView) []jobEvidenceView {
	seen := make(map[int64]bool, len(existing)+len(incoming))
	out := make([]jobEvidenceView, 0, len(existing)+len(incoming))
	for _, list := range [][]jobEvidenceView{existing, incoming} {
		for _, job := range list {
			if job.JobID <= 0 || seen[job.JobID] {
				continue
			}
			seen[job.JobID] = true
			out = append(out, job)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].JobID < out[j].JobID })
	return out
}

func laterTiming(candidate, current string) bool {
	if candidate == "" {
		return false
	}
	if current == "" {
		return true
	}
	return candidate > current
}

func reservationJobs(r pipeline.QueueReservation) []jobEvidenceView {
	var out []jobEvidenceView
	seen := map[int64]bool{}
	add := func(job jobEvidenceView) {
		if job.JobID <= 0 || seen[job.JobID] {
			return
		}
		seen[job.JobID] = true
		out = append(out, job)
	}
	for _, evidence := range r.Evidence {
		add(jobEvidenceView{JobID: evidence.JobID, InstallerID: evidence.InstallerID, Status: evidence.Status, EndDate: evidence.EndDate})
	}
	for _, source := range r.SourceJobs {
		add(jobEvidenceView{JobID: source.JobID})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].JobID < out[j].JobID })
	return out
}

func reservationLatestETA(r pipeline.QueueReservation) time.Time {
	latest := r.ETA
	for _, evidence := range r.Evidence {
		if evidence.EndDate.After(latest) {
			latest = evidence.EndDate
		}
	}
	return latest
}

func reservationStatuses(jobs []jobEvidenceView) string {
	seen := map[string]bool{}
	var statuses []string
	for _, job := range jobs {
		status := strings.TrimSpace(job.Status)
		if status == "" || seen[status] {
			continue
		}
		seen[status] = true
		statuses = append(statuses, status)
	}
	return strings.Join(statuses, ", ")
}

func reservationDestinationLabel(r pipeline.QueueReservation, locations map[int64]string) string {
	if r.LocationUnknown {
		return "location unknown"
	}
	if name := locationLabel(r.DestinationLocationID, locations); name != "location unknown" {
		return name
	}
	if name := locationLabel(r.DestinationSiteID, locations); name != "location unknown" {
		return name
	}
	return "location unknown"
}

func reservationSourceLocationLabel(r pipeline.QueueReservation, locations map[int64]string) string {
	if name := locationLabel(r.SourceLocationID, locations); name != "location unknown" {
		return name
	}
	if name := locationLabel(r.SourceSiteID, locations); name != "location unknown" {
		return name
	}
	return "location unknown"
}

func reservationOwnerLabel(r pipeline.QueueReservation) string {
	owner := strings.TrimSpace(r.OwnerKind)
	if owner == "character" {
		owner = "pilot"
	} else if owner == "corporation" {
		owner = "corp"
	}
	if owner != "" && r.OwnerID > 0 {
		return fmt.Sprintf("%s %d", owner, r.OwnerID)
	}
	return ""
}

func reservationSourceLabel(r pipeline.QueueReservation, locations map[int64]string) string {
	parts := []string{}
	if owner := reservationOwnerLabel(r); owner != "" {
		parts = append(parts, owner)
	}
	if site := reservationSourceLocationLabel(r, locations); site != "" {
		parts = append(parts, site)
	}
	if r.HangarID > 0 {
		parts = append(parts, fmt.Sprintf("hangar %d", r.HangarID))
	}
	if r.DivisionID > 0 {
		parts = append(parts, fmt.Sprintf("division %d", r.DivisionID))
	}
	if len(parts) == 0 {
		return "selected hangar"
	}
	return strings.Join(parts, " · ")
}

func provenanceFromReservation(r pipeline.QueueReservation, consumer string, names map[int64]string, locations map[int64]string) provenanceView {
	prov := provenanceView{
		TypeID: r.TypeID, TypeName: displayName(names, r.TypeID), Quantity: r.Quantity,
		Consumer: consumer, Transfer: r.NeedsShipping, LocationUnknown: r.LocationUnknown,
		PriorJobID: r.PriorJobID,
	}
	if r.LocationUnknown {
		prov.Destination = "location unknown"
	} else {
		prov.Destination = reservationDestinationLabel(r, locations)
	}
	prov.JobList = reservationJobs(r)
	latest := reservationLatestETA(r)
	if !latest.IsZero() {
		prov.Timing = latest.UTC().Format("2006-01-02 15:04 UTC")
	}
	if len(prov.JobList) > 0 {
		prov.JobID = prov.JobList[0].JobID
		prov.InstallerID = prov.JobList[0].InstallerID
	}
	if r.SourceKind == pipeline.Hangar {
		prov.Kind = "Stock"
		prov.Source = reservationSourceLabel(r, locations)
		if r.Converted {
			prov.Source += " · processed"
		}
		prov.JobList = nil
		return prov
	}
	prov.Incoming = true
	prov.Kind = "Incoming"
	prov.Source = reservationSourceLocationLabel(r, locations)
	if r.LocationUnknown {
		prov.Source = "location unknown"
	}
	prov.Status = reservationStatuses(prov.JobList)
	return prov
}

// residualBuyLayout removes actual bought-leaf allocations from the live buy
// edges so Purchase shows the residual quantity to buy.
func residualBuyLayout(projection *pipeline.JobProjection, live pipeline.Layout) pipeline.Layout {
	if projection == nil || len(projection.Bought) == 0 {
		return live
	}
	allocated := map[int64]int64{}
	for _, bought := range projection.Bought {
		if bought.TypeID > 0 && bought.Allocated > 0 {
			allocated[bought.TypeID] += bought.Allocated
		}
	}
	out := live
	out.Edges = make([]pipeline.Edge, 0, len(live.Edges))
	for _, edge := range live.Edges {
		if edge.ProducerKey != "" || edge.Quantity <= 0 {
			out.Edges = append(out.Edges, edge)
			continue
		}
		remaining := allocated[edge.ProductID]
		if remaining <= 0 {
			out.Edges = append(out.Edges, edge)
			continue
		}
		qty := edge.Quantity - remaining
		if qty < 0 {
			allocated[edge.ProductID] = -qty
			qty = 0
		} else {
			allocated[edge.ProductID] = 0
		}
		if qty > 0 {
			edge.Quantity = qty
			out.Edges = append(out.Edges, edge)
		}
	}
	return out
}

func locationLabel(locationID int64, locations map[int64]string) string {
	if locationID <= 0 || locationID >= 8_000_000_000_000_000_000 {
		return "location unknown"
	}
	if name := strings.TrimSpace(locations[locationID]); name != "" {
		return name
	}
	// A real physical ID is still useful provenance when its stored name has
	// not been cached, while synthetic/zero IDs remain true unknowns.
	return fmt.Sprintf("Location #%d", locationID)
}

func applyQueueStepData(steps []stepView, lines []lineView) {
	byKey := make(map[string]lineView, len(lines))
	for _, line := range lines {
		byKey[line.StepKey] = line
	}
	for i := range steps {
		line, ok := byKey[steps[i].Key]
		if !ok {
			continue
		}
		steps[i].LiveRuns = line.ResidualRuns
		steps[i].LiveOutput = line.ResidualOutput
		steps[i].ResidualSplit = line.ResidualSplit
		steps[i].Shortened = line.Shortened
		steps[i].Covered = line.Covered
		steps[i].StockCovered = line.StockCovered
		steps[i].FinishEligible = line.FinishEligible
		steps[i].FinishReason = line.FinishReason
		steps[i].SupplyFacts = line.SupplyFacts
		steps[i].Requested = line.Requested
		steps[i].AllocatedHangar = line.AllocatedHangar
		steps[i].AllocatedIncoming = line.AllocatedIncoming
		steps[i].Remaining = line.Remaining
		steps[i].BatchExcess = line.BatchExcess
		steps[i].LeftInPool = line.LeftInPool
		steps[i].State = line.State
		steps[i].Blockers = append([]string(nil), line.Blockers...)
		steps[i].Provenance = append([]provenanceView(nil), line.Provenance...)
		steps[i].Jobs = append([]jobEvidenceView(nil), line.Jobs...)
		liveInputs := make(map[string]inputView, len(line.Inputs))
		for _, input := range line.Inputs {
			liveInputs[fmt.Sprintf("%d|%s", input.ProductID, input.ProducerKey)] = input
		}
		for j := range steps[i].Inputs {
			key := fmt.Sprintf("%d|%s", steps[i].Inputs[j].ProductID, steps[i].Inputs[j].ProducerKey)
			if input, ok := liveInputs[key]; ok {
				steps[i].Inputs[j].LiveQuantity = input.LiveQuantity
				steps[i].Inputs[j].LiveKnown = input.LiveKnown
				steps[i].Inputs[j].Blocker = input.Blocker
				steps[i].Inputs[j].DestinationName = input.DestinationName
			}
		}
	}
}

func applyQueuePlanRows(rows []planRow, projection *pipeline.JobProjection) {
	if projection == nil || len(rows) == 0 {
		return
	}
	type totals struct{ grossRuns, liveRuns, liveOutput, stockRuns int64 }
	byProduct := map[int64]*totals{}
	for _, sp := range projection.Steps {
		if sp.ProductID <= 0 {
			continue
		}
		t := byProduct[sp.ProductID]
		if t == nil {
			t = &totals{}
			byProduct[sp.ProductID] = t
		}
		t.grossRuns += sp.Gross.Runs
		t.liveRuns += sp.Live.Runs
		t.liveOutput += sp.Live.Output
		t.stockRuns += sp.StockOnly.Runs
	}
	bought := map[int64]pipeline.BoughtQuantities{}
	for _, item := range projection.Bought {
		bought[item.TypeID] = item
	}
	for i := range rows {
		row := &rows[i]
		if t, ok := byProduct[row.TypeID]; ok {
			row.LiveKnown = true
			row.LiveRuns = t.liveRuns
			row.LiveProduced = t.liveOutput
			row.Covered = t.grossRuns > 0 && t.liveRuns == 0
			row.StockCovered = t.grossRuns > 0 && t.stockRuns == 0
			continue
		}
		if item, ok := bought[row.TypeID]; ok {
			row.LiveKnown = true
			row.Covered = item.Requested > 0 && item.Remaining == 0
			row.StockCovered = item.Requested > 0 && item.Remaining == 0 &&
				item.AllocatedHangar >= item.Requested && item.AllocatedIncoming == 0
		}
	}
}

func arrangeLineGroups(groups []lineGroup, groupMode, sortMode string) []lineGroup {
	if len(groups) == 0 {
		return nil
	}
	out := make([]lineGroup, 0, len(groups))
	if groupMode == "merged" {
		merged := lineGroup{Key: "all", Label: "All steps"}
		for _, group := range groups {
			merged.Lines = append(merged.Lines, group.Lines...)
		}
		out = append(out, merged)
	} else {
		out = append(out, groups...)
	}
	for gi := range out {
		group := &out[gi]
		if sortMode != "" {
			sort.SliceStable(group.Lines, func(i, j int) bool {
				return queueStateRank(group.Lines[i].State, sortMode) < queueStateRank(group.Lines[j].State, sortMode)
			})
		}
		finishable := 0
		counts := map[string]int{}
		for _, line := range group.Lines {
			counts[line.State]++
			if line.FinishEligible && line.Status != "finished" {
				finishable++
			}
		}
		group.Finishable = finishable
		var parts []string
		for _, state := range []string{"actionable", "blocked", "running", "covered", "finished"} {
			if counts[state] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", counts[state], state))
			}
		}
		group.Summary = strings.Join(parts, " · ")
	}
	return out
}

func queueStateRank(state, sortMode string) int {
	if state == sortMode {
		return 0
	}
	switch state {
	case "actionable":
		return 1
	case "blocked":
		return 2
	case "running":
		return 3
	case "covered":
		return 4
	case "finished":
		return 5
	default:
		return 6
	}
}

// buildPreparationView summarizes the actual projected reservations and live
// demand as items broken down by consuming site. Unallocated supply is never
// presented as assigned.
func buildPreparationView(steps []stepView, projection *pipeline.JobProjection,
	names map[int64]string, locations map[int64]string, jobNames ...map[int64]string) preparationView {
	var view preparationView
	if projection == nil {
		return view
	}
	var earlierJobNames map[int64]string
	if len(jobNames) > 0 {
		earlierJobNames = jobNames[0]
	}
	view.Items = buildPreparationItems(steps, projection, names, locations, earlierJobNames)
	view.Rows = preparationRowViews(view.Items)
	return view
}
