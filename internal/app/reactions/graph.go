package reactions

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
)

// graph is every published reaction formula with the names, volumes
// and categories the pages need, plus the reaction cost index medians
// the presets fall back on. It is small (about 120 formulas and 200
// types), so it stays resident in every mode, LOW_RAM_MODE included,
// and reloads hourly: the SDE changes at import, the medians with the
// hourly cost index read.
type graph struct {
	book     reactionplan.Book
	formulas []*reactionplan.Formula // by product name
	names    map[int64]string
	byName   map[string]int64 // lower-case name -> type ID
	volumes  map[int64]float64
	medians  map[reactionplan.Band]float64 // reaction SCI, fraction
	loadedAt time.Time
}

var (
	graphMu    sync.Mutex
	graphCache *graph
)

const graphTTL = time.Hour

// loadGraph returns the resident graph, reading it on first use and
// after an hour. A failed read keeps the last good graph.
func loadGraph(ctx context.Context, deps module.Deps) *graph {
	graphMu.Lock()
	defer graphMu.Unlock()
	if graphCache != nil && time.Since(graphCache.loadedAt) < graphTTL {
		return graphCache
	}
	g, err := readGraph(ctx, deps)
	if err != nil {
		logging.Errorf("reactions: read reaction graph: %v", err)
		if graphCache != nil {
			return graphCache
		}
		return &graph{book: reactionplan.Book{}, names: map[int64]string{}, byName: map[string]int64{}, volumes: map[int64]float64{}, medians: map[reactionplan.Band]float64{}}
	}
	graphCache = g
	return g
}

func readGraph(ctx context.Context, deps module.Deps) (*graph, error) {
	q := deps.DB()
	rows, err := q.ListSDEReactions(ctx)
	if err != nil {
		return nil, err
	}
	mats, err := q.ListSDEReactionMaterials(ctx)
	if err != nil {
		return nil, err
	}
	g := &graph{
		book:     reactionplan.Book{},
		names:    make(map[int64]string),
		byName:   make(map[string]int64),
		volumes:  make(map[int64]float64),
		medians:  make(map[reactionplan.Band]float64),
		loadedAt: time.Now(),
	}
	byFormula := make(map[int64]*reactionplan.Formula, len(rows))
	for _, r := range rows {
		cat := reactionplan.CategoryOfGroup(r.GroupName)
		if cat == "" || g.book[r.ProductTypeID] != nil {
			continue
		}
		f := &reactionplan.Formula{
			FormulaTypeID:   r.BlueprintTypeID,
			ProductTypeID:   r.ProductTypeID,
			ProductQuantity: max(1, r.ProductQuantity),
			TimeSeconds:     r.ManufacturingTimeSeconds,
			MaxRuns:         r.MaxProductionLimit,
			Category:        cat,
		}
		g.book[r.ProductTypeID] = f
		byFormula[r.BlueprintTypeID] = f
		g.formulas = append(g.formulas, f)
		g.names[r.ProductTypeID] = r.ProductName
	}
	for _, m := range mats {
		f := byFormula[m.BlueprintTypeID]
		if f == nil || m.Quantity <= 0 {
			continue
		}
		f.Materials = append(f.Materials, reactionplan.Material{TypeID: m.MaterialTypeID, Quantity: m.Quantity})
		if m.MaterialName != "" {
			g.names[m.MaterialTypeID] = m.MaterialName
		}
	}
	ids := make([]int64, 0, len(g.names))
	for id, name := range g.names {
		ids = append(ids, id)
		g.byName[strings.ToLower(name)] = id
	}
	if phys, err := q.ListSDETypePhysicsByIDs(ctx, ids); err == nil {
		for _, p := range phys {
			if p.Volume > 0 {
				g.volumes[p.TypeID] = p.Volume
			}
		}
	} else {
		logging.Errorf("reactions: read volumes: %v", err)
	}
	if meds, err := q.ListReactionCostIndexMedians(ctx); err == nil {
		for _, m := range meds {
			g.medians[reactionplan.ParseBand(m.Band)] = m.Median
		}
	} else {
		logging.Errorf("reactions: read cost index medians: %v", err)
	}
	sort.SliceStable(g.formulas, func(i, j int) bool {
		return g.names[g.formulas[i].ProductTypeID] < g.names[g.formulas[j].ProductTypeID]
	})
	return g, nil
}

// typeIDs is every type the formulas touch: products and inputs.
func (g *graph) typeIDs() []int64 {
	out := make([]int64, 0, len(g.names))
	for id := range g.names {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// name is a type's name, or its ID when the SDE has none.
func (g *graph) name(id int64) string {
	if n := g.names[id]; n != "" {
		return n
	}
	return "Type " + itoa(id)
}
