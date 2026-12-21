package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// SourceCell is one selected root hangar cell. Personal hangars use division
// 0; corporation offices use divisions 1 through 7.
type SourceCell struct {
	LocationID int64
	Division   int32
}

// SourceBranch refines a site's selected descendants. Included records an
// explicit selection and Included=false records an explicit exclusion; the
// distinction keeps stable rules as new hierarchy children arrive.
type SourceBranch struct {
	LocationID int64
	BranchID   int64
	Included   bool
}

// SourceJobRule is one include/exclude rule in the production hierarchy
// owner -> installer -> facility/output. Zero at a higher level is a wildcard;
// an exact positive installer/facility/output rule narrows its parent.
type SourceJobRule struct {
	InstallerID int64
	FacilityID  int64
	OutputID    int64
	Included    bool
}

// SourceRules is the complete stored source selection for one owner. Cells and
// Branches describe the asset side; Jobs, IncludedJobs and ExcludedJobs
// describe the production side. The two sides are saved independently.
type SourceRules struct {
	Cells        []SourceCell
	Branches     []SourceBranch
	Jobs         []SourceJobRule
	IncludedJobs []int64
	ExcludedJobs []int64
}

func validSourceOwnerKind(kind string) bool {
	return kind == "character" || kind == "corporation"
}

func validateSourceOwner(kind string, ownerID int64) error {
	if ownerID <= 0 || !validSourceOwnerKind(kind) {
		return fmt.Errorf("invalid source owner")
	}
	return nil
}

func validateSourceCells(kind string, cells []SourceCell) error {
	seen := make(map[SourceCell]bool, len(cells))
	for _, cell := range cells {
		if cell.LocationID <= 0 ||
			(kind == "character" && cell.Division != 0) ||
			(kind == "corporation" && (cell.Division < 1 || cell.Division > 7)) {
			return fmt.Errorf("invalid source cell")
		}
		if seen[cell] {
			return fmt.Errorf("duplicate source cell")
		}
		seen[cell] = true
	}
	return nil
}

func validateSourceBranches(branches []SourceBranch) error {
	type branchKey struct {
		locationID int64
		branchID   int64
	}
	seen := make(map[branchKey]bool, len(branches))
	for _, branch := range branches {
		if branch.LocationID <= 0 || branch.BranchID <= 0 {
			return fmt.Errorf("invalid source branch")
		}
		key := branchKey{locationID: branch.LocationID, branchID: branch.BranchID}
		if seen[key] {
			return fmt.Errorf("duplicate source branch")
		}
		seen[key] = true
	}
	return nil
}

type sourceJobRuleKey struct {
	installerID int64
	facilityID  int64
	outputID    int64
}

func sourceRuleKey(rule SourceJobRule) sourceJobRuleKey {
	return sourceJobRuleKey{installerID: rule.InstallerID, facilityID: rule.FacilityID, outputID: rule.OutputID}
}

func validateSourceJobs(kind string, ownerID int64, jobs []SourceJobRule, includedJobs, excludedJobs []int64) error {
	seenRules := make(map[sourceJobRuleKey]bool, len(jobs))
	for _, rule := range jobs {
		if rule.InstallerID < 0 || rule.FacilityID < 0 || rule.OutputID < 0 {
			return fmt.Errorf("invalid source job rule")
		}
		if kind == "character" && rule.InstallerID != 0 && rule.InstallerID != ownerID {
			return fmt.Errorf("invalid source job rule")
		}
		key := sourceRuleKey(rule)
		if seenRules[key] {
			return fmt.Errorf("duplicate source job rule")
		}
		seenRules[key] = true
	}
	seenJobs := make(map[int64]bool, len(includedJobs)+len(excludedJobs))
	for _, list := range [][]int64{includedJobs, excludedJobs} {
		for _, jobID := range list {
			if jobID <= 0 {
				return fmt.Errorf("invalid source job")
			}
			if seenJobs[jobID] {
				return fmt.Errorf("duplicate source job")
			}
			seenJobs[jobID] = true
		}
	}
	return nil
}

// LoadSourceRules reads one owner's complete asset and production rules from
// a consistent snapshot. Root pipeline_hangar_sources cells and legacy
// pipeline_job_sources installer rows remain compatible: legacy installers are
// returned as positive installer-only included rules, without duplicating a
// rule already stored in pipeline_job_rules.
func (s Store) LoadSourceRules(ctx context.Context, userID int64, kind string, ownerID int64) (SourceRules, error) {
	if userID <= 0 {
		return SourceRules{}, ErrNotFound
	}
	if err := validateSourceOwner(kind, ownerID); err != nil {
		return SourceRules{}, err
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return SourceRules{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1)`, userID).Scan(&exists); err != nil {
		return SourceRules{}, err
	}
	if !exists {
		return SourceRules{}, ErrNotFound
	}
	var out SourceRules

	rows, err := tx.Query(ctx, `SELECT location_id,division FROM pipeline_hangar_sources
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3 ORDER BY location_id,division`, userID, kind, ownerID)
	if err != nil {
		return SourceRules{}, err
	}
	for rows.Next() {
		var cell SourceCell
		if err := rows.Scan(&cell.LocationID, &cell.Division); err != nil {
			rows.Close()
			return SourceRules{}, err
		}
		out.Cells = append(out.Cells, cell)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return SourceRules{}, err
	}

	rows, err = tx.Query(ctx, `SELECT location_id,branch_id,included FROM pipeline_asset_branches
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3 ORDER BY location_id,branch_id`, userID, kind, ownerID)
	if err != nil {
		return SourceRules{}, err
	}
	for rows.Next() {
		var branch SourceBranch
		if err := rows.Scan(&branch.LocationID, &branch.BranchID, &branch.Included); err != nil {
			rows.Close()
			return SourceRules{}, err
		}
		out.Branches = append(out.Branches, branch)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return SourceRules{}, err
	}

	rows, err = tx.Query(ctx, `SELECT installer_id,facility_id,output_id,included FROM pipeline_job_rules
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3 ORDER BY installer_id,facility_id,output_id`, userID, kind, ownerID)
	if err != nil {
		return SourceRules{}, err
	}
	for rows.Next() {
		var rule SourceJobRule
		if err := rows.Scan(&rule.InstallerID, &rule.FacilityID, &rule.OutputID, &rule.Included); err != nil {
			rows.Close()
			return SourceRules{}, err
		}
		out.Jobs = append(out.Jobs, rule)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return SourceRules{}, err
	}

	seenRules := make(map[sourceJobRuleKey]bool, len(out.Jobs))
	for _, rule := range out.Jobs {
		seenRules[sourceRuleKey(rule)] = true
	}
	rows, err = tx.Query(ctx, `SELECT installer_id FROM pipeline_job_sources
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3 ORDER BY installer_id`, userID, kind, ownerID)
	if err != nil {
		return SourceRules{}, err
	}
	for rows.Next() {
		var installerID int64
		if err := rows.Scan(&installerID); err != nil {
			rows.Close()
			return SourceRules{}, err
		}
		rule := SourceJobRule{InstallerID: installerID, Included: true}
		key := sourceRuleKey(rule)
		if seenRules[key] {
			continue
		}
		seenRules[key] = true
		out.Jobs = append(out.Jobs, rule)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return SourceRules{}, err
	}
	sort.Slice(out.Jobs, func(i, j int) bool {
		if out.Jobs[i].InstallerID != out.Jobs[j].InstallerID {
			return out.Jobs[i].InstallerID < out.Jobs[j].InstallerID
		}
		if out.Jobs[i].FacilityID != out.Jobs[j].FacilityID {
			return out.Jobs[i].FacilityID < out.Jobs[j].FacilityID
		}
		return out.Jobs[i].OutputID < out.Jobs[j].OutputID
	})

	rows, err = tx.Query(ctx, `SELECT job_id FROM pipeline_job_inclusions
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3 ORDER BY job_id`, userID, kind, ownerID)
	if err != nil {
		return SourceRules{}, err
	}
	for rows.Next() {
		var jobID int64
		if err := rows.Scan(&jobID); err != nil {
			rows.Close()
			return SourceRules{}, err
		}
		out.IncludedJobs = append(out.IncludedJobs, jobID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return SourceRules{}, err
	}

	rows, err = tx.Query(ctx, `SELECT job_id FROM pipeline_job_exclusions
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3 ORDER BY job_id`, userID, kind, ownerID)
	if err != nil {
		return SourceRules{}, err
	}
	for rows.Next() {
		var jobID int64
		if err := rows.Scan(&jobID); err != nil {
			rows.Close()
			return SourceRules{}, err
		}
		out.ExcludedJobs = append(out.ExcludedJobs, jobID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return SourceRules{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SourceRules{}, err
	}
	return out, nil
}

// ErrSourceUnavailable reports that a source owner is no longer authorized or
// its verified snapshot changed before the batch transaction could commit.
// Callers re-render so the reader can review the current sources.
var ErrSourceUnavailable = errors.New("pipeline source changed or unavailable")

// SourceRuleChange is one owner side (asset or production) in an atomic batch
// save. FeedReady records that the caller validated Rules against a currently
// authorized snapshot; SnapshotFetchedAt identifies that exact snapshot so the
// transaction can reject a concurrent refresh. When FeedReady is false (clear
// or a feed that was unavailable while editing retained/removed saved rules),
// the transaction only permits keys that were already saved for that owner.
type SourceRuleChange struct {
	Kind              string
	OwnerID           int64
	Production        bool
	Rules             SourceRules
	FeedReady         bool
	SnapshotFetchedAt time.Time
}

// SaveSourceRules atomically replaces one owner's rules on one side under the
// queue revision lock. production=false replaces the asset cells and branch
// rules; production=true replaces production rules, one-off job selections and
// the compatible pipeline_job_sources installer rows. Positive installer-only
// included rules are stored only in pipeline_job_sources so loading never
// returns duplicate installer rules. Feed authorization and validation happen
// in the caller against the current authorized snapshots.
func (s Store) SaveSourceRules(ctx context.Context, userID, revision int64, kind string, ownerID int64, production bool, rules SourceRules) error {
	if userID <= 0 || revision <= 0 {
		return fmt.Errorf("invalid source owner or revision")
	}
	if err := validateSourceOwner(kind, ownerID); err != nil {
		return err
	}
	if err := validateSourceSide(kind, ownerID, production, rules); err != nil {
		return err
	}
	return mapQueueConflict(s.saveSourceRules(ctx, userID, revision, kind, ownerID, production, rules))
}

func validateSourceSide(kind string, ownerID int64, production bool, rules SourceRules) error {
	if production {
		return validateSourceJobs(kind, ownerID, rules.Jobs, rules.IncludedJobs, rules.ExcludedJobs)
	}
	if err := validateSourceCells(kind, rules.Cells); err != nil {
		return err
	}
	return validateSourceBranches(rules.Branches)
}

func (s Store) saveSourceRules(ctx context.Context, userID, revision int64, kind string, ownerID int64, production bool, rules SourceRules) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	if err := writeSourceRules(ctx, tx, userID, kind, ownerID, production, rules); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}

func writeSourceRules(ctx context.Context, tx pgx.Tx, userID int64, kind string, ownerID int64, production bool, rules SourceRules) error {
	if production {
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_job_sources WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_job_rules WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_job_inclusions WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_job_exclusions WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID); err != nil {
			return err
		}
		for _, rule := range rules.Jobs {
			installerOnlyIncluded := rule.Included && rule.InstallerID > 0 && rule.FacilityID == 0 && rule.OutputID == 0
			if installerOnlyIncluded {
				if _, err := tx.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
					VALUES($1,$2,$3,$4)`, userID, kind, ownerID, rule.InstallerID); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO pipeline_job_rules
				(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
				VALUES($1,$2,$3,$4,$5,$6,$7)`, userID, kind, ownerID, rule.InstallerID, rule.FacilityID, rule.OutputID, rule.Included); err != nil {
				return err
			}
		}
		for _, jobID := range rules.IncludedJobs {
			if _, err := tx.Exec(ctx, `INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
				VALUES($1,$2,$3,$4)`, userID, kind, ownerID, jobID); err != nil {
				return err
			}
		}
		for _, jobID := range rules.ExcludedJobs {
			if _, err := tx.Exec(ctx, `INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
				VALUES($1,$2,$3,$4)`, userID, kind, ownerID, jobID); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pipeline_asset_branches WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID); err != nil {
		return err
	}
	for _, cell := range rules.Cells {
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
			VALUES($1,$2,$3,$4,$5)`, userID, kind, ownerID, cell.LocationID, cell.Division); err != nil {
			return err
		}
	}
	for _, branch := range rules.Branches {
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_asset_branches
			(user_id,owner_kind,owner_id,location_id,branch_id,included)
			VALUES($1,$2,$3,$4,$5,$6)`, userID, kind, ownerID, branch.LocationID, branch.BranchID, branch.Included); err != nil {
			return err
		}
	}
	return nil
}

// SaveSourceRulesBatch atomically replaces one or more owner/source sides under
// a single queue revision lock and one queue revision increment. Every changed
// owner/source is rechecked inside the transaction: a source validated against
// a ready feed must still have the same authorized verified snapshot, while a
// clear or an unavailable-feed selection may only keep or remove keys already
// saved for that owner. Any failure rolls back every change.
func (s Store) SaveSourceRulesBatch(ctx context.Context, userID, revision int64, changes []SourceRuleChange) error {
	if userID <= 0 || revision <= 0 {
		return fmt.Errorf("invalid source owner or revision")
	}
	if len(changes) == 0 {
		return fmt.Errorf("no source changes")
	}
	type changeKey struct {
		kind       string
		ownerID    int64
		production bool
	}
	seen := make(map[changeKey]bool, len(changes))
	ordered := make([]SourceRuleChange, len(changes))
	copy(ordered, changes)
	for _, change := range ordered {
		if err := validateSourceOwner(change.Kind, change.OwnerID); err != nil {
			return err
		}
		key := changeKey{kind: change.Kind, ownerID: change.OwnerID, production: change.Production}
		if seen[key] {
			return fmt.Errorf("duplicate source change")
		}
		seen[key] = true
		if err := validateSourceSide(change.Kind, change.OwnerID, change.Production, change.Rules); err != nil {
			return err
		}
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Kind != ordered[j].Kind {
			return ordered[i].Kind < ordered[j].Kind
		}
		if ordered[i].OwnerID != ordered[j].OwnerID {
			return ordered[i].OwnerID < ordered[j].OwnerID
		}
		return !ordered[i].Production && ordered[j].Production
	})
	return mapQueueConflict(s.saveSourceRulesBatch(ctx, userID, revision, ordered))
}

func (s Store) saveSourceRulesBatch(ctx context.Context, userID, revision int64, changes []SourceRuleChange) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	for _, change := range changes {
		if err := validateSourceChangeTx(ctx, tx, userID, change); err != nil {
			return err
		}
		if err := writeSourceRules(ctx, tx, userID, change.Kind, change.OwnerID, change.Production, change.Rules); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}

func validateSourceChangeTx(ctx context.Context, tx pgx.Tx, userID int64, change SourceRuleChange) error {
	authorized, fetchedAt, err := sourceSnapshotAccessTx(ctx, tx, userID, change.Kind, change.OwnerID, change.Production)
	if err != nil {
		return err
	}
	if change.FeedReady {
		if !authorized {
			return ErrSourceUnavailable
		}
		if !change.SnapshotFetchedAt.IsZero() && !fetchedAt.Equal(change.SnapshotFetchedAt) {
			return ErrSourceUnavailable
		}
		return nil
	}
	if authorized {
		return nil
	}
	oldKeys, err := sourceSideStorageKeysTx(ctx, tx, userID, change.Kind, change.OwnerID, change.Production)
	if err != nil {
		return err
	}
	for key := range sourceSideRuleKeys(change.Production, change.Rules) {
		if !oldKeys[key] {
			return ErrSourceUnavailable
		}
	}
	return nil
}

func sourceSideRuleKeys(production bool, rules SourceRules) map[string]bool {
	keys := map[string]bool{}
	if production {
		for _, rule := range rules.Jobs {
			keys[fmt.Sprintf("r:%d:%d:%d", rule.InstallerID, rule.FacilityID, rule.OutputID)] = true
		}
		for _, jobID := range rules.IncludedJobs {
			keys[fmt.Sprintf("j:%d", jobID)] = true
		}
		for _, jobID := range rules.ExcludedJobs {
			keys[fmt.Sprintf("j:%d", jobID)] = true
		}
		return keys
	}
	for _, cell := range rules.Cells {
		keys[fmt.Sprintf("c:%d:%d", cell.LocationID, cell.Division)] = true
	}
	for _, branch := range rules.Branches {
		keys[fmt.Sprintf("b:%d:%d", branch.LocationID, branch.BranchID)] = true
	}
	return keys
}

func sourceSideStorageKeysTx(ctx context.Context, tx pgx.Tx, userID int64, kind string, ownerID int64, production bool) (map[string]bool, error) {
	keys := map[string]bool{}
	if production {
		rows, err := tx.Query(ctx, `SELECT installer_id,facility_id,output_id FROM pipeline_job_rules
			WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var installer, facility, output int64
			if err := rows.Scan(&installer, &facility, &output); err != nil {
				rows.Close()
				return nil, err
			}
			keys[fmt.Sprintf("r:%d:%d:%d", installer, facility, output)] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		rows, err = tx.Query(ctx, `SELECT installer_id FROM pipeline_job_sources
			WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var installer int64
			if err := rows.Scan(&installer); err != nil {
				rows.Close()
				return nil, err
			}
			keys[fmt.Sprintf("r:%d:0:0", installer)] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		for _, table := range []string{"pipeline_job_inclusions", "pipeline_job_exclusions"} {
			rows, err = tx.Query(ctx, `SELECT job_id FROM `+table+`
				WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var jobID int64
				if err := rows.Scan(&jobID); err != nil {
					rows.Close()
					return nil, err
				}
				keys[fmt.Sprintf("j:%d", jobID)] = true
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
		return keys, nil
	}
	rows, err := tx.Query(ctx, `SELECT location_id,division FROM pipeline_hangar_sources
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var locationID int64
		var division int32
		if err := rows.Scan(&locationID, &division); err != nil {
			rows.Close()
			return nil, err
		}
		keys[fmt.Sprintf("c:%d:%d", locationID, division)] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT location_id,branch_id FROM pipeline_asset_branches
		WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, userID, kind, ownerID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var locationID, branchID int64
		if err := rows.Scan(&locationID, &branchID); err != nil {
			rows.Close()
			return nil, err
		}
		keys[fmt.Sprintf("b:%d:%d", locationID, branchID)] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// sourceSnapshotAccessTx checks current read authorization for one owner/source
// inside the save transaction and returns the verified snapshot timestamp the
// feed is built from. Conditions mirror the stored-snapshot readers and
// pipeline_asset_lots/pipeline_job_outputs projections.
func sourceSnapshotAccessTx(ctx context.Context, tx pgx.Tx, userID int64, kind string, ownerID int64, production bool) (bool, time.Time, error) {
	var snapshotKind, scope string
	corporate := kind == "corporation"
	switch {
	case corporate && production:
		snapshotKind, scope = "corp_industry_jobs", "esi-industry.read_corporation_jobs.v1"
	case corporate:
		snapshotKind, scope = "corp_assets", "esi-assets.read_corporation_assets.v1"
	case production:
		snapshotKind, scope = "industry_jobs", "esi-industry.read_character_jobs.v1"
	default:
		snapshotKind, scope = "assets", "esi-assets.read_assets.v1"
	}
	var fetchedAt time.Time
	var err error
	if !corporate {
		err = tx.QueryRow(ctx, `SELECT s.fetched_at
			FROM character_snapshots s
			JOIN characters c ON c.character_id=s.character_id
			LEFT JOIN snapshot_fetch_state f
			  ON f.character_id=s.character_id AND f.kind=s.kind
			WHERE s.kind=$2 AND s.character_id=$3
			  AND c.user_id=$1
			  AND c.link_state IN ('','ok')
			  AND pipeline_scope_has(c.scopes,$4)
			  AND NOT pipeline_fetch_refused(f.state,f.detail)
			LIMIT 1`, userID, snapshotKind, ownerID, scope).Scan(&fetchedAt)
	} else {
		err = tx.QueryRow(ctx, `SELECT s.fetched_at
			FROM character_snapshots s
			JOIN character_corporations m
			  ON m.character_id=s.character_id
			 AND s.corporation_id IS NOT NULL
			 AND m.corporation_id=s.corporation_id
			JOIN characters c ON c.character_id=s.character_id
			JOIN corp_snapshot_access a
			  ON a.character_id=s.character_id
			 AND a.corporation_id=s.corporation_id
			 AND a.kind=s.kind
			 AND a.allowed
			LEFT JOIN character_snapshots roles
			  ON roles.character_id=s.character_id AND roles.kind='corp_roles'
			WHERE s.kind=$2 AND s.corporation_id=$3
			  AND c.user_id=$1
			  AND c.link_state='ok'
			  AND NOT (s.corporation_id >= 1000000 AND s.corporation_id < 2000000)
			  AND pipeline_scope_has(c.scopes,$4)
			  AND pipeline_corp_roles_permit(roles.payload,s.kind)
			ORDER BY s.fetched_at DESC, c.character_id ASC
			LIMIT 1`, userID, snapshotKind, ownerID, scope).Scan(&fetchedAt)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, err
	}
	return true, fetchedAt, nil
}
