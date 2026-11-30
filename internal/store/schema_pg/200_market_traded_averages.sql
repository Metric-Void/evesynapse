-- Schema step 200: traded averages stored on the stats row.
--
-- The item page's "Average price paid" reads three unit-weighted
-- averages of ESI's daily trade rows, all on the window that ends at
-- the last ESI-published day (the history figures' ref day):
--
--   * 7 days: isk_traded_7d / avg_vol_7d (both stored already).
--   * traded_avg_30d: sum(average * volume) / sum(volume) over
--     [ref-29..ref].
--   * traded_avg_prev7d: the same over [ref-13..ref-7], the week
--     before, for "this week vs last week".
--
-- 0 means no trades in the window. The history writers fill them on
-- their next pass; a first-start pass after this step recomputes every
-- real region once.

ALTER TABLE market_region_stats
    ADD COLUMN IF NOT EXISTS traded_avg_30d    DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS traded_avg_prev7d DOUBLE PRECISION NOT NULL DEFAULT 0;
