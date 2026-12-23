package pipelines

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
)

type siteOption struct {
	ID       int64
	Name     string
	HullID   int64
	Material float64
	Time     float64
}

func validSiteOptionFactor(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value > 0
}

// StructureTooltip names only this option and its own product-specific
// structure bonuses. Options without resolved multipliers show the name only.
func (o siteOption) StructureTooltip() string {
	return targetStructureTooltip(o.Name, o.Material, o.Time)
}

// sitePicker is the per-product production-site control shared by Plan lines
// and Breakdown Sources rows. Selected is "0" for Automatic, a positive saved
// site ID for an explicit or copied site, or "mixed"/"unavailable" when the
// current job-wide state cannot be represented by one selectable site.
// Resolved names the site actually selected in Automatic mode.
type sitePicker struct {
	ProductID int64
	Revision  int64
	JobID     int64
	Name      string
	View      string
	Selected  string
	Resolved  string
	Options   []siteOption
	Review    bool
}

type siteOptionKey struct {
	productID int64
	activity  string
}

type sitePickerBuilder struct {
	ctx             context.Context
	tx              pgx.Tx
	userID          int64
	revision, jobID int64
	view            string
	names           map[int64]string
	stepsByProduct  map[int64][]pipeline.Step
	facilities      []db.UserIndustryFacility
	options         map[siteOptionKey][]siteOption
}

func newSitePickerBuilder(ctx context.Context, tx pgx.Tx, userID, revision, jobID int64, view string,
	names map[int64]string, steps []pipeline.Step, facilities []db.UserIndustryFacility) *sitePickerBuilder {
	builder := &sitePickerBuilder{
		ctx: ctx, tx: tx, userID: userID, revision: revision, jobID: jobID, view: view,
		names: names, stepsByProduct: map[int64][]pipeline.Step{},
		facilities: facilities, options: map[siteOptionKey][]siteOption{},
	}
	for _, step := range steps {
		builder.stepsByProduct[step.ProductID] = append(builder.stepsByProduct[step.ProductID], step)
	}
	return builder
}

func siteActivity(kind string) string {
	switch kind {
	case "blueprint":
		return "manufacturing"
	case "reaction":
		return "reaction"
	default:
		return ""
	}
}

func (b *sitePickerBuilder) hasFacilityActivity(activity string) bool {
	if len(b.facilities) >= 200 {
		return true
	}
	for _, facility := range b.facilities {
		if facility.Activity == activity {
			return true
		}
	}
	return false
}

// loadSitePickerOptions returns only the signed-in account's available,
// product-eligible saved sites for one activity. The automatic selector already
// evaluates every auto-eligible candidate, so its candidate results are reused
// and only manual-only sites need an explicit eligibility check.
func loadSitePickerOptions(ctx context.Context, tx pgx.Tx, userID, productID int64, activity string) ([]siteOption, error) {
	if userID <= 0 || productID <= 0 || (activity != "manufacturing" && activity != "reaction") {
		return nil, fmt.Errorf("invalid site option request")
	}
	ctx = industryfac.WithSelectionSession(ctx, industryfac.SessionFor(ctx, tx))
	sel, err := industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID: userID, Activity: activity, ProductID: productID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var options []siteOption
	seen := map[int64]bool{}
	for _, candidate := range sel.Candidates {
		if candidate.FacilityID <= 0 || candidate.Activity != activity || seen[candidate.FacilityID] {
			continue
		}
		option := siteOption{ID: candidate.FacilityID, Name: strings.TrimSpace(candidate.Name), HullID: candidate.HullID}
		if option.Name == "" {
			option.Name = fmt.Sprintf("Saved site #%d", candidate.FacilityID)
		}
		if validSiteOptionFactor(candidate.Factors.Material) && validSiteOptionFactor(candidate.Factors.Time) {
			option.Material, option.Time = candidate.Factors.Material, candidate.Factors.Time
		}
		eligible := candidate.Eligible
		if !eligible && !candidate.EligibleForAuto {
			exact, err := industryfac.ResolveEligibleExact(ctx, tx, userID, candidate.FacilityID, productID, activity)
			if err != nil {
				var eligibility *industryfac.FacilityEligibilityError
				if errors.As(err, &eligibility) || errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				return nil, err
			}
			eligible = true
			if validSiteOptionFactor(exact.Factors.Material) && validSiteOptionFactor(exact.Factors.Time) {
				option.Material, option.Time = exact.Factors.Material, exact.Factors.Time
			}
		}
		if !eligible {
			continue
		}
		seen[candidate.FacilityID] = true
		options = append(options, option)
	}
	return options, nil
}

func (b *sitePickerBuilder) optionsFor(productID int64, activity string) ([]siteOption, error) {
	key := siteOptionKey{productID: productID, activity: activity}
	if options, ok := b.options[key]; ok {
		return options, nil
	}
	var options []siteOption
	if b.hasFacilityActivity(activity) {
		loaded, err := loadSitePickerOptions(b.ctx, b.tx, b.userID, productID, activity)
		if err != nil {
			return nil, err
		}
		options = loaded
	}
	if len(options) == 0 {
		options = nil
	}
	b.options[key] = options
	return options, nil
}

// sitePickerEligibilityProduct returns the item the selected recipe actually
// produces. An unrefined reaction step keeps its logical normal ProductID for
// grouping, Sources choices and posted forms, but facility eligibility must be
// checked against the raw product its formula really outputs.
func sitePickerEligibilityProduct(productID int64, steps []pipeline.Step) int64 {
	for _, step := range steps {
		if step.Unrefined != nil && step.Unrefined.Pair.RawProductID > 0 {
			return step.Unrefined.Pair.RawProductID
		}
	}
	return productID
}

func (b *sitePickerBuilder) pickerForProduct(productID int64) (*sitePicker, error) {
	var siteSteps []pipeline.Step
	for _, step := range b.stepsByProduct[productID] {
		if step.Kind == "blueprint" || step.Kind == "reaction" {
			siteSteps = append(siteSteps, step)
		}
	}
	if len(siteSteps) == 0 {
		return nil, nil
	}
	eligibilityProduct := sitePickerEligibilityProduct(productID, siteSteps)
	options, err := b.optionsFor(eligibilityProduct, siteActivity(siteSteps[0].Kind))
	if err != nil {
		return nil, err
	}
	return buildSitePicker(sitePickerInput{
		productID: productID, revision: b.revision, jobID: b.jobID,
		name: displayName(b.names, productID), view: b.view,
		steps: siteSteps, options: options,
	}), nil
}

type sitePickerInput struct {
	productID, revision, jobID int64
	name, view                 string
	steps                      []pipeline.Step
	options                    []siteOption
}

// buildSitePicker derives the dropdown selection from the resolved layout
// sites. Different branch sites are reported as "mixed" and an invalid pin or
// copied site as "unavailable", never as a false valid selection.
func buildSitePicker(in sitePickerInput) *sitePicker {
	options := append([]siteOption(nil), in.options...)
	if len(options) == 0 {
		options = nil
	}
	picker := &sitePicker{
		ProductID: in.productID, Revision: in.revision, JobID: in.jobID,
		Name: in.name, View: in.view, Selected: "0", Options: options,
	}
	if len(in.steps) == 0 {
		return picker
	}
	selected := ""
	names := make([]string, 0, len(in.steps))
	for i, step := range in.steps {
		current := "0"
		switch step.Site.Source {
		case string(industryfac.FacilitySourceExplicit), string(industryfac.FacilitySourceBlueprint):
			if step.Site.Review || step.Site.ID <= 0 {
				current = "unavailable"
				picker.Review = true
			} else {
				current = strconv.FormatInt(step.Site.ID, 10)
			}
		case string(industryfac.FacilitySourceAutomatic), string(industryfac.FacilitySourceNone):
			if step.Site.Review {
				current = "unavailable"
				picker.Review = true
			}
		default:
			if step.Site.Review {
				current = "unavailable"
				picker.Review = true
			}
		}
		if i == 0 {
			selected = current
		} else if current != selected {
			picker.Selected = "mixed"
			picker.Review = true
			return picker
		}
		names = append(names, strings.TrimSpace(step.Site.Name))
	}
	if selected == "unavailable" {
		picker.Selected = "unavailable"
		picker.Review = true
		return picker
	}
	if selected == "0" {
		for _, name := range names {
			if name != names[0] {
				picker.Selected = "mixed"
				picker.Review = true
				return picker
			}
		}
		if !picker.Review {
			picker.Resolved = names[0]
		}
		return picker
	}
	picker.Selected = selected
	if picker.Review {
		picker.Selected = "unavailable"
	}
	return picker
}
