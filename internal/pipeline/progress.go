package pipeline

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Progress is one manually recorded line state. Signature identifies the
// gross layout definition the mark belongs to; obsolete signatures are kept
// for review rather than moved to a changed line.
type Progress struct {
	StepKey    string
	LineKey    string
	Signature  string
	Status     string
	Note       string
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// ReadProgress returns every manual line state owned by the user, keyed by
// job ID. The caller owns the read snapshot and must not treat these rows as
// validated against the current layout.
func ReadProgress(ctx context.Context, tx pgx.Tx, userID int64) (map[int64][]Progress, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	rows, err := tx.Query(ctx, `SELECT p.job_id,p.step_key,p.line_key,p.definition_signature,p.status,p.note,p.started_at,p.finished_at
		FROM pipeline_line_progress p JOIN pipeline_jobs j ON j.id=p.job_id
		WHERE j.user_id=$1 AND NOT (p.status='not_started' AND p.note='')
		ORDER BY p.job_id,p.step_key,p.line_key,p.definition_signature`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]Progress)
	for rows.Next() {
		var jobID int64
		var progress Progress
		if err := rows.Scan(&jobID, &progress.StepKey, &progress.LineKey, &progress.Signature,
			&progress.Status, &progress.Note, &progress.StartedAt, &progress.FinishedAt); err != nil {
			return nil, err
		}
		out[jobID] = append(out[jobID], progress)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SetStepState applies one manual action to an aggregate step after locking
// and checking the queue revision. Suggested gross line splits are advisory;
// the step must match StepProgressLines' aggregate key and signature. Exactly
// one row with line_key='step' is written, and legacy per-slot history rows
// are left untouched.
func (s Store) SetStepState(ctx context.Context, userID, revision, jobID int64, stepKey, signature, action string) error {
	return mapQueueConflict(s.setProgressState(ctx, userID, revision, jobID, stepKey, "step", signature, action, "", true))
}

// SetLineState is the legacy per-slot action retained for old history and
// test fixtures only; HTTP step actions use SetStepState.
func (s Store) SetLineState(ctx context.Context, userID, revision, jobID int64, stepKey, lineKey, signature, action, note string) error {
	return mapQueueConflict(s.setProgressState(ctx, userID, revision, jobID, stepKey, lineKey, signature, action, note, false))
}

func (s Store) setProgressState(ctx context.Context, userID, revision, jobID int64, stepKey, lineKey, signature, action, note string, aggregateStep bool) error {
	if jobID <= 0 {
		return ErrNotFound
	}
	if stepKey == "" || lineKey == "" || signature == "" ||
		len(stepKey) > 512 || len(lineKey) > 512 || len(signature) > 512 {
		if aggregateStep {
			return fmt.Errorf("invalid pipeline step")
		}
		return fmt.Errorf("invalid pipeline line")
	}
	if aggregateStep {
		if lineKey != "step" {
			return fmt.Errorf("invalid pipeline step")
		}
		switch action {
		case "start", "finish", "reset":
		default:
			return fmt.Errorf("invalid pipeline step action")
		}
		if note != "" {
			return fmt.Errorf("invalid pipeline step action")
		}
	} else {
		switch action {
		case "start", "finish", "reset", "note":
		default:
			return fmt.Errorf("invalid pipeline line action")
		}
		if utf8.RuneCountInString(note) > 4000 {
			return fmt.Errorf("pipeline line note is too long")
		}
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
		return err
	}
	matched := false
	if aggregateStep {
		for _, step := range StepProgressLines(layout.Lines) {
			if step.StepKey == stepKey && step.LineKey == lineKey && step.Signature == signature {
				matched = true
				break
			}
		}
	} else {
		for _, line := range layout.Lines {
			if line.StepKey == stepKey && line.LineKey == lineKey && line.Signature == signature {
				matched = true
				break
			}
		}
	}
	if !matched {
		return ErrConflict
	}
	const insertPrefix = `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
		VALUES($1,$2,$3,$4,`
	const conflictSuffix = `)
		ON CONFLICT(job_id,step_key,line_key,definition_signature) DO UPDATE SET `
	switch action {
	case "start":
		_, err = tx.Exec(ctx, insertPrefix+`'started','',now(),NULL,now()`+conflictSuffix+`
			status='started',started_at=COALESCE(pipeline_line_progress.started_at,now()),finished_at=NULL,updated_at=now()`,
			jobID, stepKey, lineKey, signature)
	case "finish":
		_, err = tx.Exec(ctx, insertPrefix+`'finished','',NULL,now(),now()`+conflictSuffix+`
			status='finished',finished_at=COALESCE(pipeline_line_progress.finished_at,now()),updated_at=now()`,
			jobID, stepKey, lineKey, signature)
	case "reset":
		_, err = tx.Exec(ctx, insertPrefix+`'not_started','',NULL,NULL,now()`+conflictSuffix+`
			status='not_started',started_at=NULL,finished_at=NULL,updated_at=now()`,
			jobID, stepKey, lineKey, signature)
	case "note":
		_, err = tx.Exec(ctx, insertPrefix+`'not_started',$5,NULL,NULL,now()`+conflictSuffix+`
			note=EXCLUDED.note,updated_at=now()`,
			jobID, stepKey, lineKey, signature, note)
	}
	if err != nil {
		return err
	}
	// A not-started row without a note carries no information and would
	// otherwise become a spurious obsolete mark after a later edit.
	if _, err := tx.Exec(ctx, `DELETE FROM pipeline_line_progress
		WHERE job_id=$1 AND step_key=$2 AND line_key=$3 AND definition_signature=$4
		AND status='not_started' AND note=''`, jobID, stepKey, lineKey, signature); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
