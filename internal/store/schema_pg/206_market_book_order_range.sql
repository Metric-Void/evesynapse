-- Schema step 206: the stored book keeps each order's range.
--
-- A buy walk skips buy orders whose range does not reach the hub
-- station it sells at ("station" orders elsewhere, "solarsystem"
-- orders in another system, jump ranges too short). The held book
-- already carries the range; LOW_RAM_MODE walks read the stored top
-- orders, so they need it too. Rows written before this step keep
-- '' (unknown) and count as reaching until the next sweep rewrites
-- their type.
ALTER TABLE market_book_orders
    ADD COLUMN IF NOT EXISTS order_range TEXT NOT NULL DEFAULT '';
