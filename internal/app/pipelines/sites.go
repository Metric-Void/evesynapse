package pipelines

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pipeline"
)

func neutralSite() pipeline.Site {
	return pipeline.Site{Material: 1, Time: 1, Cost: 1}
}

func finiteFactor(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func siteSelectionExplanation(sel industryfac.FacilitySelection) string {
	if text := strings.TrimSpace(sel.Explanation.Text); text != "" {
		return text
	}
	parts := []string{}
	if sel.Source != "" {
		parts = append(parts, "source "+string(sel.Source))
	}
	if sel.Explanation.HullName != "" || sel.HullID > 0 {
		hull := sel.Explanation.HullName
		if hull == "" {
			hull = sel.HullName
		}
		parts = append(parts, fmt.Sprintf("hull %s (%d)", hull, sel.HullID))
	}
	if sel.Explanation.Band != "" || sel.Band != "" {
		band := sel.Explanation.Band
		if band == "" {
			band = sel.Band
		}
		parts = append(parts, "band "+band)
	}
	if len(sel.Explanation.Rigs) > 0 {
		rigs := make([]string, 0, len(sel.Explanation.Rigs))
		for _, rig := range sel.Explanation.Rigs {
			name := rig.Name
			if name == "" {
				name = fmt.Sprintf("Rig #%d", rig.TypeID)
			}
			if rig.Applies {
				rigs = append(rigs, fmt.Sprintf("%s (%d, applies: %s)", name, rig.TypeID, strings.Join(rig.Dimensions, ",")))
			} else {
				rigs = append(rigs, fmt.Sprintf("%s (%d, does not apply)", name, rig.TypeID))
			}
		}
		parts = append(parts, "rigs "+strings.Join(rigs, ", "))
	}
	if sel.Explanation.Material != 0 || sel.Explanation.Time != 0 || sel.Explanation.Cost != 0 {
		parts = append(parts, fmt.Sprintf("material factor %g, time factor %g, cost factor %g",
			sel.Explanation.Material, sel.Explanation.Time, sel.Explanation.Cost))
	}
	return strings.Join(parts, "; ")
}

func siteReviewExplanation(sel industryfac.FacilitySelection, review *industryfac.ReviewRequiredError) string {
	reason := strings.TrimSpace(sel.Reason)
	if reason == "" && review != nil {
		reason = strings.TrimSpace(review.Reason)
	}
	if reason == "" {
		reason = "facility requires review"
	}
	subject := "Requested facility"
	switch sel.Source {
	case industryfac.FacilitySourceBlueprint:
		subject = "Copied blueprint facility"
	case industryfac.FacilitySourceExplicit:
		subject = "Explicit facility"
	}
	if sel.FacilityID > 0 {
		subject += fmt.Sprintf(" #%d", sel.FacilityID)
	}
	if name := strings.TrimSpace(sel.Name); name != "" {
		subject += fmt.Sprintf(" (%s)", name)
	}
	return subject + " requires review: " + reason
}

const assignFacilityReason = "no enabled saved facility is eligible for this product; assign a facility"

const (
	maxAutoCandidateDetails           = 4
	maxAutoCandidateReasons           = 2
	maxAutoCandidateReasonRunes       = 140
	maxAutoAssignmentExplanationRunes = 600
)

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	if limit == 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

// safeAutoCandidateReason converts a resolver candidate reason into a short
// user-safe phrase. Reasons that can wrap an arbitrary error (SQL, fitting,
// dogma) are reduced to a fixed summary so raw backend details never reach
// the page.
func safeAutoCandidateReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	lower := strings.ToLower(reason)
	var safe string
	switch {
	case strings.HasPrefix(lower, "exact product factors unavailable"):
		safe = "exact product factors unavailable; review the saved fitting"
	case strings.HasPrefix(lower, "service fitting facts unavailable"):
		safe = "service fitting facts unavailable"
	case strings.HasPrefix(lower, "service assumptions do not fit this hull and security band"):
		safe = "service assumptions do not fit this hull and security band"
	case lower == "disabled for automatic selection",
		lower == "legacy tier estimate requires review; exact rig slots are required",
		lower == "system or security status unavailable",
		lower == "reactions cannot run in high security space",
		lower == "no industry service is assumed at this facility",
		lower == "service assumptions unavailable; service/product compatibility cannot be established",
		lower == "service/product compatibility is unresolved (type-list or missing line data)":
		safe = reason
	case strings.HasPrefix(lower, "hull ") &&
		(strings.Contains(lower, "does not support manufacturing") ||
			strings.Contains(lower, "does not support reactions") ||
			strings.Contains(lower, "cannot operate in ")):
		safe = reason
	case strings.HasPrefix(lower, "no assumed service supports product "):
		safe = reason
	default:
		return ""
	}
	return truncateRunes(safe, maxAutoCandidateReasonRunes)
}

func safeAutoCandidateReasons(reasons []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, maxAutoCandidateReasons)
	for _, reason := range reasons {
		safe := safeAutoCandidateReason(reason)
		if safe == "" || seen[safe] {
			continue
		}
		seen[safe] = true
		out = append(out, safe)
		if len(out) >= maxAutoCandidateReasons {
			break
		}
	}
	return out
}

// autoAssignmentReason keeps the assign-a-facility instruction and adds
// concise, user-safe reasons for the owner's candidates that match the
// requested activity. Candidates for other activities and unknown error text
// are omitted.
func autoAssignmentReason(sel industryfac.FacilitySelection, activity string) string {
	base := strings.TrimSpace(sel.Reason)
	if base == "" {
		base = assignFacilityReason
	}
	var details []string
	for _, candidate := range sel.Candidates {
		if candidate.Activity != activity {
			continue
		}
		reasons := safeAutoCandidateReasons(candidate.Reasons)
		if len(reasons) == 0 {
			continue
		}
		name := strings.TrimSpace(candidate.Name)
		if name == "" {
			name = fmt.Sprintf("saved facility #%d", candidate.FacilityID)
		}
		details = append(details, truncateRunes(name, 80)+": "+strings.Join(reasons, "; "))
		if len(details) >= maxAutoCandidateDetails {
			break
		}
	}
	if len(details) == 0 {
		return truncateRunes(base, maxAutoAssignmentExplanationRunes)
	}
	return truncateRunes(base+" ("+strings.Join(details, " | ")+")", maxAutoAssignmentExplanationRunes)
}

func pinnedProductUnavailableSite(ctx context.Context, tx pgx.Tx, userID, explicitID, copiedID int64, neutral pipeline.Site) (pipeline.Site, error) {
	site := neutral
	site.Review = true
	id := explicitID
	subject := "Explicit facility"
	if explicitID > 0 {
		site.Source = string(industryfac.FacilitySourceExplicit)
	} else {
		id = copiedID
		site.Source = string(industryfac.FacilitySourceBlueprint)
		subject = "Copied blueprint facility"
	}
	site.ID = id
	name, err := industryfac.SessionFor(ctx, tx).SavedFacilityName(ctx, userID, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return pipeline.Site{}, err
	}
	name = strings.TrimSpace(name)
	site.Name = name
	if id > 0 {
		subject += fmt.Sprintf(" #%d", id)
	}
	if name != "" {
		subject += fmt.Sprintf(" (%s)", name)
	}
	site.Explanation = subject + " requires review: product classification unavailable"
	return site, nil
}

func missingProductClassification(ctx context.Context, tx pgx.Tx, userID int64, explicitID, copiedID int64, neutral pipeline.Site) (pipeline.Site, error) {
	if explicitID > 0 || copiedID > 0 {
		return pinnedProductUnavailableSite(ctx, tx, userID, explicitID, copiedID, neutral)
	}
	site := neutral
	site.Explanation = "warning: product classification unavailable; base neutral factors apply; review product classification and assign a facility"
	return site, nil
}

// prefetchPipelineRouteProducts batches product classification for the routes
// discovered while loading one job definition. It only prefetches products for
// activities where the account actually has saved candidates, preserving the
// early no-candidate path that never touches product/SDE classification.
func prefetchPipelineRouteProducts(ctx context.Context, tx pgx.Tx, userID int64, routes []pipeline.Route) error {
	if userID <= 0 || len(routes) == 0 {
		return nil
	}
	session := industryfac.SessionFor(ctx, tx)
	ctx = industryfac.WithSelectionSession(ctx, session)
	byActivity := map[string][]int64{}
	for _, route := range routes {
		var activity string
		switch route.Kind {
		case "blueprint":
			activity = "manufacturing"
		case "reaction":
			activity = "reaction"
		default:
			continue
		}
		if route.ProductID <= 0 {
			continue
		}
		byActivity[activity] = append(byActivity[activity], route.ProductID)
	}
	for _, activity := range []string{"manufacturing", "reaction"} {
		productIDs := byActivity[activity]
		if len(productIDs) == 0 {
			continue
		}
		hasCandidates, err := session.HasSavedFacilityActivity(ctx, userID, activity)
		if err != nil {
			return err
		}
		if !hasCandidates {
			continue
		}
		if err := session.PrefetchProducts(ctx, productIDs); err != nil {
			return err
		}
	}
	return nil
}

// ResolveInventionSite returns the saved facility ID chosen for automatic
// invention, or zero when no eligible site is configured. Science consumables
// use this site's physical location for stock allocation and transfers.
func ResolveInventionSite(ctx context.Context, tx pgx.Tx, userID int64) (int64, error) {
	facility, err := industryfac.SelectInventionFacility(ctx, tx, userID)
	if err != nil {
		return 0, err
	}
	return facility.ID, nil
}

// ResolveSite selects one saved facility for a pipeline route. Precedence is
// the explicit job site, then the copied blueprint/formula site, then automatic
// selection. Invalid explicit or copied sites require review and never fall
// back automatically; an automatic choice with no eligible site keeps neutral
// base factors and asks for a facility to be assigned.
func ResolveSite(ctx context.Context, tx pgx.Tx, userID int64, route pipeline.Route, explicitID, copiedID int64) (pipeline.Site, error) {
	neutral := neutralSite()
	if userID <= 0 || route.ProductID <= 0 || route.RecipeID <= 0 || explicitID < 0 || copiedID < 0 {
		return pipeline.Site{}, fmt.Errorf("invalid facility resolution request")
	}
	activity := ""
	switch route.Kind {
	case "blueprint":
		activity = "manufacturing"
	case "reaction":
		activity = "reaction"
	case "planetary":
		// Planetary industry uses schematics and cycles rather than industry
		// facilities, blueprint efficiency or rigs.
		neutral.Explanation = "Planetary industry does not use a saved manufacturing or reaction facility; base neutral factors apply."
		return neutral, nil
	default:
		return pipeline.Site{}, fmt.Errorf("invalid route kind %q", route.Kind)
	}

	session := industryfac.SessionFor(ctx, tx)
	ctx = industryfac.WithSelectionSession(ctx, session)
	pinned := explicitID > 0 || copiedID > 0
	if !pinned {
		// Avoid product/SDE classification work when the account has no saved
		// site configured for this activity at all.
		hasCandidates, err := session.HasSavedFacilityActivity(ctx, userID, activity)
		if err != nil {
			return pipeline.Site{}, err
		}
		if !hasCandidates {
			neutral.Explanation = assignFacilityReason
			return neutral, nil
		}
	}

	sel, err := industryfac.SelectSavedFacility(ctx, tx, industryfac.FacilitySelectionRequest{
		UserID:              userID,
		Activity:            activity,
		ProductID:           route.ProductID,
		ExplicitFacilityID:  explicitID,
		BlueprintFacilityID: copiedID,
	})
	if err != nil {
		var review *industryfac.ReviewRequiredError
		if errors.As(err, &review) {
			site := neutral
			site.ID = sel.FacilityID
			site.Name = sel.Name
			site.Source = string(sel.Source)
			site.Review = true
			site.Explanation = siteReviewExplanation(sel, review)
			return site, nil
		}
		// SelectSavedFacility loads product classification before any facility
		// selection. A missing published type/group is wrapped pgx.ErrNoRows;
		// distinguish it from real SQL failures to show review/neutral advice.
		if errors.Is(err, pgx.ErrNoRows) {
			return missingProductClassification(ctx, tx, userID, explicitID, copiedID, neutral)
		}
		return pipeline.Site{}, err
	}

	site := pipeline.Site{
		ID:       sel.FacilityID,
		Name:     sel.Name,
		Source:   string(sel.Source),
		Material: sel.Factors.Material,
		Time:     sel.Factors.Time,
		Cost:     sel.Factors.Cost,
		Review:   sel.Review,
	}
	if sel.Status == industryfac.FacilitySelected {
		if !finiteFactor(site.Material) || !finiteFactor(site.Time) || !finiteFactor(site.Cost) {
			site = neutral
			site.ID = sel.FacilityID
			site.Name = sel.Name
			site.Source = string(sel.Source)
			site.Review = true
			site.Explanation = "Facility factors are unavailable; review the saved fitting."
			return site, nil
		}
		site.Explanation = siteSelectionExplanation(sel)
		return site, nil
	}

	// Automatic selection had no eligible site: keep base estimates and say
	// that a facility must be assigned, including why the owner's own
	// matching-activity candidates were ineligible. No unrelated site is
	// pretended to win.
	site = neutral
	site.Source = string(sel.Source)
	site.Explanation = autoAssignmentReason(sel, activity)
	return site, nil
}
