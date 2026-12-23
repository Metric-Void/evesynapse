package pipelines

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
)

// targetCardView is the server-built view model for one Final products card.
// It is a value struct (never nil) so templates can always read it, and all
// values come from the selected gross layout plus the page's existing batched
// facility and decryptor data. ME and TE are the effective integer percentages
// formatted as strings for the override inputs' placeholders. The raw target
// fields on targetFormRow (MaterialEfficiency, TimeEfficiency, FacilityID and
// Decryptor) remain authoritative for explicit overrides, copied defaults,
// automatic sites, no-decryptor and inherited states.
type targetCardView struct {
	ME, TE   string
	SiteName string
	// SiteTooltip is the concise resolved structure name plus its own
	// product-specific TE and ME bonuses from the resolved step site.
	SiteTooltip   string
	DecryptorName string
	// DecryptorTooltip is the decryptor name plus its runs, TE and ME bonuses
	// for the decryptor icon hover.
	DecryptorTooltip string
	DecryptorID      int64
	HullID           int64
	Sites            []siteOption
}

func structureBonusPercent(multiplier float64) (string, bool) {
	if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier <= 0 {
		return "", false
	}
	bonus := math.Round((1-multiplier)*100*100) / 100
	if math.Abs(bonus) < 0.005 {
		bonus = 0
	}
	return strconv.FormatFloat(bonus, 'f', -1, 64) + "%", true
}

func structureEfficiencyText(material, time float64) string {
	parts := make([]string, 0, 2)
	if te, ok := structureBonusPercent(time); ok {
		parts = append(parts, "TE "+te)
	}
	if me, ok := structureBonusPercent(material); ok {
		parts = append(parts, "ME "+me)
	}
	return strings.Join(parts, " · ")
}

func targetStructureTooltip(name string, material, time float64) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if efficiency := structureEfficiencyText(material, time); efficiency != "" {
		return name + " · " + efficiency
	}
	return name
}

func targetCardSiteTooltip(siteName string, row targetFormRow, step *pipeline.Step) string {
	name := strings.TrimSpace(siteName)
	if name == "" {
		rawFacility := strings.TrimSpace(row.FacilityID)
		switch {
		case row.Kind == "planetary":
			name = "No site applies"
		case rawFacility == "0":
			name = "Automatic"
		case rawFacility == "":
			name = "Copied default"
		default:
			name = "Saved site"
		}
	}
	if step != nil && !step.Site.Review && strings.TrimSpace(step.Site.Name) != "" {
		return targetStructureTooltip(name, step.Site.Material, step.Site.Time)
	}
	return name
}

func targetCardDecryptorTooltip(d pipeline.Decryptor) string {
	name := strings.TrimSpace(d.Name)
	if name == "" {
		return ""
	}
	return fmt.Sprintf("%s · runs %+d · TE %+d%% · ME %+d%%", name, d.RunsDelta, d.TimeDelta, d.MaterialDelta)
}

// targetCardStep returns the selected gross root step for one target row.
// Draft rows without a saved target identity have no gross step. A draft row
// whose product or kind was changed away from the saved target does not
// borrow the saved step's resolved values.
func targetCardStep(steps []pipeline.Step, row targetFormRow) *pipeline.Step {
	targetID := positive(row.ID)
	if targetID <= 0 {
		return nil
	}
	productID := positive(row.ProductID)
	for i := range steps {
		step := &steps[i]
		if !step.Root || step.TargetID != targetID {
			continue
		}
		if productID > 0 && step.ProductID != productID {
			continue
		}
		if row.Kind != "" && step.Kind != row.Kind {
			continue
		}
		return step
	}
	return nil
}

// targetCardDecryptorApplies reports whether the resolved blueprint step is in
// an invention context where an empty decryptor is a meaningful "No decryptor"
// value rather than an inapplicable control. The display row normally carries
// Inventable from the batched origin lookup; the step's resolved origin,
// science mode and decryptor source also identify invented/configured steps
// for callers that build cards without that annotation.
func targetCardDecryptorApplies(row targetFormRow, step *pipeline.Step) bool {
	if row.Inventable {
		return true
	}
	if step == nil || step.Kind != "blueprint" {
		return false
	}
	return step.OriginID > 0 || step.ScienceMode != "" || step.DecryptorID > 0 ||
		step.DecryptorSource == "copied" || step.DecryptorSource == "target" || step.DecryptorSource == "override"
}

// buildTargetCardView turns one gross root step (or the row's preserved raw
// explicit values when the selected layout is unavailable) into the always
// present card view model. It never queries storage.
func buildTargetCardView(row targetFormRow, step *pipeline.Step, sites []siteOption,
	facilities map[int64]db.UserIndustryFacility, decryptors map[int64]pipeline.Decryptor) targetCardView {
	card := targetCardView{}
	if len(sites) > 0 {
		card.Sites = append([]siteOption(nil), sites...)
	}
	rawDecryptor := strings.TrimSpace(row.Decryptor)
	rawFacility := strings.TrimSpace(row.FacilityID)

	if step != nil {
		if step.Kind == "blueprint" {
			card.ME = strconv.FormatInt(step.ME, 10)
			card.TE = strconv.FormatInt(step.TE, 10)
		}
		card.SiteName = strings.TrimSpace(step.Site.Name)
		if step.Site.ID > 0 {
			if facility, ok := facilities[step.Site.ID]; ok {
				card.HullID = facility.HullTypeID
			}
		}
		if step.DecryptorID > 0 {
			card.DecryptorID = step.DecryptorID
			if decryptor, ok := decryptors[step.DecryptorID]; ok {
				card.DecryptorName = strings.TrimSpace(decryptor.Name)
				card.DecryptorTooltip = targetCardDecryptorTooltip(decryptor)
			}
		} else if targetCardDecryptorApplies(row, step) {
			// An inventable blueprint with no effective decryptor explicitly
			// resolves to no decryptor, distinct from an inherited default
			// that happens to resolve to one.
			card.DecryptorName = "No decryptor"
			card.DecryptorTooltip = "No decryptor"
		}
		card.SiteTooltip = targetCardSiteTooltip(card.SiteName, row, step)
		return card
	}

	// The selected gross layout is unavailable (for example a saved explicit
	// decryptor no longer exists). Preserve and resolve any explicit override
	// that can still be named from the page's batched data, without dropping
	// or inventing a replacement for an unavailable one.
	if rawFacility != "" && rawFacility != "0" {
		if facilityID := positive(rawFacility); facilityID > 0 {
			if facility, ok := facilities[facilityID]; ok {
				card.SiteName = strings.TrimSpace(facility.Name)
				card.HullID = facility.HullTypeID
			}
		}
	}
	if decryptorID := positive(rawDecryptor); decryptorID > 0 {
		if decryptor, ok := decryptors[decryptorID]; ok {
			card.DecryptorID = decryptorID
			card.DecryptorName = strings.TrimSpace(decryptor.Name)
			card.DecryptorTooltip = targetCardDecryptorTooltip(decryptor)
		}
	} else if rawDecryptor == "0" && row.Kind == "blueprint" {
		card.DecryptorName = "No decryptor"
		card.DecryptorTooltip = "No decryptor"
	}
	card.SiteTooltip = targetCardSiteTooltip(card.SiteName, row, nil)
	return card
}

func facilityLookup(facilities []db.UserIndustryFacility) map[int64]db.UserIndustryFacility {
	out := make(map[int64]db.UserIndustryFacility, len(facilities))
	for _, facility := range facilities {
		if facility.ID > 0 {
			out[facility.ID] = facility
		}
	}
	return out
}

func targetDecryptorLookup(decryptors []pipeline.Decryptor) map[int64]pipeline.Decryptor {
	out := make(map[int64]pipeline.Decryptor, len(decryptors))
	for _, decryptor := range decryptors {
		if decryptor.TypeID > 0 {
			out[decryptor.TypeID] = decryptor
		}
	}
	return out
}

// applyTargetCards populates every displayed target row's Card from the
// selected gross layout, reusing the same site-picker builder and option
// filtering as the Plan. Rows that do not match a saved gross step (drafts or
// an unavailable plan) still receive a value Card with preserved explicit
// override names and, when possible, eligible site choices. No per-row SQL is
// issued here: facility and decryptor names are passed in maps and the site
// options are cached per product/activity by the existing picker builder.
func applyTargetCards(v *view, steps []pipeline.Step, builder *sitePickerBuilder,
	facilities []db.UserIndustryFacility, decryptors []pipeline.Decryptor) error {
	facilityMap := facilityLookup(facilities)
	decryptorMap := targetDecryptorLookup(decryptors)
	for i := range v.TargetRows {
		row := &v.TargetRows[i]
		step := targetCardStep(steps, *row)
		kind := row.Kind
		productID := positive(row.ProductID)
		eligibilityProduct := productID
		if step != nil {
			kind = step.Kind
			productID = step.ProductID
			eligibilityProduct = productID
			if step.Unrefined != nil && step.Unrefined.Pair.RawProductID > 0 {
				eligibilityProduct = step.Unrefined.Pair.RawProductID
			}
		}
		activity := siteActivity(kind)
		var sites []siteOption
		if builder != nil && activity != "" && eligibilityProduct > 0 {
			options, err := builder.optionsFor(eligibilityProduct, activity)
			if err != nil {
				return err
			}
			sites = options
		}
		row.Card = buildTargetCardView(*row, step, sites, facilityMap, decryptorMap)
	}
	return nil
}
