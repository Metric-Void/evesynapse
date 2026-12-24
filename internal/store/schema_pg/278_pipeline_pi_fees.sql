-- Account-owned Planetary Industry customs tax and courier fee assumptions
-- shared by Pipelines. Missing rows mean zero fees with a 1 m³ courier
-- denominator so a courier fee is never divided by zero.
CREATE TABLE IF NOT EXISTS pipeline_pi_fees (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    customs_pct DOUBLE PRECISION NOT NULL DEFAULT 0
        CHECK (customs_pct >= 0 AND customs_pct <= 100),
    courier_isk DOUBLE PRECISION NOT NULL DEFAULT 0
        CHECK (courier_isk >= 0 AND courier_isk < 'Infinity'::double precision),
    courier_m3 DOUBLE PRECISION NOT NULL DEFAULT 1
        CHECK (courier_m3 > 0 AND courier_m3 < 'Infinity'::double precision),
    courier_pct DOUBLE PRECISION NOT NULL DEFAULT 0
        CHECK (courier_pct >= 0 AND courier_pct < 'Infinity'::double precision)
);
