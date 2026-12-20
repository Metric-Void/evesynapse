package pipeline

import (
	"context"
	"fmt"
	"sort"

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
	if production {
		if err := validateSourceJobs(kind, ownerID, rules.Jobs, rules.IncludedJobs, rules.ExcludedJobs); err != nil {
			return err
		}
	} else {
		if err := validateSourceCells(kind, rules.Cells); err != nil {
			return err
		}
		if err := validateSourceBranches(rules.Branches); err != nil {
			return err
		}
	}
	return mapQueueConflict(s.saveSourceRules(ctx, userID, revision, kind, ownerID, production, rules))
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
	} else {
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
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}
