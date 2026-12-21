package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
)

// copiedDefaultsSnapshot is the job-owned copy of account blueprint/formula
// defaults stored in pipeline_jobs.copied_defaults. Reaction routes and scrap
// yield are account-global settings: they are never copied into jobs and
// historical JSON keys for them are ignored when reading old snapshots.
type copiedDefaultsSnapshot struct {
	Blueprints []BlueprintDefault     `json:"blueprints"`
	Rules      []blueprintDefaultRule `json:"rules,omitempty"`
}

// DefaultsPreview shows the job's copied blueprint defaults before and the
// user's current blueprint defaults after. Token validates that the current
// blueprint defaults have not changed between preview and an explicit
// reapply. BeforeRules and AfterRules expose the scoped rules in the same
// before/after snapshots.
type DefaultsPreview struct {
	Token       string
	Before      []BlueprintDefault
	After       []BlueprintDefault
	BeforeRules []BlueprintDefaultChange
	AfterRules  []BlueprintDefaultChange
}

func normalizeDefaults(defaults []BlueprintDefault) []BlueprintDefault {
	out := append([]BlueprintDefault(nil), defaults...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].RecipeKind != out[j].RecipeKind {
			return out[i].RecipeKind < out[j].RecipeKind
		}
		return out[i].RecipeID < out[j].RecipeID
	})
	if out == nil {
		out = []BlueprintDefault{}
	}
	return out
}

func normalizeCopiedDefaults(snapshot copiedDefaultsSnapshot) copiedDefaultsSnapshot {
	snapshot.Blueprints = normalizeDefaults(snapshot.Blueprints)
	snapshot.Rules = normalizeBlueprintDefaultRules(snapshot.Rules)
	return snapshot
}

// parseCopiedDefaults decodes current and historical copied_defaults
// documents. Historical reaction_routes and scrap_yield keys are deliberately
// ignored: those settings are read globally from the account settings tables
// for every job, including legacy jobs.
func parseCopiedDefaults(raw []byte) (copiedDefaultsSnapshot, error) {
	out := copiedDefaultsSnapshot{Blueprints: []BlueprintDefault{}}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out, nil
	}
	var stored struct {
		Blueprints []BlueprintDefault     `json:"blueprints"`
		Rules      []blueprintDefaultRule `json:"rules"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return copiedDefaultsSnapshot{}, fmt.Errorf("invalid copied defaults")
	}
	out.Blueprints = normalizeDefaults(stored.Blueprints)
	out.Rules = normalizeBlueprintDefaultRules(stored.Rules)
	return out, nil
}

func marshalCopiedDefaults(snapshot copiedDefaultsSnapshot) (json.RawMessage, error) {
	snapshot = normalizeCopiedDefaults(snapshot)
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func defaultsToken(snapshot copiedDefaultsSnapshot) (string, error) {
	raw, err := marshalCopiedDefaults(snapshot)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func loadUserCopiedDefaults(ctx context.Context, tx pgx.Tx, userID int64) (copiedDefaultsSnapshot, error) {
	blueprints, err := loadUserBlueprintDefaults(ctx, tx, userID)
	if err != nil {
		return copiedDefaultsSnapshot{}, err
	}
	rules, err := loadScopedBlueprintDefaults(ctx, tx, userID)
	if err != nil {
		return copiedDefaultsSnapshot{}, err
	}
	return normalizeCopiedDefaults(copiedDefaultsSnapshot{Blueprints: blueprints, Rules: rules}), nil
}

func readCopiedDefaultsSnapshot(ctx context.Context, tx pgx.Tx, userID, jobID int64) (copiedDefaultsSnapshot, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT copied_defaults FROM pipeline_jobs WHERE id=$1 AND user_id=$2`,
		jobID, userID).Scan(&raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return copiedDefaultsSnapshot{}, ErrNotFound
		}
		return copiedDefaultsSnapshot{}, err
	}
	return parseCopiedDefaults(raw)
}

func readCopiedDefaults(ctx context.Context, tx pgx.Tx, userID, jobID int64) ([]BlueprintDefault, error) {
	snapshot, err := readCopiedDefaultsSnapshot(ctx, tx, userID, jobID)
	if err != nil {
		return nil, err
	}
	return snapshot.Blueprints, nil
}

// PreviewDefaults reads a job's copied blueprint defaults and the account's
// current blueprint defaults from the caller's snapshot without mutating
// either. Reaction routes and scrap yield are global account settings and are
// intentionally not part of this preview.
func PreviewDefaults(ctx context.Context, tx pgx.Tx, userID, jobID int64) (DefaultsPreview, error) {
	if userID <= 0 || jobID <= 0 {
		return DefaultsPreview{}, ErrNotFound
	}
	before, err := readCopiedDefaultsSnapshot(ctx, tx, userID, jobID)
	if err != nil {
		return DefaultsPreview{}, err
	}
	after, err := loadUserCopiedDefaults(ctx, tx, userID)
	if err != nil {
		return DefaultsPreview{}, err
	}
	token, err := defaultsToken(after)
	if err != nil {
		return DefaultsPreview{}, err
	}
	return DefaultsPreview{
		Token:       token,
		Before:      before.Blueprints,
		After:       after.Blueprints,
		BeforeRules: snapshotBlueprintDefaultChanges(before),
		AfterRules:  snapshotBlueprintDefaultChanges(after),
	}, nil
}

// ReapplyDefaults atomically copies the account's current blueprint/formula
// defaults into a job after validating the preview token. Splits, job notes
// and manual line state are preserved. Reaction routes and scrap yield are
// global account settings and are neither copied nor changed here.
// Overrides and choices are preserved by default and cleared only when
// clearOverrides is explicitly requested.
func (s Store) ReapplyDefaults(ctx context.Context, userID, revision, jobID int64, token string, clearOverrides bool) error {
	return mapQueueConflict(s.reapplyDefaults(ctx, userID, revision, jobID, token, clearOverrides))
}

func (s Store) reapplyDefaults(ctx context.Context, userID, revision, jobID int64, token string, clearOverrides bool) error {
	if jobID <= 0 {
		return ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	// Reading before confirms ownership and decodes the current snapshot.
	if _, err := readCopiedDefaultsSnapshot(ctx, tx, userID, jobID); err != nil {
		return err
	}
	after, err := loadUserCopiedDefaults(ctx, tx, userID)
	if err != nil {
		return err
	}
	currentToken, err := defaultsToken(after)
	if err != nil {
		return err
	}
	if token != currentToken {
		return ErrConflict
	}
	raw, err := marshalCopiedDefaults(after)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET copied_defaults=$1::jsonb,revision=revision+1,updated_at=now()
		WHERE id=$2 AND user_id=$3`, string(raw), jobID, userID); err != nil {
		return err
	}
	if clearOverrides {
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_overrides WHERE job_id=$1`, jobID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_recipe_choices WHERE job_id=$1`, jobID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE pipeline_targets SET
			material_efficiency_override=NULL,time_efficiency_override=NULL,facility_override=NULL,
			decryptor_override=NULL,origin_override=NULL,science_mode='' WHERE job_id=$1`, jobID); err != nil {
			return err
		}
	}
	if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
