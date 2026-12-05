package app

import (
	"database/sql"
	"testing"
)

// installStatPriceSeed makes a test database turn every seeded
// market_region_stats row into the engine row (market_item_prices) a
// region sweep would have written beside it. Fixtures written before
// 2026-12-04 seed only the stats row: production then read typicals as
// a stand-in price, which is retired (the engine order now runs region
// and hub rows, true value, build cost, outside fallback). The mapping
// is the retired stand-in's, so those fixtures keep their meaning. A
// row the test writes itself replaces the seeded one (the marker table
// tells them apart). Test databases only: production has no such
// trigger.
func installStatPriceSeed(t *testing.T, conn *sql.DB) {
	t.Helper()
	if _, err := conn.Exec(`
CREATE TABLE IF NOT EXISTS zz_test_seeded_prices (region_id BIGINT, type_id BIGINT, kind TEXT NOT NULL, PRIMARY KEY (region_id, type_id));

CREATE OR REPLACE FUNCTION zz_test_seed_price() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    s_sell double precision;
    s_buy  double precision;
    s_mark double precision;
BEGIN
    -- A row someone else wrote (a sweep, the test itself) stays: the seed
    -- only ever replaces its own rows.
    IF EXISTS (SELECT 1 FROM market_item_prices p WHERE p.region_id = NEW.region_id AND p.type_id = NEW.type_id)
       AND NOT EXISTS (SELECT 1 FROM zz_test_seeded_prices z WHERE z.region_id = NEW.region_id AND z.type_id = NEW.type_id) THEN
        RETURN NEW;
    END IF;
    s_sell := CASE WHEN COALESCE(NEW.sell_far, 0) & 2 <> 0 THEN 0 ELSE COALESCE(NEW.best_sell, 0) END;
    IF s_sell <= 0 AND COALESCE(NEW.typical_sell, 0) > 0 THEN s_sell := NEW.typical_sell; END IF;
    s_buy := CASE WHEN COALESCE(NEW.buy_far, 0) & 1 <> 0 THEN 0 ELSE COALESCE(NEW.typical_buy, 0) END;
    s_mark := s_sell;
    IF COALESCE(NEW.worth, 0) > 0 THEN s_mark := NEW.worth;
    ELSIF s_sell > 0 AND s_buy > 0 AND s_buy >= 0.25 * s_sell THEN s_mark := (s_sell + s_buy) / 2.0;
    END IF;
    IF s_mark <= 0 AND s_sell <= 0 AND s_buy <= 0 THEN RETURN NEW; END IF;
    IF s_sell <= 0 AND s_mark > 0 THEN s_sell := s_mark; END IF;
    IF s_buy > 0 AND s_sell > 0 AND s_buy > s_sell THEN s_buy := s_sell; END IF;
    DELETE FROM market_item_prices p WHERE p.region_id = NEW.region_id AND p.type_id = NEW.type_id;
    INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid,
        flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
        ask_best, bid_best, ask, bid, no_market)
    VALUES (NEW.region_id, NEW.type_id, s_buy, s_sell, s_mark, COALESCE(NEW.best_buy, 0), COALESCE(NEW.best_sell, 0),
        COALESCE(NEW.typical_sell, 0), COALESCE(NEW.typical_buy, 0), s_mark, 0.5, 0.5, 0.5,
        COALESCE(NEW.sell_orders, 0), COALESCE(NEW.buy_orders, 0),
        CASE WHEN COALESCE(NEW.avg_daily_volume, 0) > 0 THEN NEW.avg_daily_volume ELSE COALESCE(NEW.avg_vol_7d, 0) END,
        'medium', 'region_microstructure', GREATEST(NEW.updated_at, COALESCE(NEW.swept_at, NEW.updated_at)),
        COALESCE(NEW.best_sell, 0), COALESCE(NEW.best_buy, 0), COALESCE(NEW.best_sell, 0), COALESCE(NEW.best_buy, 0), false);
    INSERT INTO zz_test_seeded_prices (region_id, type_id, kind) VALUES (NEW.region_id, NEW.type_id, 'stats')
        ON CONFLICT (region_id, type_id) DO UPDATE SET kind = 'stats';
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION zz_test_price_written() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF pg_trigger_depth() = 1 AND EXISTS (SELECT 1 FROM zz_test_seeded_prices z WHERE z.region_id = NEW.region_id AND z.type_id = NEW.type_id) THEN
        DELETE FROM zz_test_seeded_prices z WHERE z.region_id = NEW.region_id AND z.type_id = NEW.type_id;
        DELETE FROM market_item_prices p WHERE p.region_id = NEW.region_id AND p.type_id = NEW.type_id;
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION zz_test_seed_true_value() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    seeded TEXT;
BEGIN
    SELECT z.kind INTO seeded FROM zz_test_seeded_prices z WHERE z.region_id = 10000002 AND z.type_id = NEW.type_id;
    IF EXISTS (SELECT 1 FROM market_item_prices p WHERE p.region_id = 10000002 AND p.type_id = NEW.type_id) THEN
        IF seeded IS NULL THEN
            RETURN NEW; -- a sweep's or the test's own row: the pass's own sync handles it
        END IF;
        IF seeded = 'stats' THEN
            -- A seeded market row the test marked as no real market: the
            -- estimate takes it over, as the pass's materialization does.
            IF NEW.est_sell IS NOT NULL AND NEW.est_sell > 0 AND NEW.sell_source <> '' THEN
                UPDATE market_item_prices p SET sell = NEW.est_sell, mark = NEW.est_sell, source = 'contract_history',
                    confidence = 'fallback', updated_at = COALESCE(NEW.est_evidence_at, NEW.computed_at)
                WHERE p.region_id = 10000002 AND p.type_id = NEW.type_id AND p.no_market;
            END IF;
            RETURN NEW;
        END IF;
    END IF;
    DELETE FROM market_item_prices p WHERE p.region_id = 10000002 AND p.type_id = NEW.type_id;
    IF NEW.est_sell IS NOT NULL AND NEW.est_sell > 0 AND NEW.sell_source <> '' THEN
        INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid,
            flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at, no_market)
        VALUES (10000002, NEW.type_id, 0, NEW.est_sell, NEW.est_sell, 0, 0, 0, 0, 0, 0.5, 0, 0, 0, 0, 0, 'fallback', 'contract_history',
            COALESCE(NEW.est_evidence_at, NEW.computed_at), true);
    ELSIF NEW.build_cost > 0 THEN
        INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid,
            flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at)
        VALUES (10000002, NEW.type_id, 0, NEW.build_cost, NEW.build_cost, 0, 0, 0, 0, 0, 0.5, 0, 0, 0, 0, 0, 'fallback', 'build_cost', NEW.computed_at);
    ELSE
        DELETE FROM zz_test_seeded_prices z WHERE z.region_id = 10000002 AND z.type_id = NEW.type_id;
        RETURN NEW;
    END IF;
    INSERT INTO zz_test_seeded_prices (region_id, type_id, kind) VALUES (10000002, NEW.type_id, 'tv')
        ON CONFLICT (region_id, type_id) DO UPDATE SET kind = 'tv';
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS zz_test_seed_true_value ON true_values;
CREATE TRIGGER zz_test_seed_true_value AFTER INSERT OR UPDATE ON true_values
    FOR EACH ROW WHEN (pg_trigger_depth() = 0) EXECUTE FUNCTION zz_test_seed_true_value();

DROP TRIGGER IF EXISTS zz_test_seed_price ON market_region_stats;
CREATE TRIGGER zz_test_seed_price AFTER INSERT OR UPDATE OF best_sell, best_buy, typical_sell, typical_buy, worth, updated_at, swept_at
    ON market_region_stats FOR EACH ROW EXECUTE FUNCTION zz_test_seed_price();
DROP TRIGGER IF EXISTS zz_test_price_written ON market_item_prices;
CREATE TRIGGER zz_test_price_written BEFORE INSERT ON market_item_prices
    FOR EACH ROW EXECUTE FUNCTION zz_test_price_written();
`); err != nil {
		t.Fatalf("install stat price seed: %v", err)
	}
}

// dropStatPriceSeed turns installStatPriceSeed off for a test that pins
// the rule itself: a stats row alone is no price.
func dropStatPriceSeed(t *testing.T, conn *sql.DB) {
	t.Helper()
	if _, err := conn.Exec(`DROP TRIGGER IF EXISTS zz_test_seed_price ON market_region_stats`); err != nil {
		t.Fatalf("drop stat price seed: %v", err)
	}
}
