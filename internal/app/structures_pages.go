package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Player structure page (/structure/): where every resolved structure
// name links to. There is no public ESI record for a structure, so the
// page renders what this instance knows: the resolved name
// (structure_names, via the tiered resolution in structures.go) and the
// context the instance has recorded (structure_context: owning
// corporation, solar system, type, reported by corporation structure
// snapshots and by successful per-structure lookups alike). A first
// visit notes the want and shows a loading state that fills itself in
// once the worker lands the name. A structure nobody can name stays
// pending, and a settled 'missing' answer says the name is not
// available. Renders read stored rows only.
// ---------------------------------------------------------------------------

// structurePageView is the /structure/ page body.
type structurePageView struct {
	StructureID     int64
	State           string // "loading" | "missing" | "ready"
	Name            string // resolved name, "" until resolution lands
	IconURL         string // structure type render, "" when the type is unknown
	IconFallback    string // type icon fallback
	TypeID          int64
	TypeName        string
	StructuresURL   string // /industry/structures/ for ECs and refineries
	OwnerCorpID     int64
	OwnerCorpName   string
	SystemID        int64
	SystemName      string
	Security        float64
	SecurityBand    string
	HasSecurity     bool
	ConstellationID int64
	Constellation   string
	RegionID        int64
	Region          string
	Market          *stationMarketView
	CostIndices     []systemCostIndexRow
	CostIndicesAge  string
	SystemActivity  *placeActivityView
	HasContext      bool // any of type/owner/system known
}

// handleStructurePage renders one player structure's local record.
func (app *Application) handleStructurePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored rows only

	id, err := strconv.ParseInt(r.URL.Query().Get("structure"), 10, 64)
	if err != nil || !isStructureID(id) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	data.Structure = app.loadStructureView(ctx, id)
	if data.Structure != nil && data.Structure.State == "loading" {
		app.notePageWant(ctx, pageWantStructure, id, 0)
	}
	app.render(ctx, w, http.StatusOK, "structure.html", data)
}

// handleStructureFragment re-renders just the structure record
// body from the local stores.
func (app *Application) handleStructureFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.URL.Query().Get("structure"), 10, 64)
	if err != nil || !isStructureID(id) {
		http.Error(w, "bad structure fragment request", http.StatusBadRequest)
		return
	}
	app.renderFragment(w, "structure.html", "structure-body", app.loadStructureView(ctx, id))
}

// loadStructureView builds the render model for a structure's
// record from the local stores, noting the resolution want so the
// worker fills the name in. Cache-only; shared by the page and
// its live-region fragment.
func (app *Application) loadStructureView(ctx context.Context, id int64) *structurePageView {
	view := &structurePageView{StructureID: id, State: "loading"}

	// Join the durable resolution queue (idempotent): viewing the
	// page is the strongest signal someone wants this name.
	app.noteStructureIDs(ctx, id)

	if name := app.resolvedStructureTitle(ctx, id); name != "" {
		view.State = "ready"
		view.Name = name
	} else if row, err := app.queries.GetStructureName(ctx, id); err == nil && row.State == esi.StructureMissing {
		// Every candidate character answered no: the name isn't
		// available to this instance (private, or gone). Context,
		// when a snapshot reported any, still renders below.
		view.State = "missing"
	}

	if sc, err := app.queries.GetStructureContext(ctx, id); err == nil {
		view.TypeID = sc.TypeID
		view.OwnerCorpID = sc.OwnerCorporationID
		view.SystemID = sc.SystemID
	} else if !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("structure page: read context for %d: %v", id, err)
	}
	if view.TypeID > 0 {
		view.TypeName = app.typeNameOrID(ctx, view.TypeID)
		view.IconURL = fmt.Sprintf("https://images.evetech.net/types/%d/render?size=128", view.TypeID)
		view.IconFallback = fmt.Sprintf("https://images.evetech.net/types/%d/icon?size=64", view.TypeID)
		view.StructuresURL = structureManageURL(view.TypeID)
	}
	if view.OwnerCorpID > 0 {
		view.OwnerCorpName = app.corpDisplayName(ctx, view.OwnerCorpID)
	}
	if view.SystemID > 0 {
		if sys, err := app.queries.GetSDESystemDetail(ctx, view.SystemID); err == nil {
			view.SystemName = sys.Name
			view.Security = sys.Security
			view.SecurityBand = securityBandLabel(sys.RegionID, sys.Security)
			view.HasSecurity = true
			view.ConstellationID = sys.ConstellationID
			view.RegionID = sys.RegionID
			if sys.ConstellationID > 0 {
				if c, cerr := app.queries.GetSDEConstellation(ctx, sys.ConstellationID); cerr == nil {
					view.Constellation = c.Name
				}
			}
			if region, rerr := app.queries.GetSDERegion(ctx, sys.RegionID); rerr == nil {
				view.Region = region.Name
			}
			if lb, lerr := app.queries.GetMarketStationLeaderboardByLocation(ctx, db.GetMarketStationLeaderboardByLocationParams{
				RegionID: sys.RegionID, LocationID: id,
			}); lerr == nil && lb.OpenOrders > 0 {
				view.Market = stationMarketViewOf(lb, time.Now().UTC())
			} else if lerr != nil && !errors.Is(lerr, pgx.ErrNoRows) {
				logging.Errorf("structure page: market leaderboard %d: %v", id, lerr)
			}
			view.CostIndices, view.CostIndicesAge = app.loadSystemCostIndices(ctx, view.SystemID)
			if stats, aerr := app.queries.GetSystemActivityStats(ctx, view.SystemID); aerr == nil {
				view.SystemActivity = placeActivityViewOf(
					stats.ShipKills1h, stats.PodKills1h, stats.NpcKills1h, stats.Jumps1h,
					stats.ShipKills24h, stats.PodKills24h, stats.NpcKills24h, stats.Jumps24h,
					stats.ShipKillsDay, stats.PodKillsDay, stats.NpcKillsDay, stats.JumpsDay,
					stats.HoursCovered)
			} else if !errors.Is(aerr, pgx.ErrNoRows) {
				logging.Errorf("structure page: system activity %d: %v", view.SystemID, aerr)
			}
		}
	}
	view.HasContext = view.TypeID > 0 || view.OwnerCorpID > 0 || view.SystemID > 0
	return view
}
