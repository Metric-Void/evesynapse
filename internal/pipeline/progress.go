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

// StepFinishCandidate names one aggregate step progress row to finish. It
// always refers to the stable step identity from StepProgressLines, never a
// suggested per-slot line.
type StepFinishCandidate struct {
	StepKey   string
	Signature string
}

// StockFinishResult reports the outcome of one transactional stock-only group
// finish. Finished counts newly changed rows, AlreadyFinished counts eligible
// steps that were already finished, and Changed reports whether the queue
// revision advanced.
type StockFinishResult struct {
	Finished        int
	AlreadyFinished int
	Changed         bool
}

// FinishStockSteps locks the user's queue, verifies expectedRevision and asks
// decide to re-evaluate the current job definitions inside the same
// repeatable-read transaction. Only aggregate step rows (line_key='step') are
// written. Already-finished steps are skipped idempotently and leave the queue
// revision unchanged; any stale or racing request returns ErrConflict without
// changing progress. Legacy per-slot history is never touched.
func (s Store) FinishStockSteps(ctx context.Context, userID, revision, jobID int64, decide func(ctx context.Context, tx pgx.Tx, jobs []Job) ([]StepFinishCandidate, error)) (StockFinishResult, error) {
	result, err := s.finishStockSteps(ctx, userID, revision, jobID, decide)
	return result, mapQueueConflict(err)
}

func (s Store) finishStockSteps(ctx context.Context, userID, revision, jobID int64, decide func(ctx context.Context, tx pgx.Tx, jobs []Job) ([]StepFinishCandidate, error)) (StockFinishResult, error) {
	if jobID <= 0 {
		return StockFinishResult{}, ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return StockFinishResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return StockFinishResult{}, err
	}
	_, jobs, err := ListJobs(ctx, tx, userID)
	if err != nil {
		return StockFinishResult{}, err
	}
	found := false
	for _, job := range jobs {
		if job.ID == jobID {
			found = true
			break
		}
	}
	if !found {
		return StockFinishResult{}, ErrNotFound
	}
	candidates, err := decide(ctx, tx, jobs)
	if err != nil {
		return StockFinishResult{}, err
	}
	progress, err := ReadProgress(ctx, tx, userID)
	if err != nil {
		return StockFinishResult{}, err
	}
	type markKey struct{ step, line, signature string }
	finishedKeys := make(map[markKey]bool, len(progress[jobID]))
	for _, mark := range progress[jobID] {
		if mark.LineKey == "step" && mark.Status == "finished" {
			finishedKeys[markKey{mark.StepKey, mark.LineKey, mark.Signature}] = true
		}
	}
	seen := make(map[markKey]bool, len(candidates))
	var result StockFinishResult
	for _, candidate := range candidates {
		if candidate.StepKey == "" || candidate.Signature == "" ||
			len(candidate.StepKey) > 512 || len(candidate.Signature) > 512 {
			return StockFinishResult{}, fmt.Errorf("invalid pipeline step")
		}
		key := markKey{candidate.StepKey, "step", candidate.Signature}
		if seen[key] {
			continue
		}
		seen[key] = true
		if finishedKeys[key] {
			result.AlreadyFinished++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_line_progress
			(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
			VALUES($1,$2,'step',$3,'finished','',NULL,now(),now())
			ON CONFLICT(job_id,step_key,line_key,definition_signature) DO UPDATE SET
			status='finished',finished_at=COALESCE(pipeline_line_progress.finished_at,now()),updated_at=now()`,
			jobID, candidate.StepKey, candidate.Signature); err != nil {
			return StockFinishResult{}, err
		}
		result.Finished++
	}
	if result.Finished > 0 {
		if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
			return StockFinishResult{}, err
		}
		result.Changed = true
	}
	if err := tx.Commit(ctx); err != nil {
		return StockFinishResult{}, err
	}
	return result, nil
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
