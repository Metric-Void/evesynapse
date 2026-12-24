package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

type pipelineHangarKey struct {
	LocationID int64
	Division   int32 // 0 personal; 1–7 corporation
}

// pipelineAssetTimeKey identifies one owner's selected site/division key so
// snapshots for different owners at the same location cannot overwrite each
// other.
type pipelineAssetTimeKey struct {
	OwnerID    int64
	Corporate  bool
	LocationID int64
	Division   int32
}

// pipelineAssetOwnerKey identifies one authorized asset owner independently of
// the account that read it; request-local reuse also checks the account/user.
type pipelineAssetOwnerKey struct {
	Corporate bool
	OwnerID   int64
}

type pipelineRequestAssetSnapshot struct {
	fetchedAt time.Time
	items     []esi.Asset
}

// pipelineOwnerAssetSnapshot is one authorized owner's asset snapshot with its
// structural containment tree (or validation error) for this request. Items
// are always a request-owned copy; tree is immutable cached structure.
type pipelineOwnerAssetSnapshot struct {
	Items     []esi.Asset
	FetchedAt time.Time
	tree      *pipelineAssetTree
	treeErr   error
}

// pipelineRequestAssets holds asset snapshots already read, authorized and
// JSON-decoded for selected stock during one pipelineConvertedSupply call.
// It is intentionally request-local: no cache lifetime exists beyond that call
// and lookups require the same account and exact owner/kind. Items are read
// only for job output-site resolution; stock and incoming selection remain
// independent.
type pipelineRequestAssets struct {
	userID int64
	owners map[pipelineAssetOwnerKey]pipelineRequestAssetSnapshot
}

func newPipelineRequestAssets(userID int64) *pipelineRequestAssets {
	return &pipelineRequestAssets{
		userID: userID,
		owners: make(map[pipelineAssetOwnerKey]pipelineRequestAssetSnapshot),
	}
}

func (r *pipelineRequestAssets) remember(userID int64, corporate bool, ownerID int64, fetchedAt time.Time, items []esi.Asset) {
	if r == nil || userID <= 0 || r.userID != userID || ownerID <= 0 || items == nil {
		return
	}
	if r.owners == nil {
		r.owners = make(map[pipelineAssetOwnerKey]pipelineRequestAssetSnapshot)
	}
	r.owners[pipelineAssetOwnerKey{Corporate: corporate, OwnerID: ownerID}] = pipelineRequestAssetSnapshot{
		fetchedAt: fetchedAt,
		items:     items,
	}
}

func (r *pipelineRequestAssets) lookup(userID int64, corporate bool, ownerID int64) ([]esi.Asset, time.Time, bool) {
	if r == nil || userID <= 0 || r.userID != userID || ownerID <= 0 {
		return nil, time.Time{}, false
	}
	snapshot, ok := r.owners[pipelineAssetOwnerKey{Corporate: corporate, OwnerID: ownerID}]
	if !ok || snapshot.items == nil {
		return nil, time.Time{}, false
	}
	return snapshot.items, snapshot.fetchedAt, true
}

// pipelineStockLot retains source identity even when several owners have
// stock at the same location. Authorization and snapshot completeness must
// be established by the caller before passing items here.
type pipelineStockLot struct {
	OwnerID   int64
	Corporate bool
	ItemID    int64
	Division  int32
	Lot       pipeline.Lot
}

type pipelineStockSnapshot struct {
	Lots []pipelineStockLot
	// StockLots is the typed conversion input for the same selected holdings,
	// preserving owner, physical site, selected branch/division and type.
	StockLots []pipeline.StockLot
	// AssetTimes records the snapshot timestamp for each selected authorized
	// owner/site/division key, including empty hangars.
	AssetTimes map[pipelineAssetTimeKey]time.Time
	Complete   bool
	Notes      []string
	Oldest     time.Time
}

type pipelineAssetBranchRow struct {
	Kind       string
	OwnerID    int64
	LocationID int64
	BranchID   int64
	Included   bool
}

func pipelineUndefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

// pipelineAssetBranchRows reads personal branch overrides. The table is an
// additive projection introduced with migration 272; before that rollout step
// the absence of the table is equivalent to no overrides.
func (app *Application) pipelineAssetBranchRows(ctx context.Context, userID int64) ([]pipelineAssetBranchRow, error) {
	rows, err := app.pool.Query(ctx, `SELECT owner_kind,owner_id,location_id,branch_id,included
		FROM pipeline_asset_branches WHERE user_id=$1
		ORDER BY owner_kind,owner_id,location_id,branch_id`, userID)
	if err != nil {
		if pipelineUndefinedTable(err) {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []pipelineAssetBranchRow
	for rows.Next() {
		var row pipelineAssetBranchRow
		if err := rows.Scan(&row.Kind, &row.OwnerID, &row.LocationID, &row.BranchID, &row.Included); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (app *Application) pipelineHangarKeysFor(ctx context.Context, userID int64, kind string, ownerID int64) (map[pipelineHangarKey]bool, error) {
	rows, err := app.pool.Query(ctx, `SELECT location_id,division FROM pipeline_hangar_sources
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3
		ORDER BY location_id,division`, userID, kind, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[pipelineHangarKey]bool)
	for rows.Next() {
		var key pipelineHangarKey
		if err := rows.Scan(&key.LocationID, &key.Division); err != nil {
			return nil, err
		}
		out[key] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// pipelineOwnerAssets reads one owner's authorized asset snapshot. It returns
// a user-facing notice instead of an error for missing grants, unlinked
// characters or an absent snapshot; only storage failures are errors.
func (app *Application) pipelineOwnerAssets(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]esi.Asset, time.Time, string, bool, error) {
	snap, notice, ok, err := app.pipelineOwnerAssetSnapshot(ctx, userID, corporate, ownerID)
	if err != nil || !ok {
		return nil, snap.FetchedAt, notice, false, err
	}
	return snap.Items, snap.FetchedAt, "", true, nil
}

// pipelineOwnerAssetSnapshot is the tree-aware form of pipelineOwnerAssets.
// Authorization, grants and snapshot provenance are rechecked on every call;
// only the expensive payload decode and structural containment tree are
// reused through the content-addressed pipeline snapshot cache. Returned Items
// are a copy owned by the caller.
func (app *Application) pipelineOwnerAssetSnapshot(ctx context.Context, userID int64, corporate bool, ownerID int64) (pipelineOwnerAssetSnapshot, string, bool, error) {
	if userID <= 0 || ownerID <= 0 {
		return pipelineOwnerAssetSnapshot{}, "Invalid asset owner.", false, nil
	}
	var payload []byte
	var fetchedAt time.Time
	kind := esi.SnapAssets
	if corporate {
		kind = esi.SnapCorpAssets
		snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, ownerID, esi.SnapCorpAssets)
		if err != nil {
			return pipelineOwnerAssetSnapshot{}, "", false, err
		}
		if !ok {
			return pipelineOwnerAssetSnapshot{}, "Corporation asset access or a verified snapshot is unavailable. Check grants and sync.", false, nil
		}
		payload, fetchedAt = snap.Payload, snap.FetchedAt
	} else {
		ch, err := app.queries.GetCharacter(ctx, ownerID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return pipelineOwnerAssetSnapshot{}, "Character is not linked to this account.", false, nil
			}
			return pipelineOwnerAssetSnapshot{}, "", false, err
		}
		if ch.UserID != userID || (ch.LinkState != "" && ch.LinkState != "ok") || !characterHasScope(ch, "esi-assets.read_assets.v1") {
			return pipelineOwnerAssetSnapshot{}, "Relink this pilot with asset access.", false, nil
		}
		state, detail, _ := app.corpKindState(ctx, ownerID, esi.SnapAssets)
		if state == fetchStateRoleMissing || (state == fetchStateError && refusalDetail(detail)) {
			return pipelineOwnerAssetSnapshot{}, "Asset access was refused for this pilot.", false, nil
		}
		snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ownerID, Kind: esi.SnapAssets})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return pipelineOwnerAssetSnapshot{}, "Waiting for the first asset sync.", false, nil
			}
			return pipelineOwnerAssetSnapshot{}, "", false, err
		}
		payload, fetchedAt = []byte(snap.Payload), snap.FetchedAt
	}
	cached, err := app.pipelineAssetSnapshotFromPayload(userID, corporate, ownerID, kind, payload)
	if err != nil {
		return pipelineOwnerAssetSnapshot{FetchedAt: fetchedAt}, "Invalid asset snapshot. Waiting for sync.", false, nil
	}
	return pipelineOwnerAssetSnapshot{
		Items:     clonePipelineAssets(cached.items),
		FetchedAt: fetchedAt,
		tree:      cached.tree,
		treeErr:   cached.treeErr,
	}, "", true, nil
}

// pipelineResolveCachedAssets applies the current request's selection rules to
// a snapshot whose structural tree may have been cached. The validation error
// from tree construction is surfaced here, after classification, matching the
// uncached resolution order.
func pipelineResolveCachedAssets(ownerID int64, corporate bool, snap pipelineOwnerAssetSnapshot, meta map[int64]pipelineAssetTypeInfo, rules pipelineAssetRules, tracked map[int64]bool, verify pipelineSiteVerifier, strict bool) (pipelineAssetResolution, error) {
	if ownerID <= 0 {
		return pipelineAssetResolution{}, fmt.Errorf("invalid asset owner")
	}
	if snap.treeErr != nil {
		return pipelineAssetResolution{}, snap.treeErr
	}
	return pipelineResolveAssetTree(ownerID, corporate, snap.tree, meta, rules, tracked, verify, strict)
}

// pipelineSelectedStock rechecks ownership, scope and corporation provenance
// whenever selected sources are read. No ESI request is made here. It reads
// both legacy site/division selections and personal branch overrides.
func (app *Application) pipelineSelectedStock(ctx context.Context, userID int64, tracked map[int64]bool) (pipelineStockSnapshot, error) {
	return app.pipelineSelectedStockWithAssets(ctx, userID, tracked, nil)
}

func (app *Application) pipelineSelectedStockWithAssets(ctx context.Context, userID int64, tracked map[int64]bool, requestAssets *pipelineRequestAssets) (pipelineStockSnapshot, error) {
	out := pipelineStockSnapshot{Complete: true, AssetTimes: make(map[pipelineAssetTimeKey]time.Time)}
	if userID <= 0 {
		return pipelineStockSnapshot{}, fmt.Errorf("invalid account")
	}
	type owner struct {
		kind string
		id   int64
	}
	hangars := map[owner]map[pipelineHangarKey]bool{}
	overrides := map[owner]map[int64]map[int64]bool{}
	var owners []owner
	addOwner := func(src owner) {
		if hangars[src] == nil {
			hangars[src] = make(map[pipelineHangarKey]bool)
			owners = append(owners, src)
		}
	}
	rows, err := app.pool.Query(ctx, `SELECT owner_kind,owner_id,location_id,division FROM pipeline_hangar_sources WHERE user_id=$1
		ORDER BY owner_kind,owner_id,location_id,division`, userID)
	if err != nil {
		return pipelineStockSnapshot{}, err
	}
	for rows.Next() {
		var src owner
		var key pipelineHangarKey
		if err := rows.Scan(&src.kind, &src.id, &key.LocationID, &key.Division); err != nil {
			rows.Close()
			return pipelineStockSnapshot{}, err
		}
		addOwner(src)
		hangars[src][key] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return pipelineStockSnapshot{}, err
	}
	branchRows, err := app.pipelineAssetBranchRows(ctx, userID)
	if err != nil {
		return pipelineStockSnapshot{}, err
	}
	for _, row := range branchRows {
		// Branch overrides are defined for personal owners only; corporate
		// selections remain the location x division matrix.
		if row.Kind != "character" {
			continue
		}
		src := owner{kind: row.Kind, id: row.OwnerID}
		addOwner(src)
		if overrides[src] == nil {
			overrides[src] = make(map[int64]map[int64]bool)
		}
		if overrides[src][row.LocationID] == nil {
			overrides[src][row.LocationID] = make(map[int64]bool)
		}
		overrides[src][row.LocationID][row.BranchID] = row.Included
	}
	sort.Slice(owners, func(i, j int) bool {
		if owners[i].kind != owners[j].kind {
			return owners[i].kind < owners[j].kind
		}
		return owners[i].id < owners[j].id
	})
	verify := app.pipelineSiteVerifier(ctx, userID)
	for _, src := range owners {
		corporate := src.kind == "corporation"
		snap, _, ok, err := app.pipelineOwnerAssetSnapshot(ctx, userID, corporate, src.id)
		if err != nil {
			return pipelineStockSnapshot{}, err
		}
		if !ok {
			out.Complete = false
			out.Notes = append(out.Notes, fmt.Sprintf("%s %d asset access or snapshot unavailable", src.kind, src.id))
			continue
		}
		items, fetchedAt := snap.Items, snap.FetchedAt
		requestAssets.remember(userID, corporate, src.id, fetchedAt, items)
		meta, err := app.pipelineAssetMeta(ctx, items)
		if err != nil {
			out.Complete = false
			out.Notes = append(out.Notes, fmt.Sprintf("%s %d asset classification unavailable", src.kind, src.id))
			continue
		}
		rules := pipelineAssetRules{Hangars: hangars[src], Overrides: overrides[src]}
		resolved, err := pipelineResolveCachedAssets(src.id, corporate, snap, meta, rules, tracked, verify, true)
		if err != nil {
			out.Complete = false
			out.Notes = append(out.Notes, fmt.Sprintf("%s %d asset snapshot invalid", src.kind, src.id))
			continue
		}
		for key := range hangars[src] {
			out.AssetTimes[pipelineAssetTimeKey{
				OwnerID: src.id, Corporate: corporate, LocationID: key.LocationID, Division: key.Division,
			}] = fetchedAt
		}
		if !corporate {
			for locationID := range overrides[src] {
				out.AssetTimes[pipelineAssetTimeKey{
					OwnerID: src.id, Corporate: false, LocationID: locationID, Division: 0,
				}] = fetchedAt
			}
		}
		for _, lot := range resolved.Lots {
			out.Lots = append(out.Lots, pipelineStockLot{
				OwnerID: src.id, Corporate: corporate, ItemID: lot.Asset.ItemID, Division: lot.Division,
				Lot: pipeline.Lot{TypeID: lot.Asset.TypeID, LocationID: lot.SiteID, Kind: pipeline.Hangar, Quantity: lot.Asset.Quantity},
			})
			out.StockLots = append(out.StockLots, pipeline.StockLot{
				LotID: lot.Asset.ItemID, OwnerKind: src.kind, OwnerID: src.id,
				SiteID: lot.SiteID, HangarID: lot.SelectedBranch, DivisionID: int64(lot.Division),
				TypeID: lot.Asset.TypeID, Quantity: lot.Asset.Quantity,
			})
		}
		if out.Oldest.IsZero() || fetchedAt.Before(out.Oldest) {
			out.Oldest = fetchedAt
		}
	}
	return out, nil
}

// pipelineHangarLots resolves nested inventory to explicitly selected
// physical hangars. It rejects malformed or cyclic snapshots rather than
// presenting a partial projection as complete.
func pipelineHangarLots(ownerID int64, corporate bool, items []esi.Asset, selected map[pipelineHangarKey]bool, tracked map[int64]bool) ([]pipelineStockLot, error) {
	if ownerID <= 0 || items == nil {
		return nil, fmt.Errorf("invalid asset source")
	}
	resolved, err := pipelineResolveAssets(ownerID, corporate, items, nil, pipelineAssetRules{Hangars: selected}, tracked, pipelineLegacySiteVerifier, false)
	if err != nil {
		return nil, err
	}
	var out []pipelineStockLot
	for _, lot := range resolved.Lots {
		out = append(out, pipelineStockLot{
			OwnerID: ownerID, Corporate: corporate, ItemID: lot.Asset.ItemID, Division: lot.Division,
			Lot: pipeline.Lot{TypeID: lot.Asset.TypeID, LocationID: lot.SiteID, Kind: pipeline.Hangar, Quantity: lot.Asset.Quantity},
		})
	}
	return out, nil
}
