package pipelines

// breakdownStepCard pairs one step view with its index in view.Steps and the
// page view so the Breakdown partial can render each step's details inside its
// Sources table row. The index mirrors the step anchor used by input links.
type breakdownStepCard struct {
	Index int
	Step  stepView
	Root  *view
}

// StepCardsFor returns the Breakdown steps belonging to one Sources product,
// preserving layout order. Duplicate roots of one product each keep their card.
func (v *view) StepCardsFor(typeID int64) []breakdownStepCard {
	if v == nil {
		return nil
	}
	var cards []breakdownStepCard
	for i := range v.Steps {
		if v.Steps[i].ProductID == typeID {
			cards = append(cards, breakdownStepCard{Index: i, Step: v.Steps[i], Root: v})
		}
	}
	return cards
}

// UnlistedStepCards returns steps that have no Sources row. The live page
// always lists them, but partial views and markup tests can render Steps
// directly; those still appear in the same table instead of being dropped.
func (v *view) UnlistedStepCards() []breakdownStepCard {
	if v == nil {
		return nil
	}
	listed := make(map[int64]bool, len(v.PlanRows))
	for _, row := range v.PlanRows {
		listed[row.TypeID] = true
	}
	var cards []breakdownStepCard
	for i := range v.Steps {
		if listed[v.Steps[i].ProductID] {
			continue
		}
		cards = append(cards, breakdownStepCard{Index: i, Step: v.Steps[i], Root: v})
	}
	return cards
}
