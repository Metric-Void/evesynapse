-- NULL uses the blueprint defaults copied when the job was created.
ALTER TABLE pipeline_targets
    ADD COLUMN IF NOT EXISTS material_efficiency_override SMALLINT
    CHECK (material_efficiency_override BETWEEN 0 AND 10);
