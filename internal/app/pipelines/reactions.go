package pipelines

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const reactionsPath = "/industry/unrefined-reactions/"

// legacyReactionsPath keeps shared links to the old pipeline reactions
// settings location working. The canonical page and nav entry live at
// reactionsPath.
const legacyReactionsPath = pagePath + "reactions/"

const (
	// forgeMarkRegionID is The Forge: the regional Mark updater writes
	// market_item_prices.mark here, and both sides of the reaction
	// comparison use that stored Mark rather than raw Jita buy/sell.
	forgeMarkRegionID = int64(10000002)
	// forgeMarkServeWindow follows the regional Mark updater's own
	// freshness policy: a hub sweeps every five minutes and a held book
	// serves for two gate windows plus a five-minute margin.
	forgeMarkServeWindow = 15 * time.Minute
	reactionUnavailable  = "Unavailable"
)

type reactionRow struct {
	Pair                 pipeline.ReactionPair
	ProductName, RawName string
	UseRaw, StaleChoice  bool
	Ambiguous            bool
	Normal, Raw          reactionComparison
}

type reactionMaterial struct {
	TypeID, Quantity       int64
	Name, UnitPrice, Value string
}

type reactionComparison struct {
	FormulaID                                        int64
	Inputs, Outputs                                  []reactionMaterial
	InputCost, OutputValue, Fee, Net, Profit, Reason string
}

type reactionsView struct {
	module.ShellData
	Rows      []reactionRow
	Oldest    string
	Notice    string
	ScrapPct  string
	FeePct    string
	Freshness string
	CanSave   bool
}

func (v *reactionsView) Shell() *module.ShellData { return &v.ShellData }

func reactionISK(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return reactionUnavailable
	}
	return esi.FormatISK(value) + " ISK"
}

func finitePositive(value float64) bool {
	return value > 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

// forgeQuote is one stored The Forge Mark quote for a reaction material.
// Effective is the later of the row's own update and The Forge sweep that
// verified it (unchanged own rows are as fresh as the sweep, matching the
// pricing store). Freshness is evaluated against the same serve window as
// the regional updater.
type forgeQuote struct {
	Name        string
	Mark        float64
	Adjusted    float64
	Updated     time.Time
	Source      string
	Effective   time.Time
	HasMark     bool
	HasAdjusted bool
	Fresh       bool
}

func quoteName(q forgeQuote, typeID int64) string {
	if name := strings.TrimSpace(q.Name); name != "" {
		return name
	}
	return fmt.Sprintf("Type #%d", typeID)
}

func quoteEffectiveTime(updated time.Time, source string, sweep time.Time) time.Time {
	if source == "region_microstructure" || source == "hub_microstructure" {
		if sweep.After(updated) {
			return sweep
		}
	}
	return updated
}

func quoteFresh(effective, sweep, now time.Time) bool {
	if effective.IsZero() {
		return false
	}
	if !sweep.IsZero() && now.Sub(sweep) > forgeMarkServeWindow {
		return false
	}
	return now.Sub(effective) <= forgeMarkServeWindow
}

// loadForgeMarkQuotes reads type names, The Forge Mark quotes, adjusted
// prices and the region's sweep stamp in two batched stored queries under
// the caller's transaction. No ESI request is made on the render path.
func loadForgeMarkQuotes(ctx context.Context, tx pgx.Tx, ids []int64, now time.Time) (map[int64]forgeQuote, time.Time, error) {
	quotes := make(map[int64]forgeQuote, len(ids))
	if len(ids) == 0 {
		return quotes, time.Time{}, nil
	}
	var sweep time.Time
	err := tx.QueryRow(ctx, `SELECT swept_at FROM market_region_sweeps WHERE region_id=$1`, forgeMarkRegionID).Scan(&sweep)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, err
	}
	rows, err := tx.Query(ctx, `SELECT id,COALESCE(t.name,''),COALESCE(m.mark,0),COALESCE(g.adjusted_price,0),
		m.updated_at,COALESCE(m.source,'')
		FROM unnest($1::bigint[]) AS id
		LEFT JOIN sde_types t ON t.type_id=id
		LEFT JOIN market_item_prices m ON m.type_id=id AND m.region_id=$2
		LEFT JOIN guide_prices g ON g.type_id=id
		ORDER BY id`, ids, forgeMarkRegionID)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name, source string
		var mark, adjusted float64
		var updated *time.Time
		if err := rows.Scan(&id, &name, &mark, &adjusted, &updated, &source); err != nil {
			return nil, time.Time{}, err
		}
		q := forgeQuote{Name: name, Source: source}
		if finitePositive(mark) {
			q.Mark, q.HasMark = mark, true
		}
		if finitePositive(adjusted) {
			q.Adjusted, q.HasAdjusted = adjusted, true
		}
		if updated != nil {
			q.Updated = updated.UTC()
		}
		q.Effective = quoteEffectiveTime(q.Updated, q.Source, sweep.UTC())
		q.Fresh = q.HasMark && quoteFresh(q.Effective, sweep.UTC(), now)
		quotes[id] = q
	}
	return quotes, sweep.UTC(), rows.Err()
}

func forgeFreshness(now, sweep, oldest time.Time, haveMark bool) string {
	format := func(at time.Time) string { return at.UTC().Format("2006-01-02 15:04 UTC") }
	switch {
	case !sweep.IsZero() && now.Sub(sweep) > forgeMarkServeWindow:
		return fmt.Sprintf("The Forge Mark data is stale: last verified %s (%s).", format(sweep), scienceAgeText(now, sweep))
	case haveMark && oldest.IsZero():
		return "The Forge Mark data is stale: a stored quote has no verification timestamp."
	case haveMark && now.Sub(oldest) > forgeMarkServeWindow:
		return fmt.Sprintf("The Forge Mark data is stale: oldest stored quote %s.", format(oldest))
	case !sweep.IsZero():
		return fmt.Sprintf("The Forge Mark data is fresh: last verified %s (%s).", format(sweep), scienceAgeText(now, sweep))
	case haveMark:
		return fmt.Sprintf("The Forge Mark data is fresh: oldest stored quote %s (%s).", format(oldest), scienceAgeText(now, oldest))
	default:
		return "No stored The Forge Mark quotes are available."
	}
}

type reactionMaterialIssue struct {
	kind   string
	typeID int64
}

type reactionMaterialSet struct {
	rows      []reactionMaterial
	estimated map[int64]float64
	issues    []reactionMaterialIssue
	issueAt   map[reactionMaterialIssue]bool
}

func (s *reactionMaterialSet) addIssue(kind string, typeID int64) {
	issue := reactionMaterialIssue{kind: kind, typeID: typeID}
	if s.issueAt[issue] {
		return
	}
	if s.issueAt == nil {
		s.issueAt = map[reactionMaterialIssue]bool{}
	}
	s.issueAt[issue] = true
	s.issues = append(s.issues, issue)
}

func reactionMaterialRows(items []pipeline.Ingredient, quotes map[int64]forgeQuote) reactionMaterialSet {
	set := reactionMaterialSet{estimated: map[int64]float64{}, issueAt: map[reactionMaterialIssue]bool{}}
	for _, item := range items {
		q := quotes[item.TypeID]
		row := reactionMaterial{TypeID: item.TypeID, Quantity: item.Quantity, Name: quoteName(q, item.TypeID)}
		if item.Quantity <= 0 {
			row.Value = reactionISK(0)
			if q.HasMark && q.Fresh {
				row.UnitPrice = reactionISK(q.Mark)
			} else {
				row.UnitPrice = reactionUnavailable
			}
		} else if !q.HasMark {
			row.UnitPrice, row.Value = reactionUnavailable, reactionUnavailable
			set.addIssue("missing", item.TypeID)
		} else if !q.Fresh {
			row.UnitPrice, row.Value = reactionUnavailable, reactionUnavailable
			set.addIssue("stale", item.TypeID)
		} else {
			set.estimated[item.TypeID] = q.Mark
			row.UnitPrice = reactionISK(q.Mark)
			row.Value = reactionISK(float64(item.Quantity) * q.Mark)
		}
		set.rows = append(set.rows, row)
	}
	return set
}

func reactionIssueReason(issue reactionMaterialIssue, quotes map[int64]forgeQuote) string {
	q := quotes[issue.typeID]
	name := quoteName(q, issue.typeID)
	switch issue.kind {
	case "missing":
		return fmt.Sprintf("missing The Forge Mark quote for %s (#%d)", name, issue.typeID)
	case "stale":
		if q.Effective.IsZero() {
			return fmt.Sprintf("stale The Forge Mark quote for %s (#%d): no verification timestamp", name, issue.typeID)
		}
		return fmt.Sprintf("stale The Forge Mark quote for %s (#%d), last verified %s",
			name, issue.typeID, q.Effective.UTC().Format("2006-01-02 15:04 UTC"))
	case "adjusted":
		return fmt.Sprintf("missing adjusted price for the reprocessing fee: %s (#%d)", name, issue.typeID)
	default:
		return "reaction comparison is unavailable"
	}
}

func unavailableComparison(formulaID int64, inputs, outputs []reactionMaterial, reason string) reactionComparison {
	return reactionComparison{
		FormulaID: formulaID, Inputs: inputs, Outputs: outputs,
		InputCost: reactionUnavailable, OutputValue: reactionUnavailable,
		Fee: reactionUnavailable, Net: reactionUnavailable, Profit: reactionUnavailable,
		Reason: reason,
	}
}

// buildReactionComparison values one actual formula run. Inputs and outputs
// both use The Forge stored Mark; the reprocessing fee uses adjusted prices
// for reprocessed outputs only. Missing or stale required quotes make the
// comparison unavailable with a reason instead of using zero.
func buildReactionComparison(formulaID int64, inputs, outputs []pipeline.Ingredient,
	quotes map[int64]forgeQuote, feeFraction float64) reactionComparison {
	inputSet := reactionMaterialRows(inputs, quotes)
	outputSet := reactionMaterialRows(outputs, quotes)
	issues := append([]reactionMaterialIssue(nil), inputSet.issues...)
	seen := make(map[reactionMaterialIssue]bool, len(issues))
	for _, issue := range issues {
		seen[issue] = true
	}
	for _, issue := range outputSet.issues {
		if !seen[issue] {
			seen[issue] = true
			issues = append(issues, issue)
		}
	}
	if feeFraction > 0 {
		adjustedSet := reactionMaterialSet{issueAt: map[reactionMaterialIssue]bool{}}
		for _, item := range outputs {
			if item.Quantity <= 0 {
				continue
			}
			q := quotes[item.TypeID]
			if !q.HasMark || !q.Fresh {
				continue // already reported as missing/stale
			}
			if !q.HasAdjusted {
				issue := reactionMaterialIssue{kind: "adjusted", typeID: item.TypeID}
				if !seen[issue] {
					seen[issue] = true
					adjustedSet.issues = append(adjustedSet.issues, issue)
				}
			}
		}
		issues = append(issues, adjustedSet.issues...)
	}
	if len(issues) > 0 {
		reasons := make([]string, 0, len(issues))
		for _, issue := range issues {
			reasons = append(reasons, reactionIssueReason(issue, quotes))
		}
		return unavailableComparison(formulaID, inputSet.rows, outputSet.rows, strings.Join(reasons, "; "))
	}
	var adjusted map[int64]float64
	if feeFraction > 0 {
		adjusted = map[int64]float64{}
		for _, item := range outputs {
			if q := quotes[item.TypeID]; q.HasAdjusted {
				adjusted[item.TypeID] = q.Adjusted
			}
		}
	}
	estimated := make(map[int64]float64, len(inputSet.estimated)+len(outputSet.estimated))
	for id, price := range inputSet.estimated {
		estimated[id] = price
	}
	for id, price := range outputSet.estimated {
		estimated[id] = price
	}
	value, err := pipeline.ValueReaction(inputs, outputs, estimated, adjusted, feeFraction)
	if err != nil {
		return unavailableComparison(formulaID, inputSet.rows, outputSet.rows,
			"reaction comparison is unavailable: "+err.Error())
	}
	return reactionComparison{
		FormulaID:   formulaID,
		Inputs:      inputSet.rows,
		Outputs:     outputSet.rows,
		InputCost:   reactionISK(value.InputCost),
		OutputValue: reactionISK(value.OutputValue),
		Fee:         reactionISK(value.ReprocessFee),
		Net:         reactionISK(value.OutputValue - value.ReprocessFee - value.InputCost),
		Profit:      fmt.Sprintf("%.2f%%", value.ProfitRatio*100),
	}
}

func unrefinedComparisonIngredients(entry pipeline.ReactionCatalogEntry, yield float64) ([]pipeline.Ingredient, error) {
	batch, err := pipeline.UnrefinedRecipe{Entry: entry, ScrapYield: yield}.ForRuns(1)
	if err != nil {
		return nil, err
	}
	outputs := []pipeline.Ingredient{{TypeID: entry.Pair.ProductID, Quantity: batch.Output}}
	for _, byproduct := range batch.Byproducts {
		if byproduct.Quantity > 0 {
			outputs = append(outputs, byproduct)
		}
	}
	return outputs, nil
}

func (p page) showReactions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		http.Error(w, "Could not load reaction data.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	settings, err := pipeline.LoadReprocessingSettings(ctx, tx, p.UserID(ctx))
	if err != nil {
		http.Error(w, "Could not load reaction settings.", http.StatusInternalServerError)
		return
	}
	catalog, err := pipeline.ReactionCatalog(ctx, tx)
	if err != nil {
		logging.Errorf("pipeline reaction catalog: %v", err)
		http.Error(w, "Reaction data is unavailable or incomplete.", http.StatusServiceUnavailable)
		return
	}
	type choice struct {
		normal, raw int64
		useRaw      bool
	}
	choices := map[int64]choice{}
	rows, err := tx.Query(ctx, `SELECT product_type_id,normal_formula_id,raw_formula_id,use_raw FROM pipeline_reaction_routes WHERE user_id=$1`, p.UserID(ctx))
	if err != nil {
		http.Error(w, "Could not load reaction settings.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var id int64
		var c choice
		if err = rows.Scan(&id, &c.normal, &c.raw, &c.useRaw); err != nil {
			break
		}
		choices[id] = c
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not load reaction settings.", http.StatusInternalServerError)
		return
	}
	ids, seen := []int64{}, map[int64]bool{}
	add := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, entry := range catalog {
		add(entry.Pair.ProductID)
		add(entry.Pair.RawProductID)
		for _, list := range [][]pipeline.Ingredient{entry.NormalInputs, entry.RawInputs, entry.RawOutputs} {
			for _, item := range list {
				add(item.TypeID)
			}
		}
	}
	now := time.Now().UTC()
	quotes, sweep, err := loadForgeMarkQuotes(ctx, tx, ids, now)
	if err != nil {
		http.Error(w, "Could not load stored prices.", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Could not load reaction data.", http.StatusInternalServerError)
		return
	}
	var oldest time.Time
	haveMark := false
	for _, q := range quotes {
		if !q.HasMark {
			continue
		}
		haveMark = true
		if q.Effective.IsZero() {
			oldest = time.Time{}
			break
		}
		if oldest.IsZero() || q.Effective.Before(oldest) {
			oldest = q.Effective
		}
	}
	productCount := map[int64]int{}
	for _, entry := range catalog {
		productCount[entry.Pair.ProductID]++
	}
	v := reactionsView{
		ShellData: p.PageShell(ctx),
		ScrapPct:  percentText(settings.ScrapYield),
		FeePct:    percentText(settings.FeeFraction),
		Freshness: forgeFreshness(now, sweep, oldest, haveMark),
	}
	if !oldest.IsZero() {
		v.Oldest = oldest.UTC().Format("2006-01-02 15:04 UTC")
	}
	canSave := false
	for _, entry := range catalog {
		pair := entry.Pair
		ambiguous := productCount[pair.ProductID] > 1
		if !ambiguous {
			canSave = true
		}
		row := reactionRow{
			Pair: pair, ProductName: quoteName(quotes[pair.ProductID], pair.ProductID),
			RawName:   quoteName(quotes[pair.RawProductID], pair.RawProductID),
			Ambiguous: ambiguous,
		}
		if c, ok := choices[pair.ProductID]; ok {
			row.StaleChoice = c.normal != pair.NormalFormula || c.raw != pair.RawFormula
			row.UseRaw = !row.StaleChoice && c.useRaw
		}
		normalOutputs := []pipeline.Ingredient{{TypeID: pair.ProductID, Quantity: pair.NormalOutput}}
		row.Normal = buildReactionComparison(pair.NormalFormula, entry.NormalInputs, normalOutputs, quotes, 0)
		if rawOutputs, err := unrefinedComparisonIngredients(entry, settings.ScrapYield); err != nil {
			row.Raw = unavailableComparison(pair.RawFormula, reactionMaterialRows(entry.RawInputs, quotes).rows, nil,
				"unrefined output is unavailable: "+err.Error())
		} else {
			row.Raw = buildReactionComparison(pair.RawFormula, entry.RawInputs, rawOutputs, quotes, settings.FeeFraction)
		}
		v.Rows = append(v.Rows, row)
	}
	v.CanSave = canSave
	p.Render(ctx, w, http.StatusOK, "pipeline_reactions.html", &v)
}

// loadAmbiguousReactionProducts reports which product IDs currently have more
// than one published candidate pair, so the page can flag them and leave
// their saved route untouched.
func loadAmbiguousReactionProducts(ctx context.Context, tx pgx.Tx) (map[int64]bool, int, error) {
	catalog, err := pipeline.ReactionCatalog(ctx, tx)
	if err != nil {
		return nil, 0, err
	}
	counts := make(map[int64]int, len(catalog))
	for _, entry := range catalog {
		counts[entry.Pair.ProductID]++
	}
	ambiguous := make(map[int64]bool)
	saveable := 0
	for id, count := range counts {
		if count > 1 {
			ambiguous[id] = true
		} else {
			saveable++
		}
	}
	return ambiguous, saveable, nil
}

// reactionRouteValue returns the one explicit route radio value for a
// product. Missing, repeated or unknown route values are rejected instead of
// defaulting a row (especially a stale saved route) to normal.
func reactionRouteValue(r *http.Request, productValue string, productID int64) (string, bool) {
	key := "route_" + productValue
	values, ok := r.PostForm[key]
	formattedKey := "route_" + strconv.FormatInt(productID, 10)
	if formattedKey != key {
		if extra, exists := r.PostForm[formattedKey]; exists {
			if ok {
				return "", false // both spellings supplied: duplicate submission
			}
			values, ok = extra, true
		}
	}
	if !ok || len(values) != 1 {
		return "", false
	}
	raw := values[0]
	if raw != "normal" && raw != "raw" {
		return "", false
	}
	return raw, true
}

func (p page) saveReaction(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	products, normals, raws := r.PostForm["product"], r.PostForm["normal"], r.PostForm["raw"]
	if len(products) == 0 || len(products) != len(normals) || len(products) != len(raws) || len(products) > 1000 {
		http.Error(w, "Invalid reaction choices.", http.StatusBadRequest)
		return
	}
	for key, values := range r.PostForm {
		if strings.HasPrefix(key, "route_") && len(values) != 1 {
			http.Error(w, "Select one reaction route for each product.", http.StatusBadRequest)
			return
		}
	}
	ctx := r.Context()
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		http.Error(w, "Could not load reaction data.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	ambiguous, saveable, err := loadAmbiguousReactionProducts(ctx, tx)
	if err != nil {
		logging.Errorf("pipeline reaction catalog: %v", err)
		http.Error(w, "Reaction data is unavailable or incomplete.", http.StatusServiceUnavailable)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Could not load reaction data.", http.StatusInternalServerError)
		return
	}
	if saveable == 0 {
		http.Error(w, "No reaction pairs can be saved until ambiguous pairs are reviewed.", http.StatusBadRequest)
		return
	}
	choices := make([]pipeline.ReactionChoice, 0, len(products))
	seenProducts := map[int64]bool{}
	for i, value := range products {
		product := positive(value)
		if product == 0 {
			http.Error(w, "Select a reaction route.", http.StatusBadRequest)
			return
		}
		if ambiguous[product] {
			// Ambiguous pairs are flagged for review; leave any previously
			// saved route untouched instead of switching it automatically.
			continue
		}
		raw, ok := reactionRouteValue(r, value, product)
		if !ok {
			http.Error(w, "Select a fresh reaction route for each product.", http.StatusBadRequest)
			return
		}
		normalFormula, rawFormula := positive(normals[i]), positive(raws[i])
		if normalFormula == 0 || rawFormula == 0 || normalFormula == rawFormula || seenProducts[product] {
			http.Error(w, "Invalid reaction choices.", http.StatusBadRequest)
			return
		}
		seenProducts[product] = true
		choices = append(choices, pipeline.ReactionChoice{
			ProductID: product, NormalFormula: normalFormula, RawFormula: rawFormula, UseRaw: raw == "raw",
		})
	}
	if len(choices) == 0 {
		http.Error(w, "Select a reaction route to save.", http.StatusBadRequest)
		return
	}
	if err := p.store.SaveReactionChoices(ctx, p.UserID(ctx), choices); err != nil {
		if errors.Is(err, pipeline.ErrConflict) {
			http.Error(w, "Reaction choices conflict with the current reaction data; reload and review.", http.StatusBadRequest)
		} else {
			http.Error(w, "The selected reaction pair is unavailable.", http.StatusBadRequest)
		}
		return
	}
	http.Redirect(w, r, reactionsPath, http.StatusSeeOther)
}
