package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// sdeTopologyMaxAge is the backstop rebuild age for the SDE universe
// topology held in RAM. SDE data is static between imports; invalidation
// (importSDE) triggers a reload when a new SDE is imported.
const sdeTopologyMaxAge = 24 * time.Hour

type sdeSystemEntry struct {
	ID         int64
	Name       string
	RegionID   int64
	RegionName string
	Security   float64
	SecText    string
	SecTier    int
}

type sdeTopologySnapshot struct {
	systems      map[int64]sdeSystemEntry
	bySysName    map[string]sdeSystemEntry
	regions      map[int64]string
	types        map[int64]db.SdeType
	groups       map[int64]db.SdeGroup
	marketGroups map[int64]db.SdeMarketGroup
	stations     map[int64]db.SdeStation
}

type sdeTopologyState = memSnapshot[sdeTopologySnapshot]

func (app *Application) sdeTopologySnapshot() *sdeTopologySnapshot {
	if app.cfg.lowRAMMode {
		return nil
	}
	snap, due := app.sdeTopology.current(sdeTopologyMaxAge)
	if due {
		app.kickSDETopologyBuild()
	}
	return snap
}

func (app *Application) kickSDETopologyBuild() {
	if ctx, ok := app.snapshotBuildContext(); ok {
		app.sdeTopology.kick(ctx, "sde topology", app.buildSDETopology)
	}
}

func (app *Application) invalidateSDETopology() {
	app.invalidateRxWidgetSDE()
	app.sdeTopology.markStale()
	app.kickSDETopologyBuild()
}

func (app *Application) buildSDETopology(ctx context.Context) error {
	sysRows, err := app.queries.ListSearchIndexSystems(ctx)
	if err != nil {
		return fmt.Errorf("sde topology: systems: %w", err)
	}
	regRows, err := app.queries.ListSearchIndexRegions(ctx)
	if err != nil {
		return fmt.Errorf("sde topology: regions: %w", err)
	}
	typeRows, err := app.queries.ListSDETopologyTypes(ctx)
	if err != nil {
		return fmt.Errorf("sde topology: types: %w", err)
	}
	groupRows, err := app.queries.ListSDETopologyGroups(ctx)
	if err != nil {
		return fmt.Errorf("sde topology: groups: %w", err)
	}
	mgRows, err := app.queries.ListSDETopologyMarketGroups(ctx)
	if err != nil {
		return fmt.Errorf("sde topology: market groups: %w", err)
	}
	stationRows, err := app.queries.ListSDETopologyStations(ctx)
	if err != nil {
		return fmt.Errorf("sde topology: stations: %w", err)
	}

	snap := &sdeTopologySnapshot{
		systems:      make(map[int64]sdeSystemEntry, len(sysRows)),
		bySysName:    make(map[string]sdeSystemEntry, len(sysRows)),
		regions:      make(map[int64]string, len(regRows)),
		types:        make(map[int64]db.SdeType, len(typeRows)),
		groups:       make(map[int64]db.SdeGroup, len(groupRows)),
		marketGroups: make(map[int64]db.SdeMarketGroup, len(mgRows)),
		stations:     make(map[int64]db.SdeStation, len(stationRows)),
	}

	for _, r := range regRows {
		snap.regions[r.RegionID] = r.Name
	}

	for _, s := range sysRows {
		secText, secTier := secRound(s.Security)
		entry := sdeSystemEntry{
			ID:         s.SystemID,
			Name:       s.Name,
			RegionID:   s.RegionID,
			RegionName: s.RegionName,
			Security:   s.Security,
			SecText:    secText,
			SecTier:    secTier,
		}
		snap.systems[s.SystemID] = entry
		snap.bySysName[strings.ToLower(s.Name)] = entry
	}

	for _, t := range typeRows {
		snap.types[t.TypeID] = t
	}
	for _, g := range groupRows {
		snap.groups[g.GroupID] = g
	}
	for _, mg := range mgRows {
		snap.marketGroups[mg.MarketGroupID] = mg
	}
	for _, st := range stationRows {
		snap.stations[st.StationID] = st
	}

	app.sdeTopology.swap(snap)
	return nil
}

func (app *Application) sdeSystem(id int64) (sdeSystemEntry, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return sdeSystemEntry{}, false
	}
	entry, ok := snap.systems[id]
	return entry, ok
}

func (app *Application) sdeSystemByName(name string) (sdeSystemEntry, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return sdeSystemEntry{}, false
	}
	entry, ok := snap.bySysName[strings.ToLower(name)]
	return entry, ok
}

func (app *Application) sdeRegion(id int64) (string, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return "", false
	}
	name, ok := snap.regions[id]
	return name, ok
}

func (app *Application) sdeType(id int64) (db.SdeType, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return db.SdeType{}, false
	}
	t, ok := snap.types[id]
	return t, ok
}

func (app *Application) sdeTypeName(id int64) (string, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return "", false
	}
	t, ok := snap.types[id]
	return t.Name, ok
}

func (app *Application) sdeGroup(id int64) (db.SdeGroup, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return db.SdeGroup{}, false
	}
	g, ok := snap.groups[id]
	return g, ok
}

func (app *Application) sdeMarketGroup(id int64) (db.SdeMarketGroup, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return db.SdeMarketGroup{}, false
	}
	g, ok := snap.marketGroups[id]
	return g, ok
}

func (app *Application) sdeStation(id int64) (db.SdeStation, bool) {
	snap := app.sdeTopologySnapshot()
	if snap == nil {
		return db.SdeStation{}, false
	}
	s, ok := snap.stations[id]
	return s, ok
}
