package stockwatch

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/multibuy"
	db "evesynapse/internal/db/sqlc"
)

type invalid = multibuy.InputError

func (p page) save(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", 400)
		return
	}
	ctx := r.Context()
	user := p.UserID(ctx)
	form := r.PostForm
	id := positive(form.Get("profile_id"))
	action := form.Get("action")
	if action == "create" {
		id = 0
	}
	var input invalid
	var err error
	// Resolve snapshots and pasted names outside the transaction. The owned
	// profile lock below serializes every limit check and target addition.
	var additions map[int64]int64
	var src db.AddStockWatchSourceParams
	switch action {
	case "import":
		_, additions, err = multibuy.Resolve(ctx, p.q, form.Get("multibuy"))
	case "add", "remove":
		src, err = p.source(ctx, user, id, form)
	}
	if err == nil {
		err = pgx.BeginFunc(ctx, p.PGPool(), func(tx pgx.Tx) error {
			q := p.q.WithTx(tx)
			name := strings.TrimSpace(form.Get("name"))
			if action == "create" || action == "rename" {
				if name == "" || utf8.RuneCountInString(name) > 80 {
					return invalid("Enter a profile name of 1–80 characters.")
				}
			}
			if action == "create" {
				if _, err := q.LockStockWatchAccount(ctx, user); err != nil {
					return err
				}
				profiles, err := q.ListStockWatchProfiles(ctx, user)
				if err != nil {
					return err
				}
				if len(profiles) >= 20 {
					return invalid("You can create up to 20 profiles.")
				}
				id, err = q.CreateStockWatchProfile(ctx, db.CreateStockWatchProfileParams{UserID: user, Name: name})
				return err
			}
			if _, err := q.LockStockWatchProfile(ctx, db.LockStockWatchProfileParams{ID: id, UserID: user}); err != nil {
				return err
			}
			switch action {
			case "rename":
				return q.RenameStockWatchProfile(ctx, db.RenameStockWatchProfileParams{ID: id, UserID: user, Name: name})
			case "delete":
				return q.DeleteStockWatchProfile(ctx, db.DeleteStockWatchProfileParams{ID: id, UserID: user})
			case "add":
				n, err := q.AddStockWatchSource(ctx, src)
				if err == nil && n == 0 {
					return invalid("Hangar already selected or the 50-hangar limit reached.")
				}
				return err
			case "remove":
				return q.RemoveStockWatchSource(ctx, db.RemoveStockWatchSourceParams(src))
			case "drop":
				return q.DeleteStockWatchTarget(ctx, db.DeleteStockWatchTargetParams{ProfileID: id, UserID: user, TypeID: positive(form.Get("type_id"))})
			case "target":
				typ := positive(form.Get("type_id"))
				if item := strings.TrimSpace(form.Get("item")); item != "" {
					typ = positive(item)
					if typ == 0 {
						t, err := q.GetSDETypeByName(ctx, item)
						if errors.Is(err, pgx.ErrNoRows) {
							return invalid("Choose a known item.")
						}
						if err != nil {
							return err
						}
						typ = t.TypeID
					}
				}
				qty, ok := multibuy.ParseQuantity(form.Get("qty"))
				if !ok {
					return invalid("Enter a positive whole quantity, with or without thousands separators.")
				}
				return saveTarget(ctx, q, user, id, typ, qty)
			case "import":
				rows, err := q.ListStockWatchTargets(ctx, db.ListStockWatchTargetsParams{ID: id, UserID: user})
				if err != nil {
					return err
				}
				for _, row := range rows {
					if qty, ok := additions[row.TypeID]; ok {
						if qty > math.MaxInt64-row.TargetQty {
							return invalid("Adding these quantities would make a saved target too large.")
						}
						additions[row.TypeID] += row.TargetQty
					}
				}
				for typ, qty := range additions {
					if err := saveTarget(ctx, q, user, id, typ, qty); err != nil {
						return err
					}
				}
				return nil
			default:
				return invalid("Unknown action.")
			}
		})
	}
	switch {
	case errors.As(err, &input):
		p.render(w, r, id, err.Error())
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
	case err != nil:
		failed(w, err)
	case action == "delete":
		http.Redirect(w, r, path, 303)
	default:
		dest := fmt.Sprintf("%s?profile=%d", path, id)
		if action == "add" {
			dest += "&owner=" + url.QueryEscape(form.Get("owner"))
		}
		http.Redirect(w, r, dest, 303)
	}
}

func saveTarget(ctx context.Context, q *db.Queries, user, id, typ, qty int64) error {
	if typ == 0 || qty == 0 {
		return invalid("Enter an item and a positive whole quantity.")
	}
	n, err := q.SaveStockWatchTarget(ctx, db.SaveStockWatchTargetParams{ProfileID: id, UserID: user, TypeID: typ, TargetQty: qty})
	if err == nil && n == 0 {
		return invalid("Unknown item or the 100-type limit reached. No targets were changed.")
	}
	return err
}

func (p page) source(ctx context.Context, user, id int64, form url.Values) (db.AddStockWatchSourceParams, error) {
	o := parseOwner(form.Get("owner"))
	div, err := strconv.ParseInt(form.Get("division"), 10, 32)
	s := db.AddStockWatchSourceParams{ID: id, UserID: user, OwnerKind: o.Kind, OwnerID: o.ID, LocationID: positive(form.Get("location")), Division: int32(div)}
	if err != nil || o.ID == 0 || !(o.Kind == "character" && div == 0 || o.Kind == "corporation" && div >= 1 && div <= 7) {
		return s, invalid("Choose a pilot or a corporation and division.")
	}
	if form.Get("action") == "remove" {
		return s, nil
	}
	inv, err := p.StockInventory(ctx, user, o.Kind == "corporation", o.ID, nil)
	if err != nil {
		return s, err
	}
	if inv.Unavailable != "" {
		return s, invalid(inv.Unavailable)
	}
	if o.Kind == "character" {
		if term := strings.TrimSpace(form.Get("station")); term != "" && len(term) <= 180 {
			s.LocationID = positive(term)
			if s.LocationID == 0 {
				stations, err := p.q.SuggestMaintenanceStations(ctx, term)
				if err != nil {
					return s, err
				}
				for _, station := range stations {
					if strings.EqualFold(station.Name, term) {
						s.LocationID = station.StationID
						break
					}
				}
			}
			if _, err := p.q.GetSDEStation(ctx, s.LocationID); err == nil {
				return s, nil
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return s, err
			}
			return s, invalid("Choose a known NPC station.")
		}
	}
	if !inv.Locations[s.LocationID] {
		return s, invalid("Choose a location from this owner's inventory.")
	}
	return s, nil
}
