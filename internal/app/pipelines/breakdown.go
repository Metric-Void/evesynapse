package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

type inputView struct {
	Name, ProducerKey   string
	ProductID, Quantity int64
	DestinationID       int64
	DestinationName     string
	ProducerIndex       int
	ProducerShared      bool
	LiveQuantity        int64
	LiveKnown           bool
	Blocker             string
	// Stored market facts for Breakdown display only. Missing data reads
	// Unavailable and is never counted as zero.
	Price, Value, Volume string
}

type provenanceView struct {
	Kind, TypeName, Source, Consumer, Destination string
	TypeID, Quantity                              int64
	Incoming, Transfer, LocationUnknown           bool
	JobID, InstallerID, PriorJobID                int64
	Status, Timing                                string
	JobList                                       []jobEvidenceView
}

type jobEvidenceView struct {
	JobID, InstallerID int64
	Status             string
	EndDate            time.Time
}

type overrideView struct {
	TargetID                                           int64
	ME, TE, MaxRuns, FacilityID, DecryptorID, OriginID string
	ScienceMode                                        string
}

type stepView struct {
	pipeline.Step
	Name string
	// DisplayName and DisplayProductID are what the row shows: an unrefined
	// step runs the paired raw formula, so its row carries the raw item's
	// stored SDE name and icon. Name and ProductID stay the logical product
	// for forms, pickers, quantities and calculations.
	DisplayName       string
	DisplayProductID  int64
	Inputs            []inputView
	Overrides         []overrideView
	Origins           []originOption
	Conversion        *conversionView
	LiveRuns          int64
	LiveOutput        int64
	ResidualSplit     string
	Shortened         bool
	Covered           bool
	StockCovered      bool
	FinishReason      string
	SupplyFacts       bool
	Requested         int64
	AllocatedHangar   int64
	AllocatedIncoming int64
	Remaining         int64
	BatchExcess       int64
	LeftInPool        int64
	State             string
	Blockers          []string
	Provenance        []provenanceView
	Jobs              []jobEvidenceView
	// Step 10 Breakdown tree facts. Shared marks a batch consumed more than
	// once or by more than one target; Search carries descendant names so a
	// parent step stays visible when a child matches the filter.
	Shared        bool
	ConsumerCount int
	Search        string
	Price         string
	Value         string
	Volume        string
	UnitVolume    string
	PriceKnown    bool
	VolumeKnown   bool
}

// conversionView describes an unrefined reaction step: the raw formula that
// is actually run and the reprocessing recovery of its unrefined output.
// Formula fields are formula (blueprint type) IDs; RawProductID is the
// unrefined item. Quantities are gross for the step, not hangar stock.
type conversionView struct {
	NormalFormula, RawFormula, RawProductID int64
	RawQuantity, Remainder, Output          int64
	RawName, ScrapPct                       string
	Byproducts                              []recoveryView
}

type recoveryView struct {
	TypeID, Quantity int64
	Name             string
}

type recipeChoice struct {
	ProductID int64
	Kind      string
	RecipeID  int64
	Make      bool
}

// blueprintDefaultView shadows the stored nullable IDs with plain int64 zeros
// so templates can test them directly without pointer truthiness.
type blueprintDefaultView struct {
	pipeline.BlueprintDefault
	FacilityID      int64
	DecryptorTypeID int64
	OriginID        int64
}

// defaultsPreviewView shows only the copied blueprint defaults a reapply
// would change. Reaction routes and scrap efficiency are account settings
// that every job reads directly, so they are never copied or previewed here.
// BeforeRules and AfterRules list only scoped group rules; exact recipe rows
// stay in Before and After so a rule snapshot that also carries exact rows
// never duplicates them or renders a scoped recipe #0.
type defaultsPreviewView struct {
	Token                   string
	Before, After           []blueprintDefaultView
	BeforeRules, AfterRules []scopedDefaultPreviewView
	Preserved               []string
}

// scopedDefaultPreviewView is one scoped group rule in the reapply preview.
// Scope holds the stored key, ScopeName the human-readable group label from
// pipeline.BlueprintDefaultScopes, and ScopeKind the group's activity kind.
type scopedDefaultPreviewView struct {
	Scope, ScopeName, ScopeKind string
	blueprintDefaultView
}

func scrapPercentString(yield float64) string {
	if math.IsNaN(yield) || math.IsInf(yield, 0) {
		return "0"
	}
	pct := math.Round(yield*100*1e6) / 1e6
	return strconv.FormatFloat(pct, 'f', -1, 64)
}

// formatBreakdownSplit formats each number in a run split such as
// "2*1000+500" without changing its operators or count-first notation.
// Display quantities use the shared thousands formatter; form values, IDs
// and already-formatted prices never go through it.
func formatBreakdownSplit(split string) string {
	return breakdownSplitDigits.ReplaceAllStringFunc(split, func(token string) string {
		n, err := strconv.ParseInt(token, 10, 64)
		if err != nil {
			return token
		}
		return esi.FormatInt(n)
	})
}

func (s stepView) ResidualSplitDisplay() string {
	return formatBreakdownSplit(s.ResidualSplit)
}

func (t breakdownTarget) SharedCountText() string {
	return esi.FormatInt(int64(t.SharedCount))
}

// conversionViewForStep maps one engine unrefined batch to its display view.
// Names are supplied from the render's batched type lookup.
func conversionViewForStep(step pipeline.Step, names map[int64]string) *conversionView {
	batch := step.Unrefined
	if batch == nil {
		return nil
	}
	rawFormula := batch.Pair.RawFormula
	if rawFormula <= 0 {
		rawFormula = step.RecipeID
	}
	var byproducts []recoveryView
	if len(batch.Byproducts) > 0 {
		byproducts = make([]recoveryView, 0, len(batch.Byproducts))
		for _, item := range batch.Byproducts {
			byproducts = append(byproducts, recoveryView{
				TypeID: item.TypeID, Quantity: item.Quantity,
				Name: displayName(names, item.TypeID),
			})
		}
	}
	return &conversionView{
		NormalFormula: batch.Pair.NormalFormula, RawFormula: rawFormula,
		RawProductID: batch.Pair.RawProductID,
		RawQuantity:  batch.RawQuantity, Remainder: batch.Remainder, Output: batch.Output,
		RawName: displayName(names, batch.Pair.RawProductID), ScrapPct: scrapPercentString(batch.ScrapYield),
		Byproducts: byproducts,
	}
}

// buildConversionViews builds every step's conversion in one pass so Plan
// lines and Breakdown step rows share the same batched lookup.
func buildConversionViews(steps []pipeline.Step, names map[int64]string) map[string]*conversionView {
	out := make(map[string]*conversionView)
	for _, step := range steps {
		if view := conversionViewForStep(step, names); view != nil {
			out[step.Key] = view
		}
	}
	return out
}

// rawRowIdentity picks the name and type ID a step row shows. An unrefined
// step actually runs the paired raw formula, so its row shows the raw item's
// stored SDE name and icon; every other step shows its own product. Only the
// displayed identity changes: the logical product ID and name stay on the
// step for forms, pickers, quantities and calculations.
func rawRowIdentity(productID int64, productName string, conversion *conversionView) (string, int64) {
	if conversion != nil && conversion.RawProductID > 0 && strings.TrimSpace(conversion.RawName) != "" {
		return conversion.RawName, conversion.RawProductID
	}
	return productName, productID
}

func pointerValue(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

var (
	errorProductPattern  = regexp.MustCompile(`(?i)product\s+#?\s*([0-9]+)`)
	errorOverflowPattern = regexp.MustCompile(`(?i)overflow\s+for\s+#?([0-9]+)`)
	cyclePathPattern     = regexp.MustCompile(`(?i)^\s*recipe cycle:\s*([0-9]+(?:\s*->\s*[0-9]+)+)\s*$`)
	sdeTimePattern       = regexp.MustCompile(`(?i)^\s*(reaction|planetary)\s+recipe\s+([0-9]+)\s+for\s+product\s+([0-9]+)\s+has\s+no\s+stored\s+(duration|cycle\s+time)\s*$`)
	breakdownSplitDigits = regexp.MustCompile(`[0-9]+`)
)

func errorProductID(message string) int64 {
	for _, pattern := range []*regexp.Regexp{errorProductPattern, errorOverflowPattern} {
		if match := pattern.FindStringSubmatch(message); len(match) >= 2 {
			if id := positive(match[1]); id > 0 {
				return id
			}
		}
	}
	return 0
}

func normalizeCyclePath(raw string) string {
	parts := strings.Split(raw, "->")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, " -> ")
}

// planErrorDiagnostic maps known layout failures to actionable text. Unknown
// storage errors keep a generic message so SQL details never reach the page.
func planErrorDiagnostic(err error) string {
	if err == nil {
		return "Could not calculate this plan. Check the stored recipes, quantities and line limits."
	}
	text := strings.ToLower(err.Error())
	productID := errorProductID(err.Error())
	if match := sdeTimePattern.FindStringSubmatch(err.Error()); len(match) == 5 {
		kind := strings.ToLower(match[1])
		recipeID, productID := match[2], match[3]
		missing := "duration"
		if strings.EqualFold(strings.Join(strings.Fields(match[4]), " "), "cycle time") {
			missing = "cycle time"
		}
		return fmt.Sprintf("Stored SDE data has no %s for %s recipe #%s (product Type #%s). Check the SDE import or reapply defaults.", missing, kind, recipeID, productID)
	}
	switch {
	case strings.Contains(text, "scrap yield") || strings.Contains(text, "scrap efficiency") || strings.Contains(text, "zero yield"):
		if productID > 0 {
			return fmt.Sprintf("The selected unrefined reaction route for Type #%d has zero or invalid scrap reprocessing efficiency. Set a positive scrap efficiency in Reprocessing Settings, or switch the route to normal on Unrefined Reactions.", productID)
		}
		return "The selected unrefined reaction route has zero or invalid scrap reprocessing efficiency. Set a positive scrap efficiency in Reprocessing Settings, or switch the route to normal on Unrefined Reactions."
	case strings.Contains(text, "unrefined reaction") && strings.Contains(text, "ambiguous"):
		if productID > 0 {
			return fmt.Sprintf("The selected unrefined reaction route for Type #%d is ambiguous because more than one reaction pair matches. Review the route on Unrefined Reactions.", productID)
		}
		return "The selected unrefined reaction route is ambiguous because more than one reaction pair matches. Review the route on Unrefined Reactions."
	case strings.Contains(text, "unrefined reaction") && (strings.Contains(text, "stale") || strings.Contains(text, "unavailable")):
		if productID > 0 {
			return fmt.Sprintf("The saved unrefined reaction route or formula for Type #%d is stale or unavailable in stored SDE data. Choose the route again on Unrefined Reactions.", productID)
		}
		return "The saved unrefined reaction route or formula is stale or unavailable in stored SDE data. Choose the route again on Unrefined Reactions."
	case strings.Contains(text, "unrefined reaction"):
		if productID > 0 {
			return fmt.Sprintf("The selected unrefined reaction route for Type #%d is incomplete or invalid in stored SDE data. Review the route on Unrefined Reactions.", productID)
		}
		return "The selected unrefined reaction route is incomplete or invalid in stored SDE data. Review the route on Unrefined Reactions."
	case strings.Contains(text, "cycle"):
		if match := cyclePathPattern.FindStringSubmatch(err.Error()); len(match) > 1 {
			return fmt.Sprintf("The selected recipes form a cycle: %s. Change one Make/Buy choice or remove the circular recipe.", normalizeCyclePath(match[1]))
		}
		if productID > 0 {
			return fmt.Sprintf("The selected recipes form a cycle at Type #%d. Change one Make/Buy choice or remove the circular recipe.", productID)
		}
		return "The selected recipes form a cycle. Change one Make/Buy choice or remove the circular recipe."
	case strings.Contains(text, "too many plan nodes"):
		return fmt.Sprintf("The plan needs more than the maximum %d recipe nodes. Reduce targets or buy more ingredients.", pipeline.MaxGrossNodes)
	case strings.Contains(text, "too many plan edges"):
		return fmt.Sprintf("The plan needs more than the maximum %d material dependencies. Buy or remove some ingredients.", pipeline.MaxGrossEdges)
	case strings.Contains(text, "too many plan lines"):
		return fmt.Sprintf("The plan needs more than the maximum %d production lines. Reduce runs or lines, or remove a target.", pipeline.MaxGrossLines)
	case strings.Contains(text, "overflow"):
		if productID > 0 {
			return fmt.Sprintf("A quantity or time calculation overflowed at Type #%d. Lower the runs or line counts, or remove a target.", productID)
		}
		return "A quantity or time calculation overflowed. Lower the runs or line counts, or remove a target."
	case strings.Contains(text, "facility"):
		return "The job references an invalid or unavailable facility. Check the target and copied default facility choices."
	case strings.Contains(text, "invalid copied"):
		return "The job's copied blueprint defaults are invalid. Reapply defaults or update the job's targets."
	case strings.Contains(text, "unavailable") || strings.Contains(text, "mismatched") ||
		strings.Contains(text, "missing") || strings.Contains(text, "no stored inputs") ||
		strings.Contains(text, "not a published") || strings.Contains(text, "invalid route"):
		if productID > 0 {
			return fmt.Sprintf("A selected recipe for Type #%d is unavailable or incomplete in stored SDE data. Check the target recipe and product IDs, or reapply defaults.", productID)
		}
		return "A selected recipe is unavailable or incomplete in stored SDE data. Check the target recipes, or reapply defaults."
	case strings.Contains(text, "invalid target") || strings.Contains(text, "invalid recipe") ||
		strings.Contains(text, "invalid material") || strings.Contains(text, "invalid line"):
		return "The job has invalid target, recipe or line settings. Check the target fields, quantities and copied defaults."
	default:
		return "Could not calculate this plan. Check the stored recipes, quantities and line limits."
	}
}

// scienceSummaryText derives the target-row estimate from the layout's
// Science requirement instead of recomputing a separate aggregate estimate.
func scienceSummaryText(req pipeline.ScienceRequirement) string {
	warning := strings.TrimSpace(req.Warning)
	if req.Mode == "existing" {
		summary := "Existing blueprint copy selected; no invention is planned."
		if req.RequiredCopies > 0 && req.RunsPerCopy > 0 {
			summary = fmt.Sprintf("Existing blueprint copies: %d copies for %d runs each; no invention is planned.", req.RequiredCopies, req.RunsPerCopy)
		}
		if warning != "" {
			summary += " " + warning
		}
		return summary
	}
	if req.Attempts <= 0 && req.RequiredCopies <= 0 {
		return warning
	}
	summary := fmt.Sprintf("Estimated invention: %d attempts for %d copies (%d runs each), %.0f%% success per attempt before skills.",
		req.Attempts, req.RequiredCopies, req.RunsPerCopy, req.Probability*100)
	switch req.Mode {
	case "copy":
		summary += " Source blueprints are copied first."
	case "invent":
		summary += " Input BPC runs or a relic are consumed per attempt."
	}
	if warning != "" {
		summary += " " + warning
	}
	return summary
}

func applyTargetScienceSummaries(v *view, science []pipeline.ScienceRequirement) {
	if len(v.TargetRows) == 0 || len(science) == 0 {
		return
	}
	byTarget := make(map[int64]pipeline.ScienceRequirement, len(science))
	for _, req := range science {
		if targetID := stepTargetID(req.StepKey); targetID > 0 {
			byTarget[targetID] = req
		}
	}
	for i := range v.TargetRows {
		targetID := positive(v.TargetRows[i].ID)
		if targetID == 0 {
			continue
		}
		if req, ok := byTarget[targetID]; ok {
			v.TargetRows[i].InventionSummary = scienceSummaryText(req)
		} else {
			v.TargetRows[i].InventionSummary = ""
		}
	}
}

func planFailureDiagnostic(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"recipe cycle", "too many plan", "overflow", "selected recipe for product",
		"no stored inputs", "invalid copied", "disappeared during layout",
		"missing producer", "invalid recipe for product", "invalid recipe line settings",
		"not a published", "has no stored duration", "has no stored cycle time",
		"selected unrefined reaction", "unrefined reaction", "scrap yield", "scrap efficiency", "zero yield", "invalid raw reaction",
	} {
		if strings.Contains(text, marker) {
			return planErrorDiagnostic(err), true
		}
	}
	return "", false
}

func previewDefaultsForView(preview pipeline.DefaultsPreview) *defaultsPreviewView {
	out := &defaultsPreviewView{
		Token:       preview.Token,
		BeforeRules: previewScopedRulesForView(preview.BeforeRules),
		AfterRules:  previewScopedRulesForView(preview.AfterRules),
	}
	convert := func(list []pipeline.BlueprintDefault) []blueprintDefaultView {
		views := make([]blueprintDefaultView, len(list))
		for i, item := range list {
			views[i] = previewDefaultForView(item)
		}
		return views
	}
	out.Before = convert(preview.Before)
	out.After = convert(preview.After)
	return out
}

func previewDefaultForView(item pipeline.BlueprintDefault) blueprintDefaultView {
	return blueprintDefaultView{
		BlueprintDefault: item,
		FacilityID:       pointerValue(item.FacilityID),
		DecryptorTypeID:  pointerValue(item.DecryptorTypeID),
		OriginID:         pointerValue(item.OriginID),
	}
}

// previewScopedRulesForView keeps only scoped rules from a preview rules
// snapshot. The snapshot also lists exact recipe rows; those already render
// from Before/After, so skipping them avoids duplicates and recipe #0 rows.
// Rows follow pipeline.BlueprintDefaultScopes display order.
func previewScopedRulesForView(changes []pipeline.BlueprintDefaultChange) []scopedDefaultPreviewView {
	byScope := make(map[string]pipeline.BlueprintDefaultChange, len(changes))
	for _, change := range changes {
		scope := strings.TrimSpace(change.Scope)
		if scope == "" {
			continue
		}
		if _, exists := byScope[scope]; exists {
			continue
		}
		byScope[scope] = change
	}
	if len(byScope) == 0 {
		return nil
	}
	scopes := pipeline.BlueprintDefaultScopes()
	out := make([]scopedDefaultPreviewView, 0, len(byScope))
	for _, scope := range scopes {
		change, ok := byScope[scope.Key]
		if !ok {
			continue
		}
		delete(byScope, scope.Key)
		d := change.Default
		d.RecipeKind, d.RecipeID = "", 0
		out = append(out, scopedDefaultPreviewView{
			Scope:     scope.Key,
			ScopeName: scope.Name,
			ScopeKind: scope.Kind,
			blueprintDefaultView: blueprintDefaultView{
				BlueprintDefault: d,
				FacilityID:       pointerValue(d.FacilityID),
				DecryptorTypeID:  pointerValue(d.DecryptorTypeID),
				OriginID:         pointerValue(d.OriginID),
			},
		})
	}
	return out
}

type siteResolutionKey struct {
	userID               int64
	route                pipeline.Route
	explicitID, copiedID int64
}

type siteResolution struct {
	site pipeline.Site
	err  error
}

// memoizedStore returns a Store copy whose exact site resolutions are cached
// for one render only. The cache is scoped to the same user, route and
// explicit/copied IDs, never shared between requests.
func memoizedStore(store pipeline.Store) pipeline.Store {
	resolve := store.ResolveSite
	if resolve == nil {
		return store
	}
	cache := map[siteResolutionKey]siteResolution{}
	store.ResolveSite = func(ctx context.Context, tx pgx.Tx, userID int64, route pipeline.Route, explicitID, copiedID int64) (pipeline.Site, error) {
		key := siteResolutionKey{userID: userID, route: route, explicitID: explicitID, copiedID: copiedID}
		if hit, ok := cache[key]; ok {
			return hit.site, hit.err
		}
		site, err := resolve(ctx, tx, userID, route, explicitID, copiedID)
		cache[key] = siteResolution{site: site, err: err}
		return site, err
	}
	return store
}

func normalizeView(raw string) string {
	switch strings.TrimSpace(raw) {
	case "breakdown", "purchase", "preparation":
		return strings.TrimSpace(raw)
	default:
		return "plan"
	}
}

func requestedView(r *http.Request) string {
	if r.PostForm != nil {
		if raw := strings.TrimSpace(r.PostForm.Get("view")); raw != "" {
			return normalizeView(raw)
		}
	}
	return normalizeView(r.URL.Query().Get("view"))
}

func validScienceMode(mode string) bool {
	switch mode {
	case "", "existing", "invent", "copy":
		return true
	default:
		return false
	}
}

func formValue(values map[string][]string, key string) (string, bool) {
	list, ok := values[key]
	if !ok || len(list) == 0 {
		return "", false
	}
	return list[0], true
}

func jobNoteFormValue(values map[string][]string) (string, bool) {
	if value, ok := formValue(values, "job_note"); ok {
		return value, true
	}
	return formValue(values, "note")
}

func parseStepLineAction(values map[string][]string) (string, string, string, error) {
	lineKey := strings.TrimSpace(formGet(values, "line_key"))
	action := strings.TrimSpace(formGet(values, "line_action"))
	stepKey := strings.TrimSpace(formGet(values, "step_key"))
	signature := strings.TrimSpace(formGet(values, "signature"))
	if lineKey != "step" {
		return "", "", "", fmt.Errorf("line_key must be step")
	}
	switch action {
	case "start", "finish", "reset":
	default:
		return "", "", "", fmt.Errorf("invalid line action")
	}
	if stepKey == "" || signature == "" {
		return "", "", "", fmt.Errorf("invalid step line")
	}
	return stepKey, signature, action, nil
}

func validateJobNote(note string) error {
	if utf8.RuneCountInString(note) > 4000 {
		return fmt.Errorf("job note is too long")
	}
	return nil
}

func parseOptionalInt32(raw string, min, max int64) (*int32, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < min || n > max {
		return nil, fmt.Errorf("invalid value")
	}
	value := int32(n)
	return &value, nil
}

func parseOptionalInt64(raw string, min int64) (*int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < min {
		return nil, fmt.Errorf("invalid value")
	}
	return &n, nil
}

func parseOverrideForm(values map[string][]string) (pipeline.Override, error) {
	var override pipeline.Override
	targetID := int64(0)
	if rawTarget, ok := formValue(values, "target_id"); ok && strings.TrimSpace(rawTarget) != "" {
		parsed, err := strconv.ParseInt(strings.TrimSpace(rawTarget), 10, 64)
		if err != nil || parsed != 0 {
			return override, fmt.Errorf("invalid override")
		}
		targetID = parsed
	}
	var err error
	rawProduct, ok := formValue(values, "product_id")
	productID := positive(rawProduct)
	if !ok || productID == 0 {
		return override, fmt.Errorf("invalid override")
	}
	override.TargetID, override.ProductID = targetID, productID
	if override.MaterialEfficiency, err = parseOptionalInt32(formGet(values, "me"), 0, 10); err != nil {
		return pipeline.Override{}, err
	}
	if override.TimeEfficiency, err = parseOptionalInt32(formGet(values, "te"), 0, 20); err != nil {
		return pipeline.Override{}, err
	}
	if override.MaxRunsPerLine, err = parseOptionalInt64(formGet(values, "max_runs"), 1); err != nil {
		return pipeline.Override{}, err
	}
	if override.FacilityID, err = parseOptionalInt64(formGet(values, "facility"), 0); err != nil {
		return pipeline.Override{}, err
	}
	if override.DecryptorTypeID, err = parseOptionalInt64(formGet(values, "decryptor"), 0); err != nil {
		return pipeline.Override{}, err
	}
	if override.OriginID, err = parseOptionalInt64(formGet(values, "origin"), 1); err != nil {
		return pipeline.Override{}, err
	}
	mode := strings.TrimSpace(formGet(values, "science_mode"))
	if !validScienceMode(mode) {
		return pipeline.Override{}, fmt.Errorf("invalid science mode")
	}
	override.ScienceMode = mode
	return override, nil
}

func formGet(values map[string][]string, key string) string {
	value, _ := formValue(values, key)
	return value
}

func formatInt32Ptr(value *int32) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(int64(*value), 10)
}

func formatInt64Ptr(value *int64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}

func displayName(names map[int64]string, id int64) string {
	if name := strings.TrimSpace(names[id]); name != "" {
		return name
	}
	return fmt.Sprintf("Type #%d", id)
}

func loadTypeNames(ctx context.Context, q recipeQuerier, ids []int64) (map[int64]string, error) {
	names := map[int64]string{}
	if len(ids) == 0 {
		return names, nil
	}
	seen := make(map[int64]bool, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return names, nil
	}
	rows, err := q.Query(ctx, `SELECT type_id,name FROM sde_types WHERE type_id=ANY($1::bigint[])`, unique)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	return names, rows.Err()
}

func loadLayoutNames(ctx context.Context, tx pgx.Tx, layout pipeline.Layout) (map[int64]string, map[int64]int64, error) {
	var ids []int64
	for _, row := range layout.Rows {
		ids = append(ids, row.TypeID)
	}
	for _, line := range layout.Lines {
		ids = append(ids, line.ProductID)
	}
	for _, step := range layout.Steps {
		ids = append(ids, step.ProductID)
		if step.Unrefined != nil {
			ids = append(ids, step.Unrefined.Pair.ProductID, step.Unrefined.Pair.RawProductID)
			for _, item := range step.Unrefined.Byproducts {
				ids = append(ids, item.TypeID)
			}
		}
	}
	for _, edge := range layout.Edges {
		ids = append(ids, edge.ProductID)
	}
	names := map[int64]string{}
	groups := map[int64]int64{}
	if len(ids) == 0 {
		return names, groups, nil
	}
	seen := make(map[int64]bool, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return names, groups, nil
	}
	rows, err := tx.Query(ctx, `SELECT type_id,name,group_id FROM sde_types WHERE type_id=ANY($1::bigint[])`, unique)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, groupID int64
		var name string
		if err := rows.Scan(&id, &name, &groupID); err != nil {
			return nil, nil, err
		}
		names[id] = name
		groups[id] = groupID
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return names, groups, nil
}

func overrideViewsForStep(step pipeline.Step, overrides []pipeline.Override) []overrideView {
	if step.Root {
		return nil
	}
	var override pipeline.Override
	for _, candidate := range overrides {
		if candidate.ProductID == step.ProductID && candidate.TargetID == 0 {
			override = candidate
			break
		}
	}
	return []overrideView{{
		TargetID:    0,
		ME:          formatInt32Ptr(override.MaterialEfficiency),
		TE:          formatInt32Ptr(override.TimeEfficiency),
		MaxRuns:     formatInt64Ptr(override.MaxRunsPerLine),
		FacilityID:  formatInt64Ptr(override.FacilityID),
		DecryptorID: formatInt64Ptr(override.DecryptorTypeID),
		OriginID:    formatInt64Ptr(override.OriginID),
		ScienceMode: override.ScienceMode,
	}}
}

func buildStepViews(ctx context.Context, tx pgx.Tx, layout pipeline.Layout, overrides []pipeline.Override,
	names map[int64]string, originCache map[int64][]originOption) ([]stepView, error) {
	return buildStepViewsWithOrigins(ctx, tx, layout, overrides, names, originCache, true)
}

// buildStepViewsWithoutOrigins builds step rows for views such as Preparation
// that never render invention controls, avoiding origin lookups entirely.
func buildStepViewsWithoutOrigins(ctx context.Context, tx pgx.Tx, layout pipeline.Layout,
	overrides []pipeline.Override, names map[int64]string) ([]stepView, error) {
	return buildStepViewsWithOrigins(ctx, tx, layout, overrides, names, nil, false)
}

func buildStepViewsWithOrigins(ctx context.Context, tx pgx.Tx, layout pipeline.Layout, overrides []pipeline.Override,
	names map[int64]string, originCache map[int64][]originOption, wantOrigins bool) ([]stepView, error) {
	if wantOrigins {
		if originCache == nil {
			originCache = map[int64][]originOption{}
		}
		var missing []int64
		seen := make(map[int64]bool)
		for _, step := range layout.Steps {
			if step.Kind != "blueprint" {
				continue
			}
			if _, ok := originCache[step.RecipeID]; ok {
				continue
			}
			if seen[step.RecipeID] {
				continue
			}
			seen[step.RecipeID] = true
			missing = append(missing, step.RecipeID)
		}
		if len(missing) > 0 {
			loaded, err := loadOriginOptionsBatch(ctx, tx, missing)
			if err != nil {
				return nil, err
			}
			for _, recipeID := range missing {
				originCache[recipeID] = loaded[recipeID]
			}
		}
	}
	views := make([]stepView, len(layout.Steps))
	byKey := make(map[string]int, len(layout.Steps))
	conversions := buildConversionViews(layout.Steps, names)
	consumerCounts := make(map[string]int)
	for _, edge := range layout.Edges {
		if !edge.Science && edge.ProducerKey != "" {
			consumerCounts[edge.ProducerKey]++
		}
	}
	for i, step := range layout.Steps {
		views[i] = stepView{Step: step, Name: displayName(names, step.ProductID), Conversion: conversions[step.Key]}
		views[i].DisplayName, views[i].DisplayProductID = rawRowIdentity(step.ProductID, views[i].Name, views[i].Conversion)
		views[i].ConsumerCount = consumerCounts[step.Key]
		views[i].Shared = len(step.TargetIDs) > 1 || views[i].ConsumerCount > 1
		byKey[step.Key] = i
		if step.Kind == "blueprint" && wantOrigins {
			options, ok := originCache[step.RecipeID]
			if !ok {
				var err error
				options, err = loadOriginOptions(ctx, tx, step.RecipeID)
				if err != nil {
					return nil, err
				}
				originCache[step.RecipeID] = options
			}
			views[i].Origins = options
		}
		views[i].Overrides = overrideViewsForStep(step, overrides)
	}
	for _, edge := range layout.Edges {
		if edge.Science {
			continue
		}
		index, ok := byKey[edge.ConsumerKey]
		if !ok {
			continue
		}
		producerIndex := -1
		if edge.ProducerKey != "" {
			if i, ok := byKey[edge.ProducerKey]; ok {
				producerIndex = i
			}
		}
		views[index].Inputs = append(views[index].Inputs, inputView{
			Name: displayName(names, edge.ProductID), ProducerKey: edge.ProducerKey,
			ProductID: edge.ProductID, Quantity: edge.Quantity, DestinationID: edge.DestinationID,
			ProducerIndex: producerIndex,
		})
	}
	return views, nil
}

func applyLineSites(lines []lineView, steps []pipeline.Step) {
	byKey := make(map[string]pipeline.Step, len(steps))
	for _, step := range steps {
		byKey[step.Key] = step
	}
	for i := range lines {
		if step, ok := byKey[lines[i].StepKey]; ok {
			lines[i].Kind = step.Kind
			if step.Kind == "planetary" {
				lines[i].SiteName = ""
				lines[i].Site = pipeline.Site{}
				lines[i].SiteReview = false
				continue
			}
			lines[i].SiteName = step.Site.Name
			lines[i].Site = step.Site
			lines[i].SiteReview = step.Site.Review
		}
	}
}

func decodeCopiedDefaults(raw []byte) ([]pipeline.BlueprintDefault, error) {
	var snapshot struct {
		Blueprints []pipeline.BlueprintDefault `json:"blueprints"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			return nil, fmt.Errorf("invalid copied blueprint defaults")
		}
	}
	return snapshot.Blueprints, nil
}

func loadCopiedDefaults(ctx context.Context, tx pgx.Tx, userID, jobID int64) ([]pipeline.BlueprintDefault, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT copied_defaults FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, jobID, userID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pipeline.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodeCopiedDefaults(raw)
}

func loadCurrentDefaults(ctx context.Context, q recipeQuerier, userID int64) ([]pipeline.BlueprintDefault, error) {
	rows, err := q.Query(ctx, `SELECT recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,
		max_runs_per_line,decryptor_type_id,origin_id,facility_id FROM pipeline_blueprint_defaults
		WHERE user_id=$1 ORDER BY recipe_kind,recipe_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pipeline.BlueprintDefault
	for rows.Next() {
		var d pipeline.BlueprintDefault
		if err := rows.Scan(&d.RecipeKind, &d.RecipeID, &d.MakeProduct, &d.MaterialEfficiency,
			&d.TimeEfficiency, &d.MaxRunsPerLine, &d.DecryptorTypeID, &d.OriginID, &d.FacilityID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func defaultsByKey(defaults []pipeline.BlueprintDefault) map[string]pipeline.BlueprintDefault {
	out := make(map[string]pipeline.BlueprintDefault, len(defaults))
	for _, d := range defaults {
		out[d.RecipeKind+":"+strconv.FormatInt(d.RecipeID, 10)] = d
	}
	return out
}

func loadRecipeChoiceDetails(ctx context.Context, tx pgx.Tx, jobID int64) ([]recipeChoice, error) {
	rows, err := tx.Query(ctx, `SELECT product_type_id,recipe_kind,recipe_id,make_product
		FROM pipeline_recipe_choices WHERE job_id=$1 ORDER BY product_type_id`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []recipeChoice
	for rows.Next() {
		var choice recipeChoice
		if err := rows.Scan(&choice.ProductID, &choice.Kind, &choice.RecipeID, &choice.Make); err != nil {
			return nil, err
		}
		out = append(out, choice)
	}
	return out, rows.Err()
}

type previewNameData struct {
	types      map[int64]string
	recipes    map[int64]string
	facilities map[int64]string
	decryptors map[int64]string
}

func loadPreviewNameData(ctx context.Context, tx pgx.Tx, preview pipeline.DefaultsPreview, job pipeline.Job,
	layout *pipeline.Layout, overrides []pipeline.Override, choices []recipeChoice,
	facilities []db.UserIndustryFacility, decryptors []pipeline.Decryptor) (previewNameData, error) {
	kinds := map[int64]string{}
	recipeIDs := map[int64]bool{}
	addRecipe := func(kind string, id int64) {
		if id <= 0 {
			return
		}
		if _, exists := kinds[id]; !exists {
			kinds[id] = kind
		}
		if !recipeIDs[id] {
			recipeIDs[id] = true
		}
	}
	for _, d := range append(append([]pipeline.BlueprintDefault(nil), preview.Before...), preview.After...) {
		addRecipe(d.RecipeKind, d.RecipeID)
	}
	for _, target := range job.Targets {
		addRecipe(target.RecipeKind, target.RecipeID)
	}
	for _, choice := range choices {
		addRecipe(choice.Kind, choice.RecipeID)
	}
	if layout != nil {
		for _, route := range layout.Routes {
			addRecipe(route.Kind, route.RecipeID)
		}
		for _, step := range layout.Steps {
			addRecipe(step.Kind, step.RecipeID)
		}
	}
	var ids []int64
	seenType := map[int64]bool{}
	var originIDs []int64
	seenOrigin := map[int64]bool{}
	addProduct := func(id int64) {
		if id > 0 && !seenType[id] {
			seenType[id] = true
			ids = append(ids, id)
		}
	}
	addOrigin := func(id int64) {
		if id <= 0 {
			return
		}
		addProduct(id)
		if !seenOrigin[id] {
			seenOrigin[id] = true
			originIDs = append(originIDs, id)
		}
	}
	for _, d := range append(append([]pipeline.BlueprintDefault(nil), preview.Before...), preview.After...) {
		if d.OriginID != nil {
			addOrigin(*d.OriginID)
		}
	}
	for _, change := range append(append([]pipeline.BlueprintDefaultChange(nil), preview.BeforeRules...), preview.AfterRules...) {
		if strings.TrimSpace(change.Scope) == "" {
			continue
		}
		if change.Default.OriginID != nil {
			addOrigin(*change.Default.OriginID)
		}
	}
	for _, target := range job.Targets {
		addProduct(target.ProductID)
		if target.OriginID != nil {
			addOrigin(*target.OriginID)
		}
	}
	for _, override := range overrides {
		addProduct(override.ProductID)
		if override.OriginID != nil {
			addOrigin(*override.OriginID)
		}
	}
	for _, choice := range choices {
		addProduct(choice.ProductID)
	}
	typeNames, err := loadTypeNames(ctx, tx, ids)
	if err != nil {
		return previewNameData{}, err
	}
	var recipeIDList []int64
	for id := range recipeIDs {
		recipeIDList = append(recipeIDList, id)
	}
	display, err := loadRecipeDisplayInfo(ctx, tx, recipeIDList)
	if err != nil {
		return previewNameData{}, err
	}
	recipeNames := make(map[int64]string, len(recipeIDs)+len(ids))
	for _, id := range recipeIDList {
		info, ok := display[id]
		if ok && strings.TrimSpace(info.RecipeName) != "" {
			recipeNames[id] = info.RecipeName
		} else {
			recipeNames[id] = recipeFallbackName(kinds[id], id)
		}
	}
	for _, id := range originIDs {
		if name := strings.TrimSpace(typeNames[id]); name != "" {
			recipeNames[id] = name
		} else if _, exists := recipeNames[id]; !exists {
			recipeNames[id] = fmt.Sprintf("Type #%d", id)
		}
	}
	facilityNames := make(map[int64]string, len(facilities))
	for _, facility := range facilities {
		facilityNames[facility.ID] = facility.Name
	}
	decryptorNames := make(map[int64]string, len(decryptors))
	for _, decryptor := range decryptors {
		decryptorNames[decryptor.TypeID] = decryptor.Name
	}
	return previewNameData{types: typeNames, recipes: recipeNames, facilities: facilityNames, decryptors: decryptorNames}, nil
}

func previewPreservedDescriptions(job pipeline.Job, layout *pipeline.Layout, overrides []pipeline.Override,
	choices []recipeChoice, data previewNameData) []string {
	var out []string
	productName := func(id int64) string { return displayName(data.types, id) }
	recipeLabel := func(productID int64, kind string, recipeID int64) string {
		product := productName(productID)
		if recipeID <= 0 {
			return product
		}
		if kind == "" {
			kind = "blueprint"
		}
		name := strings.TrimSpace(data.recipes[recipeID])
		if name == "" {
			name = recipeFallbackName(kind, recipeID)
		}
		return fmt.Sprintf("%s (%s #%d %s)", product, kind, recipeID, name)
	}
	facilityLabel := func(id int64) string {
		if id == 0 {
			return "Automatic"
		}
		if name := strings.TrimSpace(data.facilities[id]); name != "" {
			return name
		}
		return fmt.Sprintf("facility #%d", id)
	}
	decryptorLabel := func(id int64) string {
		if id == 0 {
			return "None"
		}
		if name := strings.TrimSpace(data.decryptors[id]); name != "" {
			return name
		}
		return fmt.Sprintf("decryptor #%d", id)
	}
	originLabel := func(id int64) string {
		if name := strings.TrimSpace(data.types[id]); name != "" {
			return name
		}
		return fmt.Sprintf("origin #%d", id)
	}
	addField := func(prefix, label, value string) {
		out = append(out, fmt.Sprintf("%s: %s %s", prefix, label, value))
	}
	for _, target := range job.Targets {
		if target.MaterialEfficiency == nil && target.TimeEfficiency == nil && target.FacilityID == nil &&
			target.DecryptorOverride == nil && target.OriginID == nil && target.ScienceMode == "" {
			continue
		}
		prefix := fmt.Sprintf("target #%d %s", target.ID, recipeLabel(target.ProductID, target.RecipeKind, target.RecipeID))
		if target.MaterialEfficiency != nil {
			addField(prefix, "material efficiency", strconv.FormatInt(int64(*target.MaterialEfficiency), 10))
		}
		if target.TimeEfficiency != nil {
			addField(prefix, "time efficiency", strconv.FormatInt(int64(*target.TimeEfficiency), 10))
		}
		if target.FacilityID != nil {
			addField(prefix, "facility", facilityLabel(*target.FacilityID))
		}
		if target.DecryptorOverride != nil {
			addField(prefix, "decryptor", decryptorLabel(*target.DecryptorOverride))
		}
		if target.OriginID != nil {
			addField(prefix, "origin", originLabel(*target.OriginID))
		}
		if target.ScienceMode != "" {
			addField(prefix, "science mode", target.ScienceMode)
		}
	}
	routeForProduct := func(productID int64) (string, int64) {
		if layout != nil {
			for _, route := range layout.IntermediateRoutes {
				if route.ProductID == productID {
					return route.Kind, route.RecipeID
				}
			}
			for _, route := range layout.Routes {
				if route.ProductID == productID {
					return route.Kind, route.RecipeID
				}
			}
			for _, step := range layout.Steps {
				if step.ProductID == productID {
					return step.Kind, step.RecipeID
				}
			}
		}
		for _, choice := range choices {
			if choice.ProductID == productID {
				return choice.Kind, choice.RecipeID
			}
		}
		return "", 0
	}
	for _, override := range overrides {
		if override.TargetID != 0 {
			continue
		}
		kind, recipeID := routeForProduct(override.ProductID)
		label := recipeLabel(override.ProductID, kind, recipeID)
		prefix := "global " + label
		if override.MaterialEfficiency != nil {
			addField(prefix, "material efficiency", strconv.FormatInt(int64(*override.MaterialEfficiency), 10))
		}
		if override.TimeEfficiency != nil {
			addField(prefix, "time efficiency", strconv.FormatInt(int64(*override.TimeEfficiency), 10))
		}
		if override.MaxRunsPerLine != nil {
			addField(prefix, "maximum runs per line", strconv.FormatInt(*override.MaxRunsPerLine, 10))
		}
		if override.FacilityID != nil {
			addField(prefix, "facility", facilityLabel(*override.FacilityID))
		}
		if override.DecryptorTypeID != nil {
			addField(prefix, "decryptor", decryptorLabel(*override.DecryptorTypeID))
		}
		if override.OriginID != nil {
			addField(prefix, "origin", originLabel(*override.OriginID))
		}
		if override.ScienceMode != "" {
			addField(prefix, "science mode", override.ScienceMode)
		}
	}
	for _, choice := range choices {
		action := "Buy"
		if choice.Make {
			action = "Make"
		}
		out = append(out, fmt.Sprintf("explicit choice: %s %s", action, recipeLabel(choice.ProductID, choice.Kind, choice.RecipeID)))
	}
	return out
}

func buildPreviewView(ctx context.Context, tx pgx.Tx, userID int64, v *view) (*defaultsPreviewView, map[int64]string, error) {
	preview, err := pipeline.PreviewDefaults(ctx, tx, userID, v.Selected.ID)
	if err != nil {
		return nil, nil, err
	}
	overrides, err := pipeline.ReadOverrides(ctx, tx, userID, v.Selected.ID)
	if err != nil {
		return nil, nil, err
	}
	choices, err := loadRecipeChoiceDetails(ctx, tx, v.Selected.ID)
	if err != nil {
		return nil, nil, err
	}
	data, err := loadPreviewNameData(ctx, tx, preview, v.Selected, v.selectedLayout, overrides, choices, v.Facilities, v.Decryptors)
	if err != nil {
		return nil, nil, err
	}
	out := previewDefaultsForView(preview)
	out.Preserved = previewPreservedDescriptions(v.Selected, v.selectedLayout, overrides, choices, data)
	return out, data.recipes, nil
}
