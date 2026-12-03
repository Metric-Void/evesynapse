-- Schema step 213: the engine's executable prices.
--
-- ask_best and bid_best are the best sell and best usable buy order at
-- the region's hub scope (The Forge: Jita and Perimeter; other hubs: the
-- hub system; other regions: the whole book), with bait buy orders
-- removed. ask and bid are the depth median over the fill target on the
-- same orders, so ask >= ask_best and bid <= bid_best. The near columns
-- count the units and orders within 5% of each best order. mark is held
-- inside [bid_best, ask_best] from this step on.
--
-- Rows written before this step read 0 until their region's one full
-- rewrite (pricing seed v2), which runs on each region's next sweep.

ALTER TABLE market_item_prices
    ADD COLUMN IF NOT EXISTS ask_best        DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS bid_best        DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS ask             DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS bid             DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS ask_near_vol    BIGINT           NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS bid_near_vol    BIGINT           NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS ask_near_orders INTEGER          NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS bid_near_orders INTEGER          NOT NULL DEFAULT 0;
