package pipelines

import (
	"fmt"
	"strconv"
	"strings"

	"evesynapse/internal/pipeline"
)

func singlePlanFormValue(values map[string][]string, key string) (string, bool, error) {
	list, ok := values[key]
	if !ok || len(list) == 0 {
		return "", false, nil
	}
	if len(list) != 1 {
		return "", false, fmt.Errorf("invalid plan step form")
	}
	return strings.TrimSpace(list[0]), true, nil
}

// parseEditPlanStepForm parses the Plan Runs popup contract:
// product_id, target_id (0 for intermediate), runs_per_line, me, te and
// optional reset=1, alongside the normal action/revision/job_id fields.
func parseEditPlanStepForm(values map[string][]string) (pipeline.PlanStepEdit, error) {
	var edit pipeline.PlanStepEdit
	rawProduct, ok, err := singlePlanFormValue(values, "product_id")
	if err != nil {
		return edit, err
	}
	edit.ProductID = positive(rawProduct)
	if !ok || edit.ProductID == 0 {
		return pipeline.PlanStepEdit{}, fmt.Errorf("invalid product")
	}
	if rawTarget, ok, err := singlePlanFormValue(values, "target_id"); err != nil {
		return edit, err
	} else if ok && rawTarget != "" {
		targetID, parseErr := strconv.ParseInt(rawTarget, 10, 64)
		if parseErr != nil || targetID < 0 {
			return pipeline.PlanStepEdit{}, fmt.Errorf("invalid target")
		}
		edit.TargetID = targetID
	}
	if rawReset, ok, err := singlePlanFormValue(values, "reset"); err != nil {
		return edit, err
	} else if ok && rawReset != "" {
		switch rawReset {
		case "1", "true":
			edit.Reset = true
		case "0", "false":
		default:
			return pipeline.PlanStepEdit{}, fmt.Errorf("invalid reset")
		}
	}
	if !edit.Reset {
		rawRuns, ok, err := singlePlanFormValue(values, "runs_per_line")
		if err != nil {
			return edit, err
		}
		runs, parseErr := strconv.ParseInt(rawRuns, 10, 64)
		if !ok || parseErr != nil || runs <= 0 {
			return pipeline.PlanStepEdit{}, fmt.Errorf("invalid runs per line")
		}
		edit.RunsPerLine = runs
	}
	if edit.Reset {
		// Reset ignores the unsaved field values the form submitted.
		return edit, nil
	}
	if rawME, ok, err := singlePlanFormValue(values, "me"); err != nil {
		return edit, err
	} else if ok {
		me, parseErr := parseOptionalInt32(rawME, 0, 10)
		if parseErr != nil {
			return pipeline.PlanStepEdit{}, parseErr
		}
		edit.ME = me
	}
	if rawTE, ok, err := singlePlanFormValue(values, "te"); err != nil {
		return edit, err
	} else if ok {
		te, parseErr := parseOptionalInt32(rawTE, 0, 20)
		if parseErr != nil {
			return pipeline.PlanStepEdit{}, parseErr
		}
		edit.TE = te
	}
	return edit, nil
}
