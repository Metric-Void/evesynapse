-- Schema step 226: the market browser's opening list reads a region's
-- most traded items (7-day ISK traded) in order, so it reads about 50
-- index entries instead of sorting the region's whole stats table on
-- each view. The table is small (one row per traded type per region),
-- so the build holds its write lock for a moment only.

CREATE INDEX IF NOT EXISTS market_region_stats_isk_idx ON market_region_stats (region_id, isk_traded_7d DESC);
