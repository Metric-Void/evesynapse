package pipelines

import (
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestPreparationUnknownProducerOnlyForUncoveredDemand(t *testing.T) {
	const warning = "Production location unknown for 39P TTL"
	locations := map[int64]string{100: "K4 TTL", 200: "Other factory", 300: "Warehouse"}
	for _, partial := range []bool{false, true} {
		live := pipeline.StepSupplyQuantities{
			Requested: 10, AllocatedHangar: 4, AllocatedIncoming: 6,
			Consumers: []pipeline.StepDemandQuantities{
				{ConsumerKey: "k4", DestinationLocationID: 100, Requested: 10, AllocatedHangar: 4, AllocatedIncoming: 6},
			},
		}
		if partial {
			// A shared reaction can need new runs for another destination
			// without requiring any production for K4's allocation.
			live.Requested, live.Remaining, live.Runs = 12, 2, 1
			live.Consumers = append(live.Consumers, pipeline.StepDemandQuantities{
				ConsumerKey: "other", DestinationLocationID: 200, Requested: 2, Remaining: 2,
			})
		}
		projection := &pipeline.JobProjection{
			Gross: pipeline.Layout{Steps: []pipeline.Step{
				{Key: "reaction", ProductID: 1, Site: pipeline.Site{ID: 37, Name: "39P TTL", Source: "automatic"}},
			}},
			Steps: map[string]pipeline.StepProjection{
				"reaction": {StepKey: "reaction", ProductID: 1, Kind: "reaction", SiteID: 37, Live: live},
			},
			Reservations: []pipeline.QueueReservation{
				{StepKey: "reaction", ConsumerKey: "k4", TypeID: 1, Quantity: 4, SourceKind: pipeline.Hangar,
					SourceLocationID: 300, DestinationLocationID: 100, NeedsShipping: true},
				{StepKey: "reaction", ConsumerKey: "k4", TypeID: 1, Quantity: 6, SourceKind: pipeline.Production,
					SourceLocationID: 300, DestinationLocationID: 100, NeedsShipping: true},
			},
		}
		items := buildPreparationItems(nil, projection, nil, locations, nil)
		if len(items) != 1 || len(items[0].Sites) != len(live.Consumers) || items[0].HasUnknown != partial {
			t.Fatalf("partial=%v: unexpected preparation items: %+v", partial, items)
		}
		for _, site := range items[0].Sites {
			switch site.LocationID {
			case 100:
				if site.Status != "Transfer 4 · Future shipment 6" {
					t.Fatalf("covered reaction: %s", site.Status)
				}
			case 200:
				if !strings.Contains(site.Status, warning) || site.ToMake != 2 {
					t.Fatalf("uncovered reaction: %+v", site)
				}
			default:
				t.Fatalf("unexpected destination: %+v", site)
			}
		}
	}
}
