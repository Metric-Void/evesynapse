-- A target's editable runs-per-line split keeps its total committed output
-- when a popup edit does not divide the total evenly. line_count remains the
-- physical line count; remainder_runs is the final line's run count when it
-- differs from runs_per_line (zero means every line has runs_per_line runs).
ALTER TABLE pipeline_targets
    ADD COLUMN IF NOT EXISTS remainder_runs BIGINT NOT NULL DEFAULT 0;
ALTER TABLE pipeline_targets
    DROP CONSTRAINT IF EXISTS pipeline_targets_remainder_runs_check;
ALTER TABLE pipeline_targets
    ADD CONSTRAINT pipeline_targets_remainder_runs_check
    CHECK (remainder_runs >= 0 AND (remainder_runs = 0 OR remainder_runs < runs_per_line));
