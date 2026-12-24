package pipelines

import (
	"context"
	"fmt"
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
	Targets    []breakdownTarget
	GasBatches []breakdownGasBatch
}

// breakdownGasBatch is one normal gas converted to compressed for a whole
// plan at one destination. The rounded compressed quantity is computed once
// for that plan/destination pair, never per input line.
type breakdownGasBatch struct {
	GasTypeID, CompressedTypeID, DestinationID int64
	GasName, CompressedName, DestinationName   string
	NormalQuantity, CompressedQuantity         int64
	Yield, ExactQuantity, RoundingEffect       string
	UnitPrice, Total, Volume, Source, Issue    string
}

// BreakdownGasBatches returns the compressed gas plan/site batches for the
// Breakdown panel. Templates call this method so partial views without a
// built tree simply render no batches.
func (v *view) BreakdownGasBatches() []breakdownGasBatch {
	if v == nil {
		return nil
	}
	return v.Breakdown.GasBatches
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

const breakdownCompressedGasYieldPct = 95.0

func breakdownNumber(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "Unavailable"
	}
	rounded := math.Round(value*100) / 100
	if rounded == 0 {
		rounded = 0
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func breakdownDestinationName(v *view, siteID int64) string {
	if siteID == planetaryPricingSiteID {
		return "Planetary industry"
	}
	if siteID <= 0 {
		return "Unspecified site"
	}
	for _, facility := range v.Facilities {
		if facility.ID == siteID {
			if name := strings.TrimSpace(facility.Name); name != "" {
				return name
			}
		}
	}
	return "Site #" + strconv.FormatInt(siteID, 10)
}

func breakdownPricingName(pricing *materialPricing, typeID int64, fallback string) string {
	if pricing != nil {
		if name := strings.TrimSpace(pricing.names[typeID]); name != "" {
			return name
		}
	}
	if name := strings.TrimSpace(fallback); name != "" {
		return name
	}
	if typeID > 0 {
		return "Type #" + strconv.FormatInt(typeID, 10)
	}
	return "Unavailable material"
}

func breakdownGasRounding(normal, compressed int64, unit float64, unitKnown bool) (exact, effect string) {
	if normal <= 0 {
		return "0", "No rounding"
	}
	exactValue := float64(normal) * 100 / breakdownCompressedGasYieldPct
	exact = breakdownNumber(exactValue)
	if compressed <= 0 {
		return exact, "Unavailable"
	}
	extra := float64(compressed) - exactValue
	if extra < 0 {
		extra = 0
	}
	if extra < 0.0000001 {
		return exact, "Exact, no rounding up"
	}
	extraText := breakdownNumber(extra)
	if unitKnown && profitFinite(unit) && unit >= 0 {
		return exact, fmt.Sprintf("Rounded up from %s by %s (%s)", exact, extraText, breakdownISK(extra*unit))
	}
	return exact, fmt.Sprintf("Rounded up from %s by %s", exact, extraText)
}

type breakdownPriceKey struct {
	typeID, siteID int64
}

type breakdownPriceGroup struct {
	total    int64
	overflow bool
	lines    []*inputView
}

// applyBreakdownPricing replaces external purchase market facts with the
// account's configured material source and delivered destination cost. Made
// outputs and inputs produced in this plan keep their market facts. Demand is
// grouped by material and destination first, so a compressed gas quantity is
// rounded once per plan and destination instead of once per input line.
func applyBreakdownPricing(v *view, steps []stepView) []breakdownGasBatch {
	var pricing *materialPricing
	if v != nil {
		pricing = v.Science.pricing
	}
	if pricing == nil {
		return nil
	}
	typeIDByInput := map[*inputView]int64{}
	groups := map[breakdownPriceKey]*breakdownPriceGroup{}
	var order []breakdownPriceKey
	for i := range steps {
		step := &steps[i]
		for j := range step.Inputs {
			input := &step.Inputs[j]
			if input.ProducerIndex >= 0 || input.Quantity <= 0 {
				continue
			}
			siteID := input.DestinationID
			if siteID <= 0 {
				siteID = step.Site.ID
			}
			siteID = materialPricingDestination(siteID, step.Step, false)
			typeIDByInput[input] = input.ProductID
			key := breakdownPriceKey{typeID: input.ProductID, siteID: siteID}
			group := groups[key]
			if group == nil {
				group = &breakdownPriceGroup{}
				groups[key] = group
				order = append(order, key)
			}
			group.lines = append(group.lines, input)
			if group.overflow {
				continue
			}
			if input.Quantity > math.MaxInt64-group.total {
				group.overflow = true
				continue
			}
			group.total += input.Quantity
		}
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].typeID != order[j].typeID {
			return order[i].typeID < order[j].typeID
		}
		return order[i].siteID < order[j].siteID
	})

	var gasBatches []breakdownGasBatch
	for _, key := range order {
		group := groups[key]
		destination := breakdownDestinationName(v, key.siteID)
		if group.overflow {
			for _, input := range group.lines {
				input.Price, input.Value = "Unavailable", "Unavailable"
				input.PriceSource, input.PriceNote = "", ""
				input.PriceTitle = "Material quantity overflow for " + breakdownPricingName(pricing, typeIDByInput[input], input.Name)
			}
			continue
		}
		batch := pricing.batch(key.typeID, key.siteID, group.total)
		issue := strings.TrimSpace(batch.Issue)
		if issue == "" && (!profitFinite(batch.Total) || batch.Total < 0) {
			issue = "invalid material cost"
		}
		unit := 0.0
		if issue == "" {
			unit = batch.Total / float64(group.total)
			if !profitFinite(unit) || unit < 0 {
				issue = "invalid material cost"
			}
		}
		compressedID, gasSelected := pricing.settings.Compressed[key.typeID]
		converted := gasSelected && compressedID > 0 && batch.TypeID > 0 && batch.TypeID != key.typeID
		source := strings.TrimSpace(batch.Source)
		label := source
		if converted {
			if label != "" {
				label = "Compressed · " + label
			} else {
				label = "Compressed"
			}
		}
		if label == "" {
			label = "Configured material price"
		}
		title := label + " delivered to " + destination
		if !batch.Updated.IsZero() {
			title += " · " + batch.Updated.UTC().Format("2006-01-02 15:04 UTC")
		}
		if converted {
			title += fmt.Sprintf(" · compressed batch %d for %d normal, rounded once per plan and destination", batch.Quantity, group.total)
		}
		for _, input := range group.lines {
			input.PriceSource = label
			input.PriceTitle = title
			input.PriceNote = ""
			if issue != "" {
				input.Price, input.Value = "Unavailable", "Unavailable"
				input.PriceTitle = issue + " · " + title
			} else {
				lineValue := unit * float64(input.Quantity)
				if !profitFinite(lineValue) || lineValue < 0 {
					input.Price, input.Value = "Unavailable", "Unavailable"
					input.PriceTitle = "invalid material cost · " + title
				} else {
					input.Price = breakdownISK(unit)
					input.Value = breakdownISK(lineValue)
					if converted {
						input.PriceNote = "normal-equivalent"
					}
				}
			}
			if pricing.volumes != nil {
				if volume, ok := pricing.volumes[key.typeID]; ok {
					if finiteFactor(volume) && volume >= 0 {
						input.Volume = purchaseVolumeText(volume, input.Quantity)
					} else {
						input.Volume = "Unavailable"
					}
				}
			}
		}
		if !converted {
			continue
		}
		gasName := breakdownPricingName(pricing, key.typeID, group.lines[0].Name)
		compressedName := breakdownPricingName(pricing, batch.TypeID, "")
		compressedQuantity := batch.Quantity
		if compressedQuantity < 0 {
			compressedQuantity = 0
		}
		unitKnown := issue == "" && profitFinite(batch.Unit) && batch.Unit >= 0
		exact, effect := breakdownGasRounding(group.total, compressedQuantity, batch.Unit, unitKnown)
		unitPrice, total := "Unavailable", "Unavailable"
		if issue == "" && profitFinite(batch.Unit) && batch.Unit >= 0 {
			unitPrice = breakdownISK(batch.Unit)
		}
		if issue == "" && profitFinite(batch.Total) && batch.Total >= 0 {
			total = breakdownISK(batch.Total)
		}
		volumeText := "Unavailable"
		if issue == "" && pricing.volumes != nil {
			if volume, ok := pricing.volumes[batch.TypeID]; ok && finiteFactor(volume) && volume >= 0 {
				volumeText = purchaseVolumeText(volume, compressedQuantity)
			}
		}
		gasBatches = append(gasBatches, breakdownGasBatch{
			GasTypeID: key.typeID, CompressedTypeID: batch.TypeID, DestinationID: key.siteID,
			GasName: gasName, CompressedName: compressedName, DestinationName: destination,
			NormalQuantity: group.total, CompressedQuantity: compressedQuantity,
			Yield:         fmt.Sprintf("%g%%", breakdownCompressedGasYieldPct),
			ExactQuantity: exact, RoundingEffect: effect,
			UnitPrice: unitPrice, Total: total, Volume: volumeText,
			Source: source, Issue: issue,
		})
	}
	return gasBatches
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
	gasBatches := applyBreakdownPricing(v, v.Steps)
	for i := range v.Steps {
		for j := range v.Steps[i].Inputs {
			input := &v.Steps[i].Inputs[j]
			if input.ProducerIndex >= 0 && input.ProducerIndex < len(v.Steps) {
				input.ProducerShared = v.Steps[input.ProducerIndex].Shared
			}
		}
	}
	out := buildBreakdownTree(v, layout, names)
	out.GasBatches = gasBatches
	return out, nil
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
