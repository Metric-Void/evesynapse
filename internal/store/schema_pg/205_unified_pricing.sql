-- Schema step 205: unified 3-layer microstructure pricing tables and
-- supporting columns.
--
-- market_history_anchors holds Layer 2 side-separated 14-day history
-- anchors, recomputed incrementally whenever due ESI history rows
-- land. trade_pos is the 14-day weighted median of where each day's
-- average trade sat in that day's range (0 lowest, 1 highest); Mark
-- leans toward it on wide books.
--
-- market_item_prices holds Layer 3 live-clamped ItemPrice rows plus
-- pre-materialized fallback rows (contract_history, outside_fallback,
-- build_cost) so page renders never run pricing math in either normal
-- mode or LOW_RAM_MODE=1.
--
-- market_item_price_daily holds immutable daily snapshots for
-- Killmails, Market Trends, and Market Baskets (ON CONFLICT DO NOTHING).
--
-- market_book_orders gains min_volume so margin-scam buy filtering
-- behaves identically in full-RAM and LOW_RAM_MODE=1.
--
-- asset_location_values gains value_buy for the zero-compute Assets
-- instant cash-out toggle.
--
-- pub_contracts gains offered_buy and want_buy for the instant-flip
-- floor beside the Mark-based deal score.
--
-- market_station_leaderboard gains trade_worth (DailyVolume14d * HMid)
-- beside filtered open book depth.

CREATE TABLE IF NOT EXISTS market_history_anchors (
    region_id          BIGINT           NOT NULL,
    type_id            BIGINT           NOT NULL,
    h_sell             DOUBLE PRECISION NOT NULL,
    h_buy              DOUBLE PRECISION NOT NULL,
    h_mid              DOUBLE PRECISION NOT NULL,
    mad_log_sell       DOUBLE PRECISION NOT NULL,
    mad_log_buy        DOUBLE PRECISION NOT NULL,
    daily_volume_14d   DOUBLE PRECISION NOT NULL,
    flow_alpha         DOUBLE PRECISION NOT NULL,
    recent_high_2d     DOUBLE PRECISION NOT NULL DEFAULT 0,
    recent_low_2d      DOUBLE PRECISION NOT NULL DEFAULT 0,
    last_history_date  DATE             NOT NULL,
    updated_at         TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    trade_pos          DOUBLE PRECISION NOT NULL DEFAULT 0.5,
    PRIMARY KEY (region_id, type_id)
);

CREATE TABLE IF NOT EXISTS market_item_prices (
    region_id          BIGINT           NOT NULL,
    type_id            BIGINT           NOT NULL,
    buy                DOUBLE PRECISION NOT NULL,
    sell               DOUBLE PRECISION NOT NULL,
    mark               DOUBLE PRECISION NOT NULL,
    raw_best_buy       DOUBLE PRECISION NOT NULL,
    raw_best_sell      DOUBLE PRECISION NOT NULL,
    h_sell             DOUBLE PRECISION NOT NULL,
    h_buy              DOUBLE PRECISION NOT NULL,
    h_mid              DOUBLE PRECISION NOT NULL,
    flow_alpha         DOUBLE PRECISION NOT NULL,
    sell_trust         DOUBLE PRECISION NOT NULL,
    buy_trust          DOUBLE PRECISION NOT NULL,
    sell_near_orders   INTEGER          NOT NULL,
    buy_near_orders    INTEGER          NOT NULL,
    daily_volume_14d   DOUBLE PRECISION NOT NULL,
    confidence         TEXT             NOT NULL,
    source             TEXT             NOT NULL,
    updated_at         TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    PRIMARY KEY (region_id, type_id)
);

CREATE INDEX IF NOT EXISTS idx_market_item_prices_type
    ON market_item_prices (type_id, region_id);

CREATE TABLE IF NOT EXISTS market_item_price_daily (
    price_date         DATE             NOT NULL,
    region_id          BIGINT           NOT NULL,
    type_id            BIGINT           NOT NULL,
    buy                DOUBLE PRECISION NOT NULL,
    sell               DOUBLE PRECISION NOT NULL,
    mark               DOUBLE PRECISION NOT NULL,
    h_mid              DOUBLE PRECISION NOT NULL,
    flow_alpha         DOUBLE PRECISION NOT NULL,
    daily_volume       DOUBLE PRECISION NOT NULL,
    confidence         TEXT             NOT NULL,
    source             TEXT             NOT NULL,
    PRIMARY KEY (region_id, type_id, price_date)
);

CREATE INDEX IF NOT EXISTS idx_market_item_price_daily_date_region
    ON market_item_price_daily (price_date, region_id);

ALTER TABLE market_book_orders
    ADD COLUMN IF NOT EXISTS min_volume BIGINT NOT NULL DEFAULT 1;

ALTER TABLE asset_location_values
    ADD COLUMN IF NOT EXISTS value_buy DOUBLE PRECISION NOT NULL DEFAULT 0;

ALTER TABLE pub_contracts
    ADD COLUMN IF NOT EXISTS offered_buy DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS want_buy    DOUBLE PRECISION;

-- The appraisal pass treats a NULL offered_buy as due, so open
-- contracts gain the instant figures after the deploy; this index
-- finds them and empties once they are re-appraised.
CREATE INDEX IF NOT EXISTS pub_contracts_buy_due_idx
    ON pub_contracts (contract_id)
    WHERE items_state = 'stored' AND departed_at IS NULL AND offered_buy IS NULL;

ALTER TABLE market_station_leaderboard
    ADD COLUMN IF NOT EXISTS trade_worth DOUBLE PRECISION NOT NULL DEFAULT 0;
