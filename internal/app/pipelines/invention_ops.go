package pipelines

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

// inventionOpView is one manual invention operation shown on the Plan. All
// fields except Key, Status and TypeID are display strings built from the
// existing gross science estimate; Status is one of pipeline's
// InventionStatus* values. TypeID is the logical product type used for its
// icon and name. SiteName and SiteExplanation describe the independent
// invention facility chosen for this operation; the group header shows the
// name once when every operation shares it. PilotPreview drives the Time
// tooltip with qualified linked pilots, durations including skills and
// facility, free slots for the operation's activity and the skill-adjusted
// chance.
type inventionOpView struct {
	Key             string
	Name            string
	Status          string
	Attempts        string
	Copies          string
	RunsPerCopy     string
	Duration        string
	Detail          string
	TypeID          int64
	PilotPreview    pilotPreview
	SiteName        string
	SiteExplanation string
}

type inventionOpMaterial struct {
	perAttempt int64
	quantity   int64
	expected   float64
}

type inventionOpAggregate struct {
	key               string
	req               pipeline.ScienceRequirement
	copies            int64
	attempts          int64
	sourceCopies      int64
	expectedAttempts  float64
	expectedSuccesses float64
	inventionSeconds  int64
	copySeconds       int64
	steps             int
	materials         map[int64]*inventionOpMaterial
	warnings          []string
	warningSeen       map[string]bool
}

// loadInventionOps aggregates compatible gross science requirements into one
// stable operation per logical invented blueprint/product and attaches the
// job's manual statuses. It reads only the gross layout and names, never ESI
// snapshots, live supply or physical progress.
func loadInventionOps(ctx context.Context, tx pgx.Tx, layout pipeline.Layout, statuses map[string]string) ([]inventionOpView, error) {
	return loadInventionOpsWithInvention(ctx, tx, layout, statuses, industryfac.InventionFacility{}, nil)
}

// loadInventionOpsWithInvention builds the manual Plan operations using the
// selected invention site's independent time factor and the Plan-only pilot
// previews. Site, time and previews are display facts: success chance, source
// copying time and the stored manual statuses are never changed here.
func loadInventionOpsWithInvention(ctx context.Context, tx pgx.Tx, layout pipeline.Layout, statuses map[string]string,
	facility industryfac.InventionFacility, previews map[string]pilotPreview) ([]inventionOpView, error) {
	facility = normalizePlanInventionFacility(facility)
	inventionTimeFactor := planInventionTimeFactor(facility.Time)
	aggregates := make([]*inventionOpAggregate, 0, len(layout.Science))
	byKey := make(map[string]*inventionOpAggregate, len(layout.Science))
	addWarning := func(agg *inventionOpAggregate, warning string) {
		warning = strings.TrimSpace(warning)
		if warning == "" {
			return
		}
		if agg.warningSeen == nil {
			agg.warningSeen = map[string]bool{}
		}
		if agg.warningSeen[warning] {
			return
		}
		agg.warningSeen[warning] = true
		agg.warnings = append(agg.warnings, warning)
	}
	for _, req := range layout.Science {
		if !pipeline.InventionOperationEligible(req) {
			continue
		}
		key := pipeline.InventionOperationKey(req)
		agg, ok := byKey[key]
		if !ok {
			agg = &inventionOpAggregate{
				key:       key,
				req:       req,
				materials: map[int64]*inventionOpMaterial{},
			}
			byKey[key] = agg
			aggregates = append(aggregates, agg)
		}
		agg.steps++
		agg.copies = addInventionInt(agg.copies, req.RequiredCopies)
		agg.attempts = addInventionInt(agg.attempts, req.Attempts)
		agg.sourceCopies = addInventionInt(agg.sourceCopies, req.SourceRuns)
		agg.expectedAttempts += req.ExpectedAttempts
		agg.expectedSuccesses += req.ExpectedSuccesses
		agg.inventionSeconds = addInventionInt(agg.inventionSeconds,
			scalePlanInventionSeconds(req.InventionSeconds, inventionTimeFactor))
		agg.copySeconds = addInventionInt(agg.copySeconds, req.CopySeconds)
		if agg.req.RunsPerCopy <= 0 && req.RunsPerCopy > 0 {
			agg.req.RunsPerCopy = req.RunsPerCopy
		}
		addWarning(agg, req.Warning)
		for _, material := range req.Materials {
			if material.TypeID <= 0 || isSourceBlueprintCopy(req, material.TypeID) {
				continue
			}
			if material.PerAttempt <= 0 && material.Quantity <= 0 && material.Expected <= 0 {
				continue
			}
			current := agg.materials[material.TypeID]
			if current == nil {
				current = &inventionOpMaterial{}
				agg.materials[material.TypeID] = current
			}
			if material.PerAttempt > current.perAttempt {
				current.perAttempt = material.PerAttempt
			}
			current.quantity = addInventionInt(current.quantity, material.Quantity)
			current.expected += material.Expected
		}
	}
	if len(aggregates) == 0 {
		return nil, nil
	}

	var typeIDs []int64
	for _, agg := range aggregates {
		typeIDs = append(typeIDs, agg.req.ProductID, agg.req.RecipeID, agg.req.OriginID, agg.req.DecryptorID)
		for typeID := range agg.materials {
			typeIDs = append(typeIDs, typeID)
		}
	}
	names, err := loadTypeNames(ctx, tx, typeIDs)
	if err != nil {
		return nil, err
	}

	out := make([]inventionOpView, 0, len(aggregates))
	for _, agg := range aggregates {
		req := agg.req
		status := statuses[agg.key]
		if !pipeline.ValidInventionStatus(status) {
			status = pipeline.InventionStatusNotStarted
		}
		out = append(out, inventionOpView{
			Key:             agg.key,
			Name:            displayName(names, req.ProductID),
			Status:          status,
			Attempts:        inventionCountText(agg.attempts, "attempt", "attempts"),
			Copies:          inventionCountText(agg.copies, "copy", "copies"),
			RunsPerCopy:     inventionCountText(req.RunsPerCopy, "run", "runs"),
			Duration:        inventionOperationDuration(agg),
			Detail:          inventionOperationDetail(agg, names),
			TypeID:          req.ProductID,
			SiteName:        facility.Name,
			SiteExplanation: facility.Explanation,
			PilotPreview:    previews[agg.key],
		})
	}
	return out, nil
}

func addInventionInt(a, b int64) int64 {
	if b > 0 && a > (1<<63-1)-b {
		return 1<<63 - 1
	}
	if b < 0 && a < -(1<<63)+1-b {
		return -(1 << 63) + 1
	}
	return a + b
}

func inventionCountText(n int64, singular, plural string) string {
	if n <= 0 {
		return "Unavailable"
	}
	if n == 1 {
		return "1 " + singular
	}
	return esi.FormatInt(n) + " " + plural
}

// inventionHumanSeconds mirrors the Plan's human-readable duration style
// (at most two largest units, e.g. "2 d 23 h").
func inventionHumanSeconds(seconds int64) string {
	if seconds <= 0 {
		return ""
	}
	units := []struct {
		seconds int64
		label   string
	}{
		{86400, "d"},
		{3600, "h"},
		{60, "m"},
		{1, "s"},
	}
	remaining := seconds
	parts := make([]string, 0, 2)
	for _, unit := range units {
		if len(parts) >= 2 {
			break
		}
		value := remaining / unit.seconds
		if value <= 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%d %s", value, unit.label))
		remaining -= value * unit.seconds
	}
	return strings.Join(parts, " ")
}

func inventionOperationDuration(agg *inventionOpAggregate) string {
	inventing := inventionHumanSeconds(agg.inventionSeconds)
	copying := inventionHumanSeconds(agg.copySeconds)
	switch {
	case inventing != "" && copying != "":
		return inventing + " inventing + " + copying + " copying"
	case inventing != "":
		return inventing
	case copying != "":
		return copying + " copying"
	default:
		return "Unavailable"
	}
}

func inventionModeDetail(req pipeline.ScienceRequirement) string {
	switch req.Mode {
	case "copy":
		return "Copy source then invent"
	case "invent":
		return "Invent"
	case "":
		return "Invention"
	default:
		return ""
	}
}

func inventionOperationDetail(agg *inventionOpAggregate, names map[int64]string) string {
	req := agg.req
	parts := make([]string, 0, 12)
	if mode := inventionModeDetail(req); mode != "" {
		parts = append(parts, mode)
	}
	if req.RecipeID > 0 {
		parts = append(parts, "Blueprint "+displayName(names, req.RecipeID))
	}
	switch {
	case req.OriginID > 0 && req.Relic:
		parts = append(parts, "Relic "+displayName(names, req.OriginID))
	case req.OriginID > 0:
		parts = append(parts, "Source "+displayName(names, req.OriginID))
	case req.Relic:
		parts = append(parts, "Relic not selected")
	default:
		parts = append(parts, "Source not selected")
	}
	if req.DecryptorID > 0 {
		parts = append(parts, "Decryptor "+displayName(names, req.DecryptorID))
	} else {
		parts = append(parts, "No decryptor")
	}
	if req.Probability > 0 {
		parts = append(parts, "Chance "+sciencePercent(req.Probability)+" per attempt")
	}
	if agg.expectedAttempts > 0 {
		parts = append(parts, fmt.Sprintf("%.2f expected attempts", agg.expectedAttempts))
	}
	if agg.expectedSuccesses > 0 {
		parts = append(parts, fmt.Sprintf("%.2f expected copies", agg.expectedSuccesses))
	}
	if req.ME >= 0 || req.TE >= 0 {
		parts = append(parts, fmt.Sprintf("Invented copy ME %d · TE %d", req.ME, req.TE))
	}
	if !req.Relic && req.OriginID > 0 && agg.sourceCopies > 0 {
		parts = append(parts, "Source copies "+esi.FormatInt(agg.sourceCopies))
	}
	if len(agg.materials) > 0 {
		ids := make([]int64, 0, len(agg.materials))
		for typeID := range agg.materials {
			ids = append(ids, typeID)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		inputs := make([]string, 0, len(ids))
		for _, typeID := range ids {
			material := agg.materials[typeID]
			inputs = append(inputs, fmt.Sprintf("%s %s", esi.FormatInt(material.quantity), displayName(names, typeID)))
		}
		parts = append(parts, "Inputs: "+strings.Join(inputs, ", "))
	}
	for _, warning := range agg.warnings {
		parts = append(parts, "Warning: "+warning)
	}
	return strings.Join(parts, " · ")
}

func parseInventionStatus(values map[string][]string) (string, string, error) {
	keys, statuses := values["operation_key"], values["status"]
	if len(keys) != 1 || len(statuses) != 1 {
		return "", "", fmt.Errorf("invalid invention status request")
	}
	key := strings.TrimSpace(keys[0])
	status := strings.TrimSpace(statuses[0])
	if key == "" || len(key) > 512 || !pipeline.ValidInventionStatus(status) {
		return "", "", fmt.Errorf("invalid invention status request")
	}
	return key, status, nil
}
