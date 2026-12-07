-- Schema step 230: corporation refinery rig tiers detected at corp
-- assets ingest, so reaction pages never scan corp assets on render.

CREATE TABLE IF NOT EXISTS corp_structure_rigs (
    structure_id BIGINT PRIMARY KEY,
    corp_id      BIGINT NOT NULL,
    me_rig       TEXT NOT NULL DEFAULT 'none',
    te_rig       TEXT NOT NULL DEFAULT 'none',
    rigs_known   BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
