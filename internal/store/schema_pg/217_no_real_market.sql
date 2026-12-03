-- Schema step 217: the engine's "no real market" rule, stored.
--
-- no_market is pricing.NoRealMarket computed at ingest: the item does
-- not trade (zero median daily volume over 14 days) and fewer than 2
-- sell orders compete near the best ask, unless the best ask is an NPC
-- seed. It replaces the test the upserts and the Go merges each wrote
-- out on their own. A contract_history row is always no_market.
--
-- seeded marks a best sell order that is an NPC seed (duration past
-- the player cap): a fixed CCP price, a real market however rarely it
-- trades.
--
-- Rows written before this step take the old handoff test once here
-- and the stored flag from their region's next sweep on.

ALTER TABLE market_item_prices
    ADD COLUMN IF NOT EXISTS no_market BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS seeded    BOOLEAN NOT NULL DEFAULT false;

UPDATE market_item_prices
SET no_market = true
WHERE source = 'contract_history'
   OR (source IN ('region_microstructure', 'hub_microstructure')
       AND daily_volume_14d <= 0 AND sell_near_orders < 2);
