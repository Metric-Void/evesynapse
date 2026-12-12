package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const corpAssetSettingsPath = "/corporations/asset-settings/"

var corpAssetDivisionKeys = []string{"1", "2", "3", "4", "5", "6", "7", "projects", "delivery"}

type corpAssetSettingChoice struct {
	Key, Name string
	Checked   bool
}

type corpAssetSettingCell struct {
	Key      string
	Checked  bool
	Raw      bool
	Disabled bool
}

type corpAssetSettingLocation struct {
	ID    int64
	Name  string
	All   bool
	Cells []corpAssetSettingCell
}

type corpAssetSettingsView struct {
	ID, Revision int64
	Name         string
	CorpOptions  []corpOption
	Enabled      bool
	Wallets      []corpAssetSettingChoice
	Divisions    []corpAssetSettingChoice
	Locations    []corpAssetSettingLocation
	AssetsReady  bool
}

// corpAssetSettingsPlaces combines known asset roots with previously saved
// locations, so a temporarily empty hangar never loses its choices.
func (app *Application) corpAssetSettingsPlaces(ctx context.Context, userID, corpID int64, settings corpAssetSettings) (map[int64]string, bool, error) {
	places := make(map[int64]string)
	for loc := range settings.AllLocations {
		places[loc] = ""
	}
	for loc := range settings.Cells {
		places[loc] = ""
	}
	snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, corpID, esi.SnapCorpAssets)
	if err != nil {
		return places, false, err
	}
	if ok {
		var items []esi.Asset
		if err := json.Unmarshal(snap.Payload, &items); err != nil {
			return places, false, err
		}
		for _, place := range corpAssetPlaces(items) {
			places[place.LocationID] = ""
		}
		// Empty office records still represent an actual physical location.
		for _, item := range items {
			if corpAssetOffice(item) && item.LocationID > 0 &&
				(item.LocationType == "station" || item.LocationType == "structure" ||
					(item.LocationType == "item" && (item.LocationID >= 60_000_000 && item.LocationID < 70_000_000 || isStructureID(item.LocationID)))) {
				places[item.LocationID] = ""
			}
		}
	}
	for id := range places {
		places[id] = app.corpLocationTitle(ctx, id, nil)
	}
	return places, ok, nil
}

func (app *Application) handleCorpAssetSettings(w http.ResponseWriter, r *http.Request) {
	ctx, userID := r.Context(), app.userID(r.Context())
	data := app.page(ctx)
	view := &corpAssetSettingsView{}
	data.CorpAssetSettings = view
	corp, options := app.pickCorporation(ctx, r, app.playerCorps(ctx, userID))
	if raw := r.URL.Query().Get("corporation"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id != corp {
			http.Error(w, "Corporation is not available", http.StatusForbidden)
			return
		}
	}
	if corp == 0 {
		app.render(ctx, w, http.StatusOK, "corp_asset_settings.html", data)
		return
	}
	settings, revision, err := app.loadCorpAssetSettings(ctx, userID, corp)
	if err != nil {
		logging.Errorf("corp asset settings: load: %v", err)
		http.Error(w, "Could not load asset settings", http.StatusInternalServerError)
		return
	}
	places, ready, err := app.corpAssetSettingsPlaces(ctx, userID, corp, settings)
	if err != nil {
		logging.Errorf("corp asset settings: locations: %v", err)
		http.Error(w, "Could not load asset locations", http.StatusInternalServerError)
		return
	}
	view.ID, view.Name, view.CorpOptions = corp, app.corpDisplayName(ctx, corp), options
	view.Enabled, view.Revision, view.AssetsReady = settings.Enabled, revision, ready
	var divisions esi.CorpDivisions
	if snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, corp, esi.SnapCorpDivisions); err == nil && ok {
		_ = json.Unmarshal(snap.Payload, &divisions)
	}
	for i := int64(1); i <= walletDivisionCount; i++ {
		name := fmt.Sprintf("Wallet %d", i)
		for _, d := range divisions.Wallet {
			if d.Division == i && strings.TrimSpace(d.Name) != "" {
				name += " — " + d.Name
			}
		}
		view.Wallets = append(view.Wallets, corpAssetSettingChoice{Key: strconv.FormatInt(i, 10), Name: name, Checked: settings.Wallets[i]})
	}
	for _, key := range corpAssetDivisionKeys {
		flag := "CorpSAG" + key
		if key == "projects" {
			flag = "CorporationGoalDeliveries"
		} else if key == "delivery" {
			flag = "CorpDeliveries"
		}
		_, name := corpAssetDivision(flag, divisions.Hangar)
		view.Divisions = append(view.Divisions, corpAssetSettingChoice{Key: key, Name: name, Checked: settings.AllDivisions[key]})
	}
	for id, name := range places {
		row := corpAssetSettingLocation{ID: id, Name: name, All: settings.AllLocations[id]}
		for _, key := range corpAssetDivisionKeys {
			raw := settings.Cells[id][key]
			disabled := row.All || settings.AllDivisions[key]
			row.Cells = append(row.Cells, corpAssetSettingCell{
				Key: key, Raw: raw, Checked: raw || disabled, Disabled: disabled,
			})
		}
		view.Locations = append(view.Locations, row)
	}
	sort.Slice(view.Locations, func(i, j int) bool {
		if view.Locations[i].Name == view.Locations[j].Name {
			return view.Locations[i].ID < view.Locations[j].ID
		}
		return view.Locations[i].Name < view.Locations[j].Name
	})
	app.render(ctx, w, http.StatusOK, "corp_asset_settings.html", data)
}

func (app *Application) handleCorpAssetSettingsSave(w http.ResponseWriter, r *http.Request) {
	ctx, userID := r.Context(), app.userID(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	corp, err := strconv.ParseInt(r.Form.Get("corporation"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid corporation", http.StatusBadRequest)
		return
	}
	eligible := false
	for _, id := range app.playerCorps(ctx, userID) {
		eligible = eligible || id == corp
	}
	if !eligible {
		http.Error(w, "Corporation is not available", http.StatusForbidden)
		return
	}
	revision, err := strconv.ParseInt(r.Form.Get("revision"), 10, 64)
	if err != nil || revision < 0 {
		http.Error(w, "Invalid revision", http.StatusBadRequest)
		return
	}
	old, oldRevision, err := app.loadCorpAssetSettings(ctx, userID, corp)
	if err != nil {
		http.Error(w, "Could not load asset settings", http.StatusInternalServerError)
		return
	}
	if revision != oldRevision {
		http.Error(w, "Settings changed in another tab; reload before saving", http.StatusConflict)
		return
	}
	places, _, err := app.corpAssetSettingsPlaces(ctx, userID, corp, old)
	if err != nil {
		http.Error(w, "Could not load asset locations", http.StatusInternalServerError)
		return
	}
	next := corpAssetSettings{
		Enabled: r.Form.Has("enabled"), Wallets: map[int64]bool{}, AllDivisions: map[string]bool{},
		AllLocations: map[int64]bool{}, Cells: map[int64]map[string]bool{},
	}
	for _, raw := range r.Form["wallet"] {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 || n > walletDivisionCount {
			http.Error(w, "Invalid wallet", http.StatusBadRequest)
			return
		}
		next.Wallets[n] = true
	}
	for _, key := range r.Form["all_division"] {
		if !validCorpAssetDivision(key) {
			http.Error(w, "Invalid division", http.StatusBadRequest)
			return
		}
		next.AllDivisions[key] = true
	}
	for _, raw := range r.Form["all_location"] {
		id, err := strconv.ParseInt(raw, 10, 64)
		if _, ok := places[id]; err != nil || !ok || id <= 0 {
			http.Error(w, "Invalid location", http.StatusBadRequest)
			return
		}
		next.AllLocations[id] = true
	}
	for _, raw := range r.Form["cell"] {
		loc, key, found := strings.Cut(raw, ":")
		id, err := strconv.ParseInt(loc, 10, 64)
		if _, ok := places[id]; !found || err != nil || !ok || id <= 0 || !validCorpAssetDivision(key) {
			http.Error(w, "Invalid hangar", http.StatusBadRequest)
			return
		}
		if next.Cells[id] == nil {
			next.Cells[id] = map[string]bool{}
		}
		next.Cells[id][key] = true
	}
	if _, err := app.saveCorpAssetSettings(ctx, userID, corp, revision, next); err != nil {
		logging.Errorf("corp asset settings: save: %v", err)
		http.Error(w, "Settings changed or could not be saved; reload and try again", http.StatusConflict)
		return
	}
	app.flashBack(w, r, corpAddress(corpAssetSettingsPath, corp))("Saved.")
}
