package pipeline

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ScienceRequirement is one step's estimated invention/copy requirement. It is
// an estimate, not a guarantee of successful copies or consumed materials.
// Source blueprint copies are reported through SourceRuns/CopySeconds rather
// than as market inputs: BPCs are never added to Layout.Rows or Buy edges.
type ScienceRequirement struct {
	StepKey               string
	Mode                  string
	Warning               string
	ProductID             int64
	RecipeID              int64
	OriginID              int64
	DecryptorID           int64
	Relic                 bool
	CanCopy               bool
	Probability           float64
	BaseProbability       float64
	ProbabilityMultiplier float64
	ExpectedAttempts      float64
	ExpectedSuccesses     float64
	RunsPerCopy           int64
	RequiredCopies        int64
	SpareRuns             int64
	Attempts              int64
	SourceRuns            int64
	CopySeconds           int64
	InventionSeconds      int64
	ME                    int64
	TE                    int64
	EffectiveME           int64
	EffectiveTE           int64
	Materials             []ScienceMaterial
}

// ScienceMaterial is one integer consumable input for a science step.
// Quantity is the whole suggested purchase amount; Expected is the fractional
// expected consumption derived from expected attempts.
type ScienceMaterial struct {
	TypeID     int64
	PerAttempt int64
	Quantity   int64
	Expected   float64
}

func (r inventionOriginRecord) relic() bool {
	return r.GroupID == scienceRelicGroupID
}

func (r inventionOriginRecord) canCopy() bool {
	if r.relic() || r.IsReaction {
		return false
	}
	return (r.HasBlueprint && r.CopyingTimeSeconds > 0) ||
		(r.HasCopyingActivity && r.CopyingActivitySeconds > 0)
}

func (r inventionOriginRecord) copyingSeconds() int64 {
	if r.CopyingTimeSeconds > 0 {
		return r.CopyingTimeSeconds
	}
	if r.HasCopyingActivity && r.CopyingActivitySeconds > 0 {
		return r.CopyingActivitySeconds
	}
	return 0
}

func (r inventionOriginRecord) inventionSeconds() int64 {
	if r.HasBlueprint && r.BlueprintInventionSeconds > 0 {
		return r.BlueprintInventionSeconds
	}
	if r.HasInventionActivity && r.InventionActivitySeconds > 0 {
		return r.InventionActivitySeconds
	}
	return 0
}

func appendScienceWarning(req *ScienceRequirement, message string) {
	if message == "" {
		return
	}
	if req.Warning == "" {
		req.Warning = message
		return
	}
	req.Warning = strings.Join([]string{req.Warning, message}, "; ")
}

func scienceOriginMatches(origins []inventionOriginRecord, selected int64) *inventionOriginRecord {
	for i := range origins {
		if origins[i].BlueprintID == selected {
			return &origins[i]
		}
	}
	return nil
}

func scienceMaterialsValid(materials []Ingredient, originID, decryptorID int64) bool {
	if len(materials) == 0 {
		return false
	}
	seen := make(map[int64]bool, len(materials))
	for _, material := range materials {
		if material.TypeID <= 0 || material.Quantity <= 0 || seen[material.TypeID] ||
			material.TypeID == originID || (decryptorID > 0 && material.TypeID == decryptorID) {
			return false
		}
		seen[material.TypeID] = true
	}
	return true
}

func sciencePlanInput(origin inventionOriginRecord, decryptor *Decryptor, materials []Ingredient,
	sourceKind ScienceSourceKind, copying *ScienceCopying, lineRuns []int64, inventionSeconds int64,
	timeUnavailable bool) ScienceInput {
	return ScienceInput{
		Origin:                     origin.InventionOrigin,
		Decryptor:                  decryptor,
		Materials:                  materials,
		SourceKind:                 sourceKind,
		SourceCopying:              copying,
		LineRuns:                   lineRuns,
		SkillMultiplier:            1,
		InventionSecondsPerAttempt: inventionSeconds,
		TimeUnavailable:            timeUnavailable,
	}
}

func scienceCalculationWarning(err error) (string, bool) {
	message := err.Error()
	if strings.Contains(message, "overflow") {
		return "", true
	}
	switch {
	case strings.Contains(message, "probability") || strings.Contains(message, "invalid invention inputs"):
		return "Invention probability is unavailable.", false
	case strings.Contains(message, "decryptor leaves no runs"):
		return "Decryptor leaves no runs per copy.", false
	case strings.Contains(message, "invention efficiency"):
		return "Decryptor leaves invalid invention efficiency.", false
	case strings.Contains(message, "material"):
		return "Invention materials are unavailable.", false
	default:
		return "Invention calculation is unavailable.", false
	}
}

func allScienceOriginsRelic(origins []inventionOriginRecord) bool {
	if len(origins) == 0 {
		return false
	}
	for _, origin := range origins {
		if !origin.relic() {
			return false
		}
	}
	return true
}

func scienceRequirementMaterials(result ScienceResult) []ScienceMaterial {
	var materials []ScienceMaterial
	for _, need := range result.Needs {
		// Source blueprint copies are never market purchases or component
		// rows; they are represented by the copying constraint instead.
		if need.Kind == ScienceNeedSourceCopy {
			continue
		}
		materials = append(materials, ScienceMaterial{
			TypeID: need.TypeID, PerAttempt: need.PerAttempt,
			Quantity: need.Quantity, Expected: need.ExpectedQuantity,
		})
	}
	return materials
}

type scienceReferenceFacts struct {
	originsByBlueprint map[int64][]inventionOriginRecord
	decryptors         map[int64]Decryptor
	destinations       map[int64]bool
	decryptorIDs       map[int64]bool
}

func scienceBlueprintSteps(layout *Layout) ([]*Step, []int64) {
	var blueprintSteps []*Step
	var destinationIDs []int64
	if layout == nil {
		return nil, nil
	}
	for i := range layout.Steps {
		step := &layout.Steps[i]
		if step.Kind != "blueprint" {
			continue
		}
		blueprintSteps = append(blueprintSteps, step)
		destinationIDs = append(destinationIDs, step.RecipeID)
	}
	return blueprintSteps, destinationIDs
}

// loadScienceReferenceFacts reads all immutable SDE reference facts needed by
// a layout in one batch. Queue projection loads them once from the gross
// layout and applies them independently to the stock-only and live passes.
func loadScienceReferenceFacts(ctx context.Context, tx pgx.Tx, layout *Layout) (*scienceReferenceFacts, error) {
	if layout == nil {
		return nil, fmt.Errorf("invalid plan layout")
	}
	facts := &scienceReferenceFacts{
		originsByBlueprint: make(map[int64][]inventionOriginRecord),
		decryptors:         make(map[int64]Decryptor),
		destinations:       make(map[int64]bool),
		decryptorIDs:       make(map[int64]bool),
	}
	blueprintSteps, destinationIDs := scienceBlueprintSteps(layout)
	if len(blueprintSteps) == 0 {
		return facts, nil
	}
	for _, step := range blueprintSteps {
		facts.destinations[step.RecipeID] = true
	}

	originsByBlueprint, err := loadPublishedInventionOrigins(ctx, tx, destinationIDs)
	if err != nil {
		return nil, err
	}
	originIDs := make([]int64, 0)
	for _, origins := range originsByBlueprint {
		for _, origin := range origins {
			originIDs = append(originIDs, origin.BlueprintID)
		}
	}
	details, err := loadInventionBlueprintDetails(ctx, tx, originIDs)
	if err != nil {
		return nil, err
	}
	activities, err := loadInventionActivities(ctx, tx, originIDs)
	if err != nil {
		return nil, err
	}
	materialsByOrigin, invalidMaterials, err := loadInventionMaterialBatch(ctx, tx, originIDs)
	if err != nil {
		return nil, err
	}
	decryptorIDs := make([]int64, 0, len(blueprintSteps))
	for _, step := range blueprintSteps {
		if step.DecryptorID > 0 {
			decryptorIDs = append(decryptorIDs, step.DecryptorID)
			facts.decryptorIDs[step.DecryptorID] = true
		}
	}
	decryptors, err := loadInventionDecryptors(ctx, tx, decryptorIDs)
	if err != nil {
		return nil, err
	}

	for blueprintID, origins := range originsByBlueprint {
		for i := range origins {
			record := &origins[i]
			if detail, ok := details[record.BlueprintID]; ok {
				record.HasBlueprint = true
				record.IsReaction = detail.IsReaction
				record.MaxProductionLimit = detail.MaxProductionLimit
				record.CopyingTimeSeconds = detail.CopyingSeconds
				record.BlueprintInventionSeconds = detail.InventionSeconds
			}
			if activity, ok := activities[record.BlueprintID]; ok {
				if seconds, ok := activity["invention"]; ok {
					record.HasInventionActivity = true
					record.InventionActivitySeconds = seconds
				}
				if seconds, ok := activity["copying"]; ok {
					record.HasCopyingActivity = true
					record.CopyingActivitySeconds = seconds
				}
			}
			record.Materials = materialsByOrigin[record.BlueprintID]
			record.MaterialsInvalid = invalidMaterials[record.BlueprintID]
		}
		originsByBlueprint[blueprintID] = origins
	}
	facts.originsByBlueprint = originsByBlueprint
	facts.decryptors = decryptors
	return facts, nil
}

// covers verifies that a pass only asks for reference facts loaded from the
// shared gross layout rather than silently treating a missing source as absent
// SDE data.
func (f *scienceReferenceFacts) covers(layout *Layout) error {
	if f == nil {
		return fmt.Errorf("missing science reference facts")
	}
	for i := range layout.Steps {
		step := &layout.Steps[i]
		if step.Kind != "blueprint" {
			continue
		}
		if !f.destinations[step.RecipeID] {
			return fmt.Errorf("science reference facts do not cover step %s blueprint %d", step.Key, step.RecipeID)
		}
		if step.DecryptorID > 0 && !f.decryptorIDs[step.DecryptorID] {
			return fmt.Errorf("science reference facts do not cover step %s decryptor %d", step.Key, step.DecryptorID)
		}
	}
	return nil
}

// attachScience adds per-step invention/copy estimates and their bought
// consumables to a gross layout. Missing or malformed reference data becomes
// an explicit warning rather than invented materials or a silent fallback.
func attachScience(ctx context.Context, tx pgx.Tx, layout *Layout) error {
	if layout == nil {
		return fmt.Errorf("invalid plan layout")
	}
	layout.Science = nil
	facts, err := loadScienceReferenceFacts(ctx, tx, layout)
	if err != nil {
		return err
	}
	return attachScienceFacts(layout, facts)
}

// attachScienceFacts applies already loaded immutable SDE facts to one layout.
// Each pass calculates independently from its own steps, lines and rows, so
// shortened live or stock-only budgets keep distinct quantities and bought
// lines without mutating the shared reference facts.
func attachScienceFacts(layout *Layout, facts *scienceReferenceFacts) error {
	if layout == nil {
		return fmt.Errorf("invalid plan layout")
	}
	layout.Science = nil
	blueprintSteps, _ := scienceBlueprintSteps(layout)
	if len(blueprintSteps) == 0 {
		return nil
	}
	if err := facts.covers(layout); err != nil {
		return err
	}
	originsByBlueprint := facts.originsByBlueprint
	decryptors := facts.decryptors

	linesByStep := make(map[string][]int64, len(layout.Steps))
	for _, line := range layout.Lines {
		linesByStep[line.StepKey] = append(linesByStep[line.StepKey], line.Runs)
	}
	rowIndex := make(map[int64]int, len(layout.Rows))
	for i := range layout.Rows {
		rowIndex[layout.Rows[i].TypeID] = i
	}
	requirements := make([]ScienceRequirement, 0, len(blueprintSteps))

	for _, step := range blueprintSteps {
		lineRuns := linesByStep[step.Key]
		if step.Runs <= 0 && len(lineRuns) == 0 {
			// A supply-covered step schedules no work, so it needs no science
			// attempts or consumables in a stock-only/live projection pass.
			continue
		}
		origins := originsByBlueprint[step.RecipeID]
		hasSettings := step.ScienceMode != "" || step.OriginID != 0 || step.DecryptorID != 0
		if len(origins) == 0 && !hasSettings {
			// A blueprint with no published invention origins is not inventable
			// and must not display science controls or consumables.
			continue
		}

		req := ScienceRequirement{
			StepKey: step.Key, Mode: step.ScienceMode,
			ProductID: step.ProductID, RecipeID: step.RecipeID,
			OriginID: step.OriginID, DecryptorID: step.DecryptorID,
			EffectiveME: step.ME, EffectiveTE: step.TE,
		}
		if !validScienceMode(step.ScienceMode) {
			appendScienceWarning(&req, "Unknown science mode.")
			requirements = append(requirements, req)
			continue
		}

		var selectedOrigin *inventionOriginRecord
		if step.OriginID > 0 {
			selectedOrigin = scienceOriginMatches(origins, step.OriginID)
		} else if len(origins) == 1 {
			selectedOrigin = &origins[0]
		}

		// Existing output copies skip invention entirely: no attempts, no
		// consumables and no science edges or rows.
		if step.ScienceMode == "existing" {
			req.Mode = "existing"
			req.ME = step.ME
			req.TE = step.TE
			if selectedOrigin != nil {
				req.OriginID = selectedOrigin.BlueprintID
				req.Relic = selectedOrigin.relic()
				req.CanCopy = selectedOrigin.canCopy()
			} else if step.OriginID > 0 {
				appendScienceWarning(&req, "Selected invention origin is unavailable.")
			} else if allScienceOriginsRelic(origins) {
				req.Relic = true
			}
			if step.DecryptorID > 0 {
				if _, ok := decryptors[step.DecryptorID]; !ok {
					appendScienceWarning(&req, "Selected decryptor is unavailable.")
				}
			}
			requirements = append(requirements, req)
			continue
		}

		if selectedOrigin == nil {
			if len(origins) > 1 {
				appendScienceWarning(&req, "Multiple invention origins require selection.")
			} else if step.OriginID > 0 {
				appendScienceWarning(&req, "Selected invention origin is unavailable.")
			} else {
				appendScienceWarning(&req, "Invention reference data is unavailable.")
			}
			if allScienceOriginsRelic(origins) {
				req.Relic = true
			}
			requirements = append(requirements, req)
			continue
		}
		mode := step.ScienceMode
		if mode == "" {
			mode = "invent"
		}
		req.Mode = mode
		req.OriginID = selectedOrigin.BlueprintID
		req.Relic = selectedOrigin.relic()
		req.CanCopy = selectedOrigin.canCopy()

		var decryptor *Decryptor
		if step.DecryptorID > 0 {
			d, ok := decryptors[step.DecryptorID]
			if !ok {
				appendScienceWarning(&req, "Selected decryptor is unavailable.")
				requirements = append(requirements, req)
				continue
			}
			decryptor = &d
		}

		if len(lineRuns) == 0 {
			appendScienceWarning(&req, "Science line budget is unavailable.")
			requirements = append(requirements, req)
			continue
		}

		sourceKind := ScienceSourceBlueprint
		if selectedOrigin.relic() {
			sourceKind = ScienceSourceRelic
		}
		if mode == "copy" {
			if selectedOrigin.relic() || !selectedOrigin.canCopy() {
				appendScienceWarning(&req, "The source blueprint cannot be copied.")
				requirements = append(requirements, req)
				continue
			}
		}

		var copying *ScienceCopying
		if mode == "copy" {
			copyingSeconds := selectedOrigin.copyingSeconds()
			maxRuns := selectedOrigin.MaxProductionLimit
			if copyingSeconds <= 0 {
				appendScienceWarning(&req, "Source copying time is unavailable.")
			}
			if maxRuns <= 0 {
				appendScienceWarning(&req, "Source copy runs are unavailable.")
			}
			if copyingSeconds > 0 && maxRuns > 0 {
				copying = &ScienceCopying{SecondsPerRun: copyingSeconds, MaxRunsPerCopy: maxRuns}
			}
		}

		if selectedOrigin.Runs <= 0 {
			appendScienceWarning(&req, "Invention runs per copy are unavailable.")
			requirements = append(requirements, req)
			continue
		}
		if !validPositiveFloat(selectedOrigin.Probability) || selectedOrigin.Probability > 1 {
			appendScienceWarning(&req, "Invention probability is unavailable.")
			requirements = append(requirements, req)
			continue
		}

		materials := selectedOrigin.Materials
		if selectedOrigin.MaterialsInvalid ||
			!scienceMaterialsValid(materials, selectedOrigin.BlueprintID, step.DecryptorID) {
			appendScienceWarning(&req, "Invention materials are unavailable.")
			if selectedOrigin.inventionSeconds() <= 0 {
				appendScienceWarning(&req, "Invention time is unavailable.")
			}
			requirements = append(requirements, req)
			continue
		}

		inventionSeconds := selectedOrigin.inventionSeconds()
		timeUnavailable := inventionSeconds <= 0
		if timeUnavailable {
			appendScienceWarning(&req, "Invention time is unavailable.")
			inventionSeconds = 0
		}

		result, err := PlanScience(sciencePlanInput(*selectedOrigin, decryptor, materials,
			sourceKind, copying, lineRuns, inventionSeconds, timeUnavailable))
		if err != nil {
			warning, fatal := scienceCalculationWarning(err)
			if fatal {
				return fmt.Errorf("science requirement overflow for step %s: %w", step.Key, err)
			}
			appendScienceWarning(&req, warning)
			requirements = append(requirements, req)
			continue
		}

		req.BaseProbability = result.BaseProbability
		req.ProbabilityMultiplier = result.DecryptorProbabilityMultiplier * result.SkillMultiplier
		req.Probability = result.Probability
		req.ExpectedAttempts = result.ExpectedAttempts
		req.ExpectedSuccesses = result.ExpectedSuccesses
		req.RunsPerCopy = result.RunsPerCopy
		req.RequiredCopies = result.TotalCopies
		req.SpareRuns = result.SpareRunsTotal
		req.Attempts = result.SuggestedAttempts
		req.SourceRuns = result.SourceCopyQuantity
		req.ME = result.MaterialEfficiency
		req.TE = result.TimeEfficiency
		if !timeUnavailable {
			req.InventionSeconds = result.InventionWorkSeconds
		}
		if copying != nil && result.CopyingPlanned {
			req.CopySeconds = result.CopyingWorkSeconds
		}
		req.Materials = scienceRequirementMaterials(result)
		for _, material := range req.Materials {
			if len(layout.Edges) >= MaxGrossEdges {
				return fmt.Errorf("too many plan edges (limit %d)", MaxGrossEdges)
			}
			layout.Edges = append(layout.Edges, Edge{
				ConsumerKey: step.Key, ProducerKey: "",
				ProductID: material.TypeID, Quantity: material.Quantity,
				DestinationID: 0, Science: true,
			})
			if index, ok := rowIndex[material.TypeID]; ok {
				quantity, err := checkedAdd(layout.Rows[index].Intermediate, material.Quantity)
				if err != nil {
					return fmt.Errorf("demand overflow for %d", material.TypeID)
				}
				layout.Rows[index].Intermediate = quantity
				continue
			}
			if len(layout.Rows) >= MaxGrossNodes {
				return fmt.Errorf("too many plan nodes (limit %d)", MaxGrossNodes)
			}
			rowIndex[material.TypeID] = len(layout.Rows)
			layout.Rows = append(layout.Rows, Requirement{TypeID: material.TypeID, Intermediate: material.Quantity})
		}
		requirements = append(requirements, req)
	}

	sort.Slice(layout.Rows, func(i, j int) bool { return layout.Rows[i].TypeID < layout.Rows[j].TypeID })
	layout.Science = requirements
	return nil
}
