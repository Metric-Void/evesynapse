package industryfac

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

// ObservedRigSlot is one exact rig slot read from corporation structure
// observations. It is provenance read from observed snapshots only and
// must never be copied into user_industry_facilities or
// industry_facility_rigs: user-defined facilities are separate from
// detected corporation structures. HullTypeID and SystemID come from the
// authorized verified corporation structures snapshot, not from any saved
// user facility mapping.
type ObservedRigSlot struct {
	StructureID int64
	CorpID      int64
	Slot        int
	RigTypeID   int64
	UpdatedAt   time.Time
	HullTypeID  int64
	SystemID    int64
}

type observedRigQueryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

type observedStructureMeta struct {
	HullTypeID int64
	SystemID   int64
}

// authorizedObservedStructuresSQL returns structures-snapshot payloads only
// for a verified current corporation membership of userID with allowed
// access records for both structures and assets. Lost membership, revoked or
// missing access, unprovenanced snapshots and missing snapshot rows all fail
// closed by producing no rows. Current OAuth grants and readable roles use
// the same SQL predicates as migration 267's reader-validity rule; empty or
// missing grant/role records remain unknown, not locked.
const authorizedObservedStructuresSQL = `SELECT st.payload
FROM characters c
JOIN character_corporations m ON m.character_id = c.character_id
JOIN corp_snapshot_access a_st ON a_st.character_id = m.character_id
 AND a_st.corporation_id = m.corporation_id AND a_st.kind = $3 AND a_st.allowed
JOIN corp_snapshot_access a_as ON a_as.character_id = m.character_id
 AND a_as.corporation_id = m.corporation_id AND a_as.kind = $4 AND a_as.allowed
JOIN character_snapshots st ON st.character_id = m.character_id
 AND st.corporation_id = m.corporation_id AND st.kind = $3
JOIN character_snapshots ast ON ast.character_id = m.character_id
 AND ast.corporation_id = m.corporation_id AND ast.kind = $4
LEFT JOIN character_snapshots r ON r.character_id = m.character_id AND r.kind = $5
WHERE c.user_id = $1 AND c.link_state = 'ok' AND m.corporation_id = $2
 AND (btrim(c.scopes) = '' OR (
   corp_scope_text_has(c.scopes, 'esi-corporations.read_structures.v1')
   AND corp_scope_text_has(c.scopes, 'esi-assets.read_corporation_assets.v1')
 ))
 AND corp_roles_payload_allows_rig_reader(r.payload)
ORDER BY st.fetched_at DESC, c.character_id`

// observedSlotsWithSourceSQL joins observed slots to the corporation's
// source watermark so only rows matching the verified source character and
// both fetched stamps are exposed. Rows predating schema 267 (NULL source)
// or left behind by a mismatched watermark fail closed.
const observedSlotsWithSourceSQL = `SELECT s.structure_id,s.corp_id,s.slot,s.rig_type_id,s.updated_at
FROM corp_structure_rig_slots s
JOIN corp_structure_rig_slot_state src
 ON src.corp_id = s.corp_id
 AND src.source_character_id = s.source_character_id
 AND src.structures_fetched_at = s.structures_fetched_at
 AND src.assets_fetched_at = s.assets_fetched_at
WHERE s.structure_id = ANY($1::bigint[])
ORDER BY s.structure_id,s.slot`

// ObservedRigSlots returns the exact rig slots observed for structureIDs,
// each carrying the corporation that owned the observation and the hull and
// system from that corporation's verified structures snapshot. Rows come
// only from the observed corporation snapshot store; this read never
// mutates user-defined facilities or their saved rig fits. It is authorized
// against the current viewer; anonymous viewers, lost membership, revoked
// access or missing verified snapshots fail closed and return no rows.
func ObservedRigSlots(ctx context.Context, deps module.Deps, structureIDs []int64) []ObservedRigSlot {
	if len(structureIDs) == 0 || deps == nil {
		return nil
	}
	viewer := deps.UserID(ctx)
	pool := deps.PGPool()
	if viewer <= 0 || pool == nil {
		return nil
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("industryfac: observed corporation rig slots: begin: %v", err)
		return nil
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	rows, err := tx.Query(ctx, observedSlotsWithSourceSQL, structureIDs)
	if err != nil {
		logging.Errorf("industryfac: observed corporation rig slots: %v", err)
		return nil
	}
	var out []ObservedRigSlot
	corpIDs := map[int64]bool{}
	for rows.Next() {
		var row ObservedRigSlot
		var slot int16
		if err := rows.Scan(&row.StructureID, &row.CorpID, &slot, &row.RigTypeID, &row.UpdatedAt); err != nil {
			rows.Close()
			return nil
		}
		row.Slot = int(slot)
		out = append(out, row)
		corpIDs[row.CorpID] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil
	}
	rows.Close()
	if len(out) == 0 {
		return nil
	}
	structuresByCorp := make(map[int64]map[int64]observedStructureMeta, len(corpIDs))
	for corpID := range corpIDs {
		structures, err := authorizedObservedStructures(ctx, tx, viewer, corpID)
		if err != nil {
			continue // fail closed for this corporation
		}
		structuresByCorp[corpID] = structures
	}
	filtered := out[:0]
	for _, row := range out {
		structures, ok := structuresByCorp[row.CorpID]
		if !ok {
			continue
		}
		meta, ok := structures[row.StructureID]
		if !ok {
			continue
		}
		row.HullTypeID, row.SystemID = meta.HullTypeID, meta.SystemID
		filtered = append(filtered, row)
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

// authorizedObservedStructures decodes the verified structures snapshots for
// one corporation that the viewer is currently authorized to read, returning
// the observed hull and system per structure.
func authorizedObservedStructures(ctx context.Context, q observedRigQueryer, userID, corpID int64) (map[int64]observedStructureMeta, error) {
	rows, err := q.Query(ctx, authorizedObservedStructuresSQL, userID, corpID, esi.SnapCorpStructures, esi.SnapCorpAssets, esi.SnapCorpRoles)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	authorized := false
	out := map[int64]observedStructureMeta{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		authorized = true
		var structs esi.CorpStructures
		if err := json.Unmarshal([]byte(raw), &structs); err != nil {
			continue
		}
		for _, s := range structs {
			if s.CorporationID != 0 && s.CorporationID != corpID {
				continue
			}
			if s.StructureID <= 0 || s.TypeID <= 0 || s.SystemID <= 0 {
				continue
			}
			meta, exists := out[s.StructureID]
			if exists && (meta.HullTypeID != s.TypeID || meta.SystemID != s.SystemID) {
				return nil, fmt.Errorf("observed structure metadata conflict")
			}
			out[s.StructureID] = observedStructureMeta{HullTypeID: s.TypeID, SystemID: s.SystemID}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !authorized {
		return nil, fmt.Errorf("observed corporation unavailable")
	}
	return out, nil
}

func loadObservedStructureRigs(ctx context.Context, tx pgx.Tx, structureID int64) (int64, []FittedRig, error) {
	rows, err := tx.Query(ctx, `SELECT s.corp_id,s.slot,s.rig_type_id
		FROM corp_structure_rig_slots s
		JOIN corp_structure_rig_slot_state src
		 ON src.corp_id = s.corp_id
		 AND src.source_character_id = s.source_character_id
		 AND src.structures_fetched_at = s.structures_fetched_at
		 AND src.assets_fetched_at = s.assets_fetched_at
		WHERE s.structure_id=$1
		ORDER BY s.slot`, structureID)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var corpID int64
	var rigs []FittedRig
	for rows.Next() {
		var rowCorp int64
		var slot int16
		var rig FittedRig
		if err := rows.Scan(&rowCorp, &slot, &rig.TypeID); err != nil {
			return 0, nil, err
		}
		if rowCorp <= 0 || rig.TypeID <= 0 {
			return 0, nil, fmt.Errorf("invalid observed rig slot")
		}
		if corpID == 0 {
			corpID = rowCorp
		} else if corpID != rowCorp {
			return 0, nil, fmt.Errorf("observed structure has ambiguous corporation provenance")
		}
		rig.Slot = int64(slot)
		rigs = append(rigs, rig)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if corpID <= 0 || len(rigs) == 0 {
		return 0, nil, fmt.Errorf("observed exact rig fit unavailable")
	}
	return corpID, rigs, nil
}

// ResolveObservedExactFit resolves product-specific exact factors for one
// observed corporation structure. Hull and system come from the viewer's
// authorized verified corporation structures snapshot, rig slots come from
// corp_structure_rig_slots, and both structures and assets access plus
// verified snapshot provenance must still exist for a linked current
// corporation member. Loss of any of those conditions fails closed.
func ResolveObservedExactFit(ctx context.Context, tx pgx.Tx, userID, structureID, productID int64, activity string) (ExactFactors, error) {
	return resolveObservedExactFit(ctx, tx, userID, structureID, productID, activity)
}

// ResolveObservedExactManufacturing resolves manufacturing factors from an
// authorized observed corporation engineering complex fit.
func ResolveObservedExactManufacturing(ctx context.Context, tx pgx.Tx, userID, structureID, productID int64) (ExactFactors, error) {
	if userID <= 0 || structureID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid observed facility request")
	}
	return resolveObservedExactFit(ctx, tx, userID, structureID, productID, "manufacturing")
}

// ResolveObservedExactReaction resolves reaction factors from an authorized
// observed corporation refinery fit. High-security systems are rejected.
func ResolveObservedExactReaction(ctx context.Context, tx pgx.Tx, userID, structureID, productID int64) (ExactFactors, error) {
	if userID <= 0 || structureID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid observed facility request")
	}
	return resolveObservedExactFit(ctx, tx, userID, structureID, productID, "reaction")
}

func resolveObservedExactFit(ctx context.Context, tx pgx.Tx, userID, structureID, productID int64, wantActivity string) (ExactFactors, error) {
	if userID <= 0 || structureID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid observed facility request")
	}
	corpID, rigs, err := loadObservedStructureRigs(ctx, tx, structureID)
	if err != nil {
		return ExactFactors{}, err
	}
	structures, err := authorizedObservedStructures(ctx, tx, userID, corpID)
	if err != nil {
		return ExactFactors{}, fmt.Errorf("observed structure unavailable: %w", err)
	}
	meta, ok := structures[structureID]
	if !ok {
		return ExactFactors{}, fmt.Errorf("observed structure unavailable")
	}
	hullID, systemID := meta.HullTypeID, meta.SystemID
	var security float64
	if err := tx.QueryRow(ctx, `SELECT security FROM sde_systems WHERE system_id=$1`, systemID).Scan(&security); err != nil {
		return ExactFactors{}, fmt.Errorf("observed system data unavailable: %w", err)
	}
	if wantActivity == "" {
		switch {
		case IsComplex(hullID):
			wantActivity = "manufacturing"
		case IsRefinery(hullID):
			wantActivity = "reaction"
		default:
			return ExactFactors{}, fmt.Errorf("observed structure has no supported exact fit")
		}
	}
	switch wantActivity {
	case "manufacturing":
		if !IsComplex(hullID) {
			return ExactFactors{}, fmt.Errorf("observed structure has no supported exact manufacturing fit")
		}
	case "reaction":
		if hullID != reactionplan.AthanorTypeID && hullID != reactionplan.TataraTypeID {
			return ExactFactors{}, fmt.Errorf("observed structure has no supported exact reaction fit")
		}
		band := string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(systemID)))
		if band == "high" {
			return ExactFactors{}, reactionplan.ErrHighsec
		}
	default:
		return ExactFactors{}, fmt.Errorf("observed structure has no supported exact fit")
	}
	return SessionFor(ctx, tx).computeExactProductFactors(ctx, wantActivity, hullID, systemID, security, rigs, productID)
}
