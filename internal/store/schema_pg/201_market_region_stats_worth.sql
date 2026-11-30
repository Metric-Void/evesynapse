-- Schema step 201: worth, stored on the stats row.
--
-- Worth is what an item is worth now: the 7-day unit-weighted traded
-- average (isk_traded_7d / avg_vol_7d, both per-day figures over the
-- same 7 days ending at the last published day), kept inside today's
-- book: no lower than the best buy and no higher than the best sell
-- (a book with one side clamps on that side only). NULL when nothing
-- traded in the 7 days. A generated column recomputes on every write
-- of the row, so no writer can leave it out of step.
--
-- Adding a stored generated column rewrites the table once.

ALTER TABLE market_region_stats
    ADD COLUMN IF NOT EXISTS worth DOUBLE PRECISION GENERATED ALWAYS AS (
        CASE WHEN avg_vol_7d > 0 AND isk_traded_7d > 0 THEN
            LEAST(
                GREATEST(isk_traded_7d / avg_vol_7d, CASE WHEN best_buy > 0 THEN best_buy ELSE 0 END),
                CASE WHEN best_sell > 0 THEN best_sell ELSE 'Infinity'::double precision END)
        END
    ) STORED;
