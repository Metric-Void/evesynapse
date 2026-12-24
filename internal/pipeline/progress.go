package pipeline

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Progress is one manually recorded line state. Signature identifies the
// gross layout definition the mark belongs to; older signatures remain
// preserved history and are not moved to a changed line.
type Progress struct {
	StepKey    string
	LineKey    string
	Signature  string
	Status     string
	Note       string
	StartedAt  *time.Time
	FinishedAt *time.Time
	UpdatedAt  time.Time
}

// StepProgressMarkMatches reports whether an aggregate step mark can describe
// the current step definition. Legacy per-slot rows stay historical and never
// match an aggregate step.
func StepProgressMarkMatches(stepKey, currentSignature string, mark Progress) bool {
	return mark.StepKey == stepKey && mark.LineKey == "step" &&
		StepSignatureMatches(currentSignature, mark.Signature)
}

// BetterStepProgressMark chooses one effective mark when a step has both a
// current canonical row and legacy quantity-bearing rows, or several legacy
// quantity rows from earlier edits. An exact current signature always wins;
// otherwise the most recently written mark wins, then the latest recorded
// start/finish timestamp, with finished preferred over started over not
// started as a stable final tie-break.
func BetterStepProgressMark(currentSignature string, candidate, current Progress) bool {
	candidateExact := candidate.Signature == currentSignature
	currentExact := current.Signature == currentSignature
	if candidateExact != currentExact {
		return candidateExact
	}
	if !candidate.UpdatedAt.Equal(current.UpdatedAt) {
		return candidate.UpdatedAt.After(current.UpdatedAt)
	}
	candidateEvent := progressMarkEventTime(candidate)
	currentEvent := progressMarkEventTime(current)
	if !candidateEvent.Equal(currentEvent) {
		return candidateEvent.After(currentEvent)
	}
	candidateRank := progressStatusRank(candidate.Status)
	currentRank := progressStatusRank(current.Status)
	if candidateRank != currentRank {
		return candidateRank > currentRank
	}
	return candidate.Signature < current.Signature
}

func progressMarkEventTime(mark Progress) time.Time {
	var latest time.Time
	if mark.StartedAt != nil && mark.StartedAt.After(latest) {
		latest = *mark.StartedAt
	}
	if mark.FinishedAt != nil && mark.FinishedAt.After(latest) {
		latest = *mark.FinishedAt
	}
	return latest
}

func progressStatusRank(status string) int {
	switch status {
	case "finished":
		return 3
	case "started":
		return 2
	case "not_started":
		return 1
	default:
		return 0
	}
}

// ReadProgress returns every manual line state owned by the user, keyed by
// job ID. The caller owns the read snapshot and must not treat these rows as
// validated against the current layout. Empty canonical step rows are included
// only as reset shadows so older quantity-bearing rows cannot resurface.
func ReadProgress(ctx context.Context, tx pgx.Tx, userID int64) (map[int64][]Progress, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	rows, err := tx.Query(ctx, `SELECT p.job_id,p.step_key,p.line_key,p.definition_signature,p.status,p.note,p.started_at,p.finished_at,p.updated_at
		FROM pipeline_line_progress p JOIN pipeline_jobs j ON j.id=p.job_id
		WHERE j.user_id=$1 AND (NOT (p.status='not_started' AND p.note='')
			OR (p.line_key='step' AND p.status='not_started' AND p.note=''))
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
			&progress.Status, &progress.Note, &progress.StartedAt, &progress.FinishedAt, &progress.UpdatedAt); err != nil {
			return nil, err
		}
		out[jobID] = append(out[jobID], progress)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func loadStepProgressRows(ctx context.Context, tx pgx.Tx, jobID int64, stepKey string) ([]Progress, error) {
	rows, err := tx.Query(ctx, `SELECT step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at
		FROM pipeline_line_progress WHERE job_id=$1 AND step_key=$2 AND line_key='step'`, jobID, stepKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Progress
	for rows.Next() {
		var mark Progress
		if err := rows.Scan(&mark.StepKey, &mark.LineKey, &mark.Signature, &mark.Status,
			&mark.Note, &mark.StartedAt, &mark.FinishedAt, &mark.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, mark)
	}
	return out, rows.Err()
}

// SetStepState applies one manual action to an aggregate step after locking
// and checking the queue revision. Suggested gross line splits are advisory;
// the step must match StepProgressLines' aggregate key and signature. Exactly
// one row with line_key='step' is written, and legacy per-slot history rows
// are left untouched.
func (s Store) SetStepState(ctx context.Context, userID, revision, jobID int64, stepKey, signature, action string) error {
	_, err := s.SetStepStateResult(ctx, userID, revision, jobID, stepKey, signature, action)
	return err
}

// SetStepStateResult returns the committed aggregate mark, including timestamps
// retained from earlier progress. A reset may have removed the physical row.
func (s Store) SetStepStateResult(ctx context.Context, userID, revision, jobID int64, stepKey, signature, action string) (Progress, error) {
	var mark Progress
	if err := s.setProgressState(ctx, userID, revision, jobID, stepKey, "step", signature, action, "", &mark); err != nil {
		return Progress{}, mapQueueConflict(err)
	}
	return mark, nil
}

// SetLineState is the legacy per-slot action retained for old history and
// test fixtures only; HTTP step actions use SetStepState.
func (s Store) SetLineState(ctx context.Context, userID, revision, jobID int64, stepKey, lineKey, signature, action, note string) error {
	return mapQueueConflict(s.setProgressState(ctx, userID, revision, jobID, stepKey, lineKey, signature, action, note, nil))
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
	seen := make(map[markKey]bool, len(candidates))
	var result StockFinishResult
	for _, candidate := range candidates {
		if candidate.StepKey == "" || candidate.Signature == "" ||
			len(candidate.StepKey) > 512 || len(candidate.Signature) > 512 {
			return StockFinishResult{}, fmt.Errorf("invalid pipeline step")
		}
		candidateSignature := candidate.Signature
		if current, hadQuantity := stepSignatureWithoutQuantity(candidateSignature); hadQuantity {
			candidateSignature = current
		}
		if candidateSignature == "" {
			return StockFinishResult{}, fmt.Errorf("invalid pipeline step")
		}
		key := markKey{candidate.StepKey, "step", candidateSignature}
		if seen[key] {
			continue
		}
		seen[key] = true
		var effective Progress
		hasEffective := false
		for _, mark := range progress[jobID] {
			if !StepProgressMarkMatches(candidate.StepKey, candidateSignature, mark) {
				continue
			}
			if !hasEffective || BetterStepProgressMark(candidateSignature, mark, effective) {
				effective = mark
				hasEffective = true
			}
		}
		if hasEffective && effective.Status == "finished" {
			result.AlreadyFinished++
			continue
		}
		var seedStartedAt *time.Time
		if hasEffective {
			seedStartedAt = effective.StartedAt
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_line_progress
			(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
			VALUES($1,$2,'step',$3,'finished','',$4,now(),now())
			ON CONFLICT(job_id,step_key,line_key,definition_signature) DO UPDATE SET
			status='finished',
			started_at=COALESCE(pipeline_line_progress.started_at,EXCLUDED.started_at),
			finished_at=COALESCE(pipeline_line_progress.finished_at,now()),updated_at=now()`,
			jobID, candidate.StepKey, candidateSignature, seedStartedAt); err != nil {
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

func (s Store) setProgressState(ctx context.Context, userID, revision, jobID int64, stepKey, lineKey, signature, action, note string, result *Progress) error {
	aggregateStep := result != nil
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
	layoutLines, err := s.grossLayoutLinesForJob(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	writeSignature := signature
	matched := false
	if aggregateStep {
		for _, step := range StepProgressLines(layoutLines) {
			if step.StepKey == stepKey && step.LineKey == lineKey && StepSignatureMatches(step.Signature, signature) {
				writeSignature = step.Signature
				matched = true
				break
			}
		}
	} else {
		for _, line := range layoutLines {
			if line.StepKey == stepKey && line.LineKey == lineKey && line.Signature == signature {
				matched = true
				break
			}
		}
	}
	if !matched {
		return ErrConflict
	}
	if aggregateStep {
		rows, loadErr := loadStepProgressRows(ctx, tx, jobID, stepKey)
		if loadErr != nil {
			return loadErr
		}
		var effective Progress
		hasEffective := false
		hasLegacy := false
		for _, mark := range rows {
			if !StepProgressMarkMatches(stepKey, writeSignature, mark) {
				continue
			}
			if mark.Signature != writeSignature {
				hasLegacy = true
			}
			if !hasEffective || BetterStepProgressMark(writeSignature, mark, effective) {
				effective = mark
				hasEffective = true
			}
		}
		*result = Progress{StepKey: stepKey, LineKey: "step", Signature: writeSignature}
		const returning = ` RETURNING status,note,started_at,finished_at,updated_at`
		scan := func(row pgx.Row) error {
			return row.Scan(&result.Status, &result.Note, &result.StartedAt, &result.FinishedAt, &result.UpdatedAt)
		}
		switch action {
		case "start":
			var seedStartedAt *time.Time
			if hasEffective {
				seedStartedAt = effective.StartedAt
			}
			err = scan(tx.QueryRow(ctx, `INSERT INTO pipeline_line_progress
				(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
				VALUES($1,$2,'step',$3,'started','',COALESCE($4,now()),NULL,now())
				ON CONFLICT(job_id,step_key,line_key,definition_signature) DO UPDATE SET
				status='started',
				started_at=COALESCE(pipeline_line_progress.started_at,EXCLUDED.started_at),
				finished_at=NULL,updated_at=now()`+returning,
				jobID, stepKey, writeSignature, seedStartedAt))
		case "finish":
			var seedStartedAt, seedFinishedAt *time.Time
			if hasEffective {
				seedStartedAt = effective.StartedAt
				seedFinishedAt = effective.FinishedAt
			}
			err = scan(tx.QueryRow(ctx, `INSERT INTO pipeline_line_progress
				(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
				VALUES($1,$2,'step',$3,'finished','',$4,COALESCE($5,now()),now())
				ON CONFLICT(job_id,step_key,line_key,definition_signature) DO UPDATE SET
				status='finished',
				started_at=COALESCE(pipeline_line_progress.started_at,EXCLUDED.started_at),
				finished_at=COALESCE(pipeline_line_progress.finished_at,EXCLUDED.finished_at),
				updated_at=now()`+returning,
				jobID, stepKey, writeSignature, seedStartedAt, seedFinishedAt))
		case "reset":
			err = scan(tx.QueryRow(ctx, `INSERT INTO pipeline_line_progress
				(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
				VALUES($1,$2,'step',$3,'not_started','',NULL,NULL,now())
				ON CONFLICT(job_id,step_key,line_key,definition_signature) DO UPDATE SET
				status='not_started',note='',started_at=NULL,finished_at=NULL,updated_at=now()`+returning,
				jobID, stepKey, writeSignature))
			if err == nil && !hasLegacy {
				_, err = tx.Exec(ctx, `DELETE FROM pipeline_line_progress
					WHERE job_id=$1 AND step_key=$2 AND line_key='step' AND definition_signature=$3
					AND status='not_started' AND note=''`, jobID, stepKey, writeSignature)
			}
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
			return err
		}
		return tx.Commit(ctx)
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
