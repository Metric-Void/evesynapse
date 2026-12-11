// Package marketmaintenance holds the stock and price calculations for
// location-specific market maintenance.
package marketmaintenance

import "evesynapse/internal/esi"

// Stock describes one type at one location. Beaten identifies the nearest
// place with a price below our cheapest local order.
type Stock struct {
	Ours, Others, Shortfall int64
	OurOrders, OtherOrders  int64
	Lowest, OurLowest       float64
	Beaten                  string
}

// Calculate uses a complete location book and the order IDs from all of the
// user's linked characters. Callers must not call this with an incomplete
// market book or incomplete character snapshots and then present it as truth.
// regionalOrders contains public orders in the region; it can be nil if
// no current regional book is available.
func Calculate(typeID, locationID, systemID, target int64, locationOrders, regionalOrders []esi.MarketOrder, ownIDs map[int64]bool) Stock {
	var result Stock
	for _, o := range locationOrders {
		if o.IsBuyOrder || o.TypeID != typeID || o.LocationID != locationID || o.VolumeRemain <= 0 {
			continue
		}
		if result.OurOrders+result.OtherOrders == 0 || o.Price < result.Lowest {
			result.Lowest = o.Price
		}
		if ownIDs[o.OrderID] {
			result.Ours += o.VolumeRemain
			if result.OurOrders == 0 || o.Price < result.OurLowest {
				result.OurLowest = o.Price
			}
			result.OurOrders++
		} else {
			result.Others += o.VolumeRemain
			result.OtherOrders++
		}
	}
	result.Shortfall = max(target-result.Ours-result.Others, 0)
	if result.OurOrders == 0 {
		return result
	}
	if result.Lowest < result.OurLowest {
		result.Beaten = "station"
		return result
	}
	for _, o := range regionalOrders {
		if o.IsBuyOrder || o.TypeID != typeID || o.LocationID == locationID || o.VolumeRemain <= 0 || o.Price >= result.OurLowest {
			continue
		}
		result.Beaten = "region"
		if systemID > 0 && o.SystemID == systemID {
			result.Beaten = "system"
			break
		}
	}
	return result
}
