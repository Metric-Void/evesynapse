-- Schema step 198: one sweep stamp per region.
--
-- A completed region sweep fetched every type in the region's book,
-- changed or not. Step 184 recorded that on every stats row
-- (market_region_stats.swept_at), which rewrote every row of the
-- region on every pass. One row per region now records it: the
-- readers of a stats row's swept_at take the later of the row's own
-- stamp and its region's stamp.
--
-- Existing regions start from the newest stamp their rows hold, so
-- nothing reads older than it did before this step.

CREATE TABLE IF NOT EXISTS market_region_sweeps (
    region_id BIGINT PRIMARY KEY,
    swept_at  TIMESTAMPTZ NOT NULL
);

INSERT INTO market_region_sweeps (region_id, swept_at)
SELECT region_id, MAX(swept_at)
FROM market_region_stats
GROUP BY region_id
ON CONFLICT (region_id) DO UPDATE SET swept_at = GREATEST(market_region_sweeps.swept_at, excluded.swept_at);
