package app

import (
	"testing"

	"evesynapse/internal/esi"
)

// TestAggregateFiguresAreTheUnionOfOrders pins the made-up regions'
// figures: Universe's are the statistics over the union of the
// regions' orders, its top orders keep their stations, Trade hubs
// keeps only the orders at each region's hub station, and the source
// books are not changed.
func TestAggregateFiguresAreTheUnionOfOrders(t *testing.T) {
	order := func(id int64, price float64, loc int64, buy bool) esi.MarketOrder {
		return esi.MarketOrder{OrderID: id, TypeID: 34, Price: price, VolumeRemain: 10, LocationID: loc, IsBuyOrder: buy}
	}
	forge := newHubBook([][]esi.MarketOrder{{order(1, 5, 60003760, false), order(2, 6, 60000001, false), order(3, 3, 60003760, true)}})
	domain := newHubBook([][]esi.MarketOrder{{order(4, 4, 60008494, false), order(5, 100, 60000002, false), order(6, 2, 60000002, true)}})
	books := map[int64]*hubBook{10000002: forge, 10000043: domain}

	st, top := typeFigures(aggregateBook(books, false).types[34])
	if st.sell.Median != 5.5 || st.sell.Best != 4 || st.sell.Far != 100 || st.sell.Orders != 4 {
		t.Errorf("Universe sell side = median %v best %v far %v orders %d, want 5.5, 4, 100, 4", st.sell.Median, st.sell.Best, st.sell.Far, st.sell.Orders)
	}
	if st.buy.Best != 3 || st.buy.Orders != 2 {
		t.Errorf("Universe buy side = best %v orders %d, want 3, 2", st.buy.Best, st.buy.Orders)
	}
	wantSells := []struct {
		price float64
		loc   int64
	}{{4, 60008494}, {5, 60003760}, {6, 60000001}, {100, 60000002}}
	var sells []bookRow
	for _, r := range top {
		if r.isBuy == 0 {
			sells = append(sells, r)
		}
	}
	if len(sells) != len(wantSells) {
		t.Fatalf("Universe top sells = %+v, want %d rows", sells, len(wantSells))
	}
	for i, w := range wantSells {
		if sells[i].price != w.price || sells[i].locationID != w.loc {
			t.Errorf("Universe top sell %d = %v at %d, want %v at %d", i, sells[i].price, sells[i].locationID, w.price, w.loc)
		}
	}

	hubs := aggregateBook(books, true).types[34]
	if len(hubs.sells) != 2 || hubs.sells[0].Price != 4 || hubs.sells[1].Price != 5 || len(hubs.buys) != 1 || hubs.buys[0].Price != 3 {
		t.Errorf("Trade hubs book = sells %+v buys %+v, want sells 4 and 5, buy 3", hubs.sells, hubs.buys)
	}

	if s := forge.types[34].sells; len(s) != 2 || s[0].Price != 5 || s[1].Price != 6 {
		t.Errorf("The Forge's own book changed: %+v", s)
	}
}
