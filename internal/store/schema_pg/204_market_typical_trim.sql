-- Schema step 204: trimmed typicals, far flags and expected ranges.
--
-- typical_sell and typical_buy (here, in the station rows and in the
-- daily closes) become the median of a side's orders within 5x of an
-- anchor: the region's 7-day traded average when the item passes the
-- shared activity floors, else the Universe region's typical, else the
-- median of the half of the side nearest the spread. A lone order
-- stays its own typical.
--
-- sell_far and buy_far flag a side as bits: 1 when no order is inside
-- that band (the side keeps its plain median), 2 when its best order
-- is outside it (a bait bid, or a far ask). Rankings, the scanner, the
-- trade finder and the house order leave flagged sides out.
--
-- sell_expect_lo/hi and buy_expect_lo/hi are the range the anchor's
-- source expects, for the far-price warning: the 30-day P10 to P90 of
-- daily average traded prices for a traded anchor, the Universe
-- book's trimmed 9-in-10 band for a Universe anchor, the side's own
-- trimmed 9-in-10 band otherwise. 0 when unknown.
--
-- Each region's next sweep rewrites all its rows once (fetch state
-- typical_trim_seed_<region>), so every stored typical follows the
-- rule from then on.

ALTER TABLE market_region_stats
    ADD COLUMN IF NOT EXISTS sell_far       SMALLINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS buy_far        SMALLINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS sell_expect_lo DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS sell_expect_hi DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS buy_expect_lo  DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS buy_expect_hi  DOUBLE PRECISION NOT NULL DEFAULT 0;
