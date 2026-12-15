package reprowatcher

import (
	"encoding/json"
	"net/http"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

type orderView struct {
	LocationID int64   `json:"location"`
	Station    string  `json:"station"`
	Price      string  `json:"price"`
	UnitPrice  float64 `json:"unit_price"`
	Quantity   string  `json:"quantity"`
	Total      string  `json:"total"`
}

// The hover book is always regional, even for a station-only quote.
func (p *page) orders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	s := settings{Securities: filterBands(q["security"])}
	params := db.ListReproWatcherOrdersParams{
		RegionID:   positiveID(q.Get("region")),
		TypeID:     positiveID(q.Get("type")),
		Securities: s.securities(),
	}
	side := q.Get("side")
	if params.RegionID == 0 || params.TypeID == 0 || (side != sideBuy && side != sideSell) || len(s.Securities) == 0 {
		http.Error(w, "Invalid order filter.", http.StatusBadRequest)
		return
	}
	if side == sideBuy {
		params.IsBuyOrder = 1
	}
	rows, err := p.queries.ListReproWatcherOrders(ctx, params)
	if err != nil {
		p.failed(w, r, err)
		return
	}
	book := struct {
		Updated string      `json:"updated"`
		Orders  []orderView `json:"orders"`
	}{Orders: make([]orderView, 0, len(rows))}
	if len(rows) > 0 && freshStamp(rows[0].SweptAt, p.deps.MarketHubRegion(params.RegionID)) {
		book.Updated = rows[0].SweptAt.UTC().Format("15:04 UTC")
		memo := map[int64]module.PlaceRef{}
		for _, row := range rows {
			book.Orders = append(book.Orders, orderView{
				LocationID: row.LocationID,
				Station:    p.deps.StationRef(ctx, memo, row.LocationID).Name,
				Price:      esi.FormatISK(row.Price),
				UnitPrice:  row.Price,
				Quantity:   esi.FormatInt(row.VolumeRemain),
				Total:      esi.FormatISK(row.Price * float64(row.VolumeRemain)),
			})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = json.NewEncoder(w).Encode(book)
}
