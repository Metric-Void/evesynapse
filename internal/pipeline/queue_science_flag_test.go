package pipeline

import "testing"

// TestProjectQueueCarriesExplicitScienceFlagAndDestination verifies that
// allocateScienceConsumables marks its demands explicitly and that the flag
// survives through StepDemandQuantities with the consuming step's destination.
func TestProjectQueueCarriesExplicitScienceFlagAndDestination(t *testing.T) {
	s, pool := newProjectionFixture(t)
	userID := projectionUser(t, s, pool)
	manufacturing := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
		RunsPerLine: 4, Lines: 1, FacilityID: &manufacturing,
	}})
	supply := []SupplyLot{projectionTestSupplyHangar(20172, 1000, 10)}
	_, projections := projectionProcess(t, s, userID, supply)
	projection := projectionForJob(t, projections, jobID)
	step := projectionStepForProduct(t, projection, 11400)

	bought := map[int64]BoughtQuantities{}
	for _, row := range projection.Bought {
		bought[row.TypeID] = row
	}
	for _, typeID := range []int64{20172, 20424} {
		row, ok := bought[typeID]
		if !ok || len(row.Consumers) == 0 {
			t.Fatalf("science material %d missing from bought rows: %+v", typeID, projection.Bought)
		}
		for _, consumer := range row.Consumers {
			if !consumer.Science {
				t.Fatalf("science material %d consumer lost Science flag: %+v", typeID, consumer)
			}
			if consumer.ConsumerKey != step.StepKey || consumer.DestinationSiteID != step.SiteID ||
				consumer.DestinationLocationID != 1000 {
				t.Fatalf("science material %d destination grouping = %+v, step site/location=%d/%d",
					typeID, consumer, step.SiteID, step.LocationID)
			}
		}
	}
	normal, ok := bought[200]
	if !ok || len(normal.Consumers) == 0 {
		t.Fatalf("normal bought material 200 missing: %+v", projection.Bought)
	}
	for _, consumer := range normal.Consumers {
		if consumer.Science {
			t.Fatalf("normal bought material 200 consumer marked Science: %+v", consumer)
		}
		if consumer.DestinationSiteID != step.SiteID || consumer.DestinationLocationID != 1000 {
			t.Fatalf("normal bought material destination grouping = %+v", consumer)
		}
	}
}
