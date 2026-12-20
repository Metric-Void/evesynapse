package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Corporation worker pass: keeps every corp_* snapshot warm for one
// character, keyed by that character's corporation.
//
// Corporation endpoints are role-gated in-game: member tracking,
// assets and corp killmails need Director; orders need Accountant
// or Trader; wallets need Accountant or Junior Accountant;
// structures need Station Manager. A 403 is therefore an expected
// state, not a failure: it is recorded in snapshot_fetch_state
// (state "role_missing" plus the role label), the kind backs off
// for roleMissingBackoff instead of retrying every minute, the
// snapshot cache is left untouched, and the pages render a plain
// "needs the role" state from the record. A refusal that names
// the login instead (a 401, or a 403 naming the scope) settles
// under the shared refusal policy (fetch_refusal.go). Other
// errors are recorded as "error" and the pass moves on; only
// CCP's error limit (420/429) stops it, like every other
// worker pass.
// ---------------------------------------------------------------------------

const (
	// corpMappingMaxAge bounds how long the cached character to
	// corporation mapping is trusted before the worker re-reads
	// the public character sheet (characters move corps; pages key
	// corp data by the mapping).
	corpMappingMaxAge = 24 * time.Hour
	// roleMissingBackoff is how long a recorded 403 keeps a kind
	// out of the fetch rotation when a character's roles snapshot is
	// not available. Roles change slowly, and every retry without the
	// role costs ESI error budget, so fallback retries wait a week.
	roleMissingBackoff = 7 * 24 * time.Hour
	// fetchErrorBackoff is how long a transient failure of a
	// name lookup waits before it is tried again.
	fetchErrorBackoff = 6 * time.Hour
	// corpOwnFetchMaxAge bounds how long a member's own successful
	// fetch of a corporation kind lets it copy a fellow member's
	// fresh answer instead of asking ESI: past it the member asks
	// ESI itself, which re-checks its in-game role. It is also the
	// longest a role revoked in-game can keep showing that
	// member's corporation data, so it stays at fifteen minutes.
	corpOwnFetchMaxAge = 15 * time.Minute
	// maxCorpAssetNameItemsPerCycle caps the singleton-name POST
	// batches per character per cycle (ESI accepts 1,000 IDs per
	// call, so one cycle is at most one call).
	maxCorpAssetNameItemsPerCycle = 1000
)

// corpFetchOutcome is one corporation kind's result for a cycle.
type corpFetchOutcome int

const (
	corpFetchOK          corpFetchOutcome = iota
	corpFetchSkipped                      // fresh snapshot, or role-missing backoff active
	corpFetchRoleMissing                  // ESI answered 403
	corpFetchFailed                       // transient error, recorded; the pass continues
	corpFetchLimited                      // ESI error limit: the caller must stop
)

// refreshCorpSnapshots runs the corporation pass for one character
// and reports how many snapshots it stored.
func (app *Application) refreshCorpSnapshots(ctx context.Context, ch db.Character) int {
	corpID, ok := app.corpIDForCharacter(ctx, ch)
	if !ok {
		return 0
	}
	return app.refreshCorpSnapshotsFor(ctx, ch, corpID, true)
}

// refreshCorpSnapshotsFor is refreshCorpSnapshots against a known
// corporation. mayRetryMembers allows one stale-mapping retry (see
// the members case below).
func (app *Application) refreshCorpSnapshotsFor(ctx context.Context, ch db.Character, corpID int64, mayRetryMembers bool) int {
	refreshed := 0
	granted := scopeSet(ch.Scopes)
	walletsRefused := false
	rigRefresh := false
	rigAccessLost := false
	for _, kind := range corpSnapshotKinds() {
		if ctx.Err() != nil {
			return refreshed
		}
		if kindExcludedByGrants(granted, kind) {
			// The login no longer grants this kind's scope. A removed
			// structures or assets grant revokes the previously
			// recorded access and must not leave exact rig
			// observations looking current.
			if corpRigSourceKind(kind) {
				app.recordExcludedCorpRigAccess(ctx, ch, corpID, kind)
				rigAccessLost = true
			}
			continue // the login never granted this kind's scope: not planned
		}
		// The division journals and transactions need the same
		// Accountant role as the wallet list: once the wallet list
		// is refused this pass, record the 14 division kinds as
		// refused too instead of spending a 403 on each.
		if walletsRefused && (strings.HasPrefix(kind, esi.SnapCorpJournalPrefix) || strings.HasPrefix(kind, esi.SnapCorpTxnsPrefix)) {
			app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateRoleMissing, corpKindRole(kind))
			continue
		}
		outcome := app.fetchCorpKind(ctx, ch, corpID, kind)
		if kind == esi.SnapCorpWallets && outcome == corpFetchRoleMissing {
			walletsRefused = true
		}
		if corpRigSourceKind(kind) && (outcome == corpFetchRoleMissing || outcome == corpFetchFailed) {
			rigAccessLost = true
		}
		switch outcome {
		case corpFetchOK:
			refreshed++
			if kind == esi.SnapCorpStructures {
				// The structures payload names the structures:
				// seed the place cache so assets/orders elsewhere
				// in the corp can title them.
				app.seedStructurePlaceNames(ctx, ch)
				// And its Ansiblexes, for the whole alliance's map.
				app.storeCorpBridges(ctx, ch, corpID)
				rigRefresh = true
			}
			if kind == esi.SnapCorpAssets {
				rigRefresh = true
			}
		case corpFetchLimited:
			return refreshed
		case corpFetchRoleMissing:
			// The members list takes no role. A 403 there means
			// the recorded corporation is stale, not that a role
			// is missing: re-resolve the mapping once and, if the
			// corporation changed, restart against the new one.
			if kind == esi.SnapCorpMembers && mayRetryMembers {
				if newID, ok := app.refreshCorpMapping(ctx, ch); ok && newID != corpID {
					logging.Infof("worker: character %d moved from corporation %d to %d; restarting corporation pass", ch.CharacterID, corpID, newID)
					app.clearCorpStructureRigSlotsIfNoStructuresAccess(ctx, corpID)
					return refreshed + app.refreshCorpSnapshotsFor(ctx, ch, newID, false)
				}
			}
		}
	}

	if rigAccessLost {
		// A definitive structures or assets refusal (role, scope or
		// grant loss) must not leave an older read-only observation
		// looking current when no character can still read the
		// corporation's structures and assets jointly.
		app.clearCorpStructureRigSlotsIfNoStructuresAccess(ctx, corpID)
	}
	if rigRefresh {
		app.storeCorpIndustryRigs(ctx, ch, corpID)
	}
	app.refreshCorpAssetValues(ctx, ch, corpID)

	// Singleton names for the assets we just (or earlier) stored.
	app.warmCorpAssetNames(ctx, ch, corpID)
	return refreshed
}

// corpKindRequiredRoles lists the in-game corporation roles that
// satisfy kind (Director satisfies every role-gated corp endpoint).
// Empty for kinds any corporation member can read.
func corpKindRequiredRoles(kind string) []string {
	switch kind {
	case esi.SnapCorpMemberTracking, esi.SnapCorpAssets, esi.SnapCorpDivisions, esi.SnapCorpKillmails:
		return []string{"Director"}
	case esi.SnapCorpOrders:
		return []string{"Director", "Accountant", "Trader"}
	case esi.SnapCorpIndustryJobs:
		return []string{"Director", "Factory_Manager"}
	case esi.SnapCorpStructures:
		return []string{"Director", "Station_Manager"}
	case esi.SnapCorpWallets:
		return []string{"Director", "Accountant", "Junior_Accountant"}
	}
	if _, ok := divisionOfKind(kind); ok {
		return []string{"Director", "Accountant", "Junior_Accountant"}
	}
	return nil
}

// corpKindRolePermitted checks whether ch can hold the in-game role
// required for kind before asking ESI: NPC corporations never grant
// player roles, and a stored SnapCorpRoles snapshot tells us directly
// whether the character holds any required role. known is false when
// no roles snapshot is stored yet (callers then fall back to ESI).
func (app *Application) corpKindRolePermitted(ctx context.Context, characterID, corpID int64, kind string) (permitted, known bool) {
	req := corpKindRequiredRoles(kind)
	if len(req) == 0 {
		return true, true
	}
	if npcCorporation(corpID) {
		return false, true
	}
	var roles esi.CharacterRoles
	if !app.loadCorpSnapshot(ctx, characterID, esi.SnapCorpRoles, &roles) {
		return true, false
	}
	for _, held := range roles.Roles {
		if slices.Contains(req, held) {
			return true, true
		}
	}
	return false, true
}

// fetchCorpKind refreshes one corporation snapshot kind when it is
// due, recording the outcome. A fresh snapshot or a recorded
// refusal still in its window skips the ESI call entirely.
func (app *Application) fetchCorpKind(ctx context.Context, ch db.Character, corpID int64, kind string) corpFetchOutcome {
	var generation int64
	if esi.CorpSnapshotNeedsProvenance(kind) {
		mapping, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID)
		if err != nil || mapping.CorporationID != corpID {
			return corpFetchFailed
		}
		generation = mapping.MembershipGeneration
	}
	// A stored roles snapshot that confirms the character no longer holds
	// the in-game role revokes access even while the old snapshot is still
	// inside its ESI cache window; otherwise role loss would keep exact
	// observations looking current until the cache expired.
	permitted, rolesKnown := app.corpKindRolePermitted(ctx, ch.CharacterID, corpID, kind)
	if !permitted {
		app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corpID, generation, kind, false, time.Now().UTC())
		app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateRoleMissing, corpKindRole(kind))
		return corpFetchRoleMissing
	}

	snap, serr := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: kind})
	switch {
	case serr == nil && esi.SnapshotFresh(snap) && (!esi.CorpSnapshotNeedsProvenance(kind) ||
		(snap.CorporationID.Valid && snap.CorporationID.Int64 == corpID && app.corpSnapshotAccessAllowed(ctx, ch.CharacterID, corpID, kind))):
		return corpFetchSkipped
	case serr != nil && !errors.Is(serr, pgx.ErrNoRows):
		logging.Errorf("worker: read %s snapshot for character %d: %v", kind, ch.CharacterID, serr)
	}

	// A recorded refusal backs this kind off instead of retrying
	// every minute; the pages keep showing the refusal state from
	// the record in the meantime (fetch_refusal.go). When the stored
	// roles snapshot confirms the character now holds the role, clear
	// a prior role_missing backoff immediately.
	if app.refusalSettled(ctx, ch.CharacterID, kind) {
		if !rolesKnown || len(corpKindRequiredRoles(kind)) == 0 {
			return corpFetchSkipped
		}
		if st, err := app.queries.GetSnapshotFetchState(ctx, db.GetSnapshotFetchStateParams{CharacterID: ch.CharacterID, Kind: kind}); err != nil || st.State != fetchStateRoleMissing {
			return corpFetchSkipped
		}
	}

	// Another member of the corporation may already hold this
	// window's answer: copy it rather than ask ESI again.
	if app.copySiblingCorpSnapshot(ctx, ch, corpID, kind) {
		return corpFetchOK
	}

	started := time.Now().UTC()
	if err := app.esi.FetchAndStoreCorpSnapshot(ctx, ch, corpID, generation, kind); err != nil {
		switch {
		case errors.Is(err, esi.ErrErrorLimit):
			logging.Warnf("worker: ESI error limit hit refreshing %s for character %d; backing off until next cycle", kind, ch.CharacterID)
			return corpFetchLimited
		case scopeNamedRefusal(err):
			// A 401 (or a 403 naming the scope) is the login's
			// grant, not an in-game role: it settles under the
			// shared refusal policy.
			app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corpID, generation, kind, false, started)
			app.recordFetchRefusal(ctx, ch.CharacterID, kind, err)
			return corpFetchFailed
		case esi.IsForbidden(err):
			app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corpID, generation, kind, false, started)
			role := corpKindRole(kind)
			if role == "" {
				role = "corporation membership"
			}
			app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateRoleMissing, corpKindRole(kind))
			logging.Infof("worker: %s for character %d refused by ESI (403); recorded as needing the %s role in-game", kind, ch.CharacterID, role)
			return corpFetchRoleMissing
		default:
			logging.Errorf("worker: refresh %s for corporation %d (character %d): %v", kind, corpID, ch.CharacterID, err)
			app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateError, err.Error())
			return corpFetchFailed
		}
	}
	app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corpID, generation, kind, true, started)
	app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateOK, "")
	return corpFetchOK
}

// recordCorpSnapshotAccess keeps definitive access outcomes separate from
// transient errors and associates them with the corporation actually asked.
func (app *Application) recordCorpSnapshotAccess(ctx context.Context, characterID, corporationID, generation int64, kind string, allowed bool, checkedAt time.Time) {
	if !esi.CorpSnapshotNeedsProvenance(kind) {
		return
	}
	if err := app.queries.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: characterID, CorporationID: corporationID, MembershipGeneration: generation, Kind: kind, Allowed: allowed, CheckedAt: checkedAt,
	}); err != nil {
		logging.Errorf("worker: record corporation snapshot access %d/%d/%s: %v", characterID, corporationID, kind, err)
	}
}

// corpSnapshotAccessAllowed reports whether the character's last definitive
// access outcome for this corporation and kind is an allowed grant. A fresh
// snapshot is only skippable while that grant still stands; a missing or
// refused grant forces the next fetch to establish access again.
func (app *Application) corpSnapshotAccessAllowed(ctx context.Context, characterID, corporationID int64, kind string) bool {
	if !esi.CorpSnapshotNeedsProvenance(kind) {
		return true
	}
	access, err := app.queries.GetCorpSnapshotAccess(ctx, db.GetCorpSnapshotAccessParams{
		CharacterID: characterID, CorporationID: corporationID, Kind: kind,
	})
	return err == nil && access.Allowed
}

// copySiblingCorpSnapshot stores, as ch's own, a corporation dataset
// another member of ch's corporation fetched inside its current ESI
// cache window: every member's corporation endpoints answer the same
// corp-level data, so asking once per window is enough. Access stays
// per member, and ESI keeps deciding it: ch may copy only while its
// own last ESI fetch of the kind succeeded within corpOwnFetchMaxAge,
// so a member who lost the role in-game, or left the corporation,
// hits ESI's 403 on its next own fetch within that bound and stops
// seeing the data. The public corporation sheet (SnapCorpInfo)
// carries no access to prove and copies freely. Reports whether it
// copied.
func (app *Application) copySiblingCorpSnapshot(ctx context.Context, ch db.Character, corpID int64, kind string) bool {
	// The corporation's public sheet is readable by anyone, so no
	// access needs proving to copy it. Every other kind is read by
	// role or by membership, which leaving the corporation revokes.
	if kind != esi.SnapCorpInfo {
		state, err := app.queries.GetSnapshotFetchState(ctx, db.GetSnapshotFetchStateParams{CharacterID: ch.CharacterID, Kind: kind})
		if err != nil || state.State != fetchStateOK || time.Since(state.AttemptedAt) >= corpOwnFetchMaxAge {
			return false
		}
	}
	now := time.Now().UTC()
	if esi.CorpSnapshotNeedsProvenance(kind) {
		mapping, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID)
		if err != nil || mapping.CorporationID != corpID {
			return false
		}
		// An old successful fetch of a different corporation must not
		// authorize this copy, even if the generic fetch state says ok.
		access, err := app.queries.GetCorpSnapshotAccess(ctx, db.GetCorpSnapshotAccessParams{
			CharacterID: ch.CharacterID, CorporationID: corpID, Kind: kind,
		})
		if err != nil || !access.Allowed || now.Sub(access.CheckedAt) >= corpOwnFetchMaxAge {
			return false
		}
		sib, err := app.queries.GetFreshVerifiedSiblingCorpSnapshot(ctx, db.GetFreshVerifiedSiblingCorpSnapshotParams{
			CorporationID: corpID, Kind: kind, CharacterID: ch.CharacterID, Now: sql.NullTime{Time: now, Valid: true},
		})
		if err != nil || !esi.ValidCorpSnapshotPayload(kind, []byte(sib.Payload)) {
			return false
		}
		// The sibling's answer is within the current ESI cache window;
		// this copy is the recipient's newly checked snapshot.
		n, err := app.queries.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
			MembershipGeneration: mapping.MembershipGeneration, Kind: kind, Payload: sib.Payload,
			FetchedAt: now, CachedUntil: sib.CachedUntil, Etag: sib.Etag,
		})
		if err != nil || n == 0 {
			return false
		}
		app.esi.NoteCharacterChanged(ch.CharacterID)
		return true
	}
	sib, err := app.queries.GetFreshSiblingCorpSnapshot(ctx, db.GetFreshSiblingCorpSnapshotParams{
		CorporationID: corpID, Kind: kind, CharacterID: ch.CharacterID, Now: now,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("worker: read sibling %s snapshot for corporation %d: %v", kind, corpID, err)
		}
		return false
	}
	if !esi.ValidCorpSnapshotPayload(kind, []byte(sib.Payload)) {
		return false
	}
	if err := app.queries.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: ch.CharacterID, Kind: kind, Payload: sib.Payload,
		FetchedAt: sib.FetchedAt, CachedUntil: sib.CachedUntil, Etag: sib.Etag,
	}); err != nil {
		logging.Errorf("worker: copy %s snapshot to character %d: %v", kind, ch.CharacterID, err)
		return false
	}
	app.esi.NoteCharacterChanged(ch.CharacterID)
	return true
}

// recordCorpFetchState upserts one fetch-outcome row (best-effort:
// a logging failure must not break the pass).
func (app *Application) recordCorpFetchState(ctx context.Context, characterID int64, kind, state, detail string) {
	if err := app.queries.UpsertSnapshotFetchState(ctx, db.UpsertSnapshotFetchStateParams{
		CharacterID: characterID,
		Kind:        kind,
		State:       state,
		Detail:      detail,
		AttemptedAt: time.Now().UTC(),
	}); err != nil {
		logging.Errorf("worker: record fetch state %s/%s for character %d: %v", kind, state, characterID, err)
	}
}

// corpIDForCharacter resolves the character's corporation from the
// local mapping, refreshing it from the public character sheet
// when missing or older than corpMappingMaxAge. The stored value
// survives a failed refresh (a transient error shouldn't blank the
// corporation pages).
func (app *Application) corpIDForCharacter(ctx context.Context, ch db.Character) (int64, bool) {
	row, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID)
	if err == nil {
		if time.Since(row.UpdatedAt) < corpMappingMaxAge {
			return row.CorporationID, true
		}
		if newID, ok := app.corpMappingFromProfile(ctx, ch); ok {
			if newID != row.CorporationID {
				app.clearCorpStructureRigSlotsIfNoStructuresAccess(ctx, row.CorporationID)
			}
			return newID, true
		}
		if newID, ok := app.refreshCorpMapping(ctx, ch); ok {
			if newID != row.CorporationID {
				app.clearCorpStructureRigSlotsIfNoStructuresAccess(ctx, row.CorporationID)
			}
			return newID, true
		}
		return row.CorporationID, true
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("worker: read corporation mapping for character %d: %v", ch.CharacterID, err)
	}
	return app.refreshCorpMapping(ctx, ch)
}

// corpMappingFromProfile renews the mapping from the character's
// stored profile snapshot while it is inside its ESI cache window:
// the core pass already fetched the same /characters/{id}/ sheet,
// so the mapping needs no call of its own.
func (app *Application) corpMappingFromProfile(ctx context.Context, ch db.Character) (int64, bool) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: esi.SnapProfile})
	if err != nil || !esi.SnapshotFresh(snap) {
		return 0, false
	}
	var profile esi.Character
	if json.Unmarshal([]byte(snap.Payload), &profile) != nil || profile.CorporationID <= 0 {
		return 0, false
	}
	if err := app.queries.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: profile.CorporationID, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		logging.Errorf("worker: store corporation mapping for character %d: %v", ch.CharacterID, err)
	}
	return profile.CorporationID, true
}

// refreshCorpMapping re-reads the character's corporation from the
// public character sheet (no token needed) and stores it. It
// reports the corporation ID and whether it is trustworthy.
func (app *Application) refreshCorpMapping(ctx context.Context, ch db.Character) (int64, bool) {
	var pub esi.Character
	if err := app.esi.Get(ctx, "", fmt.Sprintf("/characters/%d/", ch.CharacterID), &pub); err != nil {
		if !errors.Is(err, esi.ErrErrorLimit) && ctx.Err() == nil {
			logging.Errorf("worker: resolve corporation for character %d: %v", ch.CharacterID, err)
		}
		return 0, false
	}
	if pub.CorporationID <= 0 {
		return 0, false
	}
	if err := app.queries.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID:   ch.CharacterID,
		CorporationID: pub.CorporationID,
		UpdatedAt:     time.Now().UTC(),
	}); err != nil {
		logging.Errorf("worker: store corporation mapping for character %d: %v", ch.CharacterID, err)
	}
	return pub.CorporationID, true
}

// seedStructurePlaceNames stores the corp's structure names from
// the structures snapshot into the ESI client's place cache, so
// location titles elsewhere (orders, tracking) can use them. The
// snapshot's facts also land in the durable structure_context
// store (and its names in structure_names) behind the structure
// page.
func (app *Application) seedStructurePlaceNames(ctx context.Context, ch db.Character) {
	var structures esi.CorpStructures
	if !app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapCorpStructures, &structures) {
		return
	}
	app.persistStructureContexts(ctx, structures)
	for _, s := range structures {
		if s.Name != "" {
			app.esi.StorePlaceName(s.StructureID, s.Name)
		}
	}
}

// warmCorpAssetNames resolves player-given names for the corp's
// singleton asset items (fitted ships, renamed containers) via
// POST /corporations/{id}/assets/names/, at most
// maxCorpAssetNameItemsPerCycle unresolved items per cycle. The
// names POST needs the same Director role as the assets list;
// outcomes are recorded under the corp_asset_names pseudo-kind so
// a refusal, or a 404 batch rejection, backs off instead of
// retrying every minute. CCP reports "None" for unnamed items,
// those are skipped (and retried next time the item still lacks
// a name, which costs nothing while the cycle cap holds).
func (app *Application) warmCorpAssetNames(ctx context.Context, ch db.Character, corpID int64) {
	var items []esi.Asset
	if !app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapCorpAssets, &items) {
		return // no assets snapshot yet; nothing to name
	}

	if kindExcludedByGrants(scopeSet(ch.Scopes), esi.SnapCorpAssets) {
		return // the login never granted the corp assets scope: not planned
	}
	if permitted, _ := app.corpKindRolePermitted(ctx, ch.CharacterID, corpID, esi.SnapCorpAssets); !permitted {
		app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, fetchStateRoleMissing, corpKindRole(esi.SnapCorpAssets))
		return
	}
	// Respect a recent refusal or failure on the names endpoint
	// itself. A 403 means the Director role is missing; a 404
	// (ESI rejects the whole batch when even one submitted item
	// no longer resolves, e.g. a snapshot outlived its assets)
	// won't heal by retrying every minute either. Either way the
	// next attempt waits out the usual backoff, which also keeps
	// the failure log to one line per backoff window. A recorded
	// refusal (401, or a 403 naming the scope) settles under the
	// shared policy's longer window (fetch_refusal.go).
	if app.refusalSettled(ctx, ch.CharacterID, corpAssetNamesKind) {
		return
	}
	if state, err := app.queries.GetSnapshotFetchState(ctx, db.GetSnapshotFetchStateParams{CharacterID: ch.CharacterID, Kind: corpAssetNamesKind}); err == nil {
		age := time.Since(state.AttemptedAt)
		if (state.State == fetchStateRoleMissing && age < roleMissingBackoff) || (state.State == fetchStateError && age < fetchErrorBackoff) {
			return
		}
	}

	// Only items ESI can name are asked about: assembled ships and
	// singletons with something inside them (nameableAssets, the
	// character pass's rule). Anything else 404s and splits the
	// batch. Items already named, or settled unnamed, are skipped in
	// one read.
	nameable := slices.Compact(app.nameableAssets(ctx, items))
	named := make(map[int64]bool, len(nameable))
	if len(nameable) > 0 {
		rows, err := app.queries.ListItemNamesByIDs(ctx, nameable)
		if err != nil {
			logging.Errorf("worker: read corp item names for corporation %d: %v", corpID, err)
			return
		}
		for _, r := range rows {
			named[r.ItemID] = true
		}
	}
	var missing []int64
	for _, id := range nameable {
		if !named[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })
	if len(missing) > maxCorpAssetNameItemsPerCycle {
		missing = missing[:maxCorpAssetNameItemsPerCycle]
	}

	splits := corpAssetNameSplitCalls
	names, resolvedIDs, invalid, err := app.fetchCorpAssetNamesIsolating(ctx, ch, corpID, missing, &splits)
	// Persist every resolved batch (named and unnamed alike) plus any
	// isolated invalid item before handling a trailing split error, so
	// successful halves are never re-queried on the next pass.
	answered := make(map[int64]string, len(names))
	for _, n := range names {
		name := n.Name
		if name == "None" {
			name = "" // CCP's placeholder for an unnamed item
		}
		answered[n.ItemID] = name
	}
	stored := 0
	for _, id := range resolvedIDs {
		name := answered[id] // absent or "None" settles as unnamed
		if serr := app.queries.UpsertItemName(ctx, db.UpsertItemNameParams{ItemID: id, Name: name}); serr != nil {
			logging.Errorf("worker: store item name %d: %v", id, serr)
			continue
		}
		if name != "" {
			stored++
		}
	}
	for _, id := range invalid {
		if serr := app.queries.UpsertItemName(ctx, db.UpsertItemNameParams{ItemID: id, Name: ""}); serr != nil {
			logging.Errorf("worker: settle invalid item %d: %v", id, serr)
		}
	}
	if len(invalid) > 0 {
		logging.Infof("worker: corp asset names for corporation %d: %d item(s) ESI no longer resolves, settled as unnamed", corpID, len(invalid))
	}
	if stored > 0 {
		logging.Infof("worker: stored %d corp asset name(s) for corporation %d", stored, corpID)
	}
	if err != nil {
		switch {
		case scopeNamedRefusal(err):
			app.recordFetchRefusal(ctx, ch.CharacterID, corpAssetNamesKind, err)
		case esi.IsForbidden(err):
			app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, fetchStateRoleMissing, corpKindRole(esi.SnapCorpAssets))
			logging.Infof("worker: corp asset names for corporation %d refused by ESI (403); needs the %s role in-game", corpID, corpKindRole(esi.SnapCorpAssets))
		case errors.Is(err, esi.ErrErrorLimit):
			logging.Warnf("worker: ESI error limit hit warming corp asset names for corporation %d", corpID)
		default:
			logging.Errorf("worker: corp asset names for corporation %d: %v", corpID, err)
			app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, fetchStateError, err.Error())
		}
		return
	}
	app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, fetchStateOK, "")
}

// storeCorpIndustryRigs records the reaction or manufacturing rig
// tiers fitted to each corporation refinery and engineering complex
// when corp assets sync, so Industry planners and Profit read a small
// indexed table instead of scanning corp assets at render.
func (app *Application) storeCorpIndustryRigs(ctx context.Context, ch db.Character, corpID int64) {
	var items []esi.Asset
	if !app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapCorpAssets, &items) {
		return
	}
	type rigPair struct {
		me int // 0 none, 1 t1, 2 t2
		te int
	}
	byStruct := map[int64]*rigPair{}
	structKind := map[int64]string{}
	var structs esi.CorpStructures
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapCorpStructures, &structs) {
		for _, s := range structs {
			switch s.TypeID {
			case 35835, 35836:
				byStruct[s.StructureID] = &rigPair{}
				structKind[s.StructureID] = "reaction"
			case 35825, 35826, 35827:
				byStruct[s.StructureID] = &rigPair{}
				structKind[s.StructureID] = "manufacturing"
			}
		}
	}
	var mfgRigIDs []int64
	seenRig := map[int64]bool{}
	for _, a := range items {
		if !strings.HasPrefix(a.LocationFlag, "RigSlot") {
			continue
		}
		if structKind[a.LocationID] == "manufacturing" && !seenRig[a.TypeID] {
			seenRig[a.TypeID] = true
			mfgRigIDs = append(mfgRigIDs, a.TypeID)
		}
	}
	mfgGroup := map[int64]int64{}
	mfgMat := map[int64]float64{}
	mfgTime := map[int64]float64{}
	if len(mfgRigIDs) > 0 {
		if rows, err := app.queries.ListSDETypeGroupsByIDs(ctx, mfgRigIDs); err == nil {
			for _, r := range rows {
				mfgGroup[r.TypeID] = r.GroupID
			}
		}
		if rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, mfgRigIDs); err == nil {
			for _, r := range rows {
				switch r.AttributeID {
				case 2594: // Standup manufacturing ME rig bonus
					mfgMat[r.TypeID] = r.Value
				case 2593: // Standup manufacturing TE rig bonus
					mfgTime[r.TypeID] = r.Value
				}
			}
		}
	}
	for _, a := range items {
		if !strings.HasPrefix(a.LocationFlag, "RigSlot") {
			continue
		}
		var me, te int
		if structKind[a.LocationID] == "manufacturing" {
			if !isManufacturingRigGroup(mfgGroup[a.TypeID]) {
				continue
			}
			if v := mfgMat[a.TypeID]; v <= -2.4 {
				me = 2
			} else if v < 0 {
				me = 1
			}
			if v := mfgTime[a.TypeID]; v <= -24 {
				te = 2
			} else if v < 0 {
				te = 1
			}
		} else {
			me, te = reactorRigTier(a.TypeID)
		}
		if me == 0 && te == 0 {
			continue
		}
		p := byStruct[a.LocationID]
		if p == nil {
			p = &rigPair{}
			byStruct[a.LocationID] = p
		}
		if me > p.me {
			p.me = me
		}
		if te > p.te {
			p.te = te
		}
	}
	tierStr := func(v int) string {
		switch v {
		case 2:
			return "t2"
		case 1:
			return "t1"
		default:
			return "none"
		}
	}
	for sid, p := range byStruct {
		_ = app.queries.UpsertCorpStructureRig(ctx, db.UpsertCorpStructureRigParams{
			StructureID: sid,
			CorpID:      corpID,
			MeRig:       tierStr(p.me),
			TeRig:       tierStr(p.te),
			RigsKnown:   true,
		})
	}
	app.storeCorpStructureRigSlots(ctx, ch, corpID)
}

// corpRigQuerier is the read surface shared by pgx.Tx and the pool.
type corpRigQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// corpRigSourceKind reports whether kind is one side of the exact rig
// observation pair (authorized corporation structures + assets).
func corpRigSourceKind(kind string) bool {
	return kind == esi.SnapCorpStructures || kind == esi.SnapCorpAssets
}

// corpRigKindGranted reports whether the recorded OAuth grant set permits
// kind. A character with no recorded grants is unknown, not locked, the
// same plan semantics as kindExcludedByGrants elsewhere.
func corpRigKindGranted(scopes, kind string) bool {
	return !kindExcludedByGrants(scopeSet(scopes), kind)
}

// corpRigRolesPermit reports whether a stored roles payload permits kind.
// Missing, unreadable or legacy roles data is unknown and does not deny;
// a readable roles snapshot lacking every required role does.
func corpRigRolesPermit(raw string, corpID int64, kind string) bool {
	required := corpKindRequiredRoles(kind)
	if len(required) == 0 {
		return true
	}
	if npcCorporation(corpID) {
		return false
	}
	if strings.TrimSpace(raw) == "" {
		return true
	}
	var roles esi.CharacterRoles
	if json.Unmarshal([]byte(raw), &roles) != nil {
		return true
	}
	for _, held := range roles.Roles {
		if slices.Contains(required, held) {
			return true
		}
	}
	return false
}

func loadCorpRolesPayload(ctx context.Context, q corpRigQuerier, characterID int64) string {
	var raw string
	err := q.QueryRow(ctx, `SELECT payload FROM character_snapshots WHERE character_id = $1 AND kind = $2`,
		characterID, esi.SnapCorpRoles).Scan(&raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("worker: read corporation roles for character %d: %v", characterID, err)
	}
	return raw
}

type corpRigSnapshotSource struct {
	Payload   string
	FetchedAt time.Time
	Scopes    string
}

// loadAuthorizedCorpRigSnapshot returns one half of the exact rig
// observation source only for a currently linked character whose current
// corporation mapping, recorded allowed access decision, current OAuth
// grant and current role snapshot all authorize it. Legacy unlabelled
// snapshots never qualify.
func (app *Application) loadAuthorizedCorpRigSnapshot(ctx context.Context, q corpRigQuerier, ch db.Character, corpID int64, kind string) (corpRigSnapshotSource, bool) {
	var src corpRigSnapshotSource
	if corpID <= 0 || ch.CharacterID <= 0 {
		return src, false
	}
	err := q.QueryRow(ctx, `
		SELECT s.payload, s.fetched_at, c.scopes
		FROM character_snapshots s
		JOIN character_corporations m ON m.character_id = s.character_id
		JOIN characters c ON c.character_id = s.character_id
		JOIN corp_snapshot_access a ON a.character_id = s.character_id
		  AND a.corporation_id = m.corporation_id AND a.kind = s.kind AND a.allowed
		WHERE s.character_id = $1 AND s.kind = $2 AND s.corporation_id = $3
		  AND m.corporation_id = $3 AND c.link_state = 'ok'`,
		ch.CharacterID, kind, corpID).Scan(&src.Payload, &src.FetchedAt, &src.Scopes)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("worker: load authorized %s snapshot for corporation %d character %d: %v", kind, corpID, ch.CharacterID, err)
		}
		return src, false
	}
	if !corpRigKindGranted(src.Scopes, kind) || !corpRigKindGranted(ch.Scopes, kind) {
		return src, false
	}
	if !corpRigRolesPermit(loadCorpRolesPayload(ctx, q, ch.CharacterID), corpID, kind) {
		return src, false
	}
	return src, true
}

// loadAuthorizedCorpRigSnapshotPair requires the same character to hold
// current joint structures + assets authorization and verified snapshots
// for corpID.
func (app *Application) loadAuthorizedCorpRigSnapshotPair(ctx context.Context, q corpRigQuerier, ch db.Character, corpID int64) (structures, assets corpRigSnapshotSource, ok bool) {
	structures, ok = app.loadAuthorizedCorpRigSnapshot(ctx, q, ch, corpID, esi.SnapCorpStructures)
	if !ok {
		return structures, assets, false
	}
	assets, ok = app.loadAuthorizedCorpRigSnapshot(ctx, q, ch, corpID, esi.SnapCorpAssets)
	if !ok {
		return structures, assets, false
	}
	return structures, assets, true
}

// loadAuthorizedCorpSnapshot decodes one authorized corporation snapshot
// for exact observation use. Kept for callers that need a single half.
func (app *Application) loadAuthorizedCorpSnapshot(ctx context.Context, ch db.Character, corpID int64, kind string, out any) bool {
	src, ok := app.loadAuthorizedCorpRigSnapshot(ctx, app.pool, ch, corpID, kind)
	if !ok {
		return false
	}
	return json.Unmarshal([]byte(src.Payload), out) == nil
}

func corpRigSourceStamp(structures, assets time.Time) time.Time {
	if assets.After(structures) {
		return assets
	}
	return structures
}

func (app *Application) recordExcludedCorpRigAccess(ctx context.Context, ch db.Character, corpID int64, kind string) {
	mapping, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil || mapping.CorporationID != corpID {
		return
	}
	app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corpID, mapping.MembershipGeneration, kind, false, time.Now().UTC())
}

// corpHasValidRigReader reports whether at least one currently linked
// character has a current corporation mapping, current recorded grants,
// current role snapshot, recorded allowed access and verified snapshots
// for both structures and assets. It delegates to the schema 267 SQL
// helper so worker cleanup and database triggers share one definition;
// other valid readers preserve the corporation's observations when one
// reader loses access.
func (app *Application) corpHasValidRigReader(ctx context.Context, q corpRigQuerier, corpID int64) (bool, error) {
	var valid bool
	err := q.QueryRow(ctx, `SELECT corp_rig_slots_has_valid_reader($1::bigint)`, corpID).Scan(&valid)
	return valid, err
}

func lockCorpStructureRigSlotsTx(ctx context.Context, tx pgx.Tx, corpID int64) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('corp-structure-rig-slots:' || $1::bigint::text, 0))`, corpID)
	return err
}

func clearCorpStructureRigSlotsIfNoValidReaderTx(ctx context.Context, app *Application, tx pgx.Tx, corpID int64) error {
	valid, err := app.corpHasValidRigReader(ctx, tx, corpID)
	if err != nil {
		return err
	}
	if valid {
		return nil
	}
	_, err = tx.Exec(ctx, `DELETE FROM corp_structure_rig_slots WHERE corp_id = $1`, corpID)
	return err
}

type corpRigSlot struct {
	StructureID int64
	Slot        int16
	RigTypeID   int64
}

// extractCorpIndustryRigSlots keeps exact RigSlot0..2 rigs fitted to the
// corporation's tracked refineries and engineering complexes. Flags are
// matched exactly so hull slots, cargo and other prefixes are ignored.
func extractCorpIndustryRigSlots(structs esi.CorpStructures, items []esi.Asset, corpID int64) []corpRigSlot {
	tracked := make(map[int64]bool, len(structs))
	for _, s := range structs {
		if s.CorporationID != 0 && s.CorporationID != corpID {
			continue
		}
		switch s.TypeID {
		case 35835, 35836, 35825, 35826, 35827:
			tracked[s.StructureID] = true
		}
	}
	byStructure := make(map[int64]map[int16]int64)
	for _, a := range items {
		if !tracked[a.LocationID] || a.TypeID <= 0 {
			continue
		}
		var slot int16
		switch a.LocationFlag {
		case "RigSlot0":
			slot = 0
		case "RigSlot1":
			slot = 1
		case "RigSlot2":
			slot = 2
		default:
			continue
		}
		if byStructure[a.LocationID] == nil {
			byStructure[a.LocationID] = make(map[int16]int64)
		}
		byStructure[a.LocationID][slot] = a.TypeID
	}
	structureIDs := make([]int64, 0, len(byStructure))
	for sid := range byStructure {
		structureIDs = append(structureIDs, sid)
	}
	sort.Slice(structureIDs, func(i, j int) bool { return structureIDs[i] < structureIDs[j] })
	var out []corpRigSlot
	for _, sid := range structureIDs {
		slots := byStructure[sid]
		slotIDs := make([]int16, 0, len(slots))
		for slot := range slots {
			slotIDs = append(slotIDs, slot)
		}
		sort.Slice(slotIDs, func(i, j int) bool { return slotIDs[i] < slotIDs[j] })
		for _, slot := range slotIDs {
			out = append(out, corpRigSlot{StructureID: sid, Slot: slot, RigTypeID: slots[slot]})
		}
	}
	return out
}

// storeCorpStructureRigSlots replaces one corporation's exact observed
// rig slots from a complete, currently authorized joint structures+assets
// snapshot pair. Both snapshots must decode as arrays (an empty structures
// snapshot is complete and removes the corporation's old observations).
// The replacement is transaction-scoped per corporation and guarded by a
// per-corporation source-stamp watermark, so an older authorized pair
// cannot resurrect slots removed by a newer pair or an empty replacement.
// When the acting reader is not authorized, observations are cleared only
// if no other valid reader remains.
func (app *Application) storeCorpStructureRigSlots(ctx context.Context, ch db.Character, corpID int64) {
	if corpID <= 0 {
		return
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		logging.Errorf("worker: begin exact rig slots for corporation %d: %v", corpID, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := lockCorpStructureRigSlotsTx(ctx, tx, corpID); err != nil {
		logging.Errorf("worker: lock exact rig slots for corporation %d: %v", corpID, err)
		return
	}
	structuresSrc, assetsSrc, ok := app.loadAuthorizedCorpRigSnapshotPair(ctx, tx, ch, corpID)
	if !ok {
		// The acting reader no longer holds current joint authorization.
		// Preserve the observations if another valid reader still can,
		// otherwise remove them. Record the acting reader's in-memory
		// grant loss too so the same validity check sees it.
		if ch.Scopes != "" {
			for _, kind := range []string{esi.SnapCorpStructures, esi.SnapCorpAssets} {
				if kindExcludedByGrants(scopeSet(ch.Scopes), kind) {
					if _, err := tx.Exec(ctx, `UPDATE corp_snapshot_access
						SET allowed = false, checked_at = now()
						WHERE character_id = $1 AND corporation_id = $2 AND kind = $3`,
						ch.CharacterID, corpID, kind); err != nil {
						logging.Errorf("worker: record revoked %s grant for character %d corporation %d: %v", kind, ch.CharacterID, corpID, err)
					}
				}
			}
		}
		if err := clearCorpStructureRigSlotsIfNoValidReaderTx(ctx, app, tx, corpID); err != nil {
			logging.Errorf("worker: check exact rig slot readers for corporation %d: %v", corpID, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			logging.Errorf("worker: commit exact rig slot cleanup for corporation %d: %v", corpID, err)
		}
		return
	}
	var structs esi.CorpStructures
	if strings.TrimSpace(structuresSrc.Payload) == "null" || json.Unmarshal([]byte(structuresSrc.Payload), &structs) != nil {
		logging.Errorf("worker: decode authorized structures snapshot for corporation %d: malformed payload", corpID)
		return
	}
	var items []esi.Asset
	if strings.TrimSpace(assetsSrc.Payload) == "null" || json.Unmarshal([]byte(assetsSrc.Payload), &items) != nil {
		logging.Errorf("worker: decode authorized assets snapshot for corporation %d: malformed payload", corpID)
		return
	}

	var lastStructures, lastAssets time.Time
	err = tx.QueryRow(ctx, `SELECT structures_fetched_at, assets_fetched_at
		FROM corp_structure_rig_slot_state WHERE corp_id = $1`, corpID).Scan(&lastStructures, &lastAssets)
	haveState := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("worker: read exact rig slot source state for corporation %d: %v", corpID, err)
		return
	}
	// Reject a pair that is older in either component, or not newer at
	// all, so an older authorized snapshot pair cannot resurrect slots
	// removed by a newer pair or a newer empty replacement.
	if haveState {
		if structuresSrc.FetchedAt.Before(lastStructures) || assetsSrc.FetchedAt.Before(lastAssets) ||
			(!structuresSrc.FetchedAt.After(lastStructures) && !assetsSrc.FetchedAt.After(lastAssets)) {
			return
		}
	}

	slots := extractCorpIndustryRigSlots(structs, items, corpID)
	if _, err := tx.Exec(ctx, `DELETE FROM corp_structure_rig_slots WHERE corp_id = $1`, corpID); err != nil {
		logging.Errorf("worker: clear exact rig slots for corporation %d: %v", corpID, err)
		return
	}
	stamp := corpRigSourceStamp(structuresSrc.FetchedAt, assetsSrc.FetchedAt)
	for _, slot := range slots {
		if _, err := tx.Exec(ctx, `
			INSERT INTO corp_structure_rig_slots
				(structure_id, corp_id, slot, rig_type_id, updated_at,
				 source_character_id, structures_fetched_at, assets_fetched_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (structure_id, slot) DO UPDATE SET
				corp_id = EXCLUDED.corp_id,
				rig_type_id = EXCLUDED.rig_type_id,
				updated_at = EXCLUDED.updated_at,
				source_character_id = EXCLUDED.source_character_id,
				structures_fetched_at = EXCLUDED.structures_fetched_at,
				assets_fetched_at = EXCLUDED.assets_fetched_at`,
			slot.StructureID, corpID, slot.Slot, slot.RigTypeID, stamp,
			ch.CharacterID, structuresSrc.FetchedAt, assetsSrc.FetchedAt); err != nil {
			logging.Errorf("worker: store exact rig slot for structure %d corporation %d: %v", slot.StructureID, corpID, err)
			return
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO corp_structure_rig_slot_state
			(corp_id, structures_fetched_at, assets_fetched_at, source_character_id, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (corp_id) DO UPDATE SET
			structures_fetched_at = EXCLUDED.structures_fetched_at,
			assets_fetched_at = EXCLUDED.assets_fetched_at,
			source_character_id = EXCLUDED.source_character_id,
			updated_at = EXCLUDED.updated_at`,
		corpID, structuresSrc.FetchedAt, assetsSrc.FetchedAt, ch.CharacterID, stamp); err != nil {
		logging.Errorf("worker: store exact rig slot source state for corporation %d: %v", corpID, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("worker: commit exact rig slots for corporation %d: %v", corpID, err)
	}
}

// clearCorpStructureRigSlotsIfNoStructuresAccess removes observed exact
// slots for corpID when no currently linked character holds current joint
// structures + assets authorization (mapping, grants, roles, access and
// verified snapshots). Other valid readers preserve the observations and
// other corporations are untouched. The source watermark is retained so
// an older authorized snapshot pair cannot resurrect the removed slots.
func (app *Application) clearCorpStructureRigSlotsIfNoStructuresAccess(ctx context.Context, corpID int64) {
	if corpID <= 0 {
		return
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		logging.Errorf("worker: begin clearing exact rig slots for corporation %d: %v", corpID, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := lockCorpStructureRigSlotsTx(ctx, tx, corpID); err != nil {
		logging.Errorf("worker: lock exact rig slots for corporation %d: %v", corpID, err)
		return
	}
	if err := clearCorpStructureRigSlotsIfNoValidReaderTx(ctx, app, tx, corpID); err != nil {
		logging.Errorf("worker: check exact rig slot readers for corporation %d: %v", corpID, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("worker: commit clearing exact rig slots for corporation %d: %v", corpID, err)
	}
}

// isManufacturingRigGroup reports whether an SDE group holds Standup
// manufacturing rigs (M-Set 1816..1841, L-Set 1850..1862, XL-Set
// 1867..1869), excluding research, copy and invention rigs.
func isManufacturingRigGroup(g int64) bool {
	return (g >= 1816 && g <= 1841) || (g >= 1850 && g <= 1862) || (g >= 1867 && g <= 1869)
}

// reactorRigTier maps Standup Reactor rig type IDs to (ME tier, TE tier)
// where 0=none, 1=T1, 2=T2. L-Set Tatara rigs apply to both ME and TE.
func reactorRigTier(typeID int64) (me, te int) {
	switch typeID {
	case 46496: // Standup L-Set Reactor Efficiency I
		return 1, 1
	case 46497: // Standup L-Set Reactor Efficiency II
		return 2, 2
	case 46486, 46490, 46494: // Standup M-Set Composite/Hybrid/Biochemical ME I
		return 1, 0
	case 46487, 46491, 46495: // Standup M-Set Composite/Hybrid/Biochemical ME II
		return 2, 0
	case 46484, 46488, 46492: // Standup M-Set Composite/Hybrid/Biochemical TE I
		return 0, 1
	case 46485, 46489, 46493: // Standup M-Set Composite/Hybrid/Biochemical TE II
		return 0, 2
	default:
		return 0, 0
	}
}

// corpAssetNameSplitCalls bounds the extra names calls one pass may
// spend finding the items that fail a batch: about two per halving,
// so one bad item in a full batch of 1,000 is found well inside it.
const corpAssetNameSplitCalls = 24

// fetchCorpAssetNamesIsolating asks for the names of ids. ESI
// rejects the whole batch with a 404 when even one item no longer
// resolves, so a rejected batch is split in halves and each asked
// again, down to the items that fail alone, which come back in
// invalid. The splitting spends from *splits; once that is gone the
// rejection is returned as it came.
func (app *Application) fetchCorpAssetNamesIsolating(ctx context.Context, ch db.Character, corpID int64, ids []int64, splits *int) (names []esi.AssetName, resolvedIDs []int64, invalid []int64, err error) {
	names, err = app.esi.FetchCorpAssetNames(ctx, ch, corpID, ids)
	if err == nil {
		return names, ids, nil, nil
	}
	if code, ok := esi.StatusCode(err); !ok || code != http.StatusNotFound {
		return nil, nil, nil, err
	}
	if len(ids) == 1 {
		return nil, nil, ids, nil
	}
	if *splits < 2 {
		return nil, nil, nil, err
	}
	*splits -= 2
	mid := len(ids) / 2
	for _, half := range [][]int64{ids[:mid], ids[mid:]} {
		n, okIDs, bad, herr := app.fetchCorpAssetNamesIsolating(ctx, ch, corpID, half, splits)
		names = append(names, n...)
		resolvedIDs = append(resolvedIDs, okIDs...)
		invalid = append(invalid, bad...)
		if herr != nil {
			return names, resolvedIDs, invalid, herr
		}
	}
	return names, resolvedIDs, invalid, nil
}

// warmCorpKillmailDetails warms killmail detail payloads for the
// corporation's recent list into the shared killmail_details
// store, same bound and contract as the character pass.
func (app *Application) warmCorpKillmailDetails(ctx context.Context, ch db.Character) (fetched int, limited bool) {
	return app.warmKillmailDetailsFor(ctx, ch, esi.SnapCorpKillmails)
}
