-- Schema step 225: the Sector HMAP's tiles, stored at ingest.
--
-- One row per item shown on /market/heatmap/ for a hub region: the
-- item's sector (from the SDE), its rank by 7-day ISK traded inside
-- that sector (the page shows the top of each), and every figure a
-- tile, its hover card and the table read: the estimated value and
-- its 1/7/30-day moves (market_value_moves), the best orders and the
-- ISK resting near them (market_item_prices), VWAP (30d), Volatility
-- (30d) and the 7-day ISK traded (market_region_stats), the day's move
-- in sigmas, and whether sell-side supply just dropped (the change
-- feed). The hub sweep rewrites it incrementally after the change
-- feed, so the page reads about 180 stored rows in rank order.

CREATE TABLE IF NOT EXISTS market_sector_heat (
    region_id      BIGINT NOT NULL,
    type_id        BIGINT NOT NULL,
    sector         TEXT NOT NULL,
    rank           INTEGER NOT NULL,
    mark           DOUBLE PRECISION NOT NULL,
    best_sell      DOUBLE PRECISION NOT NULL DEFAULT 0,
    best_buy       DOUBLE PRECISION NOT NULL DEFAULT 0,
    chg_1d         DOUBLE PRECISION,
    chg_7d         DOUBLE PRECISION,
    chg_30d        DOUBLE PRECISION,
    vwap_30d       DOUBLE PRECISION NOT NULL DEFAULT 0,
    volatility_30d DOUBLE PRECISION,
    sigma_1d       DOUBLE PRECISION,
    isk_traded_7d  DOUBLE PRECISION NOT NULL DEFAULT 0,
    depth_isk      DOUBLE PRECISION NOT NULL DEFAULT 0,
    supply_down    BOOLEAN NOT NULL DEFAULT false,
    updated_at     TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (region_id, type_id)
);
CREATE INDEX IF NOT EXISTS market_sector_heat_rank_idx ON market_sector_heat (region_id, sector, rank);
