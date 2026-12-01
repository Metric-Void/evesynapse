-- Schema step 203: baskets priced in the house order.
--
-- market_basket_type_values_daily holds, per region and day, the
-- house-order unit values of every type that is in a basket priced in
-- that region: unit_sell is what the appraisal's sell mode gives
-- (worth, then the stored estimate, then the best sell, then the
-- labeled fallback, then the stale own row, then build cost) and
-- unit_buy its buy mode without quantities (typical buy, then the
-- fallback's median buy). NULL when that side has no price. Written
-- after each hub sweep, kept 35 days. Only basket types are stored, so
-- the table stays small.
--
-- market_basket_values_daily.house marks the days written from those
-- values. Days stored before this step are typical-based and are never
-- read again, so a basket's line, value and changes use one figure;
-- they fill in over the first month after the deploy.

CREATE TABLE IF NOT EXISTS market_basket_type_values_daily (
    region_id BIGINT NOT NULL,
    type_id   BIGINT NOT NULL,
    day       TEXT NOT NULL,
    unit_sell DOUBLE PRECISION,
    unit_buy  DOUBLE PRECISION,
    PRIMARY KEY (region_id, type_id, day)
);

ALTER TABLE market_basket_values_daily
    ADD COLUMN IF NOT EXISTS house BOOLEAN NOT NULL DEFAULT false;
