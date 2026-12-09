package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/logging"
)

const entityDirectoryMaxAge = 24 * time.Hour

type entityDirectoryEntry struct {
	ID     int64
	Name   string
	Ticker string
	OrgID  int64
	Kind   string // "pilot", "corporation", "alliance", "structure"
}

type entityDirectorySnapshot struct {
	entities map[int64]entityDirectoryEntry
}

type entityDirectoryState = memSnapshot[entityDirectorySnapshot]

func (app *Application) entityDirectorySnapshot() *entityDirectorySnapshot {
	if app.cfg.lowRAMMode {
		return nil
	}
	snap, due := app.entityDir.current(entityDirectoryMaxAge)
	if due {
		if _, searchDue := app.searchIdx.current(searchIndexMaxAge); searchDue {
			app.kickSearchAndDirectoryBuild()
		} else {
			app.kickEntityDirectoryBuild()
		}
	}
	return snap
}

func (app *Application) kickEntityDirectoryBuild() {
	if ctx, ok := app.snapshotBuildContext(); ok {
		app.entityDir.kick(ctx, "entity directory", app.buildEntityDirectory)
	}
}

// kickSearchAndDirectoryBuild builds both the search index and the
// entity directory in one background pass so the pilot, corporation
// and alliance tables are read and decoded once at startup (and when
// both expire together) instead of twice.
func (app *Application) kickSearchAndDirectoryBuild() {
	ctx, ok := app.snapshotBuildContext()
	if !ok {
		return
	}
	app.searchIdx.mu.Lock()
	if app.searchIdx.building {
		app.searchIdx.mu.Unlock()
		app.kickEntityDirectoryBuild()
		return
	}
	app.searchIdx.building = true
	app.searchIdx.mu.Unlock()

	app.entityDir.mu.Lock()
	if app.entityDir.building {
		app.entityDir.mu.Unlock()
		go func() {
			defer func() {
				app.searchIdx.mu.Lock()
				app.searchIdx.building = false
				app.searchIdx.mu.Unlock()
			}()
			if err := app.buildSearchIndex(ctx); err != nil {
				logging.Warnf("search index: build: %v", err)
			}
		}()
		return
	}
	app.entityDir.building = true
	app.entityDir.mu.Unlock()

	go func() {
		defer func() {
			app.searchIdx.mu.Lock()
			app.searchIdx.building = false
			app.searchIdx.mu.Unlock()
			app.entityDir.mu.Lock()
			app.entityDir.building = false
			app.entityDir.mu.Unlock()
		}()
		if err := app.buildSearchAndEntityDirectory(ctx); err != nil {
			logging.Warnf("search index and entity directory: build: %v", err)
		}
	}()
}

// buildSearchAndEntityDirectory reads the SDE search tables, entity
// records and resolved structure names once in one read-only
// transaction and installs both snapshots from the same rows.
func (app *Application) buildSearchAndEntityDirectory(ctx context.Context) error {
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, set := range []string{"SET LOCAL statement_timeout = '60s'", setLocalSortMem} {
		if _, err := tx.Exec(ctx, set); err != nil {
			return err
		}
	}
	q := app.queries.WithTx(tx)
	typeRows, err := q.ListSearchIndexTypes(ctx)
	if err != nil {
		return err
	}
	systemRows, err := q.ListSearchIndexSystems(ctx)
	if err != nil {
		return err
	}
	regionRows, err := q.ListSearchIndexRegions(ctx)
	if err != nil {
		return err
	}
	pilotRows, err := q.ListSearchIndexPilotRecords(ctx)
	if err != nil {
		return err
	}
	corpRows, err := q.ListSearchIndexCorporationRecords(ctx)
	if err != nil {
		return err
	}
	allianceRows, err := q.ListSearchIndexAllianceRecords(ctx)
	if err != nil {
		return err
	}
	structRows, err := q.ListResolvedStructureNames(ctx)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	searchSnap := &searchSnapshot{
		corps:     make(map[int64]searchIndexOrg, len(corpRows)),
		alliances: make(map[int64]searchIndexOrg, len(allianceRows)),
		pilots:    make(map[int64]searchIndexPilot, len(pilotRows)),
	}
	for _, row := range typeRows {
		searchSnap.types = append(searchSnap.types, searchIndexType{
			id: row.TypeID, name: row.Name, lower: strings.ToLower(row.Name),
			group: row.GroupName, category: row.CategoryName, categoryID: row.CategoryID,
			market: row.MarketGroupID > 0, blueprint: row.HasBlueprint, skill: row.HasSkillMeta,
		})
	}
	for _, row := range systemRows {
		searchSnap.systems = append(searchSnap.systems, searchIndexSystem{
			id: row.SystemID, name: row.Name, lower: strings.ToLower(row.Name),
			regionID: row.RegionID, regionName: row.RegionName, security: row.Security,
		})
	}
	for _, row := range regionRows {
		searchSnap.regions = append(searchSnap.regions, searchIndexRegion{id: row.RegionID, name: row.Name, lower: strings.ToLower(row.Name)})
	}
	searchSnap.vocab = buildSearchVocab(searchSnap)

	dirSnap := &entityDirectorySnapshot{
		entities: make(map[int64]entityDirectoryEntry, len(pilotRows)+len(corpRows)+len(allianceRows)+len(structRows)),
	}
	for _, row := range pilotRows {
		if name, corpName, ok := searchPilotEntry(row.Payload); ok {
			searchSnap.pilots[row.CharacterID] = searchIndexPilot{name: name, lower: strings.ToLower(name), corpName: corpName}
			dirSnap.entities[row.CharacterID] = entityDirectoryEntry{
				ID:   row.CharacterID,
				Name: name,
				Kind: "pilot",
			}
		}
	}
	for _, row := range corpRows {
		if name, ticker, ok := searchCorpEntry(row.Payload); ok {
			searchSnap.corps[row.CorporationID] = searchIndexOrg{name: name, lower: strings.ToLower(name), ticker: ticker}
			if name != "" {
				dirSnap.entities[row.CorporationID] = entityDirectoryEntry{
					ID:     row.CorporationID,
					Name:   name,
					Ticker: ticker,
					Kind:   "corporation",
				}
			}
		}
	}
	for _, row := range allianceRows {
		if name, ticker, ok := searchAllianceEntry(row.Payload); ok {
			searchSnap.alliances[row.AllianceID] = searchIndexOrg{name: name, lower: strings.ToLower(name), ticker: ticker}
			if name != "" {
				dirSnap.entities[row.AllianceID] = entityDirectoryEntry{
					ID:     row.AllianceID,
					Name:   name,
					Ticker: ticker,
					Kind:   "alliance",
				}
			}
		}
	}
	for _, row := range structRows {
		if row.Name != "" {
			dirSnap.entities[row.StructureID] = entityDirectoryEntry{
				ID:   row.StructureID,
				Name: row.Name,
				Kind: "structure",
			}
		}
	}

	app.installSearchIndex(searchSnap)
	app.entityDir.swap(dirSnap)
	return nil
}

func (app *Application) buildEntityDirectory(ctx context.Context) error {
	// The cold-start load reads the whole pilot, corporation,
	// alliance and structure name sets in one consistent snapshot;
	// it gets its own ceiling so the tight server-wide timeout
	// never cuts it short.
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("entity directory: %w", err)
	}
	defer tx.Rollback(ctx)
	for _, set := range []string{"SET LOCAL statement_timeout = '60s'", setLocalSortMem} {
		if _, err := tx.Exec(ctx, set); err != nil {
			return fmt.Errorf("entity directory: %w", err)
		}
	}
	q := app.queries.WithTx(tx)
	pilotRows, err := q.ListSearchIndexPilotRecords(ctx)
	if err != nil {
		return fmt.Errorf("entity directory: pilots: %w", err)
	}
	corpRows, err := q.ListSearchIndexCorporationRecords(ctx)
	if err != nil {
		return fmt.Errorf("entity directory: corps: %w", err)
	}
	allianceRows, err := q.ListSearchIndexAllianceRecords(ctx)
	if err != nil {
		return fmt.Errorf("entity directory: alliances: %w", err)
	}
	structRows, err := q.ListResolvedStructureNames(ctx)
	if err != nil {
		return fmt.Errorf("entity directory: structures: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("entity directory: %w", err)
	}

	snap := &entityDirectorySnapshot{
		entities: make(map[int64]entityDirectoryEntry, len(pilotRows)+len(corpRows)+len(allianceRows)+len(structRows)),
	}

	for _, row := range pilotRows {
		if name, _, ok := searchPilotEntry(row.Payload); ok && name != "" {
			snap.entities[row.CharacterID] = entityDirectoryEntry{
				ID:   row.CharacterID,
				Name: name,
				Kind: "pilot",
			}
		}
	}
	for _, row := range corpRows {
		if name, ticker, ok := searchCorpEntry(row.Payload); ok && name != "" {
			snap.entities[row.CorporationID] = entityDirectoryEntry{
				ID:     row.CorporationID,
				Name:   name,
				Ticker: ticker,
				Kind:   "corporation",
			}
		}
	}
	for _, row := range allianceRows {
		if name, ticker, ok := searchAllianceEntry(row.Payload); ok && name != "" {
			snap.entities[row.AllianceID] = entityDirectoryEntry{
				ID:     row.AllianceID,
				Name:   name,
				Ticker: ticker,
				Kind:   "alliance",
			}
		}
	}
	for _, row := range structRows {
		if row.Name != "" {
			snap.entities[row.StructureID] = entityDirectoryEntry{
				ID:   row.StructureID,
				Name: row.Name,
				Kind: "structure",
			}
		}
	}

	app.entityDir.swap(snap)
	return nil
}

func (app *Application) noteEntity(id int64, entry entityDirectoryEntry, drop bool) {
	if app.cfg.lowRAMMode {
		return
	}
	s := &app.entityDir
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snap == nil {
		return
	}
	if drop {
		delete(s.snap.entities, id)
	} else {
		s.snap.entities[id] = entry
	}
}

func (app *Application) entityLookup(id int64) (entityDirectoryEntry, bool) {
	snap := app.entityDirectorySnapshot()
	if snap == nil {
		return entityDirectoryEntry{}, false
	}
	e, ok := snap.entities[id]
	return e, ok
}

func (app *Application) pilotName(id int64) (string, bool) {
	if e, ok := app.entityLookup(id); ok && e.Kind == "pilot" && e.Name != "" {
		return e.Name, true
	}
	return "", false
}

func (app *Application) corpName(id int64) (string, bool) {
	if e, ok := app.entityLookup(id); ok && e.Kind == "corporation" && e.Name != "" {
		return e.Name, true
	}
	return "", false
}

func (app *Application) allianceName(id int64) (string, bool) {
	if e, ok := app.entityLookup(id); ok && e.Kind == "alliance" && e.Name != "" {
		return e.Name, true
	}
	return "", false
}
