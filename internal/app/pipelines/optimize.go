package pipelines

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

type optimizationChange struct {
	Name string `json:"name"`
	From string `json:"from"`
	To   string `json:"to"`
}

type optimizationPreview struct {
	Current   string               `json:"current"`
	Optimized string               `json:"optimized"`
	Savings   string               `json:"savings"`
	Exact     bool                 `json:"exact"`
	Changes   []optimizationChange `json:"changes"`
	Token     string               `json:"token"`
	Warning   string               `json:"warning"`
}

// The client never supplies a route, a price, or even a product ID to apply.
// The opaque handle is scoped to the authenticated user and job revision.
type optimizationProposal struct {
	user, job, revision int64
	before, after       float64
	changes             map[int64]bool
}

var proposals = module.NewViewCache[optimizationProposal](5*time.Minute, 256)

type optimizationInputs struct {
	graph   *pipeline.Optimization
	current map[int64]bool
	order   []int64
	tree    bool
	names   map[int64]string
	price   func(pipeline.Layout) (float64, string)
}

func (p page) optimizationInputs(ctx context.Context, user, job, revision int64, proposal *optimizationProposal) (*optimizationInputs, error) {
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if proposal != nil {
		opts.AccessMode = pgx.ReadWrite
	}
	tx, err := p.PGPool().BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var rev int64
	err = tx.QueryRow(ctx, `SELECT COALESCE(q.revision,1) FROM pipeline_jobs j
		LEFT JOIN pipeline_queues q ON q.user_id=j.user_id WHERE j.user_id=$1 AND j.id=$2`, user, job).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pipeline.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if rev != revision {
		return nil, pipeline.ErrConflict
	}
	ctx = industryfac.WithSelectionSession(ctx, industryfac.NewSelectionSession(tx))
	ctx = pipeline.WithRouteProductPrefetcher(ctx, prefetchPipelineRouteProducts)
	store := memoizedStore(p.store)
	graph, err := store.LoadOptimization(ctx, tx, user, job)
	if err != nil {
		return nil, err
	}
	current := graph.Current()
	base, err := graph.Layout(current)
	if err != nil {
		return nil, err
	}
	full, err := graph.AllMakeLayout()
	tree := err == nil && independentBranches(full)
	if err != nil {
		full = graph.Coverage()
	}
	price, names, err := loadOptimizationCost(ctx, tx, user, store, []pipeline.Layout{base, full})
	if err != nil {
		return nil, err
	}
	if proposal != nil {
		before, issue := price(base)
		if issue != "" || before != proposal.before {
			return nil, pipeline.ErrConflict
		}
		validate := func(_ context.Context, _ pgx.Tx, _ *pipeline.Optimization, _ map[int64]bool, layout pipeline.Layout) error {
			after, issue := price(layout)
			if issue != "" || after != proposal.after || after >= before {
				return pipeline.ErrConflict
			}
			return nil
		}
		if err := store.ApplyOptimizationTx(ctx, tx, user, revision, job, graph, proposal.changes, validate); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &optimizationInputs{graph: graph, current: current, order: decisionOrder(full, current), tree: tree, names: names, price: price}, nil
}

func (in *optimizationInputs) evaluate(state map[int64]bool) planCandidate {
	layout, err := in.graph.Layout(state)
	if err != nil {
		return planCandidate{issue: "Some combinations could not be built within plan limits."}
	}
	cost, issue := in.price(layout)
	active := make(map[int64]bool)
	for _, row := range layout.Rows {
		if row.Intermediate > 0 {
			active[row.TypeID] = true
		}
	}
	return planCandidate{cost: cost, active: active, issue: issue}
}

func (in *optimizationInputs) preview(current float64, result planSearchResult) optimizationPreview {
	format := func(n float64) string { return esi.FormatISK(n) + " ISK" }
	out := optimizationPreview{
		Current: format(current), Optimized: format(result.cost), Savings: format(current - result.cost),
		Exact: result.exact, Changes: []optimizationChange{},
	}
	if result.issue != "" {
		out.Warning = "Some alternatives were skipped: " + result.issue
	}
	for _, id := range slices.Sorted(maps.Keys(result.changes)) {
		change := optimizationChange{Name: profitTypeLabel(in.names, id), From: "Make", To: "Buy"}
		if result.changes[id] {
			change.From, change.To = "Buy", "Make"
		}
		out.Changes = append(out.Changes, change)
	}
	return out
}

func (p page) optimize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	fail := func(status int, msg string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	const stale = "Plan or prices changed, or the preview expired. Reload and optimize again."
	handle := func(err error) {
		switch {
		case errors.Is(err, pipeline.ErrConflict):
			fail(http.StatusConflict, stale)
		case errors.Is(err, pipeline.ErrNotFound):
			fail(http.StatusNotFound, "Plan not found.")
		default:
			logging.Errorf("pipelines: optimize: %v", err)
			fail(http.StatusUnprocessableEntity, "Cannot calculate this plan. Check recipes, facilities and production limits.")
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "Invalid optimization request.")
		return
	}
	job, revision, action := positive(r.PostForm.Get("job")), positive(r.PostForm.Get("revision")), r.PostForm.Get("action")
	if job == 0 || revision == 0 || (action != "preview" && action != "apply") {
		fail(http.StatusBadRequest, "Invalid optimization request.")
		return
	}
	ctx := r.Context()
	user := p.UserID(ctx)
	var proposal *optimizationProposal
	if action == "apply" {
		var ok bool
		proposal, ok = proposals.Get(r.PostForm.Get("token"))
		if !ok || proposal.user != user || proposal.job != job || proposal.revision != revision {
			fail(http.StatusConflict, stale)
			return
		}
	}
	in, err := p.optimizationInputs(ctx, user, job, revision, proposal)
	if err != nil {
		handle(err)
		return
	}
	if proposal != nil {
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		return
	}
	base := in.evaluate(in.current)
	if base.issue != "" {
		fail(http.StatusUnprocessableEntity, "Cannot price the current plan: "+base.issue)
		return
	}
	result := searchPlans(ctx, in.current, in.order, in.tree, base, in.evaluate, 1500*time.Millisecond)
	if ctx.Err() != nil {
		return
	}
	out := in.preview(base.cost, result)
	if len(result.changes) > 0 {
		out.Token = rand.Text()
		proposals.Put(out.Token, &optimizationProposal{user: user, job: job, revision: revision, before: base.cost, after: result.cost, changes: result.changes})
	}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		logging.Errorf("pipelines: preview: %v", err)
	}
}
