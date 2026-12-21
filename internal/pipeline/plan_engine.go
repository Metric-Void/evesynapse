package pipeline

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// MaxGrossEdges bounds the dependency edges retained for one gross layout.
const MaxGrossEdges = 20000

// MaxGrossNodes bounds distinct product nodes reached while expanding a plan.
const MaxGrossNodes = 2000

// planConfig is the adapter-resolved effective configuration for one recipe
// step. The pure engine never reads the database, files, clock or prices.
type planConfig struct {
	Route           Route
	Recipe          Recipe
	BaseSeconds     int64
	ME              int64
	TE              int64
	MaxRunsPerLine  int64
	DecryptorID     int64
	OriginID        int64
	ScienceMode     string
	Site            Site
	Source          string
	MESource        string
	TESource        string
	CapSource       string
	DecryptorSource string
	OriginSource    string
	// Unrefined selects the paired raw formula with instantaneous
	// reprocessing. Route and Recipe stay the logical normal product/formula
	// configuration; Recipe.Inputs are the actual raw formula inputs and
	// BaseSeconds/site factors are the actual raw formula assumptions.
	Unrefined *UnrefinedRecipe
}

type planRoot struct {
	TargetID      int64
	RunsPerLine   int64
	Lines         int64
	RemainderRuns int64
	Config        planConfig
}

// targetTotalRuns computes the total committed runs of a target split. Lines
// is the physical line count; RemainderRuns is the final line's runs when it
// is shorter than RunsPerLine, or zero when all Lines are full.
func targetTotalRuns(runsPerLine, lines, remainder int64) (int64, error) {
	if runsPerLine <= 0 || lines <= 0 || remainder < 0 || remainder >= runsPerLine {
		return 0, fmt.Errorf("invalid root line")
	}
	full := lines
	if remainder > 0 {
		full = lines - 1
	}
	var base int64
	if full > 0 {
		if runsPerLine > math.MaxInt64/full {
			return 0, fmt.Errorf("invalid root line")
		}
		base = runsPerLine * full
	}
	if remainder > 0 {
		if base > math.MaxInt64-remainder {
			return 0, fmt.Errorf("invalid root line")
		}
		base += remainder
	}
	if base <= 0 {
		return 0, fmt.Errorf("invalid root line")
	}
	return base, nil
}

// ResolveIntermediate returns the selected made configuration for a product
// in the context of one root target branch. ok=false means buy the ingredient.
type planIntermediateFunc func(productID, targetID int64) (planConfig, bool, error)

type planGraphInput struct {
	Roots               []planRoot
	ResolveIntermediate planIntermediateFunc
	// Supply enables supply-aware re-expansion for a live or stock-only queue
	// projection pass. Nil (and the expandPlanGraph wrapper) is exact gross.
	Supply *planSupplyPolicy
}

type planProfileKey struct {
	TargetID  int64
	ProductID int64
}

type planProfileResult struct {
	Made    bool
	Config  planConfig
	Hash    string
	OwnHash string
}

type planConsumption struct {
	ConsumerKey    string
	ProductID      int64
	Quantity       int64
	LineQuantities []int64
	DestinationID  int64
	TargetIDs      []int64
	BranchKey      string
	Made           bool
}

type demandGroupKey struct {
	ProductID int64
	BranchKey string
}

type planStepKeyMeta struct {
	root      bool
	base      string
	ownKey    string
	branchKey string
}

type demandGroup struct {
	ProductID        int64
	BranchKey        string
	RepresentativeID int64
	TargetIDs        map[int64]bool
	Quantity         int64
	Config           planConfig
	OwnHash          string
}

type planResolver struct {
	input        planGraphInput
	profiles     map[planProfileKey]planProfileResult
	seenProducts map[int64]bool
	stack        []int64
}

func (r *planResolver) noteProduct(productID int64) error {
	if r.seenProducts == nil {
		r.seenProducts = make(map[int64]bool)
	}
	if r.seenProducts[productID] {
		return nil
	}
	if len(r.seenProducts) >= MaxGrossNodes {
		return fmt.Errorf("too many plan nodes (limit %d)", MaxGrossNodes)
	}
	r.seenProducts[productID] = true
	return nil
}

func profileHash(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:8])
}

func sortedIngredients(items []Ingredient) []Ingredient {
	out := slices.Clone(items)
	if len(out) > 1 {
		slices.SortStableFunc(out, func(a, b Ingredient) int { return cmp.Compare(a.TypeID, b.TypeID) })
	}
	return out
}

func sortAllocationDemands(demands []planAllocationDemand, tieStepKeys map[string]string) {
	slices.SortStableFunc(demands, func(a, b planAllocationDemand) int {
		if a.TargetOrder != b.TargetOrder {
			return cmp.Compare(a.TargetOrder, b.TargetOrder)
		}
		ka, kb := a.ConsumerKey, b.ConsumerKey
		if len(tieStepKeys) > 0 {
			if final, ok := tieStepKeys[ka]; ok {
				ka = final
			}
			if final, ok := tieStepKeys[kb]; ok {
				kb = final
			}
		}
		if ka != kb {
			return cmp.Compare(ka, kb)
		}
		return cmp.Compare(a.DestinationSiteID, b.DestinationSiteID)
	})
}

func planFactorText(value float64) string {
	return strconv.FormatFloat(normalizedFactor(value), 'g', -1, 64)
}

// effectivePlanSite keeps PI independent of saved facilities: planetary steps
// run at base cycle seconds with no facility factors or site identity.
func effectivePlanSite(cfg planConfig) Site {
	if cfg.Route.Kind != "planetary" {
		return cfg.Site
	}
	neutral := Site{Material: 1, Time: 1, Cost: 1}
	if cfg.Site.Explanation != "" {
		neutral.Explanation = cfg.Site.Explanation
	}
	return neutral
}

func appendIntText(b *strings.Builder, value int64) {
	var buf [20]byte
	b.Write(strconv.AppendInt(buf[:0], value, 10))
}

func appendFloatText(b *strings.Builder, value float64) {
	var buf [24]byte
	b.Write(strconv.AppendFloat(buf[:0], value, 'g', -1, 64))
}

func appendCanonicalInt(b *strings.Builder, key string, value int64) {
	if b.Len() > 0 {
		b.WriteByte(';')
	}
	b.WriteString(key)
	appendIntText(b, value)
}

func appendCanonicalFloat(b *strings.Builder, key string, value float64) {
	if b.Len() > 0 {
		b.WriteByte(';')
	}
	b.WriteString(key)
	appendFloatText(b, value)
}

func planConfigCanonical(cfg planConfig) string {
	site := effectivePlanSite(cfg)
	var b strings.Builder
	b.Grow(192)
	appendCanonicalInt(&b, "product=", cfg.Recipe.ProductID)
	if b.Len() > 0 {
		b.WriteByte(';')
	}
	b.WriteString("recipe=")
	b.WriteString(cfg.Route.Kind)
	b.WriteByte(':')
	appendIntText(&b, cfg.Route.RecipeID)
	appendCanonicalInt(&b, "per_run=", cfg.Recipe.Output)
	appendCanonicalInt(&b, "me=", effectiveME(cfg))
	appendCanonicalInt(&b, "te=", effectiveTE(cfg))
	appendCanonicalInt(&b, "cap=", cfg.MaxRunsPerLine)
	appendCanonicalInt(&b, "decryptor=", cfg.DecryptorID)
	appendCanonicalInt(&b, "origin=", cfg.OriginID)
	appendCanonicalInt(&b, "site_id=", site.ID)
	appendCanonicalFloat(&b, "site_material=", normalizedFactor(site.Material))
	appendCanonicalFloat(&b, "site_time=", normalizedFactor(site.Time))
	if cfg.ScienceMode != "" {
		b.WriteByte(';')
		b.WriteString("science_mode=")
		b.WriteString(cfg.ScienceMode)
	}
	if cfg.Unrefined != nil {
		pair := cfg.Unrefined.Entry.Pair
		b.WriteByte(';')
		b.WriteString("unrefined_route=reaction:")
		appendIntText(&b, pair.RawFormula)
		b.WriteByte(';')
		b.WriteString("unrefined_product=")
		appendIntText(&b, pair.RawProductID)
		b.WriteByte(';')
		b.WriteString("unrefined_output=")
		appendIntText(&b, pair.RawOutput)
		b.WriteByte('/')
		appendIntText(&b, pair.RawPortionSize)
		b.WriteByte(';')
		b.WriteString("scrap_yield=")
		appendFloatText(&b, cfg.Unrefined.ScrapYield)
	}
	return b.String()
}

func formatUnrefinedYield(yield float64) string {
	return strconv.FormatFloat(yield, 'g', -1, 64)
}

func unrefinedProgressSuffix(cfg planConfig) string {
	if cfg.Unrefined == nil {
		return ""
	}
	pair := cfg.Unrefined.Entry.Pair
	return ";route=unrefined:reaction:" + strconv.FormatInt(pair.RawFormula, 10) +
		";yield=" + formatUnrefinedYield(cfg.Unrefined.ScrapYield)
}

func sameIngredientSet(a, b []Ingredient) bool {
	// Compare by summed type quantities so recipe input ordering does not
	// matter.
	total := func(items []Ingredient) (map[int64]int64, bool) {
		out := make(map[int64]int64, len(items))
		for _, item := range items {
			if item.TypeID <= 0 || item.Quantity <= 0 {
				return nil, false
			}
			sum, err := checkedAdd(out[item.TypeID], item.Quantity)
			if err != nil {
				return nil, false
			}
			out[item.TypeID] = sum
		}
		return out, true
	}
	left, ok := total(a)
	if !ok {
		return false
	}
	right, ok := total(b)
	if !ok || len(left) != len(right) {
		return false
	}
	for id, qty := range left {
		if right[id] != qty {
			return false
		}
	}
	return true
}

func validateUnrefinedConfig(cfg planConfig, productID int64) error {
	raw := cfg.Unrefined
	if raw == nil {
		return nil
	}
	if cfg.Route.Kind != "reaction" {
		return fmt.Errorf("unrefined recipe for product %d requires a reaction route", productID)
	}
	pair := raw.Entry.Pair
	if pair.ProductID != productID || pair.NormalFormula != cfg.Route.RecipeID ||
		pair.NormalOutput != cfg.Recipe.Output {
		return fmt.Errorf("invalid unrefined recipe for product %d", productID)
	}
	if pair.NormalFormula <= 0 || pair.RawFormula <= 0 || pair.RawProductID <= 0 ||
		pair.RawOutput <= 0 || pair.RawPortionSize <= 0 || pair.NormalOutput <= 0 {
		return fmt.Errorf("invalid unrefined reaction pair for product %d", productID)
	}
	if math.IsNaN(raw.ScrapYield) || math.IsInf(raw.ScrapYield, 0) ||
		raw.ScrapYield < 0 || raw.ScrapYield > 1 {
		return fmt.Errorf("invalid unrefined scrap yield for product %d", productID)
	}
	for _, output := range raw.Entry.RawOutputs {
		if output.TypeID <= 0 || output.Quantity <= 0 {
			return fmt.Errorf("invalid unrefined output for product %d", productID)
		}
	}
	if len(raw.Entry.RawInputs) > 0 && !sameIngredientSet(cfg.Recipe.Inputs, raw.Entry.RawInputs) {
		return fmt.Errorf("unrefined recipe inputs do not match the raw formula for product %d", productID)
	}
	return nil
}

func validatePlanConfig(cfg planConfig, productID int64) error {
	if cfg.Route.ProductID != productID || cfg.Recipe.ProductID != productID {
		return fmt.Errorf("invalid recipe for product %d", productID)
	}
	maxRunsValid := cfg.MaxRunsPerLine > 0
	if cfg.Unrefined != nil {
		// Unrefined roots use zero/no copied raw cap to mean "no explicit raw
		// maximum", deriving the suggestion from the requested lines instead.
		maxRunsValid = cfg.MaxRunsPerLine >= 0
	}
	if cfg.Recipe.Output <= 0 || cfg.BaseSeconds < 0 ||
		cfg.ME < 0 || cfg.ME > 10 || cfg.TE < 0 || cfg.TE > 20 || !maxRunsValid ||
		cfg.DecryptorID < 0 || cfg.OriginID < 0 || !validScienceMode(cfg.ScienceMode) {
		return fmt.Errorf("invalid recipe line settings for product %d", productID)
	}
	if err := validateUnrefinedConfig(cfg, productID); err != nil {
		return err
	}
	durationRecipeID := cfg.Route.RecipeID
	if cfg.Unrefined != nil {
		durationRecipeID = cfg.Unrefined.Entry.Pair.RawFormula
	}
	if err := validateRecipeDuration(cfg.Route.Kind, cfg.BaseSeconds, productID, durationRecipeID); err != nil {
		return err
	}
	for _, input := range cfg.Recipe.Inputs {
		if input.TypeID <= 0 || input.Quantity <= 0 {
			return fmt.Errorf("invalid recipe for product %d", productID)
		}
	}
	return nil
}

func (r *planResolver) profile(targetID, productID int64) (planProfileResult, error) {
	key := planProfileKey{TargetID: targetID, ProductID: productID}
	if result, ok := r.profiles[key]; ok {
		return result, nil
	}
	if err := r.noteProduct(productID); err != nil {
		return planProfileResult{}, err
	}
	for i, visiting := range r.stack {
		if visiting == productID {
			path := append(append([]int64(nil), r.stack[i:]...), productID)
			parts := make([]string, len(path))
			for j, id := range path {
				parts[j] = strconv.FormatInt(id, 10)
			}
			return planProfileResult{}, fmt.Errorf("recipe cycle: %s", strings.Join(parts, " -> "))
		}
	}
	if r.input.ResolveIntermediate == nil {
		result := planProfileResult{Made: false, Hash: "buy"}
		r.profiles[key] = result
		return result, nil
	}
	cfg, made, err := r.input.ResolveIntermediate(productID, targetID)
	if err != nil {
		return planProfileResult{}, err
	}
	if !made {
		result := planProfileResult{Made: false, Hash: "buy"}
		r.profiles[key] = result
		return result, nil
	}
	if err := validatePlanConfig(cfg, productID); err != nil {
		return planProfileResult{}, err
	}
	r.stack = append(r.stack, productID)
	children := sortedIngredients(cfg.Recipe.Inputs)
	ownCanonical := planConfigCanonical(cfg)
	var canonical strings.Builder
	canonical.WriteString(ownCanonical)
	for _, child := range children {
		childResult, err := r.profile(targetID, child.TypeID)
		if err != nil {
			return planProfileResult{}, err
		}
		canonical.WriteString("{input=")
		canonical.WriteString(strconv.FormatInt(child.TypeID, 10))
		if childResult.Made {
			canonical.WriteByte(':')
			canonical.WriteString(childResult.Hash)
		} else {
			canonical.WriteString(":buy")
		}
		canonical.WriteByte('}')
	}
	r.stack = r.stack[:len(r.stack)-1]
	result := planProfileResult{
		Made:    true,
		Config:  cfg,
		Hash:    profileHash(canonical.String()),
		OwnHash: profileHash(ownCanonical),
	}
	r.profiles[key] = result
	return result, nil
}

func checkedAdd(a, b int64) (int64, error) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, fmt.Errorf("quantity overflow")
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, fmt.Errorf("quantity overflow")
	}
	return a + b, nil
}

func recipeGraphAndOrder(roots []planRoot, resolver *planResolver) (map[int64][]Recipe, []int64, error) {
	// Only made intermediates are graph nodes. A root recipe is not a made
	// ingredient recipe: root A -> make B -> Buy A is valid and must stop at A,
	// while explicitly making A as an ingredient takes part in cycle detection.
	edges := make(map[int64][]Recipe)
	seenIntermediate := make(map[int64]bool)
	var collect func(targetID, productID int64) error
	collect = func(targetID, productID int64) error {
		if seenIntermediate[productID] {
			return nil
		}
		result, err := resolver.profile(targetID, productID)
		if err != nil {
			return err
		}
		if !result.Made {
			return nil
		}
		seenIntermediate[productID] = true
		edges[productID] = append(edges[productID], result.Config.Recipe)
		children := sortedIngredients(result.Config.Recipe.Inputs)
		for _, child := range children {
			if err := collect(targetID, child.TypeID); err != nil {
				return err
			}
		}
		return nil
	}
	for _, root := range roots {
		children := sortedIngredients(root.Config.Recipe.Inputs)
		for _, child := range children {
			if err := collect(root.TargetID, child.TypeID); err != nil {
				return nil, nil, err
			}
		}
	}

	ids := make([]int64, 0, len(edges))
	for id := range edges {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	state := make(map[int64]uint8, len(ids))
	stack := make([]int64, 0, len(ids))
	order := make([]int64, 0, len(ids))
	var visit func(int64) error
	visit = func(id int64) error {
		switch state[id] {
		case 2:
			return nil
		case 1:
			for i, visiting := range stack {
				if visiting == id {
					path := append(append([]int64(nil), stack[i:]...), id)
					parts := make([]string, len(path))
					for j, p := range path {
						parts[j] = strconv.FormatInt(p, 10)
					}
					return fmt.Errorf("recipe cycle: %s", strings.Join(parts, " -> "))
				}
			}
			return fmt.Errorf("recipe cycle at product %d", id)
		}
		state[id] = 1
		stack = append(stack, id)
		for _, recipe := range edges[id] {
			inputs := sortedIngredients(recipe.Inputs)
			for _, input := range inputs {
				if _, ok := edges[input.TypeID]; !ok {
					continue
				}
				if err := visit(input.TypeID); err != nil {
					return err
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
		order = append(order, id)
		return nil
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, nil, err
		}
	}
	return edges, order, nil
}

func intermediateBaseStepKey(productID int64, route Route) string {
	return "intermediate:" + strconv.FormatInt(productID, 10) + ":" + route.Kind + ":" +
		strconv.FormatInt(route.RecipeID, 10)
}

func planIntermediateStepKey(productID int64, route Route, branchKey string) string {
	return intermediateBaseStepKey(productID, route) + ":" + branchKey
}

// planLineSiteSignature preserves the Step 3 signature text for neutral ID=0
// base factors regardless of site name, source, explanation, review or cost.
// Renaming a facility never changes marks; only production site identity and
// quantity/time factors do.
func planLineSiteSignature(cfg planConfig) string {
	site := effectivePlanSite(cfg)
	if site.ID == 0 && normalizedFactor(site.Material) == 1 && normalizedFactor(site.Time) == 1 {
		return ""
	}
	return ";site_id=" + strconv.FormatInt(site.ID, 10) +
		";site_material=" + planFactorText(site.Material) +
		";site_time=" + planFactorText(site.Time)
}

func planOriginSignature(cfg planConfig) string {
	// An automatically resolved unique origin is derived SDE data, not a user
	// definition change; keep legacy signatures stable when it does not alter
	// the effective manufacturing math.
	if cfg.OriginID <= 0 || cfg.OriginSource == "automatic" {
		return ""
	}
	return ";origin=" + strconv.FormatInt(cfg.OriginID, 10)
}

func planSignatureDecryptor(cfg planConfig) int64 {
	if cfg.DecryptorID > 0 {
		return cfg.DecryptorID
	}
	if cfg.DecryptorSource == "none" || cfg.DecryptorSource == "" {
		return -1
	}
	return 0
}

func planRootSignature(cfg planConfig, runsPerLine, lines int64) string {
	me, te := effectiveME(cfg), effectiveTE(cfg)
	return rootSignature(lineConfig{
		Recipe:             cfg.Recipe,
		Route:              cfg.Route,
		FactorNumerator:    100 - me,
		FactorDenominator:  100,
		MaterialEfficiency: me,
		TimeEfficiency:     te,
		Decryptor:          planSignatureDecryptor(cfg),
	}, runsPerLine, lines) + unrefinedProgressSuffix(cfg) + planLineSiteSignature(cfg) + planOriginSignature(cfg)
}

func planIntermediateSignature(cfg planConfig, runs int64) string {
	me, te := effectiveME(cfg), effectiveTE(cfg)
	return intermediateSignature(lineConfig{
		Recipe:             cfg.Recipe,
		Route:              cfg.Route,
		FactorNumerator:    100 - me,
		FactorDenominator:  100,
		MaterialEfficiency: me,
		TimeEfficiency:     te,
		Decryptor:          planSignatureDecryptor(cfg),
		MaxRunsPerLine:     cfg.MaxRunsPerLine,
	}, runs) + unrefinedProgressSuffix(cfg) + planLineSiteSignature(cfg) + planOriginSignature(cfg)
}

func effectiveME(cfg planConfig) int64 {
	if cfg.Route.Kind != "blueprint" {
		return 0
	}
	return cfg.ME
}

func effectiveTE(cfg planConfig) int64 {
	if cfg.Route.Kind != "blueprint" {
		return 0
	}
	return cfg.TE
}

func sumLineSeconds(cfg planConfig, runs int64) (int64, error) {
	return timeQuantity(cfg.BaseSeconds, runs, effectiveTE(cfg), effectivePlanSite(cfg).Time)
}

func lineMaterial(cfg planConfig, base, runs int64) (int64, error) {
	return materialQuantity(base, runs, effectiveME(cfg), effectivePlanSite(cfg).Material)
}

func targetLineBudget(used int, additional int64) error {
	if additional < 0 || additional > int64(MaxGrossLines-used) {
		return fmt.Errorf("too many plan lines (limit %d)", MaxGrossLines)
	}
	return nil
}

func validateUnrefinedBatch(raw *UnrefinedRecipe, batch UnrefinedBatch, need int64) error {
	if raw == nil || need <= 0 {
		return fmt.Errorf("invalid unrefined recipe demand")
	}
	if batch.Pair != raw.Entry.Pair {
		return fmt.Errorf("unrefined batch pair mismatch for product %d", raw.Entry.Pair.ProductID)
	}
	if batch.Runs <= 0 || batch.Output < need {
		return fmt.Errorf("unrefined batch does not cover demand for product %d", raw.Entry.Pair.ProductID)
	}
	if batch.RawQuantity < 0 || batch.Remainder < 0 || batch.Output < 0 {
		return fmt.Errorf("invalid unrefined batch quantities for product %d", raw.Entry.Pair.ProductID)
	}
	return nil
}

func splitUnrefinedRuns(totalRuns, capRuns int64) ([]int64, error) {
	if totalRuns <= 0 {
		return nil, fmt.Errorf("invalid unrefined run count")
	}
	if capRuns <= 0 || capRuns >= totalRuns {
		return []int64{totalRuns}, nil
	}
	full, tail := totalRuns/capRuns, totalRuns%capRuns
	lineCount := full
	if tail > 0 {
		lineCount++
	}
	if lineCount > int64(MaxGrossLines) {
		return nil, fmt.Errorf("too many plan lines (limit %d)", MaxGrossLines)
	}
	perLine := make([]int64, 0, int(lineCount))
	for n := int64(0); n < full; n++ {
		perLine = append(perLine, capRuns)
	}
	if tail > 0 {
		perLine = append(perLine, tail)
	}
	return perLine, nil
}

// unrefinedRootCap returns an explicitly copied/overridden raw formula max
// runs when the adapter supplied one. Existing target configurations use the
// requested runs-per-line as MaxRunsPerLine, so only cap-labelled sources are
// treated as an actual raw maximum.
func unrefinedRootCap(cfg planConfig) (int64, bool) {
	if cfg.MaxRunsPerLine <= 0 || cfg.MaxRunsPerLine == math.MaxInt64 {
		return 0, false
	}
	switch cfg.CapSource {
	case "target", "explicit", "fallback":
		return 0, false
	case "copied", "override":
		return cfg.MaxRunsPerLine, true
	default:
		return cfg.MaxRunsPerLine, true
	}
}

func unrefinedRootRuns(cfg planConfig, totalRuns, requestedLines int64) ([]int64, error) {
	if requestedLines <= 0 {
		return nil, fmt.Errorf("invalid root parallel count")
	}
	if capRuns, ok := unrefinedRootCap(cfg); ok {
		return splitUnrefinedRuns(totalRuns, capRuns)
	}
	// With no explicit raw maximum, honor the requested parallel line count as
	// a suggestion: each line gets ceil(totalRuns / requestedLines) runs (at
	// most that many lines, and never a zero-run line when runs are fewer).
	capRuns := totalRuns / requestedLines
	if totalRuns%requestedLines != 0 {
		capRuns++
	}
	if capRuns <= 0 {
		capRuns = 1
	}
	return splitUnrefinedRuns(totalRuns, capRuns)
}

func unrefinedLineOutputs(raw *UnrefinedRecipe, perLineRuns []int64, batch UnrefinedBatch) ([]int64, error) {
	if raw == nil || len(perLineRuns) == 0 {
		return nil, fmt.Errorf("invalid unrefined line split")
	}
	outputs := make([]int64, len(perLineRuns))
	var cumulative, previous int64
	for i, runs := range perLineRuns {
		if runs <= 0 {
			return nil, fmt.Errorf("invalid unrefined line runs")
		}
		var err error
		cumulative, err = checkedAdd(cumulative, runs)
		if err != nil {
			return nil, fmt.Errorf("unrefined run overflow")
		}
		prefix, err := raw.ForRuns(cumulative)
		if err != nil {
			return nil, err
		}
		if prefix.Pair != raw.Entry.Pair || prefix.Runs != cumulative {
			return nil, fmt.Errorf("inconsistent unrefined cumulative batch for product %d", raw.Entry.Pair.ProductID)
		}
		if prefix.Output < previous {
			return nil, fmt.Errorf("unrefined output decreased for product %d", raw.Entry.Pair.ProductID)
		}
		// Floor once for the whole combined lot, then assign each line the
		// difference between cumulative prefixes rather than flooring splits.
		outputs[i] = prefix.Output - previous
		previous = prefix.Output
	}
	if cumulative != batch.Runs || previous != batch.Output {
		return nil, fmt.Errorf("inconsistent unrefined batch totals for product %d", raw.Entry.Pair.ProductID)
	}
	return outputs, nil
}

func unrefinedInputTotals(cfg planConfig, perLineRuns []int64) (map[int64]int64, error) {
	totals, _, err := unrefinedInputTotalsAndLines(cfg, perLineRuns)
	return totals, err
}

func unrefinedInputTotalsAndLines(cfg planConfig, perLineRuns []int64) (map[int64]int64, map[int64][]int64, error) {
	totals := make(map[int64]int64, len(cfg.Recipe.Inputs))
	lines := make(map[int64][]int64, len(cfg.Recipe.Inputs))
	inputs := sortedIngredients(cfg.Recipe.Inputs)
	for _, ingredient := range inputs {
		var total int64
		perLine := lines[ingredient.TypeID]
		for lineIndex, runs := range perLineRuns {
			qty, err := lineMaterial(cfg, ingredient.Quantity, runs)
			if err != nil {
				return nil, nil, fmt.Errorf("material line overflow for %d", ingredient.TypeID)
			}
			total, err = checkedAdd(total, qty)
			if err != nil {
				return nil, nil, fmt.Errorf("material demand overflow for %d", ingredient.TypeID)
			}
			if len(perLine) == 0 {
				perLine = make([]int64, len(perLineRuns))
			}
			if lineIndex < len(perLine) {
				merged, err := checkedAdd(perLine[lineIndex], qty)
				if err != nil {
					return nil, nil, fmt.Errorf("material demand overflow for %d", ingredient.TypeID)
				}
				perLine[lineIndex] = merged
			}
		}
		if len(perLine) > 0 {
			lines[ingredient.TypeID] = perLine
		}
		merged, err := checkedAdd(totals[ingredient.TypeID], total)
		if err != nil {
			return nil, nil, fmt.Errorf("material demand overflow for %d", ingredient.TypeID)
		}
		totals[ingredient.TypeID] = merged
	}
	return totals, lines, nil
}

func splitRunsByCap(totalRuns, capRuns int64) ([]int64, error) {
	if totalRuns <= 0 {
		return nil, fmt.Errorf("invalid run count")
	}
	if capRuns <= 0 || capRuns >= totalRuns {
		return []int64{totalRuns}, nil
	}
	full, tail := totalRuns/capRuns, totalRuns%capRuns
	lineCount := full
	if tail > 0 {
		lineCount++
	}
	if lineCount > int64(MaxGrossLines) {
		return nil, fmt.Errorf("too many plan lines (limit %d)", MaxGrossLines)
	}
	perLine := make([]int64, 0, int(lineCount))
	for n := int64(0); n < full; n++ {
		perLine = append(perLine, capRuns)
	}
	if tail > 0 {
		perLine = append(perLine, tail)
	}
	return perLine, nil
}

func finalizeStepKeyMap(stepMeta map[string]planStepKeyMeta) map[string]string {
	finalStepKey := make(map[string]string, len(stepMeta))
	baseGroups := make(map[string][]string)
	for provisional, meta := range stepMeta {
		if meta.root {
			finalStepKey[provisional] = provisional
			continue
		}
		baseGroups[meta.base] = append(baseGroups[meta.base], provisional)
	}
	for base, provisionalKeys := range baseGroups {
		if len(provisionalKeys) == 1 {
			finalStepKey[provisionalKeys[0]] = base
			continue
		}
		ownCounts := make(map[string]int, len(provisionalKeys))
		for _, provisional := range provisionalKeys {
			ownCounts[stepMeta[provisional].ownKey]++
		}
		ownUnique := true
		for _, count := range ownCounts {
			if count > 1 {
				ownUnique = false
				break
			}
		}
		for _, provisional := range provisionalKeys {
			meta := stepMeta[provisional]
			if ownUnique {
				finalStepKey[provisional] = base + ":" + meta.ownKey
			} else {
				finalStepKey[provisional] = base + ":" + meta.branchKey
			}
		}
	}
	return finalStepKey
}

func expandPlanGraph(input planGraphInput) (Layout, error) {
	return expandPlanGraphWithSupply(input, input.Supply)
}

func expandPlanGraphWithSupply(input planGraphInput, policy *planSupplyPolicy) (Layout, error) {
	if policy != nil {
		policy.stats = make(map[string]*stepSupplyStat)
		policy.stepConfigs = make(map[string]planConfig)
		policy.bought = make(map[int64]BoughtQuantities)
		policy.reservations = nil
	}
	resolver := &planResolver{
		input:        input,
		profiles:     make(map[planProfileKey]planProfileResult),
		seenProducts: make(map[int64]bool),
	}
	seenTargets := make(map[int64]bool, len(input.Roots))
	for _, root := range input.Roots {
		if root.TargetID <= 0 {
			return Layout{}, fmt.Errorf("invalid root line")
		}
		if _, err := targetTotalRuns(root.RunsPerLine, root.Lines, root.RemainderRuns); err != nil {
			return Layout{}, err
		}
		if seenTargets[root.TargetID] {
			return Layout{}, fmt.Errorf("duplicate target %d", root.TargetID)
		}
		seenTargets[root.TargetID] = true
		if err := validatePlanConfig(root.Config, root.Config.Recipe.ProductID); err != nil {
			return Layout{}, err
		}
		if root.Config.Route.ProductID != root.Config.Recipe.ProductID {
			return Layout{}, fmt.Errorf("invalid root recipe")
		}
		if err := resolver.noteProduct(root.Config.Recipe.ProductID); err != nil {
			return Layout{}, err
		}
	}

	// Root recipes stand alone as targets; only made intermediates take part
	// in the ingredient recipe graph, cycle checks and topological order.
	_, topoOrder, err := recipeGraphAndOrder(input.Roots, resolver)
	if err != nil {
		return Layout{}, err
	}

	layout := Layout{}
	profileCount := len(resolver.profiles)
	demandsByProduct := make(map[int64]map[string]*demandGroup, profileCount)
	consumptionIndices := make(map[demandGroupKey][]int, profileCount)
	boughtByProduct := make(map[int64][]int)
	stepMeta := make(map[string]planStepKeyMeta, profileCount+len(input.Roots))
	producerByGroup := make(map[demandGroupKey]string, profileCount)
	targetRanks := make(map[int64]int, len(input.Roots))
	for i, root := range input.Roots {
		targetRanks[root.TargetID] = i
	}
	// Seed the complete set of logical intermediate step identities from the
	// resolved graph profiles, including branches a live pass later covers
	// completely and therefore never expands. Final step keys must remain
	// identical between gross and supply-aware passes.
	consumptionHint := 0
	for _, root := range input.Roots {
		consumptionHint += len(root.Config.Recipe.Inputs)
	}
	for key, result := range resolver.profiles {
		if !result.Made {
			continue
		}
		cfg := result.Config
		consumptionHint += len(cfg.Recipe.Inputs)
		provisional := planIntermediateStepKey(key.ProductID, cfg.Route, result.Hash)
		if _, exists := stepMeta[provisional]; exists {
			continue
		}
		stepMeta[provisional] = planStepKeyMeta{
			base:      intermediateBaseStepKey(key.ProductID, cfg.Route),
			ownKey:    result.OwnHash,
			branchKey: result.Hash,
		}
	}
	if consumptionHint > MaxGrossEdges {
		consumptionHint = MaxGrossEdges
	}
	stepCapacity := len(stepMeta) + len(input.Roots)
	lines := make([]GrossLine, 0, stepCapacity)
	steps := make([]Step, 0, stepCapacity)
	consumptions := make([]planConsumption, 0, consumptionHint)
	tieStepKeys := finalizeStepKeyMap(stepMeta)

	addConsumption := func(record planConsumption) error {
		if len(consumptions) >= MaxGrossEdges {
			return fmt.Errorf("too many plan edges (limit %d)", MaxGrossEdges)
		}
		index := len(consumptions)
		consumptions = append(consumptions, record)
		if !record.Made {
			boughtByProduct[record.ProductID] = append(boughtByProduct[record.ProductID], index)
			return nil
		}
		groupKey := demandGroupKey{ProductID: record.ProductID, BranchKey: record.BranchKey}
		consumptionIndices[groupKey] = append(consumptionIndices[groupKey], index)
		groups := demandsByProduct[record.ProductID]
		if groups == nil {
			groups = make(map[string]*demandGroup)
			demandsByProduct[record.ProductID] = groups
		}
		group := groups[record.BranchKey]
		if group == nil {
			group = &demandGroup{
				ProductID:        record.ProductID,
				BranchKey:        record.BranchKey,
				RepresentativeID: record.TargetIDs[0],
				TargetIDs:        make(map[int64]bool, len(record.TargetIDs)),
			}
			groups[record.BranchKey] = group
		}
		quantity, err := checkedAdd(group.Quantity, record.Quantity)
		if err != nil {
			return fmt.Errorf("demand overflow for %d", record.ProductID)
		}
		group.Quantity = quantity
		for _, targetID := range record.TargetIDs {
			group.TargetIDs[targetID] = true
			if targetID < group.RepresentativeID {
				group.RepresentativeID = targetID
			}
		}
		if group.Config.Recipe.ProductID == 0 {
			result, err := resolver.profile(group.RepresentativeID, record.ProductID)
			if err != nil {
				return err
			}
			if !result.Made {
				return fmt.Errorf("selected intermediate %d disappeared during layout", record.ProductID)
			}
			group.Config = result.Config
			group.OwnHash = result.OwnHash
		}
		return nil
	}

	// Root steps are independent commitments and are generated in saved order.
	for rootIndex, root := range input.Roots {
		cfg := root.Config
		runsTotal, err := targetTotalRuns(root.RunsPerLine, root.Lines, root.RemainderRuns)
		if err != nil {
			return Layout{}, err
		}
		outputTotal, ok := checkedMul(runsTotal, cfg.Recipe.Output)
		if !ok {
			return Layout{}, fmt.Errorf("root output overflow")
		}
		stepKey := rootStepKey(root.TargetID)
		signature := planRootSignature(cfg, root.RunsPerLine, root.Lines)
		site := effectivePlanSite(cfg)
		// Target commitments are allocated in saved order. Build-new skips
		// physical hangar stock for the final root product but still may use
		// incoming production; stock-target reserves both.
		rootDemands := []planAllocationDemand{{
			ProductID:             cfg.Recipe.ProductID,
			Quantity:              outputTotal,
			DestinationSiteID:     site.ID,
			DestinationLocationID: policy.locationFor(site.ID),
			ConsumerKey:           stepKey,
			StepKey:               stepKey,
			TargetIDs:             []int64{root.TargetID},
			TargetOrder:           int64(rootIndex),
			SkipHangar:            policy != nil && policy.rootSkipHangar(),
		}}
		allocSummary, err := policy.allocateDemands(rootDemands)
		if err != nil {
			return Layout{}, err
		}
		remaining := allocSummary.Remaining
		if cfg.Unrefined != nil {
			capSource := "explicit"
			if _, capped := unrefinedRootCap(cfg); capped && cfg.CapSource != "" {
				capSource = cfg.CapSource
			}
			if remaining == 0 {
				zeroBatch, err := cfg.Unrefined.ForRuns(0)
				if err != nil {
					return Layout{}, err
				}
				step := Step{
					Key:             stepKey,
					TargetID:        root.TargetID,
					ProductID:       cfg.Recipe.ProductID,
					RecipeID:        zeroBatch.Pair.RawFormula,
					Runs:            0,
					Output:          0,
					Need:            0,
					Surplus:         0,
					MaxRunsPerLine:  root.RunsPerLine,
					ME:              effectiveME(cfg),
					TE:              effectiveTE(cfg),
					DecryptorID:     cfg.DecryptorID,
					OriginID:        cfg.OriginID,
					Kind:            cfg.Route.Kind,
					Source:          "target",
					MESource:        cfg.MESource,
					TESource:        cfg.TESource,
					CapSource:       capSource,
					DecryptorSource: cfg.DecryptorSource,
					OriginSource:    cfg.OriginSource,
					ScienceMode:     cfg.ScienceMode,
					Site:            site,
					Root:            true,
					TargetIDs:       []int64{root.TargetID},
					Unrefined:       &zeroBatch,
				}
				stepMeta[stepKey] = planStepKeyMeta{root: true}
				steps = append(steps, step)
				policy.setConfig(stepKey, cfg)
				policy.setStat(stepKey, allocSummary, 0, 0, 0, nil)
				continue
			}
			// Preserve the normal target commitment (requested normal runs x
			// lines x normal batch yield), then find the minimum raw formula
			// runs whose complete-portion yield covers the remaining amount.
			batch, err := cfg.Unrefined.ForDemand(remaining)
			if err != nil {
				return Layout{}, err
			}
			if err := validateUnrefinedBatch(cfg.Unrefined, batch, remaining); err != nil {
				return Layout{}, err
			}
			perLineRuns, err := unrefinedRootRuns(cfg, batch.Runs, root.Lines)
			if err != nil {
				return Layout{}, err
			}
			if err := targetLineBudget(len(lines), int64(len(perLineRuns))); err != nil {
				return Layout{}, err
			}
			lineOutputs, err := unrefinedLineOutputs(cfg.Unrefined, perLineRuns, batch)
			if err != nil {
				return Layout{}, err
			}
			step := Step{
				Key:             stepKey,
				TargetID:        root.TargetID,
				ProductID:       cfg.Recipe.ProductID,
				RecipeID:        batch.Pair.RawFormula,
				Runs:            batch.Runs,
				Output:          batch.Output,
				Need:            remaining,
				Surplus:         batch.Output - remaining,
				MaxRunsPerLine:  perLineRuns[0],
				ME:              effectiveME(cfg),
				TE:              effectiveTE(cfg),
				DecryptorID:     cfg.DecryptorID,
				OriginID:        cfg.OriginID,
				Kind:            cfg.Route.Kind,
				Source:          "target",
				MESource:        cfg.MESource,
				TESource:        cfg.TESource,
				CapSource:       capSource,
				DecryptorSource: cfg.DecryptorSource,
				OriginSource:    cfg.OriginSource,
				ScienceMode:     cfg.ScienceMode,
				Site:            site,
				Root:            true,
				TargetIDs:       []int64{root.TargetID},
				Unrefined:       &batch,
			}
			stepMeta[stepKey] = planStepKeyMeta{root: true}
			var secondsTotal int64
			for slot, lineRuns := range perLineRuns {
				lineSeconds, err := sumLineSeconds(cfg, lineRuns)
				if err != nil {
					return Layout{}, err
				}
				secondsTotal, err = checkedAdd(secondsTotal, lineSeconds)
				if err != nil {
					return Layout{}, fmt.Errorf("line time overflow")
				}
				lines = append(lines, GrossLine{
					StepKey:   stepKey,
					LineKey:   lineKey(int64(slot)),
					Signature: signature,
					ProductID: cfg.Recipe.ProductID,
					TargetID:  root.TargetID,
					Slot:      int64(slot),
					Runs:      lineRuns,
					Output:    lineOutputs[slot],
					Seconds:   lineSeconds,
				})
			}
			step.Seconds = secondsTotal
			steps = append(steps, step)
			policy.setConfig(stepKey, cfg)
			policy.setStat(stepKey, allocSummary, batch.Runs, batch.Output, int64(len(perLineRuns)), perLineRuns)
			inputTotals, inputLines, err := unrefinedInputTotalsAndLines(cfg, perLineRuns)
			if err != nil {
				return Layout{}, err
			}
			inputIDs := make([]int64, 0, len(inputTotals))
			for inputID := range inputTotals {
				inputIDs = append(inputIDs, inputID)
			}
			slices.Sort(inputIDs)
			for _, inputID := range inputIDs {
				profile, err := resolver.profile(root.TargetID, inputID)
				if err != nil {
					return Layout{}, err
				}
				record := planConsumption{
					ConsumerKey:    stepKey,
					ProductID:      inputID,
					Quantity:       inputTotals[inputID],
					LineQuantities: inputLines[inputID],
					DestinationID:  site.ID,
					TargetIDs:      []int64{root.TargetID},
					Made:           profile.Made,
				}
				if profile.Made {
					record.BranchKey = profile.Hash
				}
				if err := addConsumption(record); err != nil {
					return Layout{}, err
				}
			}
			continue
		}
		if remaining == 0 {
			step := Step{
				Key:             stepKey,
				TargetID:        root.TargetID,
				ProductID:       cfg.Recipe.ProductID,
				RecipeID:        cfg.Route.RecipeID,
				Runs:            0,
				Output:          0,
				Need:            0,
				Surplus:         0,
				MaxRunsPerLine:  root.RunsPerLine,
				ME:              effectiveME(cfg),
				TE:              effectiveTE(cfg),
				DecryptorID:     cfg.DecryptorID,
				OriginID:        cfg.OriginID,
				Kind:            cfg.Route.Kind,
				Source:          "target",
				MESource:        cfg.MESource,
				TESource:        cfg.TESource,
				CapSource:       "explicit",
				DecryptorSource: cfg.DecryptorSource,
				OriginSource:    cfg.OriginSource,
				ScienceMode:     cfg.ScienceMode,
				Site:            site,
				Root:            true,
				TargetIDs:       []int64{root.TargetID},
			}
			stepMeta[stepKey] = planStepKeyMeta{root: true}
			steps = append(steps, step)
			policy.setConfig(stepKey, cfg)
			policy.setStat(stepKey, allocSummary, 0, 0, 0, nil)
			continue
		}
		runs := remaining / cfg.Recipe.Output
		if remaining%cfg.Recipe.Output != 0 {
			runs++
		}
		liveOutput, ok := checkedMul(runs, cfg.Recipe.Output)
		if !ok {
			return Layout{}, fmt.Errorf("root output overflow")
		}
		perLineRuns, err := splitRunsByCap(runs, root.RunsPerLine)
		if err != nil {
			return Layout{}, err
		}
		if err := targetLineBudget(len(lines), int64(len(perLineRuns))); err != nil {
			return Layout{}, err
		}
		step := Step{
			Key:             stepKey,
			TargetID:        root.TargetID,
			ProductID:       cfg.Recipe.ProductID,
			RecipeID:        cfg.Route.RecipeID,
			Runs:            runs,
			Output:          liveOutput,
			Need:            remaining,
			Surplus:         liveOutput - remaining,
			MaxRunsPerLine:  root.RunsPerLine,
			ME:              effectiveME(cfg),
			TE:              effectiveTE(cfg),
			DecryptorID:     cfg.DecryptorID,
			OriginID:        cfg.OriginID,
			Kind:            cfg.Route.Kind,
			Source:          "target",
			MESource:        cfg.MESource,
			TESource:        cfg.TESource,
			CapSource:       "explicit",
			DecryptorSource: cfg.DecryptorSource,
			OriginSource:    cfg.OriginSource,
			ScienceMode:     cfg.ScienceMode,
			Site:            site,
			Root:            true,
			TargetIDs:       []int64{root.TargetID},
		}
		stepMeta[stepKey] = planStepKeyMeta{root: true}
		var secondsTotal int64
		for slot, lineRuns := range perLineRuns {
			lineOutput, ok := checkedMul(lineRuns, cfg.Recipe.Output)
			if !ok {
				return Layout{}, fmt.Errorf("recipe output overflow")
			}
			lineSeconds, err := sumLineSeconds(cfg, lineRuns)
			if err != nil {
				return Layout{}, err
			}
			secondsTotal, err = checkedAdd(secondsTotal, lineSeconds)
			if err != nil {
				return Layout{}, fmt.Errorf("line time overflow")
			}
			lines = append(lines, GrossLine{
				StepKey:   stepKey,
				LineKey:   lineKey(int64(slot)),
				Signature: signature,
				ProductID: cfg.Recipe.ProductID,
				TargetID:  root.TargetID,
				Slot:      int64(slot),
				Runs:      lineRuns,
				Output:    lineOutput,
				Seconds:   lineSeconds,
			})
		}
		step.Seconds = secondsTotal
		steps = append(steps, step)
		policy.setConfig(stepKey, cfg)
		policy.setStat(stepKey, allocSummary, runs, liveOutput, int64(len(perLineRuns)), perLineRuns)
		inputs := sortedIngredients(cfg.Recipe.Inputs)
		for _, ingredient := range inputs {
			var quantity int64
			lineQuantities := make([]int64, len(perLineRuns))
			for lineIndex, lineRuns := range perLineRuns {
				qty, err := lineMaterial(cfg, ingredient.Quantity, lineRuns)
				if err != nil {
					return Layout{}, fmt.Errorf("material line overflow for %d", ingredient.TypeID)
				}
				quantity, err = checkedAdd(quantity, qty)
				if err != nil {
					return Layout{}, fmt.Errorf("material line overflow for %d", ingredient.TypeID)
				}
				lineQuantities[lineIndex] = qty
			}
			profile, err := resolver.profile(root.TargetID, ingredient.TypeID)
			if err != nil {
				return Layout{}, err
			}
			record := planConsumption{
				ConsumerKey:    stepKey,
				ProductID:      ingredient.TypeID,
				Quantity:       quantity,
				LineQuantities: lineQuantities,
				DestinationID:  site.ID,
				TargetIDs:      []int64{root.TargetID},
				Made:           profile.Made,
			}
			if profile.Made {
				record.BranchKey = profile.Hash
			}
			if err := addConsumption(record); err != nil {
				return Layout{}, err
			}
		}
	}

	// Process intermediate demand in consumer-before-input topological order.
	// Every demand contribution is already present before a step is rounded.
	var demandScratch []planAllocationDemand
	for i := len(topoOrder) - 1; i >= 0; i-- {
		productID := topoOrder[i]
		productGroups := demandsByProduct[productID]
		if len(productGroups) == 0 {
			continue
		}
		branchKeys := make([]string, 0, len(productGroups))
		for branchKey := range productGroups {
			branchKeys = append(branchKeys, branchKey)
		}
		slices.Sort(branchKeys)
		for _, branchKey := range branchKeys {
			group := productGroups[branchKey]
			key := demandGroupKey{ProductID: productID, BranchKey: branchKey}
			cfg := group.Config
			if err := validatePlanConfig(cfg, productID); err != nil {
				return Layout{}, err
			}
			targets := make([]int64, 0, len(group.TargetIDs))
			for targetID := range group.TargetIDs {
				targets = append(targets, targetID)
			}
			slices.Sort(targets)
			stepTargetID := int64(0)
			if len(targets) == 1 {
				stepTargetID = targets[0]
			}
			stepKey := planIntermediateStepKey(productID, cfg.Route, group.BranchKey)
			stepMeta[stepKey] = planStepKeyMeta{
				base:      intermediateBaseStepKey(productID, cfg.Route),
				ownKey:    group.OwnHash,
				branchKey: group.BranchKey,
			}
			site := effectivePlanSite(cfg)
			indexCount := len(consumptionIndices[key])
			if cap(demandScratch) < indexCount {
				demandScratch = make([]planAllocationDemand, 0, indexCount)
			} else {
				demandScratch = demandScratch[:0]
			}
			for _, ci := range consumptionIndices[key] {
				record := consumptions[ci]
				if record.ProductID != productID || record.BranchKey != branchKey || !record.Made {
					continue
				}
				order := int64(math.MaxInt64)
				for _, targetID := range record.TargetIDs {
					if rank, ok := targetRanks[targetID]; ok && int64(rank) < order {
						order = int64(rank)
					}
				}
				demandScratch = append(demandScratch, planAllocationDemand{
					ProductID:             productID,
					Quantity:              record.Quantity,
					DestinationSiteID:     record.DestinationID,
					DestinationLocationID: policy.locationFor(record.DestinationID),
					ConsumerKey:           record.ConsumerKey,
					StepKey:               stepKey,
					TargetIDs:             record.TargetIDs,
					TargetOrder:           order,
				})
			}
			sortAllocationDemands(demandScratch, tieStepKeys)
			allocSummary, err := policy.allocateDemands(demandScratch)
			if err != nil {
				return Layout{}, err
			}
			productionByGroupRemaining := allocSummary.Remaining
			producerByGroup[key] = stepKey
			var (
				runs        int64
				output      int64
				surplus     int64
				perLineRuns []int64
				lineOutputs []int64
				unrefined   *UnrefinedBatch
				stepCapRuns = cfg.MaxRunsPerLine
				recipeID    = cfg.Route.RecipeID
			)
			if productionByGroupRemaining == 0 {
				if cfg.Unrefined != nil {
					zeroBatch, err := cfg.Unrefined.ForRuns(0)
					if err != nil {
						return Layout{}, err
					}
					unrefined = &zeroBatch
					recipeID = zeroBatch.Pair.RawFormula
				}
				step := Step{
					Key:             stepKey,
					TargetID:        stepTargetID,
					ProductID:       productID,
					RecipeID:        recipeID,
					Runs:            0,
					Output:          0,
					Need:            0,
					Surplus:         0,
					MaxRunsPerLine:  stepCapRuns,
					ME:              effectiveME(cfg),
					TE:              effectiveTE(cfg),
					DecryptorID:     cfg.DecryptorID,
					OriginID:        cfg.OriginID,
					Kind:            cfg.Route.Kind,
					Source:          cfg.Source,
					MESource:        cfg.MESource,
					TESource:        cfg.TESource,
					CapSource:       cfg.CapSource,
					DecryptorSource: cfg.DecryptorSource,
					OriginSource:    cfg.OriginSource,
					ScienceMode:     cfg.ScienceMode,
					Site:            site,
					Root:            false,
					TargetIDs:       targets,
					Unrefined:       unrefined,
				}
				steps = append(steps, step)
				policy.setConfig(stepKey, cfg)
				policy.setStat(stepKey, allocSummary, 0, 0, 0, nil)
				continue
			}
			if cfg.Unrefined != nil {
				batch, err := cfg.Unrefined.ForDemand(productionByGroupRemaining)
				if err != nil {
					return Layout{}, err
				}
				if err := validateUnrefinedBatch(cfg.Unrefined, batch, productionByGroupRemaining); err != nil {
					return Layout{}, err
				}
				runs, output = batch.Runs, batch.Output
				surplus = output - productionByGroupRemaining
				recipeID = batch.Pair.RawFormula
				unrefined = &batch
				perLineRuns, err = splitUnrefinedRuns(batch.Runs, cfg.MaxRunsPerLine)
				if err != nil {
					return Layout{}, err
				}
				if err := targetLineBudget(len(lines), int64(len(perLineRuns))); err != nil {
					return Layout{}, err
				}
				lineOutputs, err = unrefinedLineOutputs(cfg.Unrefined, perLineRuns, batch)
				if err != nil {
					return Layout{}, err
				}
				if stepCapRuns <= 0 {
					stepCapRuns = perLineRuns[0]
				}
			} else {
				runs = productionByGroupRemaining / cfg.Recipe.Output
				if productionByGroupRemaining%cfg.Recipe.Output != 0 {
					runs++
				}
				var ok bool
				output, ok = checkedMul(runs, cfg.Recipe.Output)
				if !ok {
					return Layout{}, fmt.Errorf("recipe output overflow")
				}
				surplus = output - productionByGroupRemaining
				perLineRuns, err = splitRunsByCap(runs, cfg.MaxRunsPerLine)
				if err != nil {
					return Layout{}, err
				}
				if err := targetLineBudget(len(lines), int64(len(perLineRuns))); err != nil {
					return Layout{}, err
				}
			}
			step := Step{
				Key:             stepKey,
				TargetID:        stepTargetID,
				ProductID:       productID,
				RecipeID:        recipeID,
				Runs:            runs,
				Output:          output,
				Need:            productionByGroupRemaining,
				Surplus:         surplus,
				MaxRunsPerLine:  stepCapRuns,
				ME:              effectiveME(cfg),
				TE:              effectiveTE(cfg),
				DecryptorID:     cfg.DecryptorID,
				OriginID:        cfg.OriginID,
				Kind:            cfg.Route.Kind,
				Source:          cfg.Source,
				MESource:        cfg.MESource,
				TESource:        cfg.TESource,
				CapSource:       cfg.CapSource,
				DecryptorSource: cfg.DecryptorSource,
				OriginSource:    cfg.OriginSource,
				ScienceMode:     cfg.ScienceMode,
				Site:            site,
				Root:            false,
				TargetIDs:       targets,
				Unrefined:       unrefined,
			}
			inputTotals := make(map[int64]int64, len(cfg.Recipe.Inputs))
			inputLines := make(map[int64][]int64, len(cfg.Recipe.Inputs))
			var secondsTotal int64
			slot := int64(0)
			for lineIndex, lineRuns := range perLineRuns {
				var lineOutput int64
				if cfg.Unrefined != nil {
					lineOutput = lineOutputs[lineIndex]
				} else {
					var ok bool
					lineOutput, ok = checkedMul(lineRuns, cfg.Recipe.Output)
					if !ok {
						return Layout{}, fmt.Errorf("recipe output overflow")
					}
				}
				lineSeconds, err := sumLineSeconds(cfg, lineRuns)
				if err != nil {
					return Layout{}, err
				}
				secondsTotal, err = checkedAdd(secondsTotal, lineSeconds)
				if err != nil {
					return Layout{}, fmt.Errorf("line time overflow")
				}
				lines = append(lines, GrossLine{
					StepKey:   stepKey,
					LineKey:   lineKey(slot),
					Signature: planIntermediateSignature(cfg, lineRuns),
					ProductID: productID,
					TargetID:  0,
					Slot:      slot,
					Runs:      lineRuns,
					Output:    lineOutput,
					Seconds:   lineSeconds,
				})
				for _, ingredient := range cfg.Recipe.Inputs {
					qty, err := lineMaterial(cfg, ingredient.Quantity, lineRuns)
					if err != nil {
						return Layout{}, fmt.Errorf("material line overflow for %d", ingredient.TypeID)
					}
					total, err := checkedAdd(inputTotals[ingredient.TypeID], qty)
					if err != nil {
						return Layout{}, fmt.Errorf("material demand overflow for %d", ingredient.TypeID)
					}
					inputTotals[ingredient.TypeID] = total
					perLine := inputLines[ingredient.TypeID]
					if len(perLine) == 0 {
						perLine = make([]int64, len(perLineRuns))
						inputLines[ingredient.TypeID] = perLine
					}
					merged, err := checkedAdd(perLine[lineIndex], qty)
					if err != nil {
						return Layout{}, fmt.Errorf("material demand overflow for %d", ingredient.TypeID)
					}
					perLine[lineIndex] = merged
				}
				slot++
			}
			step.Seconds = secondsTotal
			steps = append(steps, step)
			policy.setConfig(stepKey, cfg)
			policy.setStat(stepKey, allocSummary, runs, output, int64(len(perLineRuns)), perLineRuns)
			inputIDs := make([]int64, 0, len(inputTotals))
			for inputID := range inputTotals {
				inputIDs = append(inputIDs, inputID)
			}
			slices.Sort(inputIDs)
			for _, inputID := range inputIDs {
				profile, err := resolver.profile(group.RepresentativeID, inputID)
				if err != nil {
					return Layout{}, err
				}
				record := planConsumption{
					ConsumerKey:    stepKey,
					ProductID:      inputID,
					Quantity:       inputTotals[inputID],
					LineQuantities: inputLines[inputID],
					DestinationID:  site.ID,
					TargetIDs:      targets,
					Made:           profile.Made,
				}
				if profile.Made {
					record.BranchKey = profile.Hash
				}
				if err := addConsumption(record); err != nil {
					return Layout{}, err
				}
			}
		}
	}

	// Bought leaf demand has no recipe step, but it must still consume the queue
	// pool deterministically and leave a net purchase remainder. All consumers
	// have contributed by now, so allocate each bought product's demand group in
	// type order with the same target-order then logical-step tie breaks.
	boughtIDs := make([]int64, 0, len(boughtByProduct))
	for productID := range boughtByProduct {
		boughtIDs = append(boughtIDs, productID)
	}
	slices.Sort(boughtIDs)
	for _, productID := range boughtIDs {
		indexCount := len(boughtByProduct[productID])
		if cap(demandScratch) < indexCount {
			demandScratch = make([]planAllocationDemand, 0, indexCount)
		} else {
			demandScratch = demandScratch[:0]
		}
		for _, ci := range boughtByProduct[productID] {
			record := consumptions[ci]
			if record.ProductID != productID || record.Made {
				continue
			}
			order := int64(math.MaxInt64)
			for _, targetID := range record.TargetIDs {
				if rank, ok := targetRanks[targetID]; ok && int64(rank) < order {
					order = int64(rank)
				}
			}
			demandScratch = append(demandScratch, planAllocationDemand{
				ProductID:             productID,
				Quantity:              record.Quantity,
				DestinationSiteID:     record.DestinationID,
				DestinationLocationID: policy.locationFor(record.DestinationID),
				ConsumerKey:           record.ConsumerKey,
				StepKey:               "",
				TargetIDs:             record.TargetIDs,
				TargetOrder:           order,
			})
		}
		sortAllocationDemands(demandScratch, tieStepKeys)
		if _, err := policy.allocateDemandsForBought(productID, demandScratch); err != nil {
			return Layout{}, err
		}
	}

	// Finalize external step keys. A single unambiguous intermediate keeps
	// the previous Step 3 logical key; split groups add only a discriminator
	// that is needed to keep them distinct (own settings first, recursive
	// grouping hash only when identical own settings were split by downstream
	// incompatibility).
	finalStepKey := finalizeStepKeyMap(stepMeta)
	mapStepKey := func(key string) string {
		if final, ok := finalStepKey[key]; ok {
			return final
		}
		return key
	}
	for i := range steps {
		steps[i].Key = mapStepKey(steps[i].Key)
	}
	for i := range lines {
		lines[i].StepKey = mapStepKey(lines[i].StepKey)
	}
	if policy != nil {
		mappedStats := make(map[string]*stepSupplyStat, len(policy.stats))
		for key, stat := range policy.stats {
			final := mapStepKey(key)
			stat.StepKey = final
			for i := range stat.Consumers {
				stat.Consumers[i].ConsumerKey = mapStepKey(stat.Consumers[i].ConsumerKey)
			}
			mappedStats[final] = stat
		}
		policy.stats = mappedStats
		if len(policy.stepConfigs) > 0 {
			mappedConfigs := make(map[string]planConfig, len(policy.stepConfigs))
			for key, cfg := range policy.stepConfigs {
				mappedConfigs[mapStepKey(key)] = cfg
			}
			policy.stepConfigs = mappedConfigs
		}
		for productID, row := range policy.bought {
			for i := range row.Consumers {
				row.Consumers[i].ConsumerKey = mapStepKey(row.Consumers[i].ConsumerKey)
			}
			policy.bought[productID] = row
		}
		for i := range policy.reservations {
			policy.reservations[i].StepKey = mapStepKey(policy.reservations[i].StepKey)
			policy.reservations[i].ConsumerKey = mapStepKey(policy.reservations[i].ConsumerKey)
		}
	}

	if len(consumptions) > MaxGrossEdges {
		return Layout{}, fmt.Errorf("too many plan edges (limit %d)", MaxGrossEdges)
	}
	edges := make([]Edge, 0, len(consumptions))
	rows := make(map[int64]*Requirement)
	rowFor := func(id int64) *Requirement {
		if rows[id] == nil {
			rows[id] = &Requirement{TypeID: id}
		}
		return rows[id]
	}
	for _, record := range consumptions {
		producerKey := ""
		if record.Made {
			key := demandGroupKey{ProductID: record.ProductID, BranchKey: record.BranchKey}
			var ok bool
			producerKey, ok = producerByGroup[key]
			if !ok {
				return Layout{}, fmt.Errorf("missing producer for product %d", record.ProductID)
			}
			producerKey = mapStepKey(producerKey)
		}
		edges = append(edges, Edge{
			ConsumerKey:    mapStepKey(record.ConsumerKey),
			ProducerKey:    producerKey,
			ProductID:      record.ProductID,
			Quantity:       record.Quantity,
			DestinationID:  record.DestinationID,
			LineQuantities: record.LineQuantities,
		})
		row := rowFor(record.ProductID)
		intermediate, err := checkedAdd(row.Intermediate, record.Quantity)
		if err != nil {
			return Layout{}, fmt.Errorf("demand overflow for %d", record.ProductID)
		}
		row.Intermediate = intermediate
	}
	for _, step := range steps {
		row := rowFor(step.ProductID)
		runs, err := checkedAdd(row.Runs, step.Runs)
		if err != nil {
			return Layout{}, fmt.Errorf("run overflow for %d", step.ProductID)
		}
		produced, err := checkedAdd(row.Produced, step.Output)
		if err != nil {
			return Layout{}, fmt.Errorf("output overflow for %d", step.ProductID)
		}
		row.Runs, row.Produced = runs, produced
		if step.Root {
			final, err := checkedAdd(row.Final, step.Need)
			if err != nil {
				return Layout{}, fmt.Errorf("target demand overflow for %d", step.ProductID)
			}
			row.Final = final
		}
	}
	rowsOut := make([]Requirement, 0, len(rows))
	for _, row := range rows {
		rowsOut = append(rowsOut, *row)
	}
	slices.SortFunc(rowsOut, func(a, b Requirement) int { return cmp.Compare(a.TypeID, b.TypeID) })

	seenRoute := map[Route]bool{}
	routes := make([]Route, 0)
	for _, root := range input.Roots {
		route := root.Config.Route
		if !seenRoute[route] {
			seenRoute[route] = true
			routes = append(routes, route)
		}
	}
	intermediateSeen := map[Route]bool{}
	intermediateRoutes := make([]Route, 0)
	for _, step := range steps {
		if step.Root {
			continue
		}
		// Unrefined steps report the actual raw formula in Step.RecipeID, but
		// Make/Buy choices and routing remain keyed by the logical normal
		// product and normal formula retained in the batch pair.
		recipeID := step.RecipeID
		if step.Unrefined != nil {
			recipeID = step.Unrefined.Pair.NormalFormula
		}
		route := Route{ProductID: step.ProductID, Kind: step.Kind, RecipeID: recipeID}
		if !intermediateSeen[route] {
			intermediateSeen[route] = true
			intermediateRoutes = append(intermediateRoutes, route)
		}
		if !seenRoute[route] {
			seenRoute[route] = true
			routes = append(routes, route)
		}
	}
	layout.Rows = rowsOut
	layout.Routes = routes
	layout.IntermediateRoutes = intermediateRoutes
	layout.Lines = lines
	layout.Steps = steps
	layout.Edges = edges
	return layout, nil
}
