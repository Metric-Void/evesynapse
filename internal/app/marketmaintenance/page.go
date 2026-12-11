package marketmaintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

type page struct {
	deps    module.Deps
	queries *db.Queries
}

type marketPage struct {
	module.ShellData
	Profiles   []profileCard
	Profile    *profileView
	Pilots     []pilotOption
	Notice     string
	ImportText string
	ImportOpen bool
}

type profileView struct {
	db.MarketMaintenanceProfile
	Location          string
	Structure         bool
	BookNote          string
	OrdersNote        string
	Rows              []marketRow
	MultibuyTargets   string
	MultibuyShortfall string
	StaleShortfall    bool
	MissingShortfall  bool
}

type profileCard struct {
	Name, URL, Location, TargetUnits, ListedUnits string
	Types                                         int
	Attention                                     string
	NeedsAttention                                bool
}

func (p *marketPage) Shell() *module.ShellData { return &p.ShellData }

type pilotOption struct {
	CharacterID int64
	Name        string
}

type marketRow struct {
	TypeID, TargetQty, ListedQty, ShortfallQty int64
	SellOrderCount                             int64
	LowestPrice                                float64
	MarketAt                                   time.Time
	Name, URL                                  string
	Orders, Units, Shortfall                   string
	Price, PriceStatus, OwnPrice               string
	SnapshotTimestamp                          string
	Beaten, Short, MarketPending               bool
	ItemKnown, MarketKnown                     bool
}

func profileURL(id int64) string {
	if id <= 0 {
		return pageURL
	}
	return pageURL + "?profile=" + strconv.FormatInt(id, 10)
}

func positiveID(raw string) int64 {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func (p *page) show(w http.ResponseWriter, r *http.Request) {
	id := positiveID(r.URL.Query().Get("profile"))
	p.render(w, r, id, http.StatusOK, "")
}

func (p *page) render(w http.ResponseWriter, r *http.Request, id int64, status int, notice string) {
	ctx := r.Context()
	user := p.deps.UserID(ctx)
	data := &marketPage{ShellData: p.deps.PageShell(ctx), Notice: notice}
	if r.PostForm.Get("action") == "import" {
		data.ImportOpen = true
		if text := r.PostForm.Get("multibuy"); len(text) <= maxMultibuyBytes {
			data.ImportText = text
		}
	}
	profiles, err := p.queries.ListMarketMaintenanceProfiles(ctx, user)
	if err != nil {
		p.failed(w, r, err)
		return
	}
	characters, err := p.queries.ListCharactersByUser(ctx, user)
	if err != nil {
		p.failed(w, r, err)
		return
	}
	for _, ch := range characters {
		if pilotCanFetch(ch) {
			data.Pilots = append(data.Pilots, pilotOption{CharacterID: ch.CharacterID, Name: ch.Name})
		}
	}
	ownIDs, ownershipKnown := p.ownOrders(ctx, characters)
	if id > 0 {
		index := slices.IndexFunc(profiles, func(p db.MarketMaintenanceProfile) bool { return p.ID == id })
		if index < 0 {
			http.NotFound(w, r)
			return
		}
		data.Profile = &profileView{MarketMaintenanceProfile: profiles[index]}
		if err := p.loadProfile(ctx, data.Profile, data.Pilots, ownIDs, ownershipKnown); err != nil {
			p.failed(w, r, err)
			return
		}
		data.Profile.multibuyExports()
	} else {
		for _, profile := range profiles {
			view := profileView{MarketMaintenanceProfile: profile}
			if err := p.loadProfile(ctx, &view, data.Pilots, ownIDs, ownershipKnown); err != nil {
				p.failed(w, r, err)
				return
			}
			data.Profiles = append(data.Profiles, view.card())
		}
	}
	p.deps.Render(ctx, w, status, templateName, data)
}

func pilotCanFetch(ch db.Character) bool {
	return granted(ch, marketScope) && (ch.LinkState == "" || ch.LinkState == "ok")
}

func (p *page) loadProfile(ctx context.Context, data *profileView, pilots []pilotOption, ownIDs map[int64]bool, ownershipKnown bool) error {
	profile := data.MarketMaintenanceProfile
	targets, err := p.queries.ListMarketMaintenanceTargets(ctx, db.ListMarketMaintenanceTargetsParams{
		ID: profile.ID, UserID: profile.UserID,
	})
	if err != nil {
		return err
	}
	data.Location = fmt.Sprintf("#%d", profile.LocationID)
	data.Structure = module.IsStructureID(profile.LocationID)
	var structureBook db.MarketMaintenanceBook
	var systemID int64
	if data.Structure {
		if known, err := p.queries.GetStructureName(ctx, profile.LocationID); err == nil && known.Name != "" {
			data.Location = known.Name
		}
		validPilot := slices.ContainsFunc(pilots, func(ch pilotOption) bool {
			return ch.CharacterID == profile.CharacterID.Int64
		})
		if !validPilot {
			data.BookNote = "Select a linked character with structure market access."
		} else if len(targets) != 0 {
			structureBook, err = p.queries.GetMarketMaintenanceBook(ctx, db.GetMarketMaintenanceBookParams{
				UserID: profile.UserID, CharacterID: profile.CharacterID.Int64, MarketID: profile.LocationID,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			switch {
			case structureBook.FetchError == "access":
				data.BookNote = "The selected character cannot access this market. Check their structure access or choose another character."
			case !structureBook.FetchedAt.Valid && structureBook.FetchError != "":
				data.BookNote = "Market refresh failed. The worker will retry."
			case !structureBook.FetchedAt.Valid:
				data.BookNote = "Waiting for the first market refresh."
			default:
				systemID = structureBook.SystemID
				if structureBook.LocationName != "" {
					data.Location = structureBook.LocationName
				}
			}
		}
	} else {
		station, err := p.queries.GetSDEStation(ctx, profile.LocationID)
		if err == nil {
			systemID, data.Location = station.SystemID, station.Name
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if len(targets) == 0 {
		return nil
	}

	publicBooks := make(map[int64]db.MarketMaintenanceBook)
	if systemID > 0 {
		system, err := p.queries.GetSDESystem(ctx, systemID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if system.RegionID > 0 {
			types := make([]int64, len(targets))
			for i, target := range targets {
				types[i] = target.TypeID
			}
			books, err := p.queries.ListMarketMaintenancePublicBooks(ctx, db.ListMarketMaintenancePublicBooksParams{
				RegionID: system.RegionID, TypeIds: types,
			})
			if err != nil {
				return err
			}
			for _, book := range books {
				publicBooks[book.TypeID] = book
			}
		}
	}
	if !ownershipKnown {
		data.OrdersNote = "The order split and price status need recent personal order data from every linked pilot."
	}
	structureOrders := make(map[int64][]esi.MarketOrder)
	decodedStructure := decodeBook(structureBook)
	for _, order := range decodedStructure {
		structureOrders[order.TypeID] = append(structureOrders[order.TypeID], order)
	}
	for _, target := range targets {
		name := target.Name
		if name == "" {
			name = fmt.Sprintf("Type #%d", target.TypeID)
		}
		row := marketRow{
			TypeID: target.TypeID, TargetQty: target.TargetQty, Name: name, ItemKnown: target.Name != "",
			URL: fmt.Sprintf("/items/type/%d/", target.TypeID),
		}
		publicBook := publicBooks[target.TypeID]
		publicOrders := decodeBook(publicBook)
		locationBook, locationOrders := publicBook, publicOrders
		if data.Structure {
			locationBook, locationOrders = structureBook, structureOrders[target.TypeID]
			if decodedStructure != nil && locationOrders == nil {
				locationOrders = []esi.MarketOrder{}
			}
		}
		row.fill(profile.LocationID, systemID, locationBook, publicBook,
			locationOrders, publicOrders, ownIDs, ownershipKnown)
		data.Rows = append(data.Rows, row)
	}
	return nil
}

func (p *profileView) card() profileCard {
	card := profileCard{Name: p.Name, URL: profileURL(p.ID), Location: p.Location, Types: len(p.Rows)}
	var targetUnits, listedUnits, qty big.Int
	var short, beaten, pending int
	for _, row := range p.Rows {
		targetUnits.Add(&targetUnits, qty.SetInt64(row.TargetQty))
		listedUnits.Add(&listedUnits, qty.SetInt64(row.ListedQty))
		if row.Short {
			short++
		}
		if row.Beaten {
			beaten++
		}
		if row.MarketPending {
			pending++
		}
	}
	card.TargetUnits = formatQuantity(&targetUnits)
	if card.Types > 0 && pending == 0 {
		card.ListedUnits = formatQuantity(&listedUnits)
	}
	var attention []string
	if short > 0 {
		attention = append(attention, fmt.Sprintf("%d below target", short))
	}
	if beaten > 0 {
		attention = append(attention, fmt.Sprintf("%d undercut", beaten))
	}
	switch {
	case p.BookNote != "":
		attention = append(attention, p.BookNote)
	case pending > 0:
		attention = append(attention, fmt.Sprintf("%d with missing or stale market data", pending))
	case p.OrdersNote != "":
		attention = append(attention, "Waiting for personal order data")
	}
	card.NeedsAttention = len(attention) > 0
	card.Attention = strings.Join(attention, " · ")
	if card.Attention == "" {
		card.Attention = "No issues found"
		if card.Types == 0 {
			card.Attention = "No targets yet"
		}
	}
	return card
}

func formatQuantity(qty *big.Int) string {
	if qty.IsInt64() {
		return esi.FormatInt(qty.Int64())
	}
	return qty.String()
}

func decodeBook(book db.MarketMaintenanceBook) []esi.MarketOrder {
	if !book.FetchedAt.Valid {
		return nil
	}
	var orders []esi.MarketOrder
	if err := json.Unmarshal([]byte(book.Orders), &orders); err != nil {
		return nil
	}
	return orders
}

func (p *page) ownOrders(ctx context.Context, characters []db.Character) (map[int64]bool, bool) {
	ids := make(map[int64]bool)
	complete := len(characters) != 0
	for _, ch := range characters {
		snapshot, err := p.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: esi.SnapOrders})
		var orders esi.CharOrders
		if err != nil || !granted(ch, ordersScope) || (ch.LinkState != "" && ch.LinkState != "ok") ||
			time.Since(snapshot.FetchedAt) > time.Hour || json.Unmarshal([]byte(snapshot.Payload), &orders) != nil {
			complete = false
			continue
		}
		for _, order := range orders {
			if !order.IsBuyOrder {
				ids[order.OrderID] = true
			}
		}
	}
	return ids, complete
}

func (row *marketRow) fill(locationID, systemID int64, book, public db.MarketMaintenanceBook,
	locationOrders, publicOrders []esi.MarketOrder, ownIDs map[int64]bool, ownershipKnown bool) {
	row.Orders, row.Units, row.Shortfall, row.Price = "—", "—", "—", "—"
	if locationOrders == nil {
		row.MarketPending = true
		row.SnapshotTimestamp = "Waiting for market data"
		if book.FetchError != "" {
			row.SnapshotTimestamp = "Market data unavailable"
		}
		return
	}
	row.MarketKnown = true
	row.MarketAt = book.FetchedAt.Time.UTC()
	row.SnapshotTimestamp = row.MarketAt.Format("Jan 2, 15:04 UTC")
	stale := book.FetchError != "" || (book.CharacterID > 0 && time.Since(book.FetchedAt.Time) > bookStale) ||
		(book.CharacterID == 0 && time.Now().After(book.NextFetch))
	if stale {
		row.SnapshotTimestamp += " (stale)"
	}
	row.MarketPending = stale
	if public.FetchError != "" || !time.Now().Before(public.NextFetch) {
		publicOrders = nil
	}
	stock := Calculate(row.TypeID, locationID, systemID, row.TargetQty, locationOrders, publicOrders, ownIDs)
	totalOrders := stock.OurOrders + stock.OtherOrders
	row.SellOrderCount = totalOrders
	totalUnits := stock.Ours + stock.Others
	row.ListedQty = totalUnits
	row.Orders = esi.FormatInt(totalOrders)
	row.Units = esi.FormatInt(totalUnits) + " units"
	row.ShortfallQty = stock.Shortfall
	row.Shortfall = esi.FormatInt(row.ShortfallQty)
	row.Short = !stale && stock.Shortfall > 0
	if ownershipKnown && !stale || totalOrders == 0 {
		row.Orders += fmt.Sprintf(" (%s/%s)", esi.FormatInt(stock.OurOrders), esi.FormatInt(stock.OtherOrders))
		row.Units += fmt.Sprintf(" (%s/%s)", esi.FormatInt(stock.Ours), esi.FormatInt(stock.Others))
	}
	if totalOrders == 0 {
		row.Price = "No sell orders"
		return
	}
	row.LowestPrice = stock.Lowest
	row.Price = esi.FormatISK(row.LowestPrice) + " ISK"
	if stale || !ownershipKnown || stock.OurOrders == 0 {
		return
	}
	row.OwnPrice = esi.FormatISK(stock.OurLowest) + " ISK"
	row.Beaten = stock.Beaten != ""
	if row.Beaten {
		row.PriceStatus = "Beaten in " + stock.Beaten
	} else {
		row.PriceStatus = "Lowest here"
	}
}

func (p *page) failed(w http.ResponseWriter, r *http.Request, err error) {
	logging.Errorf("market maintenance: %v", err)
	http.Error(w, "Market Maintenance is temporarily unavailable.", http.StatusInternalServerError)
}

func (p *page) suggestStations(w http.ResponseWriter, r *http.Request) {
	var suggestions = []module.SuggestItem{}
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(term) >= 2 && len(term) <= 180 {
		stations, err := p.queries.SuggestMaintenanceStations(r.Context(), term)
		if err != nil {
			p.failed(w, r, err)
			return
		}
		for _, station := range stations {
			suggestions = append(suggestions, module.SuggestItem{ID: station.StationID, Name: station.Name})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(suggestions)
}

func (p *page) save(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	user := p.deps.UserID(ctx)
	id := positiveID(r.PostForm.Get("profile_id"))
	action := r.PostForm.Get("action")
	invalid := func(message string) { p.render(w, r, id, http.StatusBadRequest, message) }
	var profile db.MarketMaintenanceProfile
	if action != "create" {
		profiles, err := p.queries.ListMarketMaintenanceProfiles(ctx, user)
		if err != nil {
			p.failed(w, r, err)
			return
		}
		index := slices.IndexFunc(profiles, func(p db.MarketMaintenanceProfile) bool { return p.ID == id })
		if index < 0 {
			http.NotFound(w, r)
			return
		}
		profile = profiles[index]
	}
	var err error
	switch action {
	case "create", "update":
		name := strings.TrimSpace(r.PostForm.Get("name"))
		if name == "" || utf8.RuneCountInString(name) > 80 {
			invalid("Enter a profile name up to 80 characters.")
			return
		}
		locationID := profile.LocationID
		if action == "create" {
			locationID, err = p.resolveLocation(ctx, r.PostForm.Get("location"))
			if err != nil {
				p.failed(w, r, err)
				return
			}
			if locationID == 0 {
				invalid("Choose an NPC station or enter a player-owned structure ID.")
				return
			}
		}
		var character sql.NullInt64
		if module.IsStructureID(locationID) {
			ch, lookupErr := p.queries.GetCharacter(ctx, positiveID(r.PostForm.Get("character_id")))
			if lookupErr != nil && !errors.Is(lookupErr, pgx.ErrNoRows) {
				p.failed(w, r, lookupErr)
				return
			}
			if lookupErr != nil || ch.UserID != user || !pilotCanFetch(ch) {
				invalid("Choose one of your linked characters with the structure market permission.")
				return
			}
			character = sql.NullInt64{Int64: ch.CharacterID, Valid: true}
		}
		if action == "create" {
			created, createErr := p.queries.CreateMarketMaintenanceProfile(ctx, db.CreateMarketMaintenanceProfileParams{
				UserID: user, Name: name, LocationID: locationID, CharacterID: character,
			})
			if errors.Is(createErr, pgx.ErrNoRows) {
				invalid("Could not create the profile. Check the selected character and the limit of 20 profiles.")
				return
			}
			id, err = created, createErr
		} else {
			var changed int64
			changed, err = p.queries.UpdateMarketMaintenanceProfile(ctx, db.UpdateMarketMaintenanceProfileParams{
				ID: id, UserID: user, Name: name, CharacterID: character,
			})
			if err == nil && changed == 0 {
				http.NotFound(w, r)
				return
			}
		}
	case "delete":
		err = p.queries.DeleteMarketMaintenanceProfile(ctx, db.DeleteMarketMaintenanceProfileParams{ID: id, UserID: user})
		id = 0
	case "import":
		err = p.importMultibuy(ctx, id, user, r.PostForm.Get("multibuy"))
		var input importError
		if errors.As(err, &input) {
			invalid(input.Error())
			return
		}
	case "target":
		typeID := positiveID(r.PostForm.Get("type_id"))
		if typeID == 0 {
			typeID = positiveID(r.PostForm.Get("item"))
			if typeID == 0 && strings.TrimSpace(r.PostForm.Get("item")) != "" {
				for _, item := range p.deps.SuggestTypes(ctx, strings.TrimSpace(r.PostForm.Get("item")), "market", 12) {
					if strings.EqualFold(item.Name, strings.TrimSpace(r.PostForm.Get("item"))) {
						typeID = item.ID
						break
					}
				}
			}
		}
		qty, qtyErr := strconv.ParseInt(strings.TrimSpace(r.PostForm.Get("target_qty")), 10, 64)
		if typeID <= 0 || qtyErr != nil || qty < 0 {
			invalid("Choose an item and enter a whole, non-negative target quantity.")
			return
		}
		var changed int64
		err = p.editTargets(ctx, id, user, func(q *db.Queries) error {
			var saveErr error
			changed, saveErr = q.SaveMarketMaintenanceTarget(ctx, db.SaveMarketMaintenanceTargetParams{
				ProfileID: id, UserID: user, TypeID: typeID, TargetQty: qty,
			})
			return saveErr
		})
		if err == nil && changed == 0 {
			invalid("Could not save the target. Check the item and the limit of 100 items per profile.")
			return
		}
	case "remove":
		err = p.editTargets(ctx, id, user, func(q *db.Queries) error {
			return q.DeleteMarketMaintenanceTarget(ctx, db.DeleteMarketMaintenanceTargetParams{
				ProfileID: id, UserID: user, TypeID: positiveID(r.PostForm.Get("type_id")),
			})
		})
	default:
		http.Error(w, "Unknown profile action.", http.StatusBadRequest)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		p.failed(w, r, err)
		return
	}
	http.Redirect(w, r, profileURL(id), http.StatusSeeOther)
}

func (p *page) resolveLocation(ctx context.Context, raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if id := positiveID(raw); id > 0 {
		if module.IsStructureID(id) {
			return id, nil
		}
		station, err := p.queries.GetSDEStation(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return station.StationID, err
	}
	if len(raw) < 2 || len(raw) > 180 {
		return 0, nil
	}
	stations, err := p.queries.SuggestMaintenanceStations(ctx, raw)
	for _, station := range stations {
		if strings.EqualFold(raw, station.Name) {
			return station.StationID, nil
		}
	}
	return 0, err
}
