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
	Transfers  []preparationRow
	Future     []preparationRow
	Unresolved []preparationRow
}

type preparationRow struct {
	TypeID, Quantity       int64
	Name                   string
	From, To, Consumer     string
	Detail                 string
	JobID, InstallerID     int64
	Status, Timing, Reason string
	Unknown, Transfer      bool
	Jobs                   []jobEvidenceView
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
		step := grossSteps[line.StepKey]
		if step.Key == "" {
			step = pipeline.Step{Key: line.StepKey, ProductID: line.ProductID, Runs: line.Runs, Output: line.Output, Seconds: line.Seconds}
		}
		stepName := stepDisplayName(names, step)
		sp, ok := projection.Steps[line.StepKey]
		if !ok {
			continue
		}
		line.ResidualRuns = sp.Live.Runs
		line.ResidualOutput = sp.Live.Output
		if liveStep, exists := liveSteps[line.StepKey]; exists && sp.Live.Runs > 0 {
			line.ResidualSeconds = liveStep.Seconds
		} else {
			line.ResidualSeconds = 0
		}
		line.Covered = sp.Live.Runs <= 0
		line.Shortened = !line.Covered && (sp.Live.Runs < sp.Gross.Runs || sp.Live.Output < sp.Gross.Output)
		line.ResidualSplit = residualSplitFor(line, step, sp, liveSteps, grossLines, liveLines)
		line.StockCovered = sp.StockOnlyCovered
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
			destination := inputDestinationName(step, stepSites)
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
		switch {
		case line.Status == "finished":
			line.State = "finished"
		case line.Status == "started":
			line.State = "running"
		case line.Covered:
			line.State = "covered"
		case len(blockers) > 0:
			line.State = "blocked"
		default:
			line.State = "actionable"
		}
	}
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

func reservationSourceDetail(r pipeline.QueueReservation) string {
	parts := []string{}
	if owner := reservationOwnerLabel(r); owner != "" {
		parts = append(parts, owner)
	}
	if r.HangarID > 0 {
		parts = append(parts, fmt.Sprintf("hangar %d", r.HangarID))
	}
	if r.DivisionID > 0 {
		parts = append(parts, fmt.Sprintf("division %d", r.DivisionID))
	}
	if r.Converted {
		parts = append(parts, "processed")
	}
	if r.PriorJobID > 0 {
		parts = append(parts, fmt.Sprintf("after earlier job #%d", r.PriorJobID))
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
			if line.StockCovered && line.Status != "finished" {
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

type transferAccumulator struct {
	row       preparationRow
	consumers map[string]bool
	details   map[string]bool
}

// buildPreparationView summarizes actual projected reservations: remote stock
// transfers grouped by physical route and type, future incoming deliveries,
// and unresolved locations. Unallocated supply is never presented as assigned.
func buildPreparationView(steps []stepView, projection *pipeline.JobProjection,
	names map[int64]string, locations map[int64]string) preparationView {
	var view preparationView
	if projection == nil {
		return view
	}
	stepNameByKey := map[string]string{}
	for _, step := range steps {
		name := step.Name
		if step.DisplayName != "" {
			name = step.DisplayName
		}
		stepNameByKey[step.Key] = name
	}
	unresolved := map[string]int{}
	transfers := map[string]*transferAccumulator{}
	var transferKeys []string

	for _, r := range projection.Reservations {
		name := displayName(names, r.TypeID)
		consumer := stepNameByKey[r.ConsumerKey]
		if consumer == "" {
			consumer = stepNameByKey[r.StepKey]
		}
		destLabel := reservationDestinationLabel(r, locations)
		if r.LocationUnknown || destLabel == "location unknown" {
			key := fmt.Sprintf("%d|%s", r.TypeID, consumer)
			unresolved[key] += int(r.Quantity)
			continue
		}
		if r.SourceKind == pipeline.Hangar {
			if !r.NeedsShipping {
				continue
			}
			sourceID := r.SourceSiteID
			if sourceID <= 0 {
				sourceID = r.SourceLocationID
			}
			destID := r.DestinationLocationID
			if destID <= 0 {
				destID = r.DestinationSiteID
			}
			key := fmt.Sprintf("%d|%d|%d", r.TypeID, sourceID, destID)
			acc := transfers[key]
			if acc == nil {
				acc = &transferAccumulator{
					row: preparationRow{
						TypeID: r.TypeID, Name: name, Transfer: true,
						From: locationLabel(sourceID, locations), To: destLabel, Status: "pending",
					},
					consumers: map[string]bool{},
					details:   map[string]bool{},
				}
				transfers[key] = acc
				transferKeys = append(transferKeys, key)
			}
			acc.row.Quantity += r.Quantity
			if consumer != "" {
				acc.consumers[consumer] = true
			}
			if detail := reservationSourceDetail(r); detail != "" {
				acc.details[detail] = true
			}
			continue
		}
		jobs := reservationJobs(r)
		status := reservationStatuses(jobs)
		timing := ""
		if latest := reservationLatestETA(r); !latest.IsZero() {
			timing = latest.UTC().Format("2006-01-02 15:04 UTC")
		}
		row := preparationRow{
			TypeID: r.TypeID, Quantity: r.Quantity, Name: name, To: destLabel,
			Consumer: consumer, Status: status, Timing: timing, Jobs: jobs,
			Detail: reservationSourceDetail(r),
		}
		if len(jobs) > 0 {
			row.JobID = jobs[0].JobID
			row.InstallerID = jobs[0].InstallerID
		}
		if r.NeedsShipping {
			row.Reason = "future shipment"
		} else if status == "ready" {
			row.Reason = "ready for delivery"
		} else if timing == "" {
			row.Reason = "completion time unknown"
			row.Unknown = true
		}
		view.Future = append(view.Future, row)
	}
	for _, key := range transferKeys {
		acc := transfers[key]
		acc.row.Consumer = joinSortedKeys(acc.consumers)
		acc.row.Detail = strings.Join(sortedKeys(acc.details), "; ")
		view.Transfers = append(view.Transfers, acc.row)
	}
	emittedUnresolved := map[string]bool{}
	for _, r := range projection.Reservations {
		if !r.LocationUnknown && reservationDestinationLabel(r, locations) != "location unknown" {
			continue
		}
		consumer := stepNameByKey[r.ConsumerKey]
		if consumer == "" {
			consumer = stepNameByKey[r.StepKey]
		}
		key := fmt.Sprintf("%d|%s", r.TypeID, consumer)
		if emittedUnresolved[key] {
			continue
		}
		emittedUnresolved[key] = true
		view.Unresolved = append(view.Unresolved, preparationRow{
			TypeID: r.TypeID, Quantity: int64(unresolved[key]), Name: displayName(names, r.TypeID),
			Consumer: consumer, Reason: "location unknown", Unknown: true,
		})
	}
	for _, step := range steps {
		stepName := step.Name
		if step.DisplayName != "" {
			stepName = step.DisplayName
		}
		if step.Site.ID <= 0 && step.Kind != "planetary" && !step.Covered {
			reason := "production site location unknown"
			if step.Site.Name != "" {
				reason = "location unknown for " + step.Site.Name
			}
			view.Unresolved = append(view.Unresolved, preparationRow{
				TypeID: step.ProductID, Quantity: step.LiveOutput, Name: step.Name,
				Consumer: stepName, Reason: reason, Unknown: true,
			})
		}
	}
	sortPreparationRows(view.Transfers)
	sortPreparationRows(view.Future)
	sortPreparationRows(view.Unresolved)
	return view
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func joinSortedKeys(set map[string]bool) string {
	return strings.Join(sortedKeys(set), ", ")
}

func sortPreparationRows(rows []preparationRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		if rows[i].JobID != rows[j].JobID {
			return rows[i].JobID < rows[j].JobID
		}
		if rows[i].From != rows[j].From {
			return rows[i].From < rows[j].From
		}
		return rows[i].Reason < rows[j].Reason
	})
}
