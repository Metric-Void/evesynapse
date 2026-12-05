-- Schema step 219: true values keep their proof and their history.
--
-- est_evidence_at is when the newest contract evidence behind a stored
-- estimate was seen. A type whose evidence has aged keeps its last
-- verified estimate (it is never cleared for age alone), and pages say
-- how old that evidence is. Existing estimates start from the time they
-- were computed.
--
-- true_values_daily is one row per type and day with an estimate: the
-- value-over-time line for items with no market history (contract-only
-- items, rare hulls). The true-value pass writes today's row; seeded
-- marks a day rebuilt once from the stored contract observations, not
-- written by the pass on that day.

ALTER TABLE true_values ADD COLUMN IF NOT EXISTS est_evidence_at TIMESTAMPTZ;

UPDATE true_values
SET est_evidence_at = computed_at
WHERE est_sell IS NOT NULL AND est_evidence_at IS NULL;

CREATE TABLE IF NOT EXISTS true_values_daily (
    type_id      BIGINT NOT NULL,
    day          DATE NOT NULL,
    est_sell     DOUBLE PRECISION NOT NULL,
    sell_source  TEXT NOT NULL DEFAULT '',
    sell_samples BIGINT NOT NULL DEFAULT 0,
    seeded       BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (type_id, day)
);

CREATE INDEX IF NOT EXISTS true_values_daily_day_idx ON true_values_daily (day);
