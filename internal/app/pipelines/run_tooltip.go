package pipelines

import (
	"strconv"
	"strings"

	"evesynapse/internal/pipeline"
)

// runTooltipView is the Plan Runs cell's hover/focus/touch explanation. It is
// built only from gross demand: the per-consumer gross requested quantities
// or the step's gross edges, grouped by consumer product without counting one
// consumer twice. Final target rows identify their own gross target demand
// and their own live split. OwnLive explains the hovered row's remaining live
// split when the brief Runs notation needs expanding or is zero; consumer
// RunParts are the downstream steps' gross runs per line.
type runTooltipView struct {
	Final     bool
	Need      int64
	OwnLive   *runOwnSplitView
	Consumers []runConsumerView
}

// runOwnSplitView is the hovered product's own live line split. Zero marks
// covered rows explicitly; Parts expand count-first notation into lines and
// runs per line.
type runOwnSplitView struct {
	Zero  bool
	Parts []runConsumerLinePartView
}

type runConsumerView struct {
	Name      string
	Quantity  int64
	LineParts []runConsumerLinePartView
	// RunParts are the downstream consumer step's actual gross runs per line,
	// never its per-line material demand. Separate consumer steps of the same
	// product keep their separate physical lines.
	RunParts []runConsumerLinePartView
}

// runConsumerLinePartView groups consecutive equal per-line values (material
// quantities or runs), e.g. four full lines then one remainder line.
type runConsumerLinePartView struct {
	Count    int64
	Quantity int64
}

// runConsumerAgg tracks one consumer step's gross quantity and actual line
// quantities, or a productID group of separate consumer steps. linesOK is
// false whenever any contributing edge or step lacks complete, matching line
// arithmetic; the tooltip then omits the per-line explanation. runs holds the
// consumer steps' gross layout line runs.
type runConsumerAgg struct {
	quantity int64
	lines    []int64
	linesOK  bool
	runs     []int64
}

type runConsumerOrder struct {
	keys  []string
	byKey map[string]*runConsumerAgg
}

func runProductName(names map[int64]string, productID int64) string {
	if name := strings.TrimSpace(names[productID]); name != "" {
		return name
	}
	return "Unknown product"
}

func sumLineQuantities(lines []int64) int64 {
	var total int64
	for _, quantity := range lines {
		total += quantity
	}
	return total
}

func lineQuantitiesMatch(lines []int64, quantity int64) bool {
	return len(lines) > 0 && sumLineQuantities(lines) == quantity
}

func runLineParts(lines []int64) []runConsumerLinePartView {
	if len(lines) == 0 {
		return nil
	}
	parts := make([]runConsumerLinePartView, 0, len(lines))
	for _, quantity := range lines {
		if len(parts) > 0 && parts[len(parts)-1].Quantity == quantity {
			parts[len(parts)-1].Count++
			continue
		}
		parts = append(parts, runConsumerLinePartView{Count: 1, Quantity: quantity})
	}
	return parts
}

func runConsumerLineParts(lines []int64) []runConsumerLinePartView {
	if len(lines) <= 1 {
		return nil
	}
	return runLineParts(lines)
}

// parseRunSplitParts reads the count-first split notation produced by
// pipeline.SuggestedSplit ("5*10", "4*80+10") when the live layout lines are
// unavailable. It preserves the split's shape without changing quantities.
func parseRunSplitParts(split string) []runConsumerLinePartView {
	split = strings.TrimSpace(split)
	if split == "" || split == "0" {
		return nil
	}
	var parts []runConsumerLinePartView
	for _, chunk := range strings.Split(split, "+") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			return nil
		}
		count := int64(1)
		quantityText := chunk
		if index := strings.IndexByte(chunk, '*'); index >= 0 {
			n, err := strconv.ParseInt(strings.TrimSpace(chunk[:index]), 10, 64)
			if err != nil || n <= 0 {
				return nil
			}
			count = n
			quantityText = strings.TrimSpace(chunk[index+1:])
		}
		quantity, err := strconv.ParseInt(quantityText, 10, 64)
		if err != nil || quantity <= 0 {
			return nil
		}
		parts = append(parts, runConsumerLinePartView{Count: count, Quantity: quantity})
	}
	return parts
}

// ownSplitUseful omits a plain single-line intermediate split that the Runs
// cell already shows as one number, while always explaining multi-line and
// remainder splits, zero remaining, and final targets' own runs per line.
func ownSplitUseful(step pipeline.Step, parts []runConsumerLinePartView) bool {
	if len(parts) == 0 {
		return false
	}
	return step.Root || len(parts) > 1 || parts[0].Count > 1
}

// ownLiveSplitFor explains the hovered row's own live split without changing
// it. Live layout line runs are preferred; direct tests and partial fixtures
// fall back to the already-computed residual split. Zero remaining is kept
// explicit instead of being mistaken for the gross downstream demand.
func ownLiveSplitFor(line *lineView, step pipeline.Step, projection *pipeline.JobProjection,
	runsByStep map[string][]int64) *runOwnSplitView {
	if line.Covered || strings.TrimSpace(line.ResidualSplit) == "0" {
		return &runOwnSplitView{Zero: true}
	}
	if projection != nil {
		if sp, ok := projection.Steps[step.Key]; ok {
			if line.SupplyFacts && sp.Live.Runs <= 0 {
				return &runOwnSplitView{Zero: true}
			}
			if sp.Live.Runs > 0 && len(sp.Live.LineRuns) > 0 {
				parts := runLineParts(sp.Live.LineRuns)
				if ownSplitUseful(step, parts) {
					return &runOwnSplitView{Parts: parts}
				}
				return nil
			}
		}
	}
	if split := strings.TrimSpace(line.ResidualSplit); split != "" {
		parts := parseRunSplitParts(split)
		if ownSplitUseful(step, parts) {
			return &runOwnSplitView{Parts: parts}
		}
		return nil
	}
	if line.ResidualRuns > 0 {
		parts := []runConsumerLinePartView{{Count: 1, Quantity: line.ResidualRuns}}
		if ownSplitUseful(step, parts) {
			return &runOwnSplitView{Parts: parts}
		}
		return nil
	}
	if step.Root {
		if runs := runsByStep[step.Key]; len(runs) > 0 {
			if parts := runLineParts(runs); len(parts) > 0 {
				return &runOwnSplitView{Parts: parts}
			}
		}
		if parts := parseRunSplitParts(line.Split); len(parts) > 0 {
			return &runOwnSplitView{Parts: parts}
		}
	}
	return nil
}

// mergeStepEdge adds one edge belonging to the same consumer step. Repeated
// edges of one step share its line split, so their line quantities are summed
// elementwise; a missing or mismatched shape makes the explanation incomplete.
func mergeStepEdge(agg *runConsumerAgg, edge pipeline.Edge) {
	agg.quantity += edge.Quantity
	if !agg.linesOK {
		return
	}
	if !lineQuantitiesMatch(edge.LineQuantities, edge.Quantity) {
		agg.lines = nil
		agg.linesOK = false
		return
	}
	if len(agg.lines) == 0 {
		agg.lines = append([]int64(nil), edge.LineQuantities...)
		return
	}
	if len(agg.lines) != len(edge.LineQuantities) {
		agg.lines = nil
		agg.linesOK = false
		return
	}
	for i := range edge.LineQuantities {
		agg.lines[i] += edge.LineQuantities[i]
	}
}

// applyRunTooltips attaches downstream consumer demand to each Plan row from
// the gross layout. Gross edges supply both the per-consumer quantity and the
// actual per-line rounded arithmetic; projection Gross.Consumers only fills a
// consumer the edges did not carry, so the same consumer is never counted from
// both sources. Nothing here changes the plan arithmetic or the row order.
func applyRunTooltips(lines []lineView, layout pipeline.Layout, projection *pipeline.JobProjection,
	names map[int64]string) {
	if len(lines) == 0 {
		return
	}
	stepsByKey := make(map[string]pipeline.Step, len(layout.Steps))
	for _, step := range layout.Steps {
		stepsByKey[step.Key] = step
	}
	runsByStep := make(map[string][]int64, len(layout.Steps))
	for _, layoutLine := range layout.Lines {
		runsByStep[layoutLine.StepKey] = append(runsByStep[layoutLine.StepKey], layoutLine.Runs)
	}
	byProducer := make(map[string]*runConsumerOrder)
	for _, edge := range layout.Edges {
		if edge.Science || edge.ProducerKey == "" || edge.ConsumerKey == "" || edge.ConsumerKey == edge.ProducerKey {
			continue
		}
		order := byProducer[edge.ProducerKey]
		if order == nil {
			order = &runConsumerOrder{byKey: make(map[string]*runConsumerAgg)}
			byProducer[edge.ProducerKey] = order
		}
		agg := order.byKey[edge.ConsumerKey]
		if agg == nil {
			agg = &runConsumerAgg{linesOK: true}
			order.byKey[edge.ConsumerKey] = agg
			order.keys = append(order.keys, edge.ConsumerKey)
		}
		mergeStepEdge(agg, edge)
	}

	for i := range lines {
		line := &lines[i]
		step, ok := stepsByKey[line.StepKey]
		if !ok {
			continue
		}
		need := step.Need
		if line.Need > 0 {
			need = line.Need
		}
		if step.Root {
			line.RunTooltip = &runTooltipView{Final: true, Need: need, OwnLive: ownLiveSplitFor(line, step, projection, runsByStep)}
			continue
		}
		order := byProducer[step.Key]
		var keys []string
		if order != nil {
			keys = append(keys, order.keys...)
		}
		// Use projection Gross.Consumers only for consumers missing from the
		// gross edges. Existing edge consumers keep their edge quantity and
		// per-line arithmetic, and are never duplicated.
		if projection != nil {
			if sp, exists := projection.Steps[step.Key]; exists {
				for _, consumer := range sp.Gross.Consumers {
					if consumer.Science || consumer.ConsumerKey == "" || consumer.ConsumerKey == step.Key ||
						consumer.Requested <= 0 {
						continue
					}
					existing := order != nil && order.byKey[consumer.ConsumerKey] != nil
					if existing {
						continue
					}
					if order == nil {
						order = &runConsumerOrder{byKey: make(map[string]*runConsumerAgg)}
						byProducer[step.Key] = order
					}
					if order.byKey[consumer.ConsumerKey] != nil {
						continue
					}
					order.byKey[consumer.ConsumerKey] = &runConsumerAgg{quantity: consumer.Requested}
					order.keys = append(order.keys, consumer.ConsumerKey)
					keys = append(keys, consumer.ConsumerKey)
				}
			}
		}
		grouped := make(map[int64]*runConsumerAgg, len(keys))
		productOrder := make([]int64, 0, len(keys))
		for _, key := range keys {
			agg := order.byKey[key]
			if agg == nil || agg.quantity <= 0 {
				continue
			}
			consumerStep, found := stepsByKey[key]
			productID := consumerStep.ProductID
			if !found && projection != nil {
				if sp, exists := projection.Steps[key]; exists {
					productID = sp.ProductID
					found = productID > 0
				}
			}
			if !found || productID <= 0 {
				continue
			}
			consumerRuns := runsByStep[key]
			// Same productID consumers aggregate into one named line. Separate
			// consumer steps have separate physical lines, so their actual line
			// arrays concatenate rather than being summed elementwise.
			entry := grouped[productID]
			if entry == nil {
				entry = &runConsumerAgg{
					quantity: agg.quantity, linesOK: agg.linesOK,
					lines: append([]int64(nil), agg.lines...),
					runs:  append([]int64(nil), consumerRuns...),
				}
				grouped[productID] = entry
				productOrder = append(productOrder, productID)
				continue
			}
			entry.quantity += agg.quantity
			if entry.linesOK && agg.linesOK {
				entry.lines = append(entry.lines, agg.lines...)
			} else {
				entry.lines = nil
				entry.linesOK = false
			}
			entry.runs = append(entry.runs, consumerRuns...)
		}
		consumers := make([]runConsumerView, 0, len(productOrder))
		for _, productID := range productOrder {
			entry := grouped[productID]
			if entry == nil || entry.quantity <= 0 {
				continue
			}
			var parts []runConsumerLinePartView
			if entry.linesOK && lineQuantitiesMatch(entry.lines, entry.quantity) {
				parts = runConsumerLineParts(entry.lines)
			}
			consumers = append(consumers, runConsumerView{
				Name:      runProductName(names, productID),
				Quantity:  entry.quantity,
				LineParts: parts,
				RunParts:  runLineParts(entry.runs),
			})
		}
		if len(consumers) > 0 {
			line.RunTooltip = &runTooltipView{
				Need:      need,
				OwnLive:   ownLiveSplitFor(line, step, projection, runsByStep),
				Consumers: consumers,
			}
		}
	}
}
