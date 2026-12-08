package app

// ---------------------------------------------------------------------------
// Pilot activity profiles (schema 088): what the public kill record
// says about a pilot, kept as stored aggregates (the ships they fly
// and lose, the systems they are active in, the hours, the usual
// hull, the gang size) and read by the pilot page's activity
// section (pilot_intel.go). Pages read these rows only, never the
// raw kills.
//
// A pilot first met in an intel reading (a channel report, a scan)
// is backfilled once from zKillboard's history API: up to ten
// pages of their most recent kills and losses, folded kill by kill
// into the aggregates. The walk's reach is unbounded; a kill it
// brings in already past the retention cutoff is stored by the
// ingest in its post-prune shape (summary row and priced lines,
// no attackers, no killmail), so depth costs the light shape,
// not the detail. Each history kill is also ingested into
// the kills store, public, so the pilot's board feed and killmail
// lists show every participation, not only losses and final
// blows. After that the live kill stream
// (killfeed.go) keeps the profile current, folding in each new
// kill the pilot loses or lands the final blow on. One marker per
// (kill, pilot) already folded in, written in the same transaction
// as the fold, keeps the two writers from ever counting the same
// kill twice.
//
// The backfill runs on one bounded worker: a fixed-size queue,
// drop-and-log when full (the offer is made again on the pilot's
// next reading), requests spaced out at the API's etiquette, and
// a descriptive user agent. A pilot whose backfill fails is left
// unmarked, so a later reading offers them again and the markers
// keep the retry honest.
//
// One exception to the once-only rule: a profile backfilled
// before kill involvement became permanent (schema 127) holds
// aggregates whose underlying involvement was pruned before it
// was kept, so its board figures understate the pilot. Such a
// profile is offered one restoration walk, through the same
// gate and queue; the walk's fresh stamp closes the exception
// behind it. The restoration walk ingests (restoring the
// involvement) but does not fold: the aggregates already count
// those kills from the original walk, and the fold's markers
// are pruned on the same retention line as the detail, so a
// second fold would count the old kills twice.
// ---------------------------------------------------------------------------

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/intelanalyze"
	"evesynapse/internal/logging"

	// goccyjson decodes the zKill history pages and the killmails
	// folded into pilot activity: faster than encoding/json with
	// identical results (TestAppDecoderParity in
	// decode_parity_test.go). The standard library stays for the
	// RawMessage plumbing and the history error probe.
	goccyjson "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
)

const (
	// The backfill queue's depth: readings offer pilots faster
	// than one worker at the API's pace can ever take them, and a
	// dropped offer costs nothing (the next reading repeats it).
	pilotBackfillQueueSize = 256
	// A backfill reads at most this many pages of a pilot's
	// history: 200 kills and losses a page, newest first, so the
	// profile covers the pilot's recent years and the pass stays
	// bounded however long the record runs.
	pilotBackfillMaxPages = 10
	pilotBackfillPageSize = 200 // the API's page size, per its docs
	// The pace between history requests: the API asks clients to
	// space repeated requests out; one a second is that, with
	// margin.
	pilotBackfillPace = 1100 * time.Millisecond
	// How many pre-permanence profiles one restoration offer
	// pass queues: the backfill worker walks them one at a
	// time at the API's pace, so a pass stays a slow feed,
	// never a flood.
	pilotRestorationBatch = 25
)

const pilotBackfillUserAgent = "EveSynapse pilot activity (contact: the site operator; self-hosted EVE Online companion)"

// notePilotsEncountered offers pilots met in a reading (a channel
// report, a scan) to the backfill worker. It never blocks the
// reading: a full queue drops the offer and logs it, and the
// pilot's next reading offers them again.
func (app *Application) notePilotsEncountered(ids []int64) {
	if !app.cfg.PilotBackfillEnabled() || len(ids) == 0 {
		return
	}
	ids = slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return !plausibleCharacterID(id) })
	if len(ids) == 0 {
		return
	}
	app.pilotBackfill.offer(ids, func(id int64) {
		logging.Warnf("pilot activity: backfill queue full; pilot %d waits for a later reading", id)
	})
}

// noteAnalysisPilots offers the pilots an intel analysis resolved
// to the backfill worker.
func (app *Application) noteAnalysisPilots(a intelanalyze.Analysis) {
	if len(a.Pilots) == 0 {
		return
	}
	ids := make([]int64, 0, len(a.Pilots))
	for _, p := range a.Pilots {
		ids = append(ids, p.ID)
	}
	app.notePilotsEncountered(ids)
}

// runPilotBackfill is the backfill worker: one pilot at a time,
// at the API's pace, until ctx ends.
func (app *Application) runPilotBackfill(ctx context.Context) {
	if !app.cfg.PilotBackfillEnabled() {
		logging.Infof("pilot activity: backfill off (PILOT_BACKFILL=off)")
		return
	}
	client := &http.Client{Timeout: 30 * time.Second}
	app.pilotBackfill.drain(ctx, func(id int64) {
		app.waitWhileWarmingPaused(ctx)
		app.backfillPilot(ctx, client, id)
	})
}

// killInvolvementCutoff returns the moment kill involvement
// became permanent: schema step 127's applied_at, read once
// and cached. A database that cannot answer reads as the zero
// time, under which no profile counts as stale and the
// backfill gate behaves exactly as it always has. The step's
// table is the store's own record, outside sqlc's schema, so
// the read is a plain query. A failed read is not cached: the
// next call asks again.
func (app *Application) killInvolvementCutoff(ctx context.Context) time.Time {
	app.involvementCutoffMu.Lock()
	defer app.involvementCutoffMu.Unlock()
	if app.involvementCutoffRead {
		return app.involvementCutoff
	}
	var t time.Time
	if err := app.pool.QueryRow(ctx,
		`SELECT applied_at FROM schema_migrations WHERE version = 127`).Scan(&t); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Warnf("pilot activity: read involvement cutoff: %v", err)
		}
		return time.Time{}
	}
	app.involvementCutoff, app.involvementCutoffRead = t, true
	return t
}

// offerPilotRestorations queues one bounded batch of profiles
// backfilled before kill involvement became permanent, most
// recently active first, through the same queue readings use.
// Each restored pilot's new stamp is past the cutoff, so the
// stale set drains as the worker walks it and no pilot is
// restored twice.
func (app *Application) offerPilotRestorations(ctx context.Context) {
	cutoff := app.killInvolvementCutoff(ctx)
	if cutoff.IsZero() {
		return
	}
	ids, err := app.queries.ListStalePilotProfiles(ctx, db.ListStalePilotProfilesParams{
		Before: cutoff, MaxRows: pilotRestorationBatch,
	})
	if err != nil {
		logging.Warnf("pilot activity: list stale profiles: %v", err)
		return
	}
	if len(ids) > 0 {
		logging.Infof("pilot activity: offering %d pre-permanence profiles for a restoration walk", len(ids))
		app.notePilotsEncountered(ids)
	}
}

// backfillPilot folds a pilot's recent kill history from
// zKillboard into their activity profile, once. A pilot already
// backfilled is left alone, with one exception: a profile
// backfilled before kill involvement became permanent is
// walked once more, so the involvement its aggregates rest on
// is restored to the permanent record. The restoration walk
// does not fold (see the note at the top of this file). A
// failed pass leaves the profile's stamp as it was, so a later
// reading (or the restoration offer) reaches the pilot again.
func (app *Application) backfillPilot(ctx context.Context, client *http.Client, id int64) {
	// Backfills run only for registered users' characters. A
	// pilot no user has linked gets no history walk, so the
	// store never grows for strangers.
	if _, err := app.queries.GetCharacter(ctx, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			logging.Infof("pilot activity: skip backfill for unregistered pilot %d", id)
		} else {
			logging.Warnf("pilot activity: read character %d: %v", id, err)
		}
		return
	}
	prof, err := app.queries.GetPilotActivityProfile(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Warnf("pilot activity: read profile %d: %v", id, err)
		return
	}
	if err == nil && prof.BackfilledAt.Valid && !prof.BackfilledAt.Time.Before(app.killInvolvementCutoff(ctx)) {
		return
	}
	// Past the gate with a stamp in hand, the pass is a
	// restoration: the profile's aggregates already count this
	// history, so the walk below ingests only.
	restoring := err == nil && prof.BackfilledAt.Valid
	if err != nil {
		// No profile yet: claim it. The row's presence is what
		// lets the live stream maintain the profile from here on.
		if err := app.queries.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{
			CharacterID: id, UpdatedAt: time.Now().UTC(),
		}); err != nil {
			logging.Warnf("pilot activity: claim profile %d: %v", id, err)
			return
		}
	}
	base := app.cfg.ZKillAPIBaseURL()
	seen := 0
	for page := 1; page <= pilotBackfillMaxPages; page++ {
		if !killfeedSleepCtx(ctx, pilotBackfillPace) {
			return
		}
		entries, err := zkillHistoryPage(ctx, client, base, zkillHistoryCharacter, id, page)
		if err != nil {
			logging.Warnf("pilot activity: backfill pilot %d, page %d: %v", id, page, err)
			return
		}
		for _, e := range entries {
			if e.KillmailID <= 0 || e.KillmailTime.IsZero() {
				continue
			}
			seen++
			// The ingest feeds every list the pilot appears
			// on; the fold feeds the profile (a restoration
			// walk skips the fold: the profile already
			// counts these kills). A failed ingest is logged
			// and the pass goes on: it must not block the
			// fold or the backfilled mark, and the board's
			// copy can still land from a later offer or the
			// stream.
			if len(e.Raw) > 0 {
				if _, err := app.ingestKill(ctx, e.Raw, e.ZKB.Hash, &e.ZKB, "zkill", true, true); err != nil {
					logging.Warnf("pilot activity: ingest history kill %d for pilot %d: %v", e.KillmailID, id, err)
				}
			}
			if !restoring {
				if _, err := app.applyPilotKill(ctx, id, e.killmailFull, false); err != nil {
					logging.Warnf("pilot activity: fold kill %d for pilot %d: %v", e.KillmailID, id, err)
				}
			}
		}
		if len(entries) < pilotBackfillPageSize {
			break
		}
	}
	if err := app.queries.MarkPilotActivityBackfilled(ctx, db.MarkPilotActivityBackfilledParams{
		CharacterID: id, BackfilledAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
	}); err != nil {
		logging.Warnf("pilot activity: mark pilot %d backfilled: %v", id, err)
		return
	}
	logging.Infof("pilot activity: backfilled pilot %d from %d kills and losses", id, seen)
}

// zkillHistoryKind selects whose history a zKillboard history
// query reads: a pilot's kills and losses, or a corporation's.
// The value is the API's path segment for the entity.
type zkillHistoryKind string

const (
	zkillHistoryCharacter   zkillHistoryKind = "characterID"
	zkillHistoryCorporation zkillHistoryKind = "corporationID"
	// zkillHistoryKill reads one kill by id: a one-entry page.
	zkillHistoryKill zkillHistoryKind = "killID"
)

// zkillHistoryEntry is one killmail from zKillboard's history
// API: the ESI killmail with zKillboard's metadata beside it.
type zkillHistoryEntry struct {
	killmailFull
	ZKB killZKB `json:"zkb"`
	// Raw is the entry exactly as the API sent it: what the
	// backfills hand the kill store, so a backfilled kill is
	// stored byte for byte, not re-marshalled from the decode.
	Raw json.RawMessage `json:"-"`
}

// zkillHistoryPage fetches one page of an entity's kills and
// losses from zKillboard's history API, newest first, 200 to a
// page. The API may answer an error as a JSON object holding an
// error field without a failure status, so the body is checked
// too. The page is decoded in two passes: the entries are split
// first, so each keeps its raw bytes, then each entry decodes.
func zkillHistoryPage(ctx context.Context, client *http.Client, base string, kind zkillHistoryKind, id int64, page int) ([]zkillHistoryEntry, error) {
	url := base + string(kind) + "/" + strconv.FormatInt(id, 10) + "/"
	if page > 1 {
		url += "page/" + strconv.Itoa(page) + "/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", pilotBackfillUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("history API answered %d", resp.StatusCode)
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal(body, &rawEntries); err != nil {
		var apiErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != "" {
			return nil, fmt.Errorf("history API error: %s", apiErr.Error)
		}
		return nil, fmt.Errorf("decode history page: %w", err)
	}
	entries := make([]zkillHistoryEntry, 0, len(rawEntries))
	for _, raw := range rawEntries {
		var e zkillHistoryEntry
		if err := goccyjson.Unmarshal(raw, &e); err != nil {
			return nil, fmt.Errorf("decode history page: %w", err)
		}
		e.Raw = raw
		entries = append(entries, e)
	}
	return entries, nil
}

// applyPilotKill folds one killmail into one pilot's activity
// profile: their part in it (a loss, a kill, a final blow, the
// gang they flew with on it) and where and when it happened
// (applyPilotPart). It reports whether the kill was newly folded
// in. requireProfile limits the fold to a pilot who already has a
// profile.
func (app *Application) applyPilotKill(ctx context.Context, characterID int64, km killmailFull, requireProfile bool) (bool, error) {
	part, ok := pilotPartOf(characterID, km)
	if !ok {
		return false, nil
	}
	return app.applyPilotPart(ctx, characterID, part, requireProfile)
}

// pilotKillPart is one pilot's part in one kill: what the profile
// fold counts.
type pilotKillPart struct {
	KillmailID   int64
	Time         time.Time
	SystemID     int64
	Victim       bool
	VictimShip   int64
	Attacker     bool
	AttackerShip int64
	FinalBlow    bool
	Gang         int // everyone on the attacker list
}

// pilotPartOf reads a pilot's part from a killmail; false when the
// pilot is not on it.
func pilotPartOf(characterID int64, km killmailFull) (pilotKillPart, bool) {
	if characterID <= 0 || km.KillmailID <= 0 || km.KillmailTime.IsZero() {
		return pilotKillPart{}, false
	}
	p := pilotKillPart{KillmailID: km.KillmailID, Time: km.KillmailTime.UTC(), SystemID: km.SolarSystemID, Gang: len(km.Attackers)}
	if km.Victim.CharacterID == characterID {
		p.Victim, p.VictimShip = true, km.Victim.ShipTypeID
	}
	for _, a := range km.Attackers {
		if a.CharacterID == characterID {
			p.Attacker, p.AttackerShip, p.FinalBlow = true, a.ShipTypeID, a.FinalBlow
			break
		}
	}
	return p, p.Victim || p.Attacker
}

// applyPilotPart folds one pilot's part in one kill into the
// pilot's profile. It reports whether the kill was newly folded in.
// The (kill, pilot) marker is written in the same transaction, so no
// writer counts a kill twice. requireProfile limits the fold to a
// pilot who already has a profile.
func (app *Application) applyPilotPart(ctx context.Context, characterID int64, p pilotKillPart, requireProfile bool) (bool, error) {
	if characterID <= 0 || p.KillmailID <= 0 || p.Time.IsZero() || (!p.Victim && !p.Attacker) {
		return false, nil
	}
	if requireProfile {
		// Most pilots have no profile: check before opening
		// the transaction, so the common case costs one
		// indexed lookup instead of a tx that rolls back.
		if _, err := app.queries.GetPilotActivityProfile(ctx, characterID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err := q.MarkPilotKillApplied(ctx, db.MarkPilotKillAppliedParams{
		KillmailID: p.KillmailID, CharacterID: characterID, KillmailTime: p.Time,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // already folded in
		}
		return false, err
	}
	pp := db.ApplyPilotActivityKillParams{
		CharacterID: characterID, AppliedAt: time.Now().UTC(),
		KillmailTime: sql.NullTime{Time: p.Time, Valid: true},
	}
	if p.Attacker {
		pp.Kills = 1
		pp.GangTotal = int64(p.Gang)
		pp.GangSamples = 1
	}
	if p.Victim {
		pp.Losses = 1
	}
	if p.FinalBlow {
		pp.FinalBlows = 1
	}
	if err := q.ApplyPilotActivityKill(ctx, pp); err != nil {
		return false, err
	}
	if p.Victim && p.VictimShip > 0 {
		if err := q.ApplyPilotActivityShip(ctx, db.ApplyPilotActivityShipParams{
			CharacterID: characterID, ShipTypeID: p.VictimShip, Lost: 1,
		}); err != nil {
			return false, err
		}
	}
	if p.Attacker && p.AttackerShip > 0 {
		sp := db.ApplyPilotActivityShipParams{CharacterID: characterID, ShipTypeID: p.AttackerShip, Flown: 1}
		if p.FinalBlow {
			sp.FinalBlows = 1
		}
		if err := q.ApplyPilotActivityShip(ctx, sp); err != nil {
			return false, err
		}
	}
	if p.SystemID > 0 {
		if err := q.ApplyPilotActivitySystem(ctx, db.ApplyPilotActivitySystemParams{
			CharacterID: characterID, SystemID: p.SystemID, KillmailTime: p.Time,
		}); err != nil {
			return false, err
		}
	}
	if err := q.ApplyPilotActivityHour(ctx, db.ApplyPilotActivityHourParams{
		CharacterID: characterID, Hour: int16(p.Time.Hour()),
	}); err != nil {
		return false, err
	}
	// The usual ship is derived from the ship rows: only
	// re-sort it when this kill actually moved one.
	if (p.Victim && p.VictimShip > 0) || (p.Attacker && p.AttackerShip > 0) {
		if err := q.RefreshPilotUsualShip(ctx, characterID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// maintainPilotActivity folds a kill from the live stream into the
// profile of every pilot on it who has one: the victim and every
// attacker, final blow or not. One lookup per kill finds them, so a
// big gang costs writes only for the profiled pilots in it. The fold
// is not backfill: it fetches nothing and only folds a kill the
// stream already ingested into profiles that already exist, so the
// backfill switch does not gate it. Kills the stream once left out
// are folded by the mend (pilot_activity_mend.go).
func (app *Application) maintainPilotActivity(ctx context.Context, raw json.RawMessage) {
	var km killmailFull
	if err := goccyjson.Unmarshal(raw, &km); err != nil {
		return
	}
	ids := make([]int64, 0, len(km.Attackers)+1)
	seen := map[int64]bool{}
	add := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	add(km.Victim.CharacterID)
	for _, a := range km.Attackers {
		add(a.CharacterID)
	}
	if len(ids) == 0 {
		return
	}
	profiled, err := app.queries.ListProfiledPilots(ctx, ids)
	if err != nil {
		logging.Warnf("pilot activity: profiled pilots on kill %d: %v", km.KillmailID, err)
		return
	}
	for _, id := range profiled {
		if _, err := app.applyPilotKill(ctx, id, km, false); err != nil {
			logging.Warnf("pilot activity: fold stream kill %d for pilot %d: %v", km.KillmailID, id, err)
		}
	}
}

// killfeedSleepCtx waits d, or until ctx ends; it reports whether
// the wait ran its course.
func killfeedSleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// pilotActivityShip is one row of the activity section's ships
// panel, in a profile's terms.
type pilotActivityShip struct {
	ID   int64
	Name string
	Pct  int
	Text string // the counts that are not zero, e.g. "12 flown · 3 final blows · 2 lost"
}

// pilotActivityView is a pilot's stored kill record, read for
// their page by pilot_intel.go: the aggregates of every recorded
// kill and loss, which take over the activity section's numbers
// when the pilot has a profile with a record.
type pilotActivityView struct {
	Any         bool
	Kills       int64
	Losses      int64
	UsualShip   string
	UsualShipID int64
	Gang        string
	LastActive  string
	UpdatedAgo  string
	Ships       []pilotActivityShip
	Systems     []pilotCount
	Hours       []pilotHour
	Peak        string
}

// loadPilotActivity reads a pilot's stored kill record: the
// profile row and its top ships, systems and hours, all stored
// aggregates with bounded reads. No profile (the pilot has not
// been met in a reading yet) reads as nil, and the pilot's page
// falls back to the killboard read.
func (app *Application) loadPilotActivity(ctx context.Context, id int64, names *killNames, now time.Time) *pilotActivityView {
	prof, err := app.queries.GetPilotActivityProfile(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Warnf("pilot activity %d: read profile: %v", id, err)
		}
		return nil
	}
	v := &pilotActivityView{Kills: prof.Kills, Losses: prof.Losses, UpdatedAgo: ageText(now, prof.UpdatedAt)}
	v.Any = prof.Kills+prof.Losses > 0
	if !v.Any {
		return v
	}
	if prof.UsualShipTypeID > 0 {
		v.UsualShipID = prof.UsualShipTypeID
		v.UsualShip = names.typeName(prof.UsualShipTypeID)
	}
	if prof.GangSamples > 0 {
		avg := float64(prof.GangTotal) / float64(prof.GangSamples)
		if avg == float64(int64(avg)) {
			v.Gang = strconv.FormatInt(int64(avg), 10)
		} else {
			v.Gang = strconv.FormatFloat(avg, 'f', 1, 64)
		}
	}
	if prof.LastActiveAt.Valid {
		v.LastActive = ageText(now, prof.LastActiveAt.Time)
	}
	if rows, err := app.queries.ListPilotActivityShips(ctx, db.ListPilotActivityShipsParams{CharacterID: id, MaxRows: 8}); err == nil && len(rows) > 0 {
		for _, r := range rows {
			var parts []string
			if r.Flown > 0 {
				parts = append(parts, fmt.Sprintf("%d flown", r.Flown))
			}
			if r.FinalBlows > 0 {
				parts = append(parts, fmt.Sprintf("%d final blows", r.FinalBlows))
			}
			if r.Lost > 0 {
				parts = append(parts, fmt.Sprintf("%d lost", r.Lost))
			}
			v.Ships = append(v.Ships, pilotActivityShip{
				ID: r.ShipTypeID, Name: names.typeName(r.ShipTypeID),
				Pct: pctOf(r.Flown+r.Lost, rows[0].Flown+rows[0].Lost), Text: strings.Join(parts, " · "),
			})
		}
	} else if err != nil {
		logging.Warnf("pilot activity %d: ships: %v", id, err)
	}
	if rows, err := app.queries.ListPilotActivitySystems(ctx, db.ListPilotActivitySystemsParams{CharacterID: id, MaxRows: 8}); err == nil && len(rows) > 0 {
		for _, r := range rows {
			sys := names.system(r.SystemID)
			c := pilotCount{ID: r.SystemID, Name: sys.Name, N: r.Events, Pct: pctOf(r.Events, rows[0].Events), Ago: ageText(now, r.LastAt)}
			c.SecText, c.SecTier = secRound(sys.Security)
			v.Systems = append(v.Systems, c)
		}
	} else if err != nil {
		logging.Warnf("pilot activity %d: systems: %v", id, err)
	}
	if rows, err := app.queries.ListPilotActivityHours(ctx, id); err == nil && len(rows) > 0 {
		v.Hours = make([]pilotHour, 24)
		var top int64
		for h := range v.Hours {
			v.Hours[h].Hour = h
		}
		for _, r := range rows {
			if r.Hour >= 0 && r.Hour < 24 {
				v.Hours[r.Hour].N = r.Events
				top = max(top, r.Events)
			}
		}
		for h := range v.Hours {
			if v.Hours[h].N > 0 {
				v.Hours[h].Pct = pctOf(v.Hours[h].N, top)
			}
		}
		v.Peak = peakHours(v.Hours)
	} else if err != nil {
		logging.Warnf("pilot activity %d: hours: %v", id, err)
	}
	return v
}
