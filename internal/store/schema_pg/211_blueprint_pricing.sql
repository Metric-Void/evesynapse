-- Blueprint pricing corpus, SDE blueprint activity times, and unified
-- blueprint price storage (E2 PR 1, also carries A3 SDE activity fields).

ALTER TABLE true_value_contract_observations
    ADD COLUMN IF NOT EXISTS is_copy   BOOLEAN  NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS runs      INTEGER  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS me        SMALLINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS te        SMALLINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS issuer_id BIGINT   NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS tv_obs_bp_variant_idx
    ON true_value_contract_observations (type_id, is_copy, runs, me, te, vanished_at)
    WHERE shape IN ('bp_copy', 'bp_research');

CREATE INDEX IF NOT EXISTS tv_obs_bp_live_idx
    ON true_value_contract_observations (contract_id)
    WHERE shape IN ('bp_copy', 'bp_research') AND vanished_at IS NULL;

CREATE INDEX IF NOT EXISTS tv_obs_bp_vanished_idx
    ON true_value_contract_observations (vanished_at)
    WHERE shape IN ('bp_copy', 'bp_research') AND vanished_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS tv_obs_bp_issuer_idx
    ON true_value_contract_observations (issuer_id, type_id, is_copy, runs, me, te, first_seen_at)
    WHERE shape IN ('bp_copy', 'bp_research') AND issuer_id > 0;

ALTER TABLE sde_blueprints
    ADD COLUMN IF NOT EXISTS copying_time_seconds     BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS research_me_time_seconds BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS research_te_time_seconds BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS invention_time_seconds   BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS is_reaction              BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE sde_invention
    ADD COLUMN IF NOT EXISTS probability DOUBLE PRECISION NOT NULL DEFAULT 0;

-- Unified stored blueprint variant prices (written by the true-value worker;
-- read through pricing_store.go with full-RAM and LOW_RAM_MODE=1 parity).
-- Pooled copy medians (across ME/TE) store me = -1 and te = -1.
-- Researched originals store is_copy = FALSE, runs = 0, me >= 0, te >= 0.
CREATE TABLE IF NOT EXISTS market_blueprint_prices (
    type_id     BIGINT           NOT NULL,
    is_copy     BOOLEAN          NOT NULL,
    runs        INTEGER          NOT NULL,
    me          SMALLINT         NOT NULL,
    te          SMALLINT         NOT NULL,
    price       DOUBLE PRECISION NOT NULL,
    samples     BIGINT           NOT NULL,
    evidence    TEXT             NOT NULL,
    computed_at TIMESTAMPTZ      NOT NULL,
    PRIMARY KEY (type_id, is_copy, runs, me, te)
);

-- Precomputed per-type blueprint formula inputs (written at ingest by the
-- true-value pass). Lets GetBlueprintPrices evaluate unseen (runs, me, te)
-- variants in O(1) without BOM joins at render.
CREATE TABLE IF NOT EXISTS blueprint_formula_inputs (
    type_id            BIGINT           PRIMARY KEY,
    bp_class           TEXT             NOT NULL,
    bpo_price          DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_runs           INTEGER          NOT NULL DEFAULT 0,
    copy_time_sec      BIGINT           NOT NULL DEFAULT 0,
    res_me_time_sec    BIGINT           NOT NULL DEFAULT 0,
    res_te_time_sec    BIGINT           NOT NULL DEFAULT 0,
    eiv                DOUBLE PRECISION NOT NULL DEFAULT 0,
    product_net_margin DOUBLE PRECISION NOT NULL DEFAULT 0,
    product_liquid     BOOLEAN          NOT NULL DEFAULT FALSE,
    inv_expected_cost  DOUBLE PRECISION NOT NULL DEFAULT 0,
    inv_base_runs      INTEGER          NOT NULL DEFAULT 0,
    updated_at         TIMESTAMPTZ      NOT NULL
);
