-- Admin usage split (public vs signed-up minus bots/blocked, real user
-- errors, and sign-in entry pages) and Beszel-parity host telemetry
-- columns on stats_host_minute / stats_host_hourly.

CREATE TABLE IF NOT EXISTS stats_usage_minute (
    minute      TIMESTAMPTZ NOT NULL,
    route_group TEXT        NOT NULL,
    audience    TEXT        NOT NULL,
    requests    BIGINT      NOT NULL DEFAULT 0,
    errors      BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (minute, route_group, audience)
);
CREATE INDEX IF NOT EXISTS stats_usage_minute_audience_idx
    ON stats_usage_minute (audience, minute);

CREATE TABLE IF NOT EXISTS stats_usage_hourly (
    hour        TIMESTAMPTZ NOT NULL,
    route_group TEXT        NOT NULL,
    audience    TEXT        NOT NULL,
    requests    BIGINT      NOT NULL DEFAULT 0,
    errors      BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (hour, route_group, audience)
);
CREATE INDEX IF NOT EXISTS stats_usage_hourly_audience_idx
    ON stats_usage_hourly (audience, hour);

ALTER TABLE stats_host_minute
    ADD COLUMN IF NOT EXISTS cpu_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS app_cpu_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS mem_cache_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS swap_used_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS swap_total_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS heap_inuse_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS net_rx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS net_tx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS disk_read_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS disk_write_bps DOUBLE PRECISION NOT NULL DEFAULT 0;

ALTER TABLE stats_host_hourly
    ADD COLUMN IF NOT EXISTS load1_max DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS cpu_pct_sum DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS cpu_pct_max DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS app_cpu_pct_sum DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS mem_cache_sum BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS swap_used_sum BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS swap_total_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS heap_inuse_sum BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS net_rx_bps_sum DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS net_tx_bps_sum DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS disk_read_bps_sum DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS disk_write_bps_sum DOUBLE PRECISION NOT NULL DEFAULT 0;
