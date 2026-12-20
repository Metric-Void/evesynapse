-- Science mode records how an inventable blueprint is sourced:
-- '' automatic (existing legacy behavior), 'existing' already owned/output BPC,
-- 'invent' invent from a selected/sourced blueprint or relic, or 'copy' copy a
-- source original before invention. Values are validated against stored SDE
-- invention and copying activity when saving targets/overrides.
ALTER TABLE pipeline_targets
    ADD COLUMN IF NOT EXISTS science_mode TEXT NOT NULL DEFAULT ''
    CHECK (science_mode IN ('', 'existing', 'invent', 'copy'));

ALTER TABLE pipeline_overrides
    ADD COLUMN IF NOT EXISTS science_mode TEXT NOT NULL DEFAULT ''
    CHECK (science_mode IN ('', 'existing', 'invent', 'copy'));
