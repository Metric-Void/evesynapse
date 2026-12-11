package esi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	json "github.com/goccy/go-json"
)

// FetchStructureSellOrders reads every page of a structure market and keeps
// its sell orders. A partial or mixed-window response is never usable.
func (c *Client) FetchStructureSellOrders(ctx context.Context, token string, structureID int64) ([]MarketOrder, time.Time, error) {
	path := fmt.Sprintf("/markets/structures/%d/?page=", structureID)
	orders := make([]MarketOrder, 0)
	var expires time.Time
	var window string
	pageCount, bytesRead := 1, 0
	seen := make(map[int64]struct{})
	for page := 1; page <= pageCount; page++ {
		body, header, err := c.FetchRawLong(ctx, token, path+strconv.Itoa(page))
		if err != nil {
			return nil, time.Time{}, err
		}
		bytesRead += len(body)
		if bytesRead > 64<<20 {
			return nil, time.Time{}, fmt.Errorf("structure %d market exceeds the snapshot size limit", structureID)
		}
		count := 1
		if value := header.Get("X-Pages"); value != "" {
			count, err = strconv.Atoi(value)
			if err != nil || count < 0 {
				return nil, time.Time{}, fmt.Errorf("invalid market page count %q", value)
			}
		}
		stamp := header.Get("Last-Modified")
		if stamp == "" {
			stamp = header.Get("Expires")
		}
		if page == 1 {
			pageCount = count
			window = stamp
			expires, _ = http.ParseTime(header.Get("Expires"))
		} else if count != pageCount || stamp == "" || stamp != window {
			return nil, time.Time{}, fmt.Errorf("market changed during pagination")
		}
		var batch []MarketOrder
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, time.Time{}, err
		}
		if batch == nil || count == 0 && len(batch) != 0 {
			return nil, time.Time{}, fmt.Errorf("invalid market order list")
		}
		for _, order := range batch {
			if _, duplicate := seen[order.OrderID]; duplicate || order.OrderID <= 0 {
				return nil, time.Time{}, fmt.Errorf("invalid or repeated market order ID")
			}
			seen[order.OrderID] = struct{}{}
			if order.IsBuyOrder || order.VolumeRemain <= 0 {
				continue
			}
			if order.LocationID != structureID {
				return nil, time.Time{}, fmt.Errorf("order location %d does not match structure %d", order.LocationID, structureID)
			}
			orders = append(orders, order)
		}
	}
	return orders, expires, nil
}
