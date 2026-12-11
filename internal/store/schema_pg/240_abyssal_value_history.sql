-- Schema step 240: each rolled item's estimated value per day, kept a
-- year. abyssal_items holds one estimate per item, overwritten every
-- rescore; this keeps its history for the item's own page and the
-- model's checks. The scoring pass writes the day's row with the
-- estimate (UpdateAbyssalItemEstimate): the last value of the day,
-- the day's low and high, and the last likely range.
CREATE TABLE IF NOT EXISTS abyssal_item_values_daily (
    item_id    BIGINT           NOT NULL,
    day        DATE             NOT NULL,
    value      DOUBLE PRECISION NOT NULL,
    low        DOUBLE PRECISION NOT NULL,
    high       DOUBLE PRECISION NOT NULL,
    range_low  DOUBLE PRECISION,
    range_high DOUBLE PRECISION,
    updated_at TIMESTAMPTZ      NOT NULL,
    PRIMARY KEY (item_id, day)
);
-- The year's prune deletes by day.
CREATE INDEX IF NOT EXISTS abyssal_item_values_daily_day_idx ON abyssal_item_values_daily (day);

-- Backfill: every item's current estimate as the day it was scored.
INSERT INTO abyssal_item_values_daily (item_id, day, value, low, high, range_low, range_high, updated_at)
SELECT item_id, (scored_at AT TIME ZONE 'UTC')::date, est_value, est_value, est_value, est_low, est_high, scored_at
FROM abyssal_items
WHERE est_value IS NOT NULL AND scored_at IS NOT NULL
ON CONFLICT (item_id, day) DO NOTHING;
