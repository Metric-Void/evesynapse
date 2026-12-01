package app

import (
	"testing"

	"evesynapse/internal/esi"
)

// heldViewBook is a held Forge book with 10,000 sells and 5,000 buys of
// type 34 beside 50,000 orders of other types, spread over the hub
// station, another station and forty player structures.
func heldViewBook() *hubBook {
	const hub, station, structure = 60003760, 60003466, 1_035_000_000_000
	order := func(id, typeID int64, price float64, buy bool) esi.MarketOrder {
		loc := int64(hub)
		switch id % 4 {
		case 0:
			loc = structure + id%40
		case 1:
			loc = station
		}
		return esi.MarketOrder{OrderID: id, TypeID: typeID, LocationID: loc, SystemID: 30000142,
			IsBuyOrder: buy, Price: price, VolumeRemain: 10 + id%7, VolumeTotal: 20,
			Range: "region", Issued: "2026-12-01T12:00:00Z", Duration: 90}
	}
	page := make([]esi.MarketOrder, 0, 65_000)
	id := int64(1)
	for i := 0; i < 10_000; i++ {
		page = append(page, order(id, 34, 5+float64(i)*0.01, false))
		id++
	}
	for i := 0; i < 5_000; i++ {
		page = append(page, order(id, 34, 4.9-float64(i)*0.0005, true))
		id++
	}
	for i := 0; i < 50_000; i++ {
		page = append(page, order(id, 35+int64(i%500), 100+float64(i%97), i%3 == 0))
		id++
	}
	return newHubBook([][]esi.MarketOrder{page})
}

// BenchmarkHeldBookItemView times what one market item view does with
// a held book (the calls loadMarketItem makes for a held source). Its
// cost must not grow with the book: only the rendered rows are copied.
func BenchmarkHeldBookItemView(b *testing.B) {
	book := heldViewBook()
	book.noteTotals(60003760)
	b.ReportAllocs()
	for b.Loop() {
		sells, buys, fig := book.itemView(34, maxExpandedMarketOrders, 0, 0)
		_, _, _ = sells, buys, fig
	}
}
