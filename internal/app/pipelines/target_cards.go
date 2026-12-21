package pipelines

import (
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
	ME, TE        string
	SiteName      string
	DecryptorName string
	DecryptorID   int64
	HullID        int64
	Sites         []siteOption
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
	facilities map[int64]db.UserIndustryFacility, decryptors map[int64]string) targetCardView {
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
			card.DecryptorName = strings.TrimSpace(decryptors[step.DecryptorID])
		} else if targetCardDecryptorApplies(row, step) {
			// An inventable blueprint with no effective decryptor explicitly
			// resolves to no decryptor, distinct from an inherited default
			// that happens to resolve to one.
			card.DecryptorName = "No decryptor"
		}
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
		if name, ok := decryptors[decryptorID]; ok {
			card.DecryptorID = decryptorID
			card.DecryptorName = strings.TrimSpace(name)
		}
	} else if rawDecryptor == "0" && row.Kind == "blueprint" {
		card.DecryptorName = "No decryptor"
	}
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

func decryptorNameLookup(decryptors []pipeline.Decryptor) map[int64]string {
	out := make(map[int64]string, len(decryptors))
	for _, decryptor := range decryptors {
		if decryptor.TypeID > 0 {
			out[decryptor.TypeID] = decryptor.Name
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
	decryptorMap := decryptorNameLookup(decryptors)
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
