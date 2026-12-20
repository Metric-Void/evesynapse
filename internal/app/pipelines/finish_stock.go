package pipelines

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

// finishStock is the stock-only group Finish action.
//
// API contract (used by Plan form/right-click handlers):
//   - group identifies the existing lineGroup grouping by its stable
//     pipeline.StepGroup value ("planetary", "fuel", "gas",
//     "basic_reaction", "advanced_reaction", "components",
//     "manufacturing", "final"), or "all"/"All steps" for the merged group.
//     The display labels used by lineGroupOrder are accepted as aliases.
//   - userID, revision and jobID are treated as untrusted request values. The
//     queue revision is checked while the user's queue lock is held inside the
//     write transaction; stale or racing requests return pipeline.ErrConflict.
//     A missing/foreign job returns pipeline.ErrNotFound.
//   - Eligibility is re-evaluated inside that transaction from the current
//     job definitions, the current gross signatures and selected supply lots.
//     Only aggregate step progress rows (line_key='step') are written; no
//     suggested per-slot line is ever matched or marked.
//   - Repeats at the current revision are idempotent no-ops (the queue revision
//     does not advance when no step changes). The returned notice reports
//     finished, already-finished and skipped counts plus skip reasons.
//   - Supply is loaded before the write transaction starts so callers with
//     constrained connection pools never wait on a second connection while
//     holding the queue lock.
func (p page) finishStock(ctx context.Context, userID, revision, jobID int64, group string) (string, error) {
	groupID, groupLabel, ok := finishStockGroup(group)
	if !ok {
		return "", fmt.Errorf("invalid pipeline group")
	}
	if userID <= 0 || revision <= 0 {
		return "", fmt.Errorf("invalid owner or revision")
	}
	if jobID <= 0 {
		return "", pipeline.ErrNotFound
	}
	lots, notes, complete, err := p.finishStockSupply(ctx, userID)
	if err != nil {
		return "", err
	}
	report := finishStockReport{group: groupLabel}
	if !complete {
		report.incomplete = true
		report.notes = append([]string(nil), notes...)
	}
	result, err := p.store.FinishStockSteps(ctx, userID, revision, jobID,
		func(ctx context.Context, tx pgx.Tx, jobs []pipeline.Job) ([]pipeline.StepFinishCandidate, error) {
			// Stale revisions and missing jobs are checked before this
			// callback. Once inside, incomplete supply cannot justify a
			// finish and produces a reasoned no-op.
			if report.incomplete {
				return nil, nil
			}
			projection, ok, err := p.finishStockProjection(ctx, tx, userID, jobID, jobs, lots)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, pipeline.ErrNotFound
			}
			_, groupIDs, err := loadLayoutNames(ctx, tx, projection.Gross)
			if err != nil {
				return nil, err
			}
			progressByStep := make(map[string]pipeline.GrossLine, len(projection.Gross.Steps))
			for _, line := range pipeline.StepProgressLines(projection.Gross.Lines) {
				progressByStep[line.StepKey] = line
			}
			candidates := make([]pipeline.StepFinishCandidate, 0, len(projection.Gross.Steps))
			for _, step := range projection.Gross.Steps {
				stepGroup := pipeline.ClassifyStep(step.ProductID, groupIDs[step.ProductID], step.Kind, step.Root)
				if groupID != "" && string(stepGroup) != string(groupID) {
					continue
				}
				report.matched++
				line, hasProgress := progressByStep[step.Key]
				if !hasProgress || line.Signature == "" {
					report.skip("step identity unavailable")
					continue
				}
				eligibility, hasEligibility := projection.eligibility[step.Key]
				if !hasEligibility {
					report.skip("stock coverage unavailable")
					continue
				}
				if !eligibility.Eligible {
					report.skip(eligibility.Reason)
					continue
				}
				candidates = append(candidates, pipeline.StepFinishCandidate{
					StepKey:   line.StepKey,
					Signature: line.Signature,
				})
			}
			return candidates, nil
		})
	if err != nil {
		return "", err
	}
	report.finished = result.Finished
	report.alreadyFinished = result.AlreadyFinished
	return finishStockLimitNotice(report.notice()), nil
}

// finishStockLimitNotice keeps the redirect notice within the page's 2000
// character limit without dropping the counts or first reasons.
func finishStockLimitNotice(text string) string {
	const maxRunes = 1800
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes-1]) + "…"
}

type finishStockEligibility struct {
	Eligible bool
	Reason   string
}

type finishStockProjection struct {
	Gross       pipeline.Layout
	eligibility map[string]finishStockEligibility
}

// finishStockProjection evaluates the selected job inside the caller's
// transaction using Store.ProjectQueue's gross and hangar-only stock-only
// passes. Eligibility and its blocker reason come from the projection's
// FinishSteps, which already excludes bought rows, incoming-only coverage,
// Build new roots covered only by jobs and partially covered steps.
func (p page) finishStockProjection(ctx context.Context, tx pgx.Tx, userID, jobID int64, jobs []pipeline.Job, supply []pipeline.SupplyLot) (finishStockProjection, bool, error) {
	projections, err := p.store.ProjectQueue(ctx, tx, userID, jobs, supply)
	if err != nil {
		return finishStockProjection{}, false, err
	}
	if len(projections) != len(jobs) {
		return finishStockProjection{}, false, fmt.Errorf("queue projection returned %d jobs for %d", len(projections), len(jobs))
	}
	var projection pipeline.JobProjection
	found := false
	for _, candidate := range projections {
		if candidate.JobID == jobID {
			projection = candidate
			found = true
			break
		}
	}
	if !found {
		for i, job := range jobs {
			if job.ID == jobID {
				projection = projections[i]
				found = true
				break
			}
		}
	}
	if !found {
		return finishStockProjection{}, false, nil
	}
	eligibility := make(map[string]finishStockEligibility, len(projection.FinishSteps))
	for _, step := range projection.FinishSteps {
		eligibility[step.StepKey] = finishStockEligibility{Eligible: step.Eligible, Reason: step.Reason}
	}
	return finishStockProjection{Gross: projection.Gross, eligibility: eligibility}, true, nil
}

type pipelineQueueSupplySource interface {
	PipelineQueueSupply(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string, error)
}

type pipelineQueueSupplyStateSource interface {
	PipelineQueueSupplyState(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string, bool, error)
}

// finishStockSupply loads the selected converted supply outside any write
// transaction. The explicit state form supplies the completeness flag so
// stale, unauthorized or uncertain snapshots cannot justify a finish.
func (p page) finishStockSupply(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string, bool, error) {
	if source, ok := p.Deps.(pipelineQueueSupplyStateSource); ok {
		return source.PipelineQueueSupplyState(ctx, userID)
	}
	if source, ok := p.Deps.(pipelineQueueSupplySource); ok {
		lots, notes, err := source.PipelineQueueSupply(ctx, userID)
		if err != nil {
			return nil, nil, false, err
		}
		return lots, notes, len(notes) == 0, nil
	}
	return nil, nil, false, fmt.Errorf("pipeline supply dependency unavailable")
}

func finishStockGroup(raw string) (pipeline.StepGroup, string, bool) {
	groups := []struct {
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
	trimmed := strings.TrimSpace(raw)
	if strings.EqualFold(trimmed, "all") || strings.EqualFold(trimmed, "All steps") {
		return "", "All steps", true
	}
	for _, entry := range groups {
		if trimmed == string(entry.group) || strings.EqualFold(trimmed, entry.label) {
			return entry.group, entry.label, true
		}
	}
	return "", "", false
}

type finishStockReport struct {
	group           string
	incomplete      bool
	notes           []string
	matched         int
	finished        int
	alreadyFinished int
	skipOrder       []string
	skipCounts      map[string]int
}

func (r *finishStockReport) skip(reason string) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "still needs production"
	}
	if r.skipCounts == nil {
		r.skipCounts = map[string]int{}
	}
	if _, seen := r.skipCounts[reason]; !seen {
		r.skipOrder = append(r.skipOrder, reason)
	}
	r.skipCounts[reason]++
}

func finishStockCount(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (r *finishStockReport) notice() string {
	if r.incomplete {
		reason := "selected snapshots are incomplete or stale"
		if len(r.notes) > 0 {
			reason = strings.Join(r.notes, "; ")
		}
		return fmt.Sprintf("No steps finished in %s: %s.", r.group, reason)
	}
	if r.matched == 0 {
		return fmt.Sprintf("No matching steps in %s.", r.group)
	}
	skipped := 0
	for _, count := range r.skipCounts {
		skipped += count
	}
	var parts []string
	if r.finished > 0 {
		parts = append(parts, "Finished "+finishStockCount(r.finished, "step"))
	} else {
		parts = append(parts, "No steps changed")
	}
	if r.alreadyFinished > 0 {
		parts = append(parts, finishStockCount(r.alreadyFinished, "step")+" already finished")
	}
	if skipped > 0 {
		var reasons []string
		for _, reason := range r.skipOrder {
			reasons = append(reasons, fmt.Sprintf("%s (%d)", reason, r.skipCounts[reason]))
		}
		parts = append(parts, fmt.Sprintf("skipped %s: %s", finishStockCount(skipped, "step"), strings.Join(reasons, "; ")))
	}
	return fmt.Sprintf("%s in %s.", strings.Join(parts, ", "), r.group)
}
