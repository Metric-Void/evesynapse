package pipelines

import (
	"context"
	"html/template"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

// Step 10 Breakdown: one expandable tree per saved target. A shared batch is
// rendered once (its canonical card) and every repeated consumer links back to
// it instead of rendering a second copy. Quantities come from the existing
// gross/live/stock projection; prices and volumes are stored SDE/market rows
// loaded in one batch.

const (
	breakdownJitaStationID = int64(60003760)
	breakdownJitaRegionID  = int64(10000002)
)

type breakdownView struct {
	Targets []breakdownTarget
}

type breakdownTarget struct {
	ID               int64
	Index            int
	Name             string
	DisplayProductID int64
	Kind             string
	GrossRuns        int64
	GrossOutput      int64
	ResidualRuns     int64
	ResidualOutput   int64
	SharedCount      int
	Rows             []breakdownRow
	Suffix           template.HTML
	Root             *breakdownNode
}

type breakdownRow struct {
	// Prefix is trusted, server-built structural markup that closes the
	// previous branch of the flattened tree and opens the next nested list.
	Prefix template.HTML
	Node   *breakdownNode
}

type breakdownNode struct {
	Step      *stepView
	StepIndex int
	LinkOnly  bool
	Quantity  int64
	Children  []*breakdownNode
}

type breakdownOpen struct {
	childrenOpen bool
}

type breakdownMarketFact struct {
	price       float64
	priceKnown  bool
	volume      float64
	volumeKnown bool
}

// BreakdownDisplay returns the real Breakdown tree, or a flat fallback for
// unit tests and partial views that render saved step views directly without
// the page loader. Templates call this method so both paths share one markup.
func (v *view) BreakdownDisplay() breakdownView {
	if len(v.Breakdown.Targets) > 0 {
		return v.Breakdown
	}
	if len(v.Steps) == 0 {
		return breakdownView{}
	}
	target := breakdownTarget{
		ID: v.Selected.ID, Index: 1, Name: v.Selected.Name,
		DisplayProductID: v.Steps[0].DisplayProductID,
		Kind:             v.Steps[0].Kind,
		GrossRuns:        v.Steps[0].Runs,
		GrossOutput:      v.Steps[0].Output,
		ResidualRuns:     v.Steps[0].LiveRuns,
		ResidualOutput:   v.Steps[0].LiveOutput,
	}
	for i := range v.Steps {
		node := &breakdownNode{Step: &v.Steps[i], StepIndex: i}
		prefix := ""
		if i > 0 {
			prefix = `</details></li>`
		}
		target.Rows = append(target.Rows, breakdownRow{Prefix: template.HTML(prefix), Node: node})
		if i == 0 {
			target.Root = node
		}
	}
	target.Suffix = template.HTML(`</details></li></ul></details></li>`)
	return breakdownView{Targets: []breakdownTarget{target}}
}

func breakdownISK(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "Unavailable"
	}
	return esi.FormatISK(value) + " ISK"
}

func breakdownVolume(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return "Unavailable"
	}
	return purchaseVolumeText(value, 1)
}

// loadBreakdownMarketFacts reads stored Jita best-sell quotes and SDE volumes
// for every type in the job in one batched query. Missing rows stay unavailable.
func loadBreakdownMarketFacts(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]breakdownMarketFact, error) {
	out := make(map[int64]breakdownMarketFact, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT ids.type_id,
		COALESCE(p.type_id,0) <> 0,
		COALESCE(p.volume,0),
		COALESCE(ms.best_sell,0)
		FROM unnest($1::bigint[]) AS ids(type_id)
		LEFT JOIN sde_type_physics p ON p.type_id=ids.type_id
		LEFT JOIN market_station_stats ms ON ms.location_id=$2 AND ms.region_id=$3 AND ms.type_id=ids.type_id
		ORDER BY ids.type_id`, ids, breakdownJitaStationID, breakdownJitaRegionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var typeID int64
		var hasPhysics bool
		var volume, price float64
		if err := rows.Scan(&typeID, &hasPhysics, &volume, &price); err != nil {
			return nil, err
		}
		fact := breakdownMarketFact{volume: volume, volumeKnown: hasPhysics && finiteFactor(volume)}
		if price > 0 && finiteFactor(price) {
			fact.price = price
			fact.priceKnown = true
		}
		out[typeID] = fact
	}
	return out, rows.Err()
}

func breakdownMarketStrings(fact breakdownMarketFact, quantity int64) (price, value, volume, unitVolume string) {
	price, value = "Unavailable", "Unavailable"
	if fact.priceKnown {
		price = breakdownISK(fact.price)
		value = breakdownISK(float64(quantity) * fact.price)
	}
	volume, unitVolume = "Unavailable", "Unavailable"
	if fact.volumeKnown {
		unitVolume = breakdownVolume(fact.volume)
		if quantity < 0 {
			quantity = 0
		}
		volume = purchaseVolumeText(fact.volume, quantity)
	}
	return
}

func applyBreakdownMarketFacts(steps []stepView, facts map[int64]breakdownMarketFact) {
	for i := range steps {
		step := &steps[i]
		fact := facts[step.ProductID]
		grossQty := step.Need
		if grossQty < 0 {
			grossQty = 0
		}
		step.PriceKnown, step.VolumeKnown = fact.priceKnown, fact.volumeKnown
		step.Price, step.Value, step.Volume, step.UnitVolume = breakdownMarketStrings(fact, grossQty)
		for j := range step.Inputs {
			input := &step.Inputs[j]
			fact := facts[input.ProductID]
			price, value, volume, _ := breakdownMarketStrings(fact, input.Quantity)
			input.Price, input.Value, input.Volume = price, value, volume
		}
	}
}

func breakdownMarketIDs(v *view, layout pipeline.Layout) []int64 {
	seen := map[int64]bool{}
	var ids []int64
	add := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for i := range v.Steps {
		step := &v.Steps[i]
		add(step.ProductID)
		add(step.DisplayProductID)
		if step.Unrefined != nil {
			add(step.Unrefined.Pair.ProductID)
			add(step.Unrefined.Pair.RawProductID)
			for _, byproduct := range step.Unrefined.Byproducts {
				add(byproduct.TypeID)
			}
		}
		for _, input := range step.Inputs {
			add(input.ProductID)
		}
	}
	for _, edge := range layout.Edges {
		add(edge.ProductID)
	}
	for _, target := range v.Selected.Targets {
		add(target.ProductID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// buildBreakdownView enriches the step views with stored market facts and
// builds the per-target dependency tree for the Breakdown.
func buildBreakdownView(ctx context.Context, tx pgx.Tx, v *view, layout pipeline.Layout,
	names map[int64]string) (breakdownView, error) {
	facts, err := loadBreakdownMarketFacts(ctx, tx, breakdownMarketIDs(v, layout))
	if err != nil {
		return breakdownView{}, err
	}
	applyBreakdownMarketFacts(v.Steps, facts)
	for i := range v.Steps {
		for j := range v.Steps[i].Inputs {
			input := &v.Steps[i].Inputs[j]
			if input.ProducerIndex >= 0 && input.ProducerIndex < len(v.Steps) {
				input.ProducerShared = v.Steps[input.ProducerIndex].Shared
			}
		}
	}
	return buildBreakdownTree(v, layout, names), nil
}

func breakdownEdgesByConsumer(layout pipeline.Layout) map[string][]pipeline.Edge {
	out := map[string][]pipeline.Edge{}
	for _, edge := range layout.Edges {
		if edge.Science {
			continue
		}
		out[edge.ConsumerKey] = append(out[edge.ConsumerKey], edge)
	}
	for key := range out {
		edges := out[key]
		sort.SliceStable(edges, func(i, j int) bool {
			if edges[i].ProductID != edges[j].ProductID {
				return edges[i].ProductID < edges[j].ProductID
			}
			if edges[i].ProducerKey != edges[j].ProducerKey {
				return edges[i].ProducerKey < edges[j].ProducerKey
			}
			return edges[i].DestinationID < edges[j].DestinationID
		})
	}
	return out
}

func enrichBreakdownSearch(rows []breakdownRow) {
	var walk func(node *breakdownNode, seen map[*stepView]bool) string
	walk = func(node *breakdownNode, seen map[*stepView]bool) string {
		if node == nil || node.Step == nil {
			return ""
		}
		var b strings.Builder
		b.WriteString(node.Step.DisplayName)
		b.WriteByte(' ')
		b.WriteString(node.Step.Name)
		b.WriteByte(' ')
		if node.Step.Conversion != nil {
			b.WriteString(node.Step.Conversion.RawName)
			b.WriteByte(' ')
		}
		if node.LinkOnly || seen[node.Step] {
			return b.String()
		}
		seen[node.Step] = true
		for _, child := range node.Children {
			b.WriteString(walk(child, seen))
		}
		return b.String()
	}
	for _, row := range rows {
		if row.Node == nil || row.Node.Step == nil || row.Node.LinkOnly {
			continue
		}
		row.Node.Step.Search = strings.TrimSpace(walk(row.Node, map[*stepView]bool{}))
	}
}

func flattenBreakdownTree(root *breakdownNode) ([]breakdownRow, string, int) {
	var rows []breakdownRow
	var open []breakdownOpen
	closeTo := func(depth int) string {
		var b strings.Builder
		for len(open) > depth {
			top := open[len(open)-1]
			open = open[:len(open)-1]
			if top.childrenOpen {
				b.WriteString(`</ul>`)
			}
			b.WriteString(`</details></li>`)
		}
		return b.String()
	}
	var walk func(node *breakdownNode, depth int)
	walk = func(node *breakdownNode, depth int) {
		if node == nil {
			return
		}
		prefix := closeTo(depth)
		if depth > 0 && !open[depth-1].childrenOpen {
			prefix += `<ul class="pipeline-tree-children">`
			open[depth-1].childrenOpen = true
		}
		rows = append(rows, breakdownRow{Prefix: template.HTML(prefix), Node: node})
		if node.LinkOnly {
			return
		}
		open = append(open, breakdownOpen{})
		for _, child := range node.Children {
			walk(child, depth+1)
		}
	}
	walk(root, 0)
	suffix := closeTo(0) + `</ul></details></li>`
	shared := 0
	seen := map[*stepView]bool{}
	for _, row := range rows {
		if row.Node == nil || row.Node.LinkOnly || row.Node.Step == nil || seen[row.Node.Step] {
			continue
		}
		seen[row.Node.Step] = true
		if row.Node.Step.Shared {
			shared++
		}
	}
	return rows, suffix, shared
}

func buildBreakdownTree(v *view, layout pipeline.Layout, names map[int64]string) breakdownView {
	if len(v.Steps) == 0 || len(v.Selected.Targets) == 0 {
		return breakdownView{}
	}
	stepIndex := make(map[string]int, len(v.Steps))
	for i := range v.Steps {
		stepIndex[v.Steps[i].Key] = i
	}
	edges := breakdownEdgesByConsumer(layout)
	emitted := map[string]bool{}
	var visit func(stepKey string, quantity int64) *breakdownNode
	visit = func(stepKey string, quantity int64) *breakdownNode {
		index, ok := stepIndex[stepKey]
		if !ok {
			return nil
		}
		if emitted[stepKey] {
			return &breakdownNode{Step: &v.Steps[index], StepIndex: index, LinkOnly: true, Quantity: quantity}
		}
		emitted[stepKey] = true
		node := &breakdownNode{Step: &v.Steps[index], StepIndex: index}
		for _, edge := range edges[stepKey] {
			if edge.ProducerKey == "" || edge.ProducerKey == stepKey {
				continue
			}
			child := visit(edge.ProducerKey, edge.Quantity)
			if child != nil {
				node.Children = append(node.Children, child)
			}
		}
		return node
	}
	var targets []breakdownTarget
	for index, target := range v.Selected.Targets {
		rootKey := "target:" + strconv.FormatInt(target.ID, 10)
		root := visit(rootKey, 0)
		if root == nil {
			continue
		}
		rows, suffix, shared := flattenBreakdownTree(root)
		enrichBreakdownSearch(rows)
		branch := breakdownTarget{
			ID: target.ID, Index: index + 1, Name: displayName(names, target.ProductID),
			DisplayProductID: root.Step.DisplayProductID, Kind: root.Step.Kind,
			GrossRuns: root.Step.Runs, GrossOutput: root.Step.Output,
			ResidualRuns: root.Step.LiveRuns, ResidualOutput: root.Step.LiveOutput,
			SharedCount: shared, Rows: rows, Suffix: template.HTML(suffix), Root: root,
		}
		targets = append(targets, branch)
	}
	// Any step that did not belong to a reachable target still appears once,
	// so an unexpected layout shape never silently drops production.
	var leftovers []*breakdownNode
	seenLeftover := map[*stepView]bool{}
	for i := range v.Steps {
		if emitted[v.Steps[i].Key] || seenLeftover[&v.Steps[i]] {
			continue
		}
		emitted[v.Steps[i].Key] = true
		seenLeftover[&v.Steps[i]] = true
		leftovers = append(leftovers, &breakdownNode{Step: &v.Steps[i], StepIndex: i})
	}
	if len(leftovers) > 0 {
		branch := breakdownTarget{Index: len(targets) + 1, Name: "Other batches", Kind: leftovers[0].Step.Kind,
			DisplayProductID: leftovers[0].Step.DisplayProductID}
		for i, node := range leftovers {
			prefix := ""
			if i > 0 {
				prefix = `</details></li>`
			}
			branch.Rows = append(branch.Rows, breakdownRow{Prefix: template.HTML(prefix), Node: node})
		}
		branch.Root = leftovers[0]
		branch.Suffix = template.HTML(`</details></li></ul></details></li>`)
		enrichBreakdownSearch(branch.Rows)
		targets = append(targets, branch)
	}
	return breakdownView{Targets: targets}
}
