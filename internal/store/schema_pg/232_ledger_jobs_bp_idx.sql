-- Covering index for ListPoolJobsForBlueprint and duration backfills on
-- ledger_jobs, plus case-insensitive system lookup by name for structure saves.
CREATE INDEX IF NOT EXISTS ledger_jobs_bp_at_idx
    ON ledger_jobs (owner_kind, owner_id, blueprint_type_id, at DESC);

CREATE INDEX IF NOT EXISTS sde_systems_lower_name_idx
    ON sde_systems (LOWER(name));
