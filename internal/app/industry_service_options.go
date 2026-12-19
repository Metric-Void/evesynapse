package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/reactionplan"
)

// handleIndustryServiceOptions returns the service assumption choices for a
// new facility hull in a system's security band. A blank or unresolved system
// falls back to the conservative high-security band.
func (app *Application) handleIndustryServiceOptions(w http.ResponseWriter, r *http.Request) {
	hull, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("hull")), 10, 64)
	if err != nil || !(industryfac.IsComplex(hull) || industryfac.IsRefinery(hull)) {
		http.Error(w, "Invalid or unsupported hull.", http.StatusBadRequest)
		return
	}
	band := "high"
	if sysText := strings.TrimSpace(r.URL.Query().Get("system")); sysText != "" {
		if sysID, security, ok := app.industryFormSystem(r.Context(), sysText); ok {
			band = string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(sysID)))
		}
	}
	choices, serviceErr := app.industryServiceChoicesFor(r.Context(), hull, band)
	if serviceErr {
		http.Error(w, "Service options unavailable.", http.StatusInternalServerError)
		return
	}
	if choices == nil {
		choices = []industryServiceChoice{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(choices)
}
