package pipelines

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

type planRow struct {
	TypeID                              int64
	Name                                string
	Final, Intermediate, Runs, Produced int64
	LiveRuns, LiveProduced              int64
	LiveKnown, Covered, StockCovered    bool
	Made                                bool
	HasChoice                           bool
	ChoiceSource                        string
	Options                             []routeOption
	SitePicker                          *sitePicker
}

type routeOption struct {
	pipeline.Route
	Selected bool
}

type progressSummary struct {
	Finished, Total, Started, Percent int
	Unavailable                       bool
}

// stockLocationView is one available selected supply pool grouped by
// physical location for the Plan's stock breakdown. Location is already the
// resolved stored name, or "location unknown" for synthetic/unresolved IDs.
type stockLocationView struct {
	Location string
	Quantity int64
}

// stockView is the selected supply available to this product before this
// job's own reservations: physical on-hand and unfinished ESI incoming
// output, each split by physical location. Known is false only when the
// queue projection itself is unavailable.
type stockView struct {
	Known             bool
	OnHand            int64
	Incoming          int64
	OnHandLocations   []stockLocationView
	IncomingLocations []stockLocationView
}

// efficiencyView is the effective manufacturing ME/TE applied to one
// blueprint step, shown in the Plan product tooltip. Reaction and planetary
// steps have no applicable efficiency and leave it nil.
type efficiencyView struct {
	ME, TE int64
}

// runEditView carries the integer effective values shown in the Plan Runs
// popup and the identity posted back with edit_plan_step. TargetID is zero
// for job-wide intermediate product edits.
type runEditView struct {
	ProductID     int64
	TargetID      int64
	RunsPerLine   int64
	ME            int64
	TE            int64
	CanEfficiency bool
	CanReset      bool
}

type lineView struct {
	pipeline.GrossLine
	Name, Status, Note string
	// DisplayName and DisplayProductID are what the row shows: an unrefined
	// step runs the paired raw formula, so its row carries the raw item's
	// stored SDE name and icon. Name and ProductID stay the logical product
	// for the site picker, the progress marks and the gross figures.
	DisplayName      string
	DisplayProductID int64
	Kind             string
	Split            string
	SiteName         string
	Site             pipeline.Site
	SiteReview       bool
	SitePicker       *sitePicker
	Conversion       *conversionView
	Efficiency       *efficiencyView
	// RunEdit is non-nil when the Plan Runs popup can edit this row's runs per
	// line and, for blueprints, ME/TE.
	RunEdit               *runEditView
	StartedAt, FinishedAt *time.Time
	// Step 9 live queue data. GrossLine values stay the durable gross work;
	// these fields describe what remains after earlier live jobs and supply.
	ResidualRuns, ResidualOutput, ResidualSeconds int64
	ResidualSplit                                 string
	Shortened, Covered, StockCovered              bool
	FinishReason                                  string
	SupplyFacts                                   bool
	Requested, AllocatedHangar, AllocatedIncoming int64
	Remaining, BatchExcess, LeftInPool            int64
	State                                         string
	Inputs                                        []inputView
	// NeededAt is the single destination shared by this step's ingredients,
	// shown once in the product tooltip instead of repeated on every input.
	NeededAt   string
	Blockers   []string
	Provenance []provenanceView
	Jobs       []jobEvidenceView
	Stock      stockView
	// Step 10 Plan row facts and presentation. Need is the total gross
	// product units needed in normal-product units (never output, excess
	// or runs); StartableRuns, CanStartSplit and CanStartAll come from the
	// step projection's physical hangar readiness. PlanTone drives the row
	// background and PlanToneText is its accessible explanation.
	Need          int64
	StartableRuns int64
	CanStartSplit bool
	CanStartAll   bool
	PlanTone      string
	PlanToneText  string
	// RunTooltip explains the gross downstream demand behind the Runs number
	// and its needed quantity. It is display-only, built from gross edges or
	// the final target's gross demand, and never changes runs or tones.
	RunTooltip *runTooltipView
	// PilotPreview drives the Plan Time tooltip: qualified linked pilots,
	// their durations with skills and facility, and remaining slots by
	// activity. Zero fields render the missing-data message.
	PilotPreview pilotPreview
}

type lineGroup struct {
	Key, Label string
	Lines      []lineView
	Summary    string
	Finishable int
}

// Coordinate is the stable group key posted with stock-only group finish.
// Older tests construct lineGroup with only a Label, so the label remains the
// last-resort coordinate instead of inventing an unresolved key.
func (g lineGroup) Coordinate() string {
	if g.Key != "" {
		return g.Key
	}
	return g.Label
}

// Progress is the group's display-only summary using the same weighting as
// the overall job summary: gross seconds of finished logical steps over the
// group's total gross seconds, falling back to finished / total counts when
// no step has a duration. It follows the lines wherever they are arranged,
// including the merged All steps group.
func (g lineGroup) Progress() progressSummary {
	summary := progressSummary{Total: len(g.Lines)}
	var totalSeconds, finishedSeconds float64
	for _, line := range g.Lines {
		totalSeconds += float64(line.Seconds)
		switch line.Status {
		case "started":
			summary.Started++
		case "finished":
			summary.Finished++
			finishedSeconds += float64(line.Seconds)
		}
	}
	if totalSeconds > 0 {
		summary.Percent = roundedPercent(finishedSeconds, totalSeconds)
	} else {
		summary.Percent = roundedPercent(float64(summary.Finished), float64(summary.Total))
	}
	return summary
}

var lineGroupOrder = []struct {
	group pipeline.StepGroup
	label string
}{
	{pipeline.GroupPlanetary, "Planetary"},
	{pipeline.GroupFuel, "Fuel blocks"},
	{pipeline.GroupGas, "Gas"},
	{pipeline.GroupBasicReaction, "Basic reactions"},
	{pipeline.GroupAdvancedReaction, "Advanced reactions"},
	{pipeline.GroupComponents, "Components"},
	{pipeline.GroupManufacturing, "Other manufacturing"},
	{pipeline.GroupFinal, "Final products"},
}

// applySuggestedSplits annotates aggregate step lines with the advisory split
// text. Root steps use the target's actual runs per line; intermediate steps
// use the recipe maximum runs per line.
func applySuggestedSplits(views []lineView, layout pipeline.Layout) {
	stepsByKey := make(map[string]pipeline.Step, len(layout.Steps))
	for _, step := range layout.Steps {
		stepsByKey[step.Key] = step
	}
	physicalRuns := make(map[string][]int64)
	for _, line := range layout.Lines {
		physicalRuns[line.StepKey] = append(physicalRuns[line.StepKey], line.Runs)
	}
	for i := range views {
		step, ok := stepsByKey[views[i].StepKey]
		capRuns := int64(0)
		if ok {
			if step.Root {
				if runs := physicalRuns[views[i].StepKey]; len(runs) > 0 {
					capRuns = runs[0]
				}
			} else {
				capRuns = step.MaxRunsPerLine
			}
		}
		if capRuns <= 0 {
			if runs := physicalRuns[views[i].StepKey]; len(runs) > 0 {
				capRuns = runs[0]
			}
		}
		if capRuns <= 0 {
			capRuns = views[i].Runs
		}
		views[i].Split = pipeline.SuggestedSplit(views[i].Runs, capRuns)
	}
}

// applyLineRunEdits attaches the Runs popup values for each Plan row from the
// same layout Step and stored overrides/targets. Root rows edit their target
// row; shared intermediate rows edit the product-wide job override. Inherited
// invented ME/TE and licensed per-copy runs are shown as effective values so
// an unchanged save leaves them unpinned.
func applyLineRunEdits(lines []lineView, steps []pipeline.Step, targets []pipeline.Target, overrides []pipeline.Override) {
	stepsByKey := make(map[string]pipeline.Step, len(steps))
	for _, step := range steps {
		stepsByKey[step.Key] = step
	}
	targetsByID := make(map[int64]pipeline.Target, len(targets))
	for _, target := range targets {
		targetsByID[target.ID] = target
	}
	overridesByProduct := make(map[int64]pipeline.Override, len(overrides))
	for _, override := range overrides {
		if override.TargetID == 0 {
			overridesByProduct[override.ProductID] = override
		}
	}
	for i := range lines {
		step, ok := stepsByKey[lines[i].StepKey]
		if !ok {
			continue
		}
		edit := &runEditView{
			ProductID:     step.ProductID,
			ME:            step.ME,
			TE:            step.TE,
			CanEfficiency: step.Kind == "blueprint",
		}
		if step.Root {
			target, ok := targetsByID[step.TargetID]
			if !ok || target.ProductID != step.ProductID {
				continue
			}
			edit.TargetID = target.ID
			edit.RunsPerLine = target.RunsPerLine
			edit.CanReset = target.MaterialEfficiency != nil || target.TimeEfficiency != nil
		} else {
			edit.RunsPerLine = step.MaxRunsPerLine
			if edit.RunsPerLine <= 0 || edit.RunsPerLine == math.MaxInt64 {
				edit.RunsPerLine = step.Runs
			}
			if override, ok := overridesByProduct[step.ProductID]; ok {
				edit.CanReset = override.MaterialEfficiency != nil || override.TimeEfficiency != nil ||
					override.MaxRunsPerLine != nil
			}
		}
		lines[i].RunEdit = edit
	}
}

// groupLines is display-only: it takes the engine's existing line order and
// only partitions copies into the fixed group order, omitting empty groups.
func groupLines(lines []lineView, steps []pipeline.Step, groupIDs map[int64]int64) []lineGroup {
	groupsByKey := make(map[string]pipeline.StepGroup, len(steps))
	for _, step := range steps {
		groupsByKey[step.Key] = pipeline.ClassifyStep(step.ProductID, groupIDs[step.ProductID], step.Kind, step.Root)
	}
	buckets := make(map[pipeline.StepGroup][]lineView, len(lineGroupOrder))
	for _, line := range lines {
		group, ok := groupsByKey[line.StepKey]
		if !ok {
			group = pipeline.ClassifyStep(line.ProductID, groupIDs[line.ProductID], line.Kind, line.TargetID > 0)
		}
		buckets[group] = append(buckets[group], line)
	}
	var out []lineGroup
	for _, entry := range lineGroupOrder {
		if grouped := buckets[entry.group]; len(grouped) > 0 {
			out = append(out, lineGroup{Key: string(entry.group), Label: entry.label, Lines: grouped})
		}
	}
	return out
}

// Number is the human-facing line number; the layout's Slot stays zero-based.
func (v lineView) Number() int64 { return v.Slot + 1 }

// obsoleteView keeps every stored progress field available while exposing a
// human-readable label for marks that no longer match a current plan line.
type obsoleteView struct {
	pipeline.Progress
	Label string
}

func signatureProductID(signature string) int64 {
	fields := strings.FieldsFunc(signature, func(r rune) bool {
		return r == ';' || r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	for _, field := range fields {
		if value, ok := strings.CutPrefix(field, "product="); ok {
			if id := positive(value); id > 0 {
				return id
			}
		}
	}
	return 0
}

func stepProductID(stepKey string) int64 {
	rest, ok := strings.CutPrefix(stepKey, "intermediate:")
	if !ok {
		return 0
	}
	product, _, _ := strings.Cut(rest, ":")
	return positive(product)
}

func stepTargetID(stepKey string) int64 {
	rest, ok := strings.CutPrefix(stepKey, "target:")
	if !ok {
		return 0
	}
	return positive(rest)
}

func oneBasedLine(lineKey string) (int64, bool) {
	for _, prefix := range []string{"slot:", "line:"} {
		value, ok := strings.CutPrefix(lineKey, prefix)
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err == nil && n >= 0 && n < math.MaxInt64 {
			return n + 1, true
		}
	}
	return 0, false
}

func obsoleteProductID(mark pipeline.Progress) int64 {
	if id := signatureProductID(mark.Signature); id > 0 {
		return id
	}
	return stepProductID(mark.StepKey)
}

// progressLabel turns an obsolete mark's stable keys into readable text. It
// prefers the signature's product ID, falls back to the logical step key for
// legacy rows, and finally to a generic saved-line label instead of raw keys.
func progressLabel(mark pipeline.Progress, names map[int64]string) string {
	productID := obsoleteProductID(mark)
	product := ""
	if productID > 0 {
		if name := strings.TrimSpace(names[productID]); name != "" {
			product = name
		} else {
			product = fmt.Sprintf("Type #%d", productID)
		}
	}
	targetID := stepTargetID(mark.StepKey)
	line, hasLine := oneBasedLine(mark.LineKey)
	switch {
	case product != "" && hasLine && targetID > 0:
		return fmt.Sprintf("%s line %d of target %d", product, line, targetID)
	case product != "" && hasLine:
		return fmt.Sprintf("%s line %d", product, line)
	case product != "" && targetID > 0:
		return fmt.Sprintf("%s of target %d", product, targetID)
	case product != "":
		return product
	case hasLine && targetID > 0:
		return fmt.Sprintf("line %d of target %d", line, targetID)
	case hasLine:
		return fmt.Sprintf("line %d", line)
	case targetID > 0:
		return fmt.Sprintf("target %d", targetID)
	default:
		return "Saved line"
	}
}

func loadObsoleteViews(ctx context.Context, tx pgx.Tx, marks []pipeline.Progress) ([]obsoleteView, error) {
	if len(marks) == 0 {
		return nil, nil
	}
	seen := make(map[int64]bool, len(marks))
	var ids []int64
	for _, mark := range marks {
		if id := obsoleteProductID(mark); id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	names := map[int64]string{}
	if len(ids) > 0 {
		rows, err := tx.Query(ctx, `SELECT type_id,name FROM sde_types WHERE type_id=ANY($1::bigint[])`, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				rows.Close()
				return nil, err
			}
			names[id] = name
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	out := make([]obsoleteView, 0, len(marks))
	for _, mark := range marks {
		out = append(out, obsoleteView{Progress: mark, Label: progressLabel(mark, names)})
	}
	return out, nil
}

// roundedPercent is display-only. Parts and totals use float64 so summing
// many valid int64 line durations cannot overflow before the percentage is
// calculated.
func roundedPercent(part, whole float64) int {
	if whole <= 0 || part <= 0 {
		return 0
	}
	if part >= whole {
		return 100
	}
	return int(math.Round(100 * part / whole))
}

// summarize matches marks to the current layout by their stable step, line
// and definition signature, never by row position. Aggregate step marks also
// recognise legacy quantity-bearing signatures for the same definition, and
// all such legacy variants are consumed rather than sent to review. Matched
// lines contribute their gross work seconds; counts are used only when every
// line has no duration. Unmatched marks are returned only for the selected
// job so they stay available for review after an edit.
func summarize(lines []pipeline.GrossLine, marks []pipeline.Progress, selected bool) (progressSummary, []lineView, []pipeline.Progress) {
	used := make([]bool, len(marks))
	matched := make([]int, len(lines))
	for i := range matched {
		matched[i] = -1
	}
	for li, line := range lines {
		for mi, mark := range marks {
			if used[mi] {
				continue
			}
			if mark.StepKey == line.StepKey && mark.LineKey == line.LineKey && mark.Signature == line.Signature {
				matched[li] = mi
				used[mi] = true
				break
			}
		}
	}
	for li, line := range lines {
		if line.LineKey != "step" {
			continue
		}
		best := matched[li]
		for mi, mark := range marks {
			if !pipeline.StepProgressMarkMatches(line.StepKey, line.Signature, mark) {
				continue
			}
			if best < 0 || (mi != best && pipeline.BetterStepProgressMark(line.Signature, mark, marks[best])) {
				best = mi
			}
			used[mi] = true
		}
		if best >= 0 {
			matched[li] = best
			used[best] = true
		}
	}
	summary := progressSummary{Total: len(lines)}
	var views []lineView
	var totalSeconds, finishedSeconds float64
	for li, line := range lines {
		var mark pipeline.Progress
		ok := false
		if matched[li] >= 0 {
			mark = marks[matched[li]]
			ok = true
		}
		status := mark.Status
		if !ok || (status != "started" && status != "finished") {
			status = "not_started"
		}
		totalSeconds += float64(line.Seconds)
		switch status {
		case "started":
			summary.Started++
		case "finished":
			summary.Finished++
			finishedSeconds += float64(line.Seconds)
		}
		if selected {
			views = append(views, lineView{
				GrossLine: line, Status: status, Note: mark.Note,
				StartedAt: mark.StartedAt, FinishedAt: mark.FinishedAt,
			})
		}
	}
	if totalSeconds > 0 {
		summary.Percent = roundedPercent(finishedSeconds, totalSeconds)
	} else {
		summary.Percent = roundedPercent(float64(summary.Finished), float64(summary.Total))
	}
	var obsolete []pipeline.Progress
	if selected {
		for i, mark := range marks {
			if used[i] || (mark.Status == "not_started" && mark.Note == "") {
				continue
			}
			obsolete = append(obsolete, mark)
		}
	}
	return summary, views, obsolete
}

func (p page) queueLocationNames(ctx context.Context, tx pgx.Tx, projection *pipeline.JobProjection,
	facilities []db.UserIndustryFacility) map[int64]string {
	out := make(map[int64]string, len(facilities))
	ids := map[int64]bool{}
	add := func(id int64) {
		if id > 0 && id < 8_000_000_000_000_000_000 {
			ids[id] = true
		}
	}
	for _, facility := range facilities {
		name := strings.TrimSpace(facility.Name)
		if facility.ID > 0 && name != "" {
			out[facility.ID] = name
		}
		add(facility.ID)
		// A pool's LocationID is the physical station/structure, which may
		// differ from the saved facility row ID. Keep the stored facility
		// name as a fallback when no station/structure name is cached.
		if facility.StructureID.Valid && facility.StructureID.Int64 > 0 {
			if name != "" {
				out[facility.StructureID.Int64] = name
			}
			add(facility.StructureID.Int64)
		}
	}
	if projection != nil {
		for _, layout := range []pipeline.Layout{projection.Gross, projection.StockOnly, projection.Live} {
			for _, step := range layout.Steps {
				if step.Site.ID > 0 && strings.TrimSpace(step.Site.Name) != "" {
					out[step.Site.ID] = step.Site.Name
				}
				add(step.Site.ID)
			}
		}
		for _, step := range projection.Steps {
			add(step.SiteID)
			add(step.LocationID)
		}
		for _, reservation := range projection.Reservations {
			add(reservation.SourceLocationID)
			add(reservation.SourceSiteID)
			add(reservation.DestinationLocationID)
			add(reservation.DestinationSiteID)
		}
		// Stock breakdowns read every pool balance, including pools no
		// step or reservation touches (unused stock/incoming), so their
		// stored names must resolve in the same query.
		for _, balance := range projection.PoolBalances {
			add(balance.LocationID)
		}
	}
	if len(ids) == 0 {
		return out
	}
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	rows, err := tx.Query(ctx, `SELECT station_id,name FROM sde_stations WHERE station_id=ANY($1::bigint[])
		UNION ALL
		SELECT structure_id,name FROM structure_names WHERE structure_id=ANY($1::bigint[]) AND name<>''`, list)
	if err != nil {
		logging.Errorf("pipelines: resolve location names: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			logging.Errorf("pipelines: scan location name: %v", err)
			return out
		}
		if strings.TrimSpace(name) != "" {
			out[id] = name
		}
	}
	if err := rows.Err(); err != nil {
		logging.Errorf("pipelines: read location names: %v", err)
	}
	return out
}

func (p page) loadPlans(ctx context.Context, tx pgx.Tx, v *view) error {
	v.Progress = make(map[int64]progressSummary, len(v.Jobs))
	v.Preparation = preparationView{}
	v.Profit = unavailableProfit("No job selected.")
	if len(v.Jobs) == 0 {
		return nil
	}
	userID := p.UserID(ctx)
	marks, err := pipeline.ReadProgress(ctx, tx, userID)
	if err != nil {
		return err
	}
	pageProjection, projectErr := p.store.ProjectQueuePage(ctx, tx, userID, v.Jobs, v.supply, v.Selected.ID)
	if projectErr != nil {
		logging.Errorf("pipelines: project queue: %v", projectErr)
	} else if len(pageProjection.StepLines) != len(v.Jobs) {
		projectErr = fmt.Errorf("queue projection returned %d jobs for %d", len(pageProjection.StepLines), len(v.Jobs))
		logging.Errorf("pipelines: %v", projectErr)
	} else if v.Selected.ID != 0 && pageProjection.Selected == nil {
		for _, job := range v.Jobs {
			if job.ID == v.Selected.ID {
				projectErr = fmt.Errorf("queue projection missing selected job %d", job.ID)
				logging.Errorf("pipelines: %v", projectErr)
				break
			}
		}
	}
	for i, job := range v.Jobs {
		selected := job.ID == v.Selected.ID
		var gross, live pipeline.Layout
		var projection *pipeline.JobProjection
		var stepLines []pipeline.GrossLine
		var inventionFacility industryfac.InventionFacility
		hasInvention := false
		var pilotPreviews map[string]pilotPreview
		if projectErr == nil {
			stepLines = pageProjection.StepLines[i]
			if selected {
				projection = pageProjection.Selected
				gross, live = projection.Gross, projection.Live
			}
		} else {
			layout, layoutErr := p.store.BuildJobLayout(ctx, tx, userID, job.ID)
			if layoutErr != nil {
				logging.Errorf("pipelines: layout job %d: %v", job.ID, layoutErr)
				v.Progress[job.ID] = progressSummary{Unavailable: true}
				if selected {
					v.PlanError = planErrorDiagnostic(layoutErr)
					if v.Obsolete, err = loadObsoleteViews(ctx, tx, marks[job.ID]); err != nil {
						return err
					}
				}
				continue
			}
			gross, live = layout, layout
			stepLines = pipeline.StepProgressLines(gross.Lines)
		}
		if selected {
			grossCopy := gross
			v.selectedLayout = &grossCopy
			// Resolve the independent invention site once per selected job.
			// Existing blueprint copies are not invention jobs and need no
			// science facility; manufacturing sites never supply this factor.
			hasInvention = layoutHasInvention(gross.Science)
			if hasInvention {
				if inventionFacility, err = industryfac.SelectInventionFacility(ctx, tx, userID); err != nil {
					return err
				}
			}
			inventionFacility = normalizePlanInventionFacility(inventionFacility)
			switch v.View {
			case "plan", "breakdown", "purchase", "preparation":
				if v.Science, err = loadScienceViewForQueueWithInventionFactor(ctx, tx, gross,
					residualBuyLayout(projection, live), inventionFacility.Time); err != nil {
					return err
				}
			}
			// Pilot previews are Plan-only display facts. Failure to load
			// them never affects queue projections, progress marks or queue state.
			if v.View == "plan" && projection != nil {
				if pilotPreviews, err = loadPlanPilotPreviews(ctx, tx, userID, projection, inventionFacility.Time); err != nil {
					return err
				}
			}
			var inventionStatuses map[string]string
			if len(gross.Science) > 0 {
				if inventionStatuses, err = pipeline.ReadInventionStatuses(ctx, tx, userID, job.ID); err != nil {
					return err
				}
			}
			if v.InventionOps, err = loadInventionOpsWithInvention(ctx, tx, gross, inventionStatuses, inventionFacility, pilotPreviews); err != nil {
				return err
			}
			if v.ShellData.Notice == "" {
				applyTargetScienceSummaries(v, gross.Science)
			}
		}
		summary, lines, obsolete := summarize(stepLines, marks[job.ID], selected)
		v.Progress[job.ID] = summary
		if selected {
			if v.Obsolete, err = loadObsoleteViews(ctx, tx, obsolete); err != nil {
				return err
			}
			applyLineSites(lines, gross.Steps)
			names, groupIDs, err := loadLayoutNames(ctx, tx, gross)
			if err != nil {
				return err
			}
			applyLineNamesAndConversions(lines, gross.Steps, names)
			applySuggestedSplits(lines, gross)
			locations := map[int64]string{}
			if projection != nil {
				locations = p.queueLocationNames(ctx, tx, projection, v.Facilities)
			}
			applyQueuePlanData(lines, projection, names, locations)
			applyRunTooltips(lines, gross, projection, names)
			if v.View == "purchase" {
				v.Science.Purchase = buildPurchaseView(gross, live, projection, names, locations, v.Science)
			}
			overrides, err := pipeline.ReadOverrides(ctx, tx, userID, job.ID)
			if err != nil {
				return err
			}
			applyLineRunEdits(lines, gross.Steps, v.Selected.Targets, overrides)
			pickerBuilder := newSitePickerBuilder(ctx, tx, userID, v.Revision, job.ID, v.View, names,
				gross.Steps, v.Facilities)
			for i := range lines {
				if lines[i].Kind != "blueprint" && lines[i].Kind != "reaction" {
					continue
				}
				picker, err := pickerBuilder.pickerForProduct(lines[i].ProductID)
				if err != nil {
					return err
				}
				lines[i].SitePicker = picker
			}
			if err := applyTargetCards(v, gross.Steps, pickerBuilder, v.Facilities, v.Decryptors); err != nil {
				return err
			}
			applyLinePilotPreviews(lines, pilotPreviews)
			v.LineGroups = arrangeLineGroups(groupLines(lines, gross.Steps, groupIDs), v.PlanGroup, v.PlanSort)
			if v.View == "breakdown" {
				originCache := map[int64][]originOption{}
				if v.Steps, err = buildStepViews(ctx, tx, gross, overrides, names, originCache); err != nil {
					return err
				}
				applyQueueStepData(v.Steps, lines)
				choices, err := loadRecipeChoices(ctx, tx, job.ID)
				if err != nil {
					return err
				}
				if v.PlanRows, err = planRows(ctx, tx, gross.Rows, gross.Edges, gross.IntermediateRoutes, gross.Steps, choices, names); err != nil {
					return err
				}
				applyQueuePlanRows(v.PlanRows, projection)
				for i := range v.PlanRows {
					row := &v.PlanRows[i]
					if !row.Made && row.Final <= 0 {
						continue
					}
					picker, err := pickerBuilder.pickerForProduct(row.TypeID)
					if err != nil {
						return err
					}
					row.SitePicker = picker
				}
				if v.Breakdown, err = buildBreakdownView(ctx, tx, v, gross, names); err != nil {
					return err
				}
			}
			if v.View == "preparation" {
				stepViews, err := buildStepViewsWithoutOrigins(ctx, tx, gross, overrides, names)
				if err != nil {
					return err
				}
				applyQueueStepData(stepViews, lines)
				jobNames := make(map[int64]string, len(v.Jobs))
				for _, queueJob := range v.Jobs {
					if name := strings.TrimSpace(queueJob.Name); name != "" {
						jobNames[queueJob.ID] = name
					}
				}
				v.Preparation = buildPreparationView(stepViews, projection, names, locations, jobNames)
			}
			v.Lines = lines
			if v.selectedLayout != nil {
				var invention *profitInvention
				if hasInvention {
					invention = newProfitInvention(inventionFacility)
				}
				if v.Profit, err = loadProfitViewWithInvention(ctx, tx, userID, *v.selectedLayout, invention); err != nil {
					return err
				}
			}
		}
	}
	if v.Selected.ID != 0 && v.selectedLayout == nil {
		builder := newSitePickerBuilder(ctx, tx, userID, v.Revision, v.Selected.ID, v.View, nil, nil, v.Facilities)
		if err := applyTargetCards(v, nil, builder, v.Facilities, v.Decryptors); err != nil {
			return err
		}
		reason := strings.TrimSpace(v.PlanError)
		if reason == "" {
			reason = "Gross plan is unavailable."
		}
		v.Profit = unavailableProfit(reason)
	}
	return nil
}

// loadPlanPilotPreviews loads the optional Plan previews inside a savepoint.
// A preview query failure rolls back only the savepoint so the surrounding
// read transaction stays usable and the Plan still renders without previews.
func loadPlanPilotPreviews(ctx context.Context, tx pgx.Tx, userID int64,
	projection *pipeline.JobProjection, inventionTimeFactor float64) (map[string]pilotPreview, error) {
	if _, err := tx.Exec(ctx, `SAVEPOINT pipeline_pilot_previews`); err != nil {
		return nil, err
	}
	previews, loadErr := loadPilotPreviews(ctx, tx, userID, projection, inventionTimeFactor)
	if loadErr != nil {
		logging.Errorf("pipelines: load pilot previews: %v", loadErr)
		if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT pipeline_pilot_previews`); err != nil {
			return nil, fmt.Errorf("pipelines: roll back pilot preview savepoint: %w", err)
		}
		if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT pipeline_pilot_previews`); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT pipeline_pilot_previews`); err != nil {
		return nil, err
	}
	return previews, nil
}

func loadRecipeChoices(ctx context.Context, tx pgx.Tx, jobID int64) (map[int64]bool, error) {
	rows, err := tx.Query(ctx, `SELECT product_type_id,make_product FROM pipeline_recipe_choices WHERE job_id=$1`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var productID int64
		var makeProduct bool
		if err := rows.Scan(&productID, &makeProduct); err != nil {
			return nil, err
		}
		out[productID] = makeProduct
	}
	return out, rows.Err()
}

// scienceOnlyProducts marks products whose only gross demand comes from
// science consumable edges. A product with any normal demand stays a normal
// row even when it also appears as a science consumable.
func scienceOnlyProducts(edges []pipeline.Edge, gross []pipeline.Requirement) map[int64]bool {
	science := map[int64]bool{}
	normal := map[int64]bool{}
	for _, edge := range edges {
		if edge.Science {
			science[edge.ProductID] = true
		} else {
			normal[edge.ProductID] = true
		}
	}
	for _, row := range gross {
		if row.Final > 0 {
			normal[row.TypeID] = true
		}
	}
	out := map[int64]bool{}
	for id := range science {
		if !normal[id] {
			out[id] = true
		}
	}
	return out
}

// applyLineNamesAndConversions names each Plan step row and attaches its
// unrefined conversion and effective blueprint ME/TE from the same batched
// step lookup. Only blueprint steps get an efficiency fact; reactions and
// planetary recipes have fixed yields and no applicable ME/TE.
func applyLineNamesAndConversions(lines []lineView, steps []pipeline.Step, names map[int64]string) {
	conversions := buildConversionViews(steps, names)
	stepsByKey := make(map[string]pipeline.Step, len(steps))
	for _, step := range steps {
		stepsByKey[step.Key] = step
	}
	for i := range lines {
		lines[i].Name = displayName(names, lines[i].ProductID)
		lines[i].Conversion = conversions[lines[i].StepKey]
		lines[i].DisplayName, lines[i].DisplayProductID = rawRowIdentity(lines[i].ProductID, lines[i].Name, lines[i].Conversion)
		if step, ok := stepsByKey[lines[i].StepKey]; ok {
			if step.Kind == "blueprint" {
				lines[i].Efficiency = &efficiencyView{ME: step.ME, TE: step.TE}
			} else {
				lines[i].Efficiency = nil
			}
		}
	}
}

// logicalNormalRoute keeps the Sources table on the logical normal recipe
// when a step actually runs an unrefined formula. A raw formula belongs to the
// raw product's SDE row; the Sources Make/Buy choice and its displayed recipe
// stay the normal product's selected recipe.
func logicalNormalRoute(route pipeline.Route, pairs map[int64]pipeline.ReactionPair) pipeline.Route {
	pair, ok := pairs[route.ProductID]
	if !ok || route.Kind != "reaction" || pair.NormalFormula <= 0 {
		return route
	}
	if route.ProductID == pair.RawProductID && pair.ProductID > 0 {
		route.ProductID = pair.ProductID
	}
	if route.RecipeID == pair.RawFormula || route.RecipeID == pair.NormalFormula {
		route.RecipeID = pair.NormalFormula
	}
	return route
}

// planRows resolves the Sources table on the Breakdown view. Only non-root
// intermediate routes count as made choices; rows include both final and
// intermediate demand. Science consumables stay Buy-only rows.
func planRows(ctx context.Context, tx pgx.Tx, gross []pipeline.Requirement, edges []pipeline.Edge,
	intermediateRoutes []pipeline.Route, steps []pipeline.Step, choices map[int64]bool, names map[int64]string) ([]planRow, error) {
	scienceOnly := scienceOnlyProducts(edges, gross)
	unrefinedPairs := map[int64]pipeline.ReactionPair{}
	for _, step := range steps {
		if step.Unrefined == nil {
			continue
		}
		pair := step.Unrefined.Pair
		if pair.ProductID <= 0 {
			pair.ProductID = step.ProductID
		}
		unrefinedPairs[pair.ProductID] = pair
		if pair.RawProductID > 0 {
			if _, exists := unrefinedPairs[pair.RawProductID]; !exists {
				unrefinedPairs[pair.RawProductID] = pair
			}
		}
	}
	var intermediateIDs []int64
	for _, row := range gross {
		if row.Intermediate > 0 && !scienceOnly[row.TypeID] {
			intermediateIDs = append(intermediateIDs, row.TypeID)
		}
	}
	options, err := pipeline.DiscoverRoutes(ctx, tx, intermediateIDs)
	if err != nil {
		return nil, err
	}
	made := map[int64]pipeline.Route{}
	for _, route := range intermediateRoutes {
		route = logicalNormalRoute(route, unrefinedPairs)
		made[route.ProductID] = route
	}
	byProduct := map[int64][]routeOption{}
	for _, route := range options {
		byProduct[route.ProductID] = append(byProduct[route.ProductID], routeOption{Route: route, Selected: made[route.ProductID] == route})
	}
	out := make([]planRow, 0, len(gross))
	for _, row := range gross {
		if scienceOnly[row.TypeID] {
			out = append(out, planRow{
				TypeID: row.TypeID, Name: displayName(names, row.TypeID),
				Final: row.Final, Intermediate: row.Intermediate, Runs: row.Runs, Produced: row.Produced,
				ChoiceSource: "science material",
			})
			continue
		}
		_, isMade := made[row.TypeID]
		isMade, hasExplicitChoice, source := planRowChoice(row, isMade, len(byProduct[row.TypeID]), choices)
		out = append(out, planRow{
			TypeID: row.TypeID, Name: displayName(names, row.TypeID),
			Final: row.Final, Intermediate: row.Intermediate, Runs: row.Runs, Produced: row.Produced,
			Made: isMade, HasChoice: hasExplicitChoice, ChoiceSource: source, Options: byProduct[row.TypeID],
		})
	}
	return out, nil
}

// planRowChoice ignores stale saved choices once a product no longer has
// intermediate demand, and avoids repeating the rendered Buy/Target label.
func planRowChoice(row pipeline.Requirement, isMade bool, optionCount int, choices map[int64]bool) (bool, bool, string) {
	if row.Intermediate <= 0 {
		return false, false, ""
	}
	if _, ok := choices[row.TypeID]; ok {
		return isMade, true, "explicit"
	}
	if isMade {
		return true, false, "copied default"
	}
	if optionCount > 0 {
		return false, false, "Buy fallback"
	}
	return false, false, "no recipe"
}
