package pipeline

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestProjectQueueCarriesExplicitScienceFlagAndDestination verifies that
// allocateScienceConsumables marks its demands explicitly and that the flag
// survives through StepDemandQuantities. Without an invention site resolver
// the destination falls back to the consuming manufacturing step's site.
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

// TestProjectQueueScienceConsumablesUseInventionSite verifies that invention
// inputs are allocated, reserved and shipped at the selected invention
// facility's location, while manufacturing ingredients stay on the
// manufacturing step's site and the step itself keeps its manufacturing site.
func TestProjectQueueScienceConsumablesUseInventionSite(t *testing.T) {
	s, pool := newProjectionFixture(t)
	userID := projectionUser(t, s, pool)
	manufacturing := projectionFacility(t, pool, userID,
		"1DH-SX - 888 Equip Drone Ammo", projectionLocation(1000), "manufacturing")
	invention := projectionFacility(t, pool, userID,
		"F2OY-X - Copy Invention", projectionLocation(2000), "manufacturing")
	s.ResolveInventionSite = func(ctx context.Context, tx pgx.Tx, id int64) (int64, error) {
		if id != userID {
			t.Fatalf("invention resolver user = %d, want %d", id, userID)
		}
		return invention, nil
	}
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
		RunsPerLine: 4, Lines: 1, FacilityID: &manufacturing,
	}})
	supply := []SupplyLot{
		projectionTestSupplyHangar(20172, 2000, 100), // datacore stock already at invention site
		projectionTestSupplyHangar(20424, 1000, 100), // datacore stock at manufacturing site, ships to invention
		projectionTestSupplyHangar(200, 1000, 100),   // manufacturing ingredient
	}
	_, projections := projectionProcess(t, s, userID, supply)
	projection := projectionForJob(t, projections, jobID)
	step := projectionStepForProduct(t, projection, 11400)
	if step.SiteID != manufacturing || step.LocationID != 1000 {
		t.Fatalf("manufacturing step moved: %+v, want site %d location 1000", step, manufacturing)
	}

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
			if !consumer.Science || consumer.DestinationSiteID != invention ||
				consumer.DestinationLocationID != 2000 {
				t.Fatalf("science material %d consumer destination = %+v, want invention site/location %d/2000",
					typeID, consumer, invention)
			}
		}
	}
	normal, ok := bought[200]
	if !ok || len(normal.Consumers) == 0 {
		t.Fatalf("normal bought material 200 missing: %+v", projection.Bought)
	}
	for _, consumer := range normal.Consumers {
		if consumer.Science || consumer.DestinationSiteID != manufacturing ||
			consumer.DestinationLocationID != 1000 {
			t.Fatalf("normal material 200 destination = %+v, want manufacturing site/location %d/1000",
				consumer, manufacturing)
		}
	}

	for name, layout := range map[string]Layout{
		"gross": projection.Gross, "stock": projection.StockOnly, "live": projection.Live,
	} {
		scienceEdges := 0
		for _, edge := range layout.Edges {
			if edge.Science {
				scienceEdges++
				if edge.DestinationID != invention {
					t.Fatalf("%s science edge destination = %d, want invention site %d", name, edge.DestinationID, invention)
				}
				continue
			}
			if edge.ProductID == 200 && edge.DestinationID != manufacturing {
				t.Fatalf("%s normal edge destination = %d, want manufacturing site %d", name, edge.DestinationID, manufacturing)
			}
		}
		if scienceEdges == 0 {
			t.Fatalf("%s layout has no science edges", name)
		}
	}

	type reservationKey struct {
		typeID, source, destination int64
		shipping                    bool
	}
	seen := map[reservationKey]bool{}
	for _, reservation := range projection.Reservations {
		if reservation.TypeID != 20172 && reservation.TypeID != 20424 && reservation.TypeID != 200 {
			continue
		}
		key := reservationKey{
			typeID: reservation.TypeID, source: reservation.SourceLocationID,
			destination: reservation.DestinationLocationID, shipping: reservation.NeedsShipping,
		}
		seen[key] = true
	}
	if !seen[reservationKey{typeID: 20172, source: 2000, destination: 2000, shipping: false}] {
		t.Fatalf("datacore 20172 at invention site reserved remotely or elsewhere: %+v", projection.Reservations)
	}
	if !seen[reservationKey{typeID: 20424, source: 1000, destination: 2000, shipping: true}] {
		t.Fatalf("datacore 20424 was not shipped to the invention site: %+v", projection.Reservations)
	}
	if !seen[reservationKey{typeID: 200, source: 1000, destination: 1000, shipping: false}] {
		t.Fatalf("normal material 200 did not stay at the manufacturing site: %+v", projection.Reservations)
	}
}
