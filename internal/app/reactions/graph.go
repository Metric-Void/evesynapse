package reactions

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
)

// graph is every published reaction formula with the names, volumes
// and categories the pages need. It is small (about 120 formulas and 200
// types), so it stays resident in every mode, LOW_RAM_MODE included,
// and reloads hourly (the SDE changes at import).
type graph struct {
	book     reactionplan.Book
	formulas []*reactionplan.Formula // by product name
	names    map[int64]string
	byName   map[string]int64 // lower-case name -> type ID
	volumes  map[int64]float64
	reqLevel map[int64]int // product type ID -> max required Reactions skill level
	loadedAt time.Time
}

// One graph per application (module.Deps): two apps in one process
// (the tests) read their own databases.
var (
	graphMu    sync.RWMutex
	graphCache = map[module.Deps]*graph{}
	graphSF    singleflight.Group
)

const graphTTL = time.Hour

// loadGraph returns the resident graph, reading it on first use and
// after an hour without holding graphMu across DB I/O. A failed read
// keeps the last good graph.
func loadGraph(ctx context.Context, deps module.Deps) *graph {
	graphMu.RLock()
	cached := graphCache[deps]
	graphMu.RUnlock()
	if cached != nil && time.Since(cached.loadedAt) < graphTTL {
		return cached
	}
	key := fmt.Sprintf("%p", deps)
	res, _, _ := graphSF.Do(key, func() (any, error) {
		graphMu.RLock()
		cur := graphCache[deps]
		graphMu.RUnlock()
		if cur != nil && time.Since(cur.loadedAt) < graphTTL {
			return cur, nil
		}
		g, err := readGraph(ctx, deps)
		if err != nil {
			logging.Errorf("reactions: read reaction graph: %v", err)
			if cur != nil {
				return cur, nil
			}
			return &graph{book: reactionplan.Book{}, names: map[int64]string{}, byName: map[string]int64{}, volumes: map[int64]float64{}, reqLevel: map[int64]int{}}, nil
		}
		graphMu.Lock()
		graphCache[deps] = g
		graphMu.Unlock()
		return g, nil
	})
	return res.(*graph)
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
		reqLevel: make(map[int64]int),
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
	formulaIDs := make([]int64, 0, len(byFormula))
	for fid := range byFormula {
		formulaIDs = append(formulaIDs, fid)
	}
	if srows, err := q.ListSDEBlueprintSkillsForBlueprints(ctx, formulaIDs); err == nil {
		for _, sr := range srows {
			if f := byFormula[sr.BlueprintTypeID]; f != nil && int(sr.Level) > g.reqLevel[f.ProductTypeID] {
				g.reqLevel[f.ProductTypeID] = int(sr.Level)
			}
		}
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
