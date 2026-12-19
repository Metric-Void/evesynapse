package buildplanner

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
	"evesynapse/internal/tags"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Build Planner page (/planner/): pick a manufacturable product,
// get its full build chain with owned-blueprint ME/TE prefilled,
// your stockpile netted against requirements, and a priced
// shopping list. Everything reads local state, the SDE industry
// tables, the blueprint/asset snapshots, and the price cache, so
// the handler never touches ESI.
// ---------------------------------------------------------------------------

// plannerView is the Planner page body.
type plannerView struct {
	Warming  bool // planner tables empty: SDE industry import outstanding
	Query    string
	Searched bool
	Fix      string // the corrected query the results answer when Query as typed found nothing
	Results  []plannerResultRow
	Notice   string // soft dead-end (pick can't be manufactured, plan too large)
	Plan     *planView
}

// plannerResultRow is one product search hit.
type plannerResultRow struct {
	Name string
	URL  string // /planner/?product=<type id>
}

// planView is one computed build plan, display-ready.
type planView struct {
	ProductTypeID  int64
	ProductName    string
	BlueprintName  string
	Payload        template.JS // plan JSON for the interactive tabs; "" when none
	Meta           *planPayload
	ChainMap       *chainmap.Map
	Market         string // "guide" (The Forge) | a region id
	MarketName     string // "The Forge" | the picked region's name
	SystemName     string
	IndexLine      string
	SlotsLine      string
	TimeFactorNote string
	OwnerNote      string // set when the plan spans characters (planOwnerNote)
	VerdictText    string
	VerdictCls     string
	FacilityNote   string
	FeeTerms       string // "facility tax 0.25% · SCC surcharge 4%"
	FacilityTaxPct string // the facility tax in use, as a percentage
	AlphaClone     bool   // an Alpha clone installs the jobs
	StructureID    int64
	RigTier        string
	ExactFit       bool // selected saved manufacturing structure uses exact rig slots
	// Reactions is the reaction chain setting and its refinery;
	// SavedStructures the viewer's saved engineering complexes, and
	// SavedStructure the one in use ("" for the presets).
	Reactions       planReactionView
	SavedStructures []plannerChoice
	CorpStructures  []plannerChoice
	SavedStructure  string
	HdrProfitCls    string
	HdrLanded       string
	HdrLandedSub    string
	HdrValue        string
	HdrMargin       string
	HdrMarginSub    string
	HdrElapsed      string
	HdrElapsedSub   string
	Runs            int64
	ProducedLine    string // "1,200 units (12 runs × 100 per run)"
	StockNote       string // "Requirements are netted against everything your characters hold."
	MaxRunNote      string // blueprint max production limit, "" when unknown
	Skills          []string
	Rows            []planRowView
	MEInputs        []planMEInput
	MESummary       string        // one-line rollup of MEInputs; "" when none
	Shopping        []planRowView // reuses the row shape; only name/qty/price cells fill
	ShoppingTotal   string        // "" when some lines are unpriced
	TotalTime       string
	ProductValue    string
	Margin          string
	MarginNote      string
	PricesNote      string

	// "Judge as" scoping (character or tag), empty/nil when the
	// plan is judged generally: a skill check against the
	// scope's trained skills and a worth-making verdict priced
	// from the same stored sources as the rest of the page.
	JudgeOptions []judgeOption
	JudgeLabel   string // current scope's display name; "Everyone together" when general
	SkillsJudge  *skillsJudge
	Verdict      *planVerdict
}

// judgeOption is one entry of the "Judge as" select.
type judgeOption struct {
	Value    string // "" | "char:<id>" | "tag:<name>"
	Label    string
	Selected bool
}

// skillJudgeLine is one required skill held up against a scope.
type skillJudgeLine struct {
	Text string
	OK   bool
}

// skillsJudge is the can-this-scope-build-it answer.
type skillsJudge struct {
	Heading  string // "Can Burzrujat build this?"
	Known    bool   // the scope has skill snapshots at all
	Note     string // why not, or partial-coverage honesty
	CanBuild bool
	Lines    []skillJudgeLine
	Summary  string
	Tip      string // hover text for the glyph: coverage summary, or the short skills
}

// planVerdict is the worth-making economics of a scoped plan.
type planVerdict struct {
	Heading   string // "Worth it?, judged as …"
	Cost      string // net buy cost after stock, "" when unpriceable
	SellValue string // expected value of the output, "" when unknown
	Profit    string // whole plan before job fees, "" unless both sides known
	Fees      string // job fees of every build in the tree, "" when any is unknown
	// ProfitAfterFees is the profit less the job fees, "" unless
	// the profit and every fee are known; AfterFeesCls colours it.
	ProfitAfterFees string
	AfterFeesCls    string
	ProfitPerRun    string
	MarginPct       string
	Incomplete      bool // some input price is missing
	Note            string
}

// planRowView is one display row of the plan tree (or, with fewer
// cells filled, of the shopping list).
type planRowView struct {
	Pad        int // indent in px (depth × 18)
	Name       string
	URL        string // item details page
	Badge      string // "Build" | "Buy" | "Have"
	Base       string // "×86 per run"
	Need       string
	Have       string
	ToBuy      string
	RunsLine   string // "3 runs → 300 produced"
	ME         string // "10% (owned blueprint)"
	Time       string
	UnitPrice  string
	LineCost   string
	BvB        string // Buy-vs-build delta ("Build saves 1.2M" / "Buy saves 500K")
	Note       string // surplus / cycle / covered-by-stock notes
	SkillsLine string
}

// planMEInput is one blueprint's ME override field in the plan form.
type planMEInput struct {
	FieldName string // me_<blueprint type id>
	Label     string // product built from this blueprint
	Value     int
	Source    string // engine MESource: "override" | "owned" | "assumed"
}

// planMESummary compresses the ME wall into one line: the
// all-default case names the count, otherwise every non-default
// blueprint is listed and the rest collapse into one tail.
func planMESummary(inputs []planMEInput) string {
	if len(inputs) == 0 {
		return ""
	}
	var parts []string
	rest := 0
	restAssumed := true
	for _, in := range inputs {
		if in.Value != 0 {
			parts = append(parts, in.Label+" at ME"+strconv.Itoa(in.Value)+" ("+in.Source+")")
			continue
		}
		rest++
		if in.Source != "assumed" {
			restAssumed = false
		}
	}
	if rest > 0 {
		tail := strconv.Itoa(rest) + " at ME0"
		if rest == len(inputs) {
			tail = strconv.Itoa(rest) + " component" + humanize.PluralSuffix(rest) + " at ME0"
		}
		if restAssumed {
			tail += " (assumed)"
		}
		parts = append(parts, tail)
	}
	return strings.Join(parts, ", ")
}

// plannerMaxRunsInput clamps the runs form field; the node cap in
// the engine is the real guard against runaway plans.
const plannerMaxRunsInput = 1000000

// handlePlannerSuggest serves GET /planner/suggest?kind=system|region&q=:
// the settings pickers' autocomplete feed, in the shared
// suggest shape the app's other search boxes use. System rows
// carry their region as the label; region rows stand alone.
func handlePlannerSuggest(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		newPlanner(deps).suggest(w, r)
	}
}

func (app *planner) suggest(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	out := []module.SuggestItem{}
	for attempt := 0; len(q) >= 2 && attempt < 2; attempt++ {
		if attempt == 1 {
			if len(out) > 0 {
				break
			}
			// Nothing as typed: read it with its misspellings fixed.
			fix, ok := app.deps.CorrectSearch(q)
			if !ok {
				break
			}
			q = fix
		}
		pattern := "%" + q + "%"
		switch r.URL.Query().Get("kind") {
		case "region":
			// Universe and Trade hubs, the market's combined regions,
			// lead when the typed text matches their names.
			for _, id := range app.deps.MarketCombinedRegions() {
				if name, ok := app.deps.MarketRegionName(r.Context(), id); ok && strings.Contains(strings.ToLower(name), strings.ToLower(q)) {
					out = append(out, module.SuggestItem{ID: id, Name: name})
				}
			}
			rows, err := app.queries.SearchSDERegions(r.Context(), pattern)
			if err != nil {
				logging.Errorf("planner suggest regions %q: %v", q, err)
				break
			}
			for _, row := range rows {
				out = append(out, module.SuggestItem{ID: row.RegionID, Name: row.Name})
			}
		default:
			rows, err := app.queries.SearchSDESystems(r.Context(), pattern)
			if err != nil {
				logging.Errorf("planner suggest systems %q: %v", q, err)
				break
			}
			for _, row := range rows {
				out = append(out, module.SuggestItem{ID: row.SystemID, Name: row.Name, Label: row.RegionName})
			}
		}
	}
	app.deps.WriteSuggest(w, out)
}

func handlePlanner(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		newPlanner(deps).page(w, r)
	}
}

func (app *planner) page(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)} // public: no session needed
	data.HeadMeta = app.deps.HeadMeta(module.PageMeta{Title: "Build Planner", Description: "Plan EVE Online industry builds: materials, build steps and costs for manufacturable items, worked out from local market data.", CanonicalPath: "/planner/"})
	view := &plannerView{}
	data.Planner = view

	count, err := app.queries.CountSDEBlueprints(ctx)
	if err != nil {
		logging.Errorf("planner: count blueprints: %v", err)
		data.Error = "Could not load planner data; check the server log."
		app.deps.Render(ctx, w, http.StatusOK, "planner.html", data)
		return
	}
	if count == 0 {
		view.Warming = true
		app.deps.Render(ctx, w, http.StatusOK, "planner.html", data)
		return
	}

	q := r.URL.Query()
	view.Query = strings.TrimSpace(q.Get("q"))
	if view.Query != "" {
		view.Searched = true
		hits, err := app.queries.SearchManufacturableProducts(ctx, view.Query)
		if err == nil && len(hits) == 0 {
			if fix, ok := app.deps.CorrectSearch(view.Query); ok {
				if hits, err = app.queries.SearchManufacturableProducts(ctx, fix); err == nil && len(hits) > 0 {
					view.Fix = fix
				}
			}
		}
		if err != nil {
			logging.Errorf("planner: search %q: %v", view.Query, err)
			data.Error = "Search failed; check the server log."
		}
		for _, hit := range hits {
			view.Results = append(view.Results, plannerResultRow{
				Name: hit.Name,
				URL:  fmt.Sprintf("/planner/?product=%d", hit.TypeID),
			})
		}
	}

	if productID, perr := strconv.ParseInt(q.Get("product"), 10, 64); perr == nil && productID > 0 {
		plan, notice := app.buildPlanView(ctx, q, productID)
		switch {
		case notice != "":
			view.Notice = notice
		case plan != nil:
			view.Plan = plan
		}
	}

	if r.URL.Query().Get("format") == "csv" && view.Plan != nil {
		app.servePlannerCSV(w, view.Plan)
		return
	}
	if r.URL.Query().Get("format") == "json" && view.Plan != nil && view.Plan.Payload != "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(view.Plan.Payload))
		return
	}
	app.deps.Render(ctx, w, http.StatusOK, "planner.html", data)
}

// servePlannerCSV writes the build plan's material rows and
// shopping list as a CSV download.
func (app *planner) servePlannerCSV(w http.ResponseWriter, plan *planView) {
	header := []string{"Item", "Per run", "Need", "Have", "To buy", "Build", "ME/TE", "Time", "Unit price", "Buy cost", "Buy vs build"}
	rows := make([][]string, 0, len(plan.Rows)+len(plan.Shopping)+2)
	for _, row := range plan.Rows {
		rows = append(rows, []string{
			row.Name,
			row.Base,
			row.Need,
			row.Have,
			row.ToBuy,
			row.RunsLine,
			row.ME,
			row.Time,
			row.UnitPrice,
			row.LineCost,
			row.BvB,
		})
	}
	if len(plan.Shopping) > 0 {
		rows = append(rows, []string{}) // blank separator
		rows = append(rows, []string{"Shopping list", "Qty", "Unit price", "Line cost"})
		for _, row := range plan.Shopping {
			rows = append(rows, []string{
				row.Name,
				row.Need,
				row.UnitPrice,
				row.LineCost,
			})
		}
	}
	app.deps.ServeCSV(w, "build-plan", header, rows)
}

// buildPlanView runs the engine for one product pick and shapes
// the result for the template. notice is a user-safe dead-end.
func (app *planner) buildPlanView(ctx context.Context, q url.Values, productID int64) (*planView, string) {
	// A saved or corporation structure stands in for the planner's
	// own facility fields; work on a copy so the caller's query keeps
	// its pick.
	q = cloneValues(q)
	userChars := app.plannerAccountChars(ctx)
	allCharIDs := make([]int64, 0, len(userChars))
	for _, c := range userChars {
		allCharIDs = append(allCharIDs, c.CharacterID)
	}
	structPick := app.planSavedStructure(ctx, q, allCharIDs)
	runs := int64(1)
	if raw := q.Get("runs"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 1 {
			runs = n
		}
	}
	if runs > plannerMaxRunsInput {
		runs = plannerMaxRunsInput
	}
	overrides := map[int64]int{}
	for key, vals := range q {
		if !strings.HasPrefix(key, "me_") || len(vals) == 0 {
			continue
		}
		bpID, err1 := strconv.ParseInt(strings.TrimPrefix(key, "me_"), 10, 64)
		me, err2 := strconv.Atoi(vals[0])
		if err1 == nil && err2 == nil && bpID > 0 && me >= 0 && me <= 10 {
			overrides[bpID] = me
		}
	}

	src := &sdePlannerSource{app: app, ctx: ctx, memo: make(map[int64]*buildplan.Blueprint), none: make(map[int64]bool), reactions: q.Get("react") == "1"}
	// Warm the blueprint closure up front: expansion walks the
	// same tree, and per-blueprint reads stall capital plans.
	src.prefetch(productID)

	// "Judge as" scoping: the account's characters are the
	// universe of scopes (one character, or everyone carrying a
	// tag). An unknown or stale pick degrades to the general
	// view, exactly like a stale widget scope on Home. No pick
	// at all defaults to the acting character; an explicit
	// empty pick is the way back to everyone together.
	judgeParam := q.Get("judge")
	if !q.Has("judge") {
		judgeParam = defaultJudgeParam(userChars, app.deps.SessionCharacterID(ctx))
	}
	scope, judgeOptions := resolveJudgeScope(judgeParam, userChars)
	inputChars := userChars
	if scope.active() {
		// The All V stand-in owns nothing: its plan nets no stock.
		inputChars = scope.Chars
	}
	scoped := app.plannerInputsForChars(ctx, inputChars)
	owned, stock := scoped.Owned, scoped.Stock
	// One expansion per plan. The price source is settled before
	// it: a region needs only the type IDs of the blueprint
	// closure, which the warm above already holds. Every figure
	// on the page, in the CSV and in the plan data then comes from
	// the one result. Plan prices resolve from the stored house
	// sources (planPriceMap); job fees are charged on adjusted
	// prices, whatever the market, so the fee base still comes
	// from the guide.
	guide := app.deps.ValuationPrices(ctx)
	closure := src.closureTypes(productID)
	prices, market, marketName, pricesNote := app.planMarket(ctx, q, closure, productID, app.planPriceMap(ctx, closure))
	adjusted := planAdjustedMap(guide)
	systemID, systemName, costIndex, indexKnown := app.planBuildSystem(ctx, q.Get("system"))
	if structPick.HasSCIOverride {
		costIndex, indexKnown = structPick.SCIOverride/100, true
	}

	meRig, teRig := q.Get("rig"), q.Get("rig")
	if structPick.HasOverride {
		meRig, teRig = structPick.MERig, structPick.TERig
	}
	facMat, facTime, facCost, facNote, facStructure, facRig := app.planFacility(ctx, q.Get("structure"), meRig, teRig, systemID)
	exactManufacturingWanted := structPick.ExactFit && structPick.SavedID > 0
	if exactManufacturingWanted {
		// Exact fits are product-specific per built node: never pass the
		// saved legacy tier factors as a scalar fallback or label the
		// facility with a legacy rig tier.
		facMat, facTime, facCost = 1, 1, 1
		facRig = ""
		facNote = structPick.Name + " · exact rig fit"
	}
	facTax, alphaClone, feeTerms := planJobTaxes(q, facStructure)
	rxLevel, rxKnown := 5, false
	if owner := planOwner(inputChars, app.deps.SessionCharacterID(ctx)); owner != nil {
		if trained, ok := scoped.Skills[owner.CharacterID]; ok {
			rxLevel, rxKnown = trained[reactionplan.ReactionsSkill], true
		}
	}
	charIDs := make([]int64, 0, len(inputChars))
	for _, c := range inputChars {
		charIDs = append(charIDs, c.CharacterID)
	}
	// The reaction picker reads independent state from the pool; settle it
	// before opening any exact-fit read transaction so no pooled connection
	// is held across unrelated queries.
	rxView, rxFac, rxExact := app.planReactions(ctx, q, charIDs, rxLevel, rxKnown)

	var exactTx pgx.Tx
	var exactManufacturing, exactReaction buildplan.ExactFactorResolver
	rxExactActive := rxView.On && rxExact.Enabled
	if exactManufacturingWanted || rxExactActive {
		tx, txErr := app.deps.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if txErr != nil {
			logging.Errorf("planner: exact facility transaction: %v", txErr)
			return nil, "That facility's exact rig fit could not be loaded."
		}
		exactTx = tx
		userID := app.deps.UserID(ctx)
		if exactManufacturingWanted {
			exactManufacturing = planExactManufacturingResolver(ctx, tx, userID, structPick.SavedID)
		}
		if rxExactActive {
			exactReaction = planExactReactionResolver(ctx, tx, userID, rxExact.SavedID, rxExact.SkillTimeFactor)
		}
	}

	// Build performs only pure expansion plus the exact resolvers above, so
	// the read transaction lives no longer than this call.
	res, err := buildplan.Build(src, productID, buildplan.Input{
		Runs:               runs,
		MEOverride:         overrides,
		Owned:              owned,
		Stock:              stock,
		Prices:             prices,
		CostIndex:          costIndex,
		Adjusted:           adjusted,
		FacilityMatFactor:  facMat,
		FacilityTimeFactor: facTime,
		FacilityCostFactor: facCost,
		ExactManufacturing: exactManufacturing,
		ExactReaction:      exactReaction,
		FacilityTax:        facTax,
		AlphaClone:         alphaClone,
		Reaction:           rxFac,
	})
	if exactTx != nil {
		exactTx.Rollback(ctx) //nolint:errcheck
	}
	if errors.Is(err, buildplan.ErrExactFactorsUnavailable) {
		logging.Errorf("planner: exact facility (structure %d, refinery %d): %v", structPick.SavedID, rxExact.SavedID, err)
		if rxExactActive && strings.Contains(err.Error(), "reaction product") {
			return nil, "This refinery has exact rig slots whose product-specific reaction factors are unavailable for a product in this plan. Review the facility or use a legacy-tier refinery."
		}
		return nil, "This facility has exact rig slots whose product-specific factors are unavailable for a product in this plan. Review the facility or use a legacy-tier facility."
	}
	if errors.Is(err, buildplan.ErrNotManufacturable) {
		return nil, "That item has no manufacturing blueprint in the local data, so it can't be planned."
	}
	if err != nil {
		logging.Errorf("planner: build plan for product %d: %v", productID, err)
		return nil, "That plan couldn't be computed; check the server log."
	}
	if res.TooLarge {
		return nil, "That plan is too large to lay out."
	}

	// Names for everything on screen: tree items, shopping items,
	// blueprints, skills.
	ids := []int64{productID}
	buildplan.Walk(res.Root, func(n *buildplan.Node) {
		ids = append(ids, n.TypeID)
		if n.Blueprint != nil {
			ids = append(ids, n.Blueprint.BlueprintTypeID)
			for _, s := range n.Blueprint.Skills {
				ids = append(ids, s.TypeID)
			}
		}
	})
	names := app.deps.CachedTypeNames(ctx, ids)
	nameOf := func(id int64) string {
		if n, ok := names[id]; ok && n != "" {
			return n
		}
		return fmt.Sprintf("Type #%d", id)
	}

	root := res.Root
	rootBP := root.Blueprint
	view := &planView{
		ProductTypeID: productID,
		ProductName:   nameOf(productID),
		Runs:          runs,
	}
	if rootBP != nil {
		view.BlueprintName = nameOf(rootBP.BlueprintTypeID)
		perRun := buildplan.QuantityPerRun(rootBP)
		if perRun > 1 {
			view.ProducedLine = fmt.Sprintf("%s units (%s runs × %s per run)",
				esi.FormatInt(root.ProducedQty), esi.FormatInt(root.Runs), esi.FormatInt(perRun))
		} else {
			view.ProducedLine = fmt.Sprintf("%s units (%s runs)", esi.FormatInt(root.ProducedQty), esi.FormatInt(root.Runs))
		}
		if rootBP.MaxProductionLimit > 0 {
			view.MaxRunNote = fmt.Sprintf("Blueprint max production limit: %s runs", esi.FormatInt(rootBP.MaxProductionLimit))
		}
		for _, s := range rootBP.Skills {
			view.Skills = append(view.Skills, fmt.Sprintf("%s %s", nameOf(s.TypeID), esi.RomanLevel(int(s.Level))))
		}
	}
	if scope.active() {
		view.StockNote = scopeStockNote(scope, scoped)
	} else if len(stock) > 0 {
		view.StockNote = "Requirements are net of everything your linked characters currently hold."
	}
	view.JudgeOptions = judgeOptions
	view.JudgeLabel = "Everyone together"
	if scope.active() {
		view.JudgeLabel = scope.Label
	}
	if scope.active() {
		view.SkillsJudge = judgeSkills(scope, scoped, requiredSkillLevels(root), nameOf)
		view.Verdict = planVerdictFor(res, prices, productID)
	}

	// The header figures come from this payload, so the page
	// carries it too (planner.html, #plan-data): plan.js reads it
	// there and never asks for the plan a second time.
	payload, meta := app.buildPlanPayloadView(ctx, planPayloadArgs{
		Query: q, Result: res, Prices: prices,
		Market: market, MarketName: marketName, PricesNote: pricesNote,
		Stock: stock, Scoped: scoped, Chars: inputChars, ProductID: productID,
		SystemID: systemID, SystemName: systemName, Index: costIndex, IndexKnown: indexKnown,
		NameOf: nameOf,
	})
	view.Payload = payload
	view.Meta = meta
	view.ChainMap = buildPlanChainMap(meta)
	view.Market = meta.Market
	view.MarketName = meta.MarketName
	view.SystemName = meta.SystemName
	if meta.IndexKnown {
		view.IndexLine = strconv.FormatFloat(meta.IndexPct, 'f', 2, 64) + "%"
	} else {
		view.IndexLine = "unknown"
	}
	view.SlotsLine = strconv.Itoa(meta.Slots) + " slot"
	if meta.Slots != 1 {
		view.SlotsLine += "s"
	}
	if rxView.On {
		view.SlotsLine += " · " + strconv.Itoa(meta.RxSlots) + " reaction slot"
		if meta.RxSlots != 1 {
			view.SlotsLine += "s"
		}
	}
	view.TimeFactorNote = meta.TimeNote
	view.OwnerNote = meta.OwnerNote
	view.VerdictText, view.VerdictCls = planVerdictLine(meta)
	view.FacilityNote = facNote
	view.FeeTerms = feeTerms
	view.FacilityTaxPct = strconv.FormatFloat(facTax*100, 'f', -1, 64)
	view.AlphaClone = alphaClone
	view.StructureID = facStructure
	view.RigTier = facRig
	view.ExactFit = exactManufacturingWanted
	view.Reactions = rxView
	view.SavedStructures, view.CorpStructures, view.SavedStructure = structPick.SavedChoices, structPick.CorpChoices, structPick.Name
	if meta.Optimized.ProfKnown {
		switch {
		case meta.Optimized.Profit > 0:
			view.HdrProfitCls = "pos"
		case meta.Optimized.Profit < 0:
			view.HdrProfitCls = "neg"
		}
	}
	view.HdrLanded, view.HdrLandedSub, view.HdrValue, view.HdrMargin, view.HdrMarginSub, view.HdrElapsed, view.HdrElapsedSub = planHeaderLines(meta)

	// Flatten the tree; collect the ME inputs once per blueprint.
	seenME := make(map[int64]bool)
	buildplan.Walk(root, func(n *buildplan.Node) {
		view.Rows = append(view.Rows, planRow(n, nameOf))
		if n.Blueprint != nil && !seenME[n.Blueprint.BlueprintTypeID] {
			seenME[n.Blueprint.BlueprintTypeID] = true
			view.MEInputs = append(view.MEInputs, planMEInput{
				FieldName: fmt.Sprintf("me_%d", n.Blueprint.BlueprintTypeID),
				Label:     nameOf(n.TypeID),
				Value:     n.ME,
				Source:    n.MESource,
			})
		}
	})
	sort.Slice(view.MEInputs, func(i, j int) bool { return view.MEInputs[i].Label < view.MEInputs[j].Label })
	view.MESummary = planMESummary(view.MEInputs)

	// The shopping list (CSV) is the full build's, each line priced by
	// walking the sell orders for its quantity (planFinishPreset), so it
	// matches the list the page draws.
	var shopTotal int64
	unpriced := 0
	for _, line := range meta.Full.Shopping {
		row := planRowView{
			Name: line.Name,
			URL:  fmt.Sprintf("/items/type/%d/", line.TypeID),
			Need: esi.FormatInt(line.Qty),
		}
		if line.Known {
			row.UnitPrice = isk(float64(line.Unit) / 100)
			row.LineCost = isk(float64(line.Cost) / 100)
			shopTotal += line.Cost
		} else {
			row.UnitPrice = "no price data"
			unpriced++
		}
		view.Shopping = append(view.Shopping, row)
	}
	sort.Slice(view.Shopping, func(i, j int) bool { return view.Shopping[i].Name < view.Shopping[j].Name })

	view.TotalTime = humanize.Duration(time.Duration(res.TotalSeconds) * time.Second)

	if unpriced > 0 {
		view.PricesNote = fmt.Sprintf("Shopping lines walk the sell orders for their quantity; %d have no price data, so totals are partial.", unpriced)
	} else {
		view.PricesNote = "Shopping lines walk the sell orders for their quantity."
		view.ShoppingTotal = isk(float64(shopTotal) / 100)
	}

	// The margin stands on the tree priced at best sell (the buy
	// cost the tree rolled up), not on the walked shopping list.
	buyTotal := root.LineCost

	if p, ok := buildplan.UnitPrice(prices, productID); ok {
		value := p * float64(root.ProducedQty)
		view.ProductValue = isk(value)
		if root.CostComplete && res.UnpricedLines == 0 && value > 0 {
			margin := value - buyTotal
			view.Margin = isk(margin)
			view.MarginNote = fmt.Sprintf("%.1f%% of market value", margin/value*100)
		} else if root.CostComplete && res.UnpricedLines == 0 && value <= 0 {
			view.MarginNote = "No margin to compute at a zero market value."
		} else {
			view.MarginNote = "Margin needs a full buy cost; some prices are missing."
		}
	} else {
		view.MarginNote = "No market price for the finished product yet, so no margin to show."
	}

	return view, ""
}

// planExactManufacturingResolver resolves product-specific exact
// manufacturing factors for built nodes in one read-only transaction.
// Results (including errors) are memoized per product so shared
// sub-assemblies resolve once. It enforces product/service/security
// compatibility through the shared resolver; a failed product is
// returned to buildplan, which rejects the plan rather than flattening
// the root's factors or falling back to legacy tiers.
func planExactManufacturingResolver(ctx context.Context, tx pgx.Tx, userID, facilityID int64) buildplan.ExactFactorResolver {
	return exactManufacturingResolver(func(productID int64) (industryfac.ExactFactors, error) {
		return industryfac.ResolveEligibleExact(ctx, tx, userID, facilityID, productID, "manufacturing")
	})
}

// exactManufacturingResolver adapts a per-product exact lookup into the
// engine's resolver, memoizing each product (including failures) so shared
// sub-assemblies are resolved once per plan.
func exactManufacturingResolver(resolve func(productID int64) (industryfac.ExactFactors, error)) buildplan.ExactFactorResolver {
	return exactFacilityResolver(resolve, 1)
}

// planExactReactionResolver resolves product-specific exact reaction factors
// per built reaction node through the shared eligibility resolver. The
// Reactions skill multiplier is applied once here because buildplan's
// reaction seconds consume the already-skilled product time factor.
func planExactReactionResolver(ctx context.Context, tx pgx.Tx, userID, facilityID int64, skillTimeFactor float64) buildplan.ExactFactorResolver {
	return exactReactionResolver(func(productID int64) (industryfac.ExactFactors, error) {
		return industryfac.ResolveEligibleExact(ctx, tx, userID, facilityID, productID, "reaction")
	}, skillTimeFactor)
}

// exactReactionResolver adapts a per-product exact reaction lookup into the
// engine's resolver, scaling each product's hull-and-rig time factor by the
// Reactions skill once. Results (including failures) are memoized per product.
func exactReactionResolver(resolve func(productID int64) (industryfac.ExactFactors, error), skillTimeFactor float64) buildplan.ExactFactorResolver {
	return exactFacilityResolver(resolve, skillTimeFactor)
}

// exactFacilityResolver memoizes exact product lookups and applies
// timeScale only to the node's time factor. Manufacturing passes 1; reaction
// passes the single Reactions skill multiplier.
func exactFacilityResolver(resolve func(productID int64) (industryfac.ExactFactors, error), timeScale float64) buildplan.ExactFactorResolver {
	type result struct {
		factors buildplan.FacilityFactors
		err     error
	}
	cache := make(map[int64]result)
	return func(productID int64) (buildplan.FacilityFactors, error) {
		if cached, ok := cache[productID]; ok {
			return cached.factors, cached.err
		}
		exact, err := resolve(productID)
		var out buildplan.FacilityFactors
		if err == nil {
			out = buildplan.FacilityFactors{
				Material: exact.Factors.Material,
				Time:     exact.Factors.Time * timeScale,
				Cost:     exact.Factors.Cost,
			}
		}
		cache[productID] = result{out, err}
		return out, err
	}
}

// isk formats a float as a template-ready price string.
func isk(f float64) string {
	return esi.FormatISK(f) + " ISK"
}

// planRow shapes one engine node for the tree table.
func planRow(n *buildplan.Node, nameOf func(int64) string) planRowView {
	row := planRowView{
		Pad:  n.Depth * 18,
		Name: nameOf(n.TypeID),
		URL:  fmt.Sprintf("/items/type/%d/", n.TypeID),
		Need: esi.FormatInt(n.RequiredQty),
	}
	if n.BasePerRun > 0 {
		row.Base = "×" + esi.FormatInt(n.BasePerRun)
	}
	if n.Have > 0 {
		row.Have = esi.FormatInt(n.Have)
	}
	switch {
	case n.Blueprint != nil:
		row.Badge = "Build"
		row.RunsLine = fmt.Sprintf("%s runs → %s", esi.FormatInt(n.Runs), esi.FormatInt(n.ProducedQty))
		switch n.MESource {
		case "owned":
			row.ME = fmt.Sprintf("ME %d%% · TE %d%% (owned blueprint)", n.ME, n.TE)
		case "override":
			row.ME = fmt.Sprintf("ME %d%% · TE %d%% (your override)", n.ME, n.TE)
		default:
			row.ME = fmt.Sprintf("ME %d%% (assumed unresearched)", n.ME)
		}
		row.Time = humanize.Duration(time.Duration(n.TimeSeconds) * time.Second)
		if len(n.Blueprint.Skills) > 0 {
			parts := make([]string, 0, len(n.Blueprint.Skills))
			for _, s := range n.Blueprint.Skills {
				parts = append(parts, fmt.Sprintf("%s %s", nameOf(s.TypeID), esi.RomanLevel(int(s.Level))))
			}
			row.SkillsLine = "Requires " + strings.Join(parts, ", ")
		}
		var notes []string
		if n.SurplusQty > 0 {
			notes = append(notes, fmt.Sprintf("%s left over", esi.FormatInt(n.SurplusQty)))
		}
		if n.Shortfall <= 0 {
			notes = append(notes, "covered by stock on hand")
		}
		row.Note = strings.Join(notes, " · ")
		if n.CostComplete {
			row.LineCost = isk(n.LineCost)
		} else {
			row.LineCost = "partial"
		}
		// Per-node buy-vs-build delta.
		if n.BvBApplicable && n.PriceKnown {
			if n.BvBDelta > 0 {
				row.BvB = "Build saves " + isk(n.BvBDelta)
			} else if n.BvBDelta < 0 {
				row.BvB = "Buy saves " + isk(-n.BvBDelta)
			} else {
				row.BvB = "Even"
			}
		}
	case n.Shortfall <= 0:
		row.Badge = "Have"
		row.Note = "covered by stock on hand"
	default:
		row.Badge = "Buy"
		row.ToBuy = esi.FormatInt(n.Shortfall)
		if n.PriceKnown {
			row.UnitPrice = isk(n.UnitPrice)
			row.LineCost = isk(n.LineCost)
		} else {
			row.UnitPrice = "no price data"
		}
		if n.Cycle {
			row.Note = "part of a build cycle, buy it"
		} else if n.DepthCapped {
			row.Note = "chain cut off here, buy it"
		}
	}
	return row
}

// sdePlannerSource resolves blueprints from the local SDE tables,
// memoized per render (a recipe tree revisits the same products).
type sdePlannerSource struct {
	app  *planner
	ctx  context.Context
	memo map[int64]*buildplan.Blueprint
	none map[int64]bool
	// reactions: a product no blueprint makes falls back to the
	// published reaction formula that makes it (reaction chains on).
	reactions bool
}

// plannerPrefetchDepth bounds the closure warm below the
// engine's own depth cap (buildplan stops expanding at 32).
const plannerPrefetchDepth = 32

// prefetch loads the product's whole blueprint closure level by
// level with batched reads, so expansion never pays
// per-blueprint queries. A capital tree touches hundreds of
// distinct blueprints; three sequential reads per blueprint
// stalls first load by seconds, while a level at a time costs
// three reads per level. Products with no blueprint are
// remembered as misses exactly like the lazy path.
func (s *sdePlannerSource) prefetch(root int64) {
	frontier := map[int64]bool{root: true}
	for depth := 0; depth < plannerPrefetchDepth && len(frontier) > 0; depth++ {
		var ids []int64
		for id := range frontier {
			if _, ok := s.memo[id]; !ok && !s.none[id] {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return
		}
		rows, err := s.app.queries.GetSDEBlueprintsForProducts(s.ctx, ids)
		if err != nil {
			logging.Errorf("planner: prefetch blueprints: %v", err)
			return
		}
		bpByProduct := make(map[int64]int64, len(rows))
		for _, row := range rows {
			// The lazy path picks the lowest blueprint ID on
			// duplicates; the warm matches it.
			if prev, ok := bpByProduct[row.ProductTypeID]; ok && prev <= row.BlueprintTypeID {
				continue
			}
			bpByProduct[row.ProductTypeID] = row.BlueprintTypeID
			s.memo[row.ProductTypeID] = &buildplan.Blueprint{
				BlueprintTypeID:    row.BlueprintTypeID,
				ProductTypeID:      row.ProductTypeID,
				ProductQuantity:    row.ProductQuantity,
				MaxProductionLimit: row.MaxProductionLimit,
				TimeSeconds:        row.ManufacturingTimeSeconds,
			}
		}
		if s.reactions {
			var missing []int64
			for _, id := range ids {
				if _, ok := bpByProduct[id]; !ok {
					missing = append(missing, id)
				}
			}
			if len(missing) > 0 {
				rx, err := s.app.queries.GetSDEReactionsForProducts(s.ctx, missing)
				if err != nil {
					logging.Errorf("planner: prefetch reaction formulas: %v", err)
				}
				for _, row := range rx {
					if _, ok := bpByProduct[row.ProductTypeID]; ok {
						continue
					}
					bpByProduct[row.ProductTypeID] = row.BlueprintTypeID
					s.memo[row.ProductTypeID] = &buildplan.Blueprint{
						BlueprintTypeID:    row.BlueprintTypeID,
						ProductTypeID:      row.ProductTypeID,
						ProductQuantity:    row.ProductQuantity,
						MaxProductionLimit: row.MaxProductionLimit,
						TimeSeconds:        row.ManufacturingTimeSeconds,
						Reaction:           true,
					}
				}
			}
		}
		for _, id := range ids {
			if _, ok := bpByProduct[id]; !ok {
				s.none[id] = true
			}
		}
		var bpIDs []int64
		for _, bpID := range bpByProduct {
			bpIDs = append(bpIDs, bpID)
		}
		if len(bpIDs) == 0 {
			return
		}
		mats, err := s.app.queries.ListSDEBlueprintMaterialsForBlueprints(s.ctx, bpIDs)
		if err != nil {
			logging.Errorf("planner: prefetch materials: %v", err)
			return
		}
		byBP := make(map[int64][]buildplan.Material, len(bpIDs))
		next := make(map[int64]bool)
		for _, m := range mats {
			byBP[m.BlueprintTypeID] = append(byBP[m.BlueprintTypeID],
				buildplan.Material{TypeID: m.MaterialTypeID, Quantity: m.Quantity})
			next[m.MaterialTypeID] = true
		}
		skills, err := s.app.queries.ListSDEBlueprintSkillsForBlueprints(s.ctx, bpIDs)
		if err != nil {
			logging.Errorf("planner: prefetch skills: %v", err)
			return
		}
		byBPSkills := make(map[int64][]buildplan.SkillReq, len(bpIDs))
		for _, sk := range skills {
			byBPSkills[sk.BlueprintTypeID] = append(byBPSkills[sk.BlueprintTypeID],
				buildplan.SkillReq{TypeID: sk.SkillTypeID, Level: sk.Level})
		}
		for productID, bpID := range bpByProduct {
			bp := s.memo[productID]
			bp.Materials = byBP[bpID]
			bp.Skills = byBPSkills[bpID]
		}
		frontier = next
	}
}

// closureTypes lists every type the build tree of root can name:
// the product and each material, down to the leaves. It walks
// blueprints, not quantities, so it is cheap next to an
// expansion, and prefetch has normally loaded all of it.
func (s *sdePlannerSource) closureTypes(root int64) []int64 {
	seen := map[int64]bool{root: true}
	ids := []int64{root}
	for i := 0; i < len(ids); i++ {
		bp, ok := s.BlueprintForProduct(ids[i])
		if !ok {
			continue
		}
		for _, m := range bp.Materials {
			if !seen[m.TypeID] {
				seen[m.TypeID] = true
				ids = append(ids, m.TypeID)
			}
		}
	}
	return ids
}

func (s *sdePlannerSource) BlueprintForProduct(productTypeID int64) (*buildplan.Blueprint, bool) {
	if bp, ok := s.memo[productTypeID]; ok {
		return bp, true
	}
	if s.none[productTypeID] {
		return nil, false
	}
	var bp *buildplan.Blueprint
	row, err := s.app.queries.GetSDEBlueprintForProduct(s.ctx, productTypeID)
	switch {
	case err == nil:
		bp = &buildplan.Blueprint{
			BlueprintTypeID:    row.BlueprintTypeID,
			ProductTypeID:      row.ProductTypeID,
			ProductQuantity:    row.ProductQuantity,
			MaxProductionLimit: row.MaxProductionLimit,
			TimeSeconds:        row.ManufacturingTimeSeconds,
		}
	case !errors.Is(err, pgx.ErrNoRows):
		logging.Errorf("planner: blueprint for product %d: %v", productTypeID, err)
	case s.reactions:
		if rx, rerr := s.app.queries.GetSDEReactionsForProducts(s.ctx, []int64{productTypeID}); rerr == nil && len(rx) > 0 {
			bp = &buildplan.Blueprint{
				BlueprintTypeID:    rx[0].BlueprintTypeID,
				ProductTypeID:      rx[0].ProductTypeID,
				ProductQuantity:    rx[0].ProductQuantity,
				MaxProductionLimit: rx[0].MaxProductionLimit,
				TimeSeconds:        rx[0].ManufacturingTimeSeconds,
				Reaction:           true,
			}
		}
	}
	if bp == nil {
		s.none[productTypeID] = true
		return nil, false
	}
	if mats, err := s.app.queries.ListSDEBlueprintMaterials(s.ctx, bp.BlueprintTypeID); err == nil {
		for _, m := range mats {
			bp.Materials = append(bp.Materials, buildplan.Material{TypeID: m.MaterialTypeID, Quantity: m.Quantity})
		}
	} else {
		logging.Errorf("planner: materials for blueprint %d: %v", bp.BlueprintTypeID, err)
	}
	if skills, err := s.app.queries.ListSDEBlueprintSkills(s.ctx, bp.BlueprintTypeID); err == nil {
		for _, sk := range skills {
			bp.Skills = append(bp.Skills, buildplan.SkillReq{TypeID: sk.SkillTypeID, Level: sk.Level})
		}
	} else {
		logging.Errorf("planner: skills for blueprint %d: %v", bp.BlueprintTypeID, err)
	}
	s.memo[productTypeID] = bp
	return bp, true
}

// plannerAccountChars lists the signed-in user's characters,
// the universe the planner's scopes pick from. A dev-login
// session (no user) simply has none.
func (app *planner) plannerAccountChars(ctx context.Context) []db.Character {
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		return nil
	}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("planner: list characters for user %d: %v", userID, err)
		return nil
	}
	return chars
}

// plannerScopeData is everything a set of characters contributes
// to a plan: their owned blueprints and stockpile (for netting),
// how many of them have hangar data at all (honesty), and each
// character's trained skills where a snapshot exists.
type plannerScopeData struct {
	Owned        map[int64]buildplan.OwnedBlueprint
	Stock        map[int64]int64
	AssetsLoaded int // characters whose assets snapshot was present
	Skills       map[int64]map[int64]int
}

// plannerInputsForChars aggregates owned blueprints (best copy
// per blueprint type), total stockpile, and trained skills over
// exactly the given characters, the whole account for the
// general view, one character or one tag's members when judged.
func (app *planner) plannerInputsForChars(ctx context.Context, chars []db.Character) plannerScopeData {
	data := plannerScopeData{
		Owned:  make(map[int64]buildplan.OwnedBlueprint),
		Stock:  make(map[int64]int64),
		Skills: make(map[int64]map[int64]int),
	}

	type ownedBest struct {
		original bool
		me, te   int
	}
	best := make(map[int64]ownedBest)
	consider := func(bp esi.Blueprint) {
		cand := ownedBest{
			original: bp.Quantity == -1, // ESI: -1 original, -2 copy
			me:       int(bp.MaterialEfficiency),
			te:       int(bp.TimeEfficiency),
		}
		cur, ok := best[bp.TypeID]
		switch {
		case !ok:
			best[bp.TypeID] = cand
		case cand.original != cur.original:
			if cand.original {
				best[bp.TypeID] = cand
			}
		case cand.me != cur.me:
			if cand.me > cur.me {
				best[bp.TypeID] = cand
			}
		case cand.te > cur.te:
			best[bp.TypeID] = cand
		}
	}

	for _, ch := range chars {
		var bps esi.Blueprints
		if app.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapBlueprints, &bps) {
			for _, bp := range bps {
				consider(bp)
			}
		}
		var assets []esi.Asset
		if app.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapAssets, &assets) {
			data.AssetsLoaded++
			for _, a := range assets {
				if a.Quantity > 0 {
					data.Stock[a.TypeID] += a.Quantity
				}
			}
		}
		var skills esi.Skills
		if app.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapSkills, &skills) {
			trained := make(map[int64]int, len(skills.Skills))
			for _, s := range skills.Skills {
				trained[s.SkillID] = s.TrainedSkillLevel
			}
			data.Skills[ch.CharacterID] = trained
		}
	}
	for typeID, b := range best {
		data.Owned[typeID] = buildplan.OwnedBlueprint{ME: b.me, TE: b.te}
	}
	return data
}

// judgeScope is a resolved "Judge as" pick: the characters it
// covers and how the copy names it.
type judgeScope struct {
	Kind  string // "" (general) | "char" | "tag" | "allv" (a stand-in pilot with every skill at V)
	Tag   string
	Label string // "Burzrujat" | `the "industry" tag`
	Chars []db.Character
}

func (s judgeScope) active() bool { return s.Kind == judgeAllV || (s.Kind != "" && len(s.Chars) > 0) }

// judgeAllV is the stand-in pilot with every skill at V: what an
// anonymous visitor's plans are judged as, and a pick for everyone.
const judgeAllV = "allv"

// resolveJudgeScope validates a raw `judge` parameter against
// the account and builds the picker's options with the current
// pick marked. Anything stale or foreign degrades to the
// general view, never an empty judgment.
func defaultJudgeParam(chars []db.Character, actingID int64) string {
	for _, ch := range chars {
		if ch.CharacterID == actingID {
			return "char:" + strconv.FormatInt(actingID, 10)
		}
	}
	if len(chars) > 0 {
		return "char:" + strconv.FormatInt(chars[0].CharacterID, 10)
	}
	return judgeAllV
}

func resolveJudgeScope(raw string, chars []db.Character) (judgeScope, []judgeOption) {
	scope := judgeScope{}
	selected := ""
	switch {
	case raw == judgeAllV:
		scope = judgeScope{Kind: judgeAllV, Label: "All V pilot"}
		selected = raw
	case strings.HasPrefix(raw, "char:"):
		if id, err := strconv.ParseInt(strings.TrimPrefix(raw, "char:"), 10, 64); err == nil && id > 0 {
			for _, ch := range chars {
				if ch.CharacterID == id {
					scope = judgeScope{Kind: "char", Label: ch.Name, Chars: []db.Character{ch}}
					selected = raw
				}
			}
		}
	case strings.HasPrefix(raw, "tag:"):
		tag := strings.TrimPrefix(raw, "tag:")
		var members []db.Character
		for _, ch := range chars {
			if slices.Contains(tags.Split(ch.Tags), tag) {
				members = append(members, ch)
			}
		}
		if tag != "" && len(members) > 0 {
			scope = judgeScope{Kind: "tag", Tag: tag, Label: fmt.Sprintf("the %q tag", tag), Chars: members}
			selected = raw
		}
	}

	options := []judgeOption{{Value: "", Label: "Everyone together"}, {Value: judgeAllV, Label: "All V pilot", Selected: selected == judgeAllV}}
	for _, ch := range chars {
		value := "char:" + strconv.FormatInt(ch.CharacterID, 10)
		options = append(options, judgeOption{Value: value, Label: ch.Name, Selected: value == selected})
	}
	for _, tag := range tags.InUse(chars) {
		value := "tag:" + tag
		options = append(options, judgeOption{Value: value, Label: "Tag: " + tag, Selected: value == selected})
	}
	return scope, options
}

// scopeStockNote warns only when hangar data is missing: whose
// stock the plan netted against is the normal state and needs
// no announcement, but a plan computed without stock it should
// have had must say so.
func scopeStockNote(scope judgeScope, data plannerScopeData) string {
	switch scope.Kind {
	case "char":
		if data.AssetsLoaded > 0 {
			return ""
		}
		return fmt.Sprintf("%s's hangars haven't synced yet, so everything counts as to-buy for now.", scope.Chars[0].Name)
	case "tag":
		n := len(scope.Chars)
		if data.AssetsLoaded == 0 {
			return fmt.Sprintf("None of your %q characters have hangar data yet, so everything counts as to-buy for now.", scope.Tag)
		}
		if data.AssetsLoaded < n {
			return fmt.Sprintf("Hangar data is in for %d of %d of your %q characters so far. The rest counts as to-buy.", data.AssetsLoaded, n, scope.Tag)
		}
	}
	return ""
}

// requiredSkillLevels collects the highest required level per
// skill across every blueprint the plan actually builds.
func requiredSkillLevels(root *buildplan.Node) map[int64]int64 {
	reqs := make(map[int64]int64)
	buildplan.Walk(root, func(n *buildplan.Node) {
		if n.Blueprint == nil {
			return
		}
		for _, s := range n.Blueprint.Skills {
			if s.Level > reqs[s.TypeID] {
				reqs[s.TypeID] = s.Level
			}
		}
	})
	return reqs
}

// judgeSkills holds a plan's skill requirements up against a
// scope: one character's trained skills, or the best level
// across a tag's characters. Levels are EVE's 0–5.
func judgeSkills(scope judgeScope, data plannerScopeData, reqs map[int64]int64, nameOf func(int64) string) *skillsJudge {
	judge := &skillsJudge{}
	switch scope.Kind {
	case judgeAllV:
		judge.Heading = "Can an All V pilot build this?"
	case "char":
		judge.Heading = fmt.Sprintf("Can %s build this?", scope.Chars[0].Name)
	case "tag":
		judge.Heading = fmt.Sprintf("Can your %q characters build this?", scope.Tag)
	}

	loaded := 0
	if scope.Kind == judgeAllV {
		loaded = 1 // every skill is known: it is V
	}
	for _, ch := range scope.Chars {
		if _, ok := data.Skills[ch.CharacterID]; ok {
			loaded++
		}
	}
	if loaded == 0 {
		switch scope.Kind {
		case "char":
			judge.Note = fmt.Sprintf("Skills haven't synced for %s yet. Once they land, this says what they can build.", scope.Chars[0].Name)
		default:
			judge.Note = "Skills haven't synced for anyone with this tag yet. Once they land, this says what they can build."
		}
		judge.Tip = judge.Note
		return judge
	}
	judge.Known = true
	if scope.Kind == "tag" && loaded < len(scope.Chars) {
		judge.Note = fmt.Sprintf("Skills are on file for %d of %d tagged characters; the rest count as untrained until they sync.", loaded, len(scope.Chars))
	}

	best := func(skillID int64) int {
		if scope.Kind == judgeAllV {
			return 5
		}
		level := 0
		for _, ch := range scope.Chars {
			if trained, ok := data.Skills[ch.CharacterID]; ok && trained[skillID] > level {
				level = trained[skillID]
			}
		}
		return level
	}

	ids := make([]int64, 0, len(reqs))
	for id := range reqs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return nameOf(ids[i]) < nameOf(ids[j]) })

	judge.CanBuild = true
	var short []string
	for _, id := range ids {
		need, have := reqs[id], int64(best(id))
		ok := have >= need
		if !ok {
			judge.CanBuild = false
		}
		line := skillJudgeLine{OK: ok}
		switch {
		case scope.Kind == "tag" && have == 0:
			line.Text = fmt.Sprintf("%s: needs %s · nobody with this tag has it trained", nameOf(id), esi.RomanLevel(int(need)))
		case scope.Kind == "tag":
			line.Text = fmt.Sprintf("%s: needs %s · best on the tag %s", nameOf(id), esi.RomanLevel(int(need)), esi.RomanLevel(int(have)))
		case have == 0:
			line.Text = fmt.Sprintf("%s: needs %s · not trained", nameOf(id), esi.RomanLevel(int(need)))
		default:
			line.Text = fmt.Sprintf("%s: needs %s · trained %s", nameOf(id), esi.RomanLevel(int(need)), esi.RomanLevel(int(have)))
		}
		judge.Lines = append(judge.Lines, line)
		if !ok {
			short = append(short, line.Text)
		}
	}

	switch {
	case len(reqs) == 0:
		judge.Summary = "Nothing in this build chain lists a skill requirement."
	case judge.CanBuild:
		judge.Summary = "Every skill in the chain is covered."
	default:
		judge.Summary = "Not yet. The short skills are listed above."
	}
	switch {
	case !judge.Known:
		judge.Tip = judge.Note
	case judge.CanBuild:
		judge.Tip = judge.Summary
	default:
		judge.Tip = "Short skills: " + strings.Join(short, "; ")
		if judge.Note != "" {
			judge.Tip = judge.Note + " " + judge.Tip
		}
	}
	return judge
}

// planVerdictFor prices a scoped plan's judgement: the net buy
// cost after stock against the expected sell value of what
// comes out. Unknown prices stay unknown, the verdict says so
// instead of pricing missing inputs at zero.
func planVerdictFor(res *buildplan.Result, prices map[int64]esi.MarketPrice, productID int64) *planVerdict {
	root := res.Root
	verdict := &planVerdict{Heading: "Profit Analysis"}
	var notes []string

	if fees, ok := planJobFees(root); ok {
		verdict.Fees = isk(fees)
	}
	costKnown := root.CostComplete && res.UnpricedLines == 0
	if costKnown {
		verdict.Cost = isk(root.LineCost)
	} else if res.UnpricedLines > 0 {
		verdict.Incomplete = true
		notes = append(notes, fmt.Sprintf("Prices incomplete: %d shopping items have no price yet, so a profit figure would be a guess.", res.UnpricedLines))
	}

	if p, ok := buildplan.UnitPrice(prices, productID); ok {
		value := p * float64(root.ProducedQty)
		verdict.SellValue = isk(value)
		if costKnown && value > 0 {
			profit := value - root.LineCost
			verdict.Profit = isk(profit)
			// Per run and the margin follow the profit after fees
			// when every fee is known, before fees otherwise.
			net := profit
			if fees, ok := planJobFees(root); ok {
				net = profit - fees
				verdict.ProfitAfterFees = isk(net)
				switch {
				case net > 0:
					verdict.AfterFeesCls = "pos"
				case net < 0:
					verdict.AfterFeesCls = "neg"
				}
			}
			if root.Runs > 0 {
				verdict.ProfitPerRun = isk(net / float64(root.Runs))
			}
			verdict.MarginPct = fmt.Sprintf("%.1f%% of the sell value", net/value*100)
		}
	} else {
		notes = append(notes, "No market price for the finished item yet, so there's no sell value to judge against.")
	}
	verdict.Note = strings.Join(notes, " ")
	return verdict
}

// planJobFees sums the installation fee of every build in the tree
// (the full build the cash view describes). ok is false when any
// build's fee is unknown: a partial sum would read as a real total.
func planJobFees(root *buildplan.Node) (float64, bool) {
	total, ok := 0.0, true
	buildplan.Walk(root, func(n *buildplan.Node) {
		if n.Blueprint == nil || n.Cycle || n.Runs <= 0 {
			return
		}
		if !n.JobKnown {
			ok = false
			return
		}
		total += n.JobCost
	})
	return total, ok
}
