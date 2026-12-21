package pipelines

import (
	"strings"

	"evesynapse/internal/pipeline"
)

// runTooltipView is the Plan Runs cell's hover/focus/touch explanation. It is
// built only from gross demand: the per-consumer gross requested quantities
// or the step's gross edges, grouped by consumer product without counting one
// consumer twice. Final target rows identify their own gross target demand.
type runTooltipView struct {
	Final     bool
	Need      int64
	Consumers []runConsumerView
}

type runConsumerView struct {
	Name      string
	Quantity  int64
	LineParts []runConsumerLinePartView
}

// runConsumerLinePartView groups consecutive equal per-line rounded input
// quantities for one consumer, e.g. four full lines then one remainder line.
type runConsumerLinePartView struct {
	Count    int64
	Quantity int64
}

// runConsumerAgg tracks one consumer step's gross quantity and actual line
// quantities, or a productID group of separate consumer steps. linesOK is
// false whenever any contributing edge or step lacks complete, matching line
// arithmetic; the tooltip then omits the per-line explanation.
type runConsumerAgg struct {
	quantity int64
	lines    []int64
	linesOK  bool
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

func runConsumerLineParts(lines []int64) []runConsumerLinePartView {
	if len(lines) <= 1 {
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
			line.RunTooltip = &runTooltipView{Final: true, Need: need}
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
			// Same productID consumers aggregate into one named line. Separate
			// consumer steps have separate physical lines, so their actual line
			// arrays concatenate rather than being summed elementwise.
			entry := grouped[productID]
			if entry == nil {
				entry = &runConsumerAgg{quantity: agg.quantity, linesOK: agg.linesOK, lines: append([]int64(nil), agg.lines...)}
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
			})
		}
		if len(consumers) > 0 {
			line.RunTooltip = &runTooltipView{Need: need, Consumers: consumers}
		}
	}
}
