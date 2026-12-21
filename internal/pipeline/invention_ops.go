package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Manual invention operation states. An operation is a logical invented
// blueprint/product with one compatible source, decryptor and mode, not a
// physical line and not an ESI job. The state is recorded by the user and is
// never inferred from assets or industry jobs.
const (
	InventionStatusNotStarted = "not_started"
	InventionStatusStarted    = "started"
	InventionStatusPaused     = "paused"
	InventionStatusFinished   = "finished"
)

// ValidInventionStatus reports whether status is one of the stored manual
// invention operation states.
func ValidInventionStatus(status string) bool {
	switch status {
	case InventionStatusNotStarted, InventionStatusStarted, InventionStatusPaused, InventionStatusFinished:
		return true
	default:
		return false
	}
}

// InventionOperationEligible reports whether a science requirement represents
// an invention operation the user can track. Existing blueprint copies skip
// invention entirely and therefore create no manual operation.
func InventionOperationEligible(req ScienceRequirement) bool {
	return req.Mode != "existing"
}

// InventionOperationKey returns the stable identity of one logical invention
// operation. The invented blueprint/product plus the compatible source,
// decryptor and resolved mode identify the operation; quantities, runs,
// line splits, costs and timestamps are deliberately excluded so manual state
// survives quantity edits. Different sources or decryptors stay separate.
func InventionOperationKey(req ScienceRequirement) string {
	var b strings.Builder
	b.Grow(128)
	b.WriteString("invention:v1;product=")
	b.WriteString(strconv.FormatInt(req.ProductID, 10))
	b.WriteString(";recipe=")
	b.WriteString(strconv.FormatInt(req.RecipeID, 10))
	b.WriteString(";origin=")
	b.WriteString(strconv.FormatInt(req.OriginID, 10))
	b.WriteString(";decryptor=")
	b.WriteString(strconv.FormatInt(req.DecryptorID, 10))
	b.WriteString(";mode=")
	b.WriteString(req.Mode)
	return b.String()
}

// InventionOperationExists reports whether key identifies a current invention
// operation in the gross layout. It is used to reject writes for stale or
// unknown operations while holding the queue lock.
func InventionOperationExists(layout Layout, key string) bool {
	if key == "" {
		return false
	}
	for _, req := range layout.Science {
		if !InventionOperationEligible(req) {
			continue
		}
		if InventionOperationKey(req) == key {
			return true
		}
	}
	return false
}

// ReadInventionStatuses returns the stored manual states for one owned job,
// keyed by operation key. Jobs with no operations yield an empty map.
func ReadInventionStatuses(ctx context.Context, tx pgx.Tx, userID, jobID int64) (map[string]string, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	out := map[string]string{}
	if jobID <= 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT o.operation_key,o.status
		FROM pipeline_invention_ops o
		JOIN pipeline_jobs j ON j.id=o.job_id
		WHERE o.job_id=$1 AND j.user_id=$2
		ORDER BY o.operation_key`, jobID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, status string
		if err := rows.Scan(&key, &status); err != nil {
			return nil, err
		}
		if ValidInventionStatus(status) {
			out[key] = status
		}
	}
	return out, rows.Err()
}

// SetInventionStatus persists one manual invention operation state after
// locking the account queue and checking the expected revision. The job must
// belong to the user and the operation key must exist in the job's current
// gross layout; an unknown or stale operation key returns ErrConflict. Reset
// (not_started) removes the stored row so the default state needs no row.
func (s Store) SetInventionStatus(ctx context.Context, userID, revision, jobID int64, operationKey, status string) error {
	return mapQueueConflict(s.setInventionStatus(ctx, userID, revision, jobID, operationKey, status))
}

func (s Store) setInventionStatus(ctx context.Context, userID, revision, jobID int64, operationKey, status string) error {
	if jobID <= 0 {
		return ErrNotFound
	}
	if operationKey == "" || len(operationKey) > 512 {
		return fmt.Errorf("invalid invention operation")
	}
	if !ValidInventionStatus(status) {
		return fmt.Errorf("invalid invention status")
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if !InventionOperationExists(layout, operationKey) {
		return ErrConflict
	}
	if status == InventionStatusNotStarted {
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_invention_ops WHERE job_id=$1 AND operation_key=$2`,
			jobID, operationKey); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_invention_ops
			(job_id,operation_key,status,started_at,paused_at,finished_at,updated_at)
			VALUES($1,$2,$3::text,
				CASE WHEN $3::text IN ('started','paused') THEN now() ELSE NULL END,
				CASE WHEN $3::text='paused' THEN now() ELSE NULL END,
				CASE WHEN $3::text='finished' THEN now() ELSE NULL END,
				now())
			ON CONFLICT(job_id,operation_key) DO UPDATE SET
				status=EXCLUDED.status,
				started_at=CASE
					WHEN EXCLUDED.status IN ('started','paused')
					THEN COALESCE(pipeline_invention_ops.started_at, now())
					ELSE pipeline_invention_ops.started_at
				END,
				paused_at=CASE WHEN EXCLUDED.status='paused' THEN now() ELSE NULL END,
				finished_at=CASE
					WHEN EXCLUDED.status='finished'
					THEN COALESCE(pipeline_invention_ops.finished_at, now())
					ELSE NULL
				END,
				updated_at=now()`,
			jobID, operationKey, status); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
