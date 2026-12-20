-- Job-level note is separate from the retained per-line historical notes.
ALTER TABLE pipeline_jobs
    ADD COLUMN IF NOT EXISTS note TEXT NOT NULL DEFAULT ''
    CHECK (length(note) <= 4000);

-- Explicit per-target overrides. NULL inherits the job's copied defaults;
-- facility 0 explicitly requests automatic selection and origin 0 is not
-- used (only positive invention origins are valid).
ALTER TABLE pipeline_targets
    ADD COLUMN IF NOT EXISTS time_efficiency_override SMALLINT
        CHECK (time_efficiency_override BETWEEN 0 AND 20),
    ADD COLUMN IF NOT EXISTS facility_override BIGINT
        CHECK (facility_override >= 0),
    ADD COLUMN IF NOT EXISTS origin_override BIGINT
        CHECK (origin_override > 0);

-- Copied blueprint/formula defaults may include the selected invention origin.
ALTER TABLE pipeline_blueprint_defaults
    ADD COLUMN IF NOT EXISTS origin_id BIGINT
        CHECK (origin_id > 0);

-- Intermediate branch settings. A zero target_id applies to all branches;
-- a positive target_id limits the override to that owned root target.
-- facility_id=0 explicitly requests automatic selection; decryptor_type_id=0
-- explicitly means no decryptor.
CREATE TABLE IF NOT EXISTS pipeline_overrides (
    job_id            BIGINT NOT NULL REFERENCES pipeline_jobs(id) ON DELETE CASCADE,
    target_id         BIGINT NOT NULL DEFAULT 0 CHECK (target_id >= 0),
    product_type_id   BIGINT NOT NULL CHECK (product_type_id > 0),
    material_efficiency SMALLINT CHECK (material_efficiency BETWEEN 0 AND 10),
    time_efficiency   SMALLINT CHECK (time_efficiency BETWEEN 0 AND 20),
    max_runs_per_line BIGINT CHECK (max_runs_per_line > 0),
    facility_id       BIGINT CHECK (facility_id >= 0),
    decryptor_type_id BIGINT CHECK (decryptor_type_id >= 0),
    origin_id         BIGINT CHECK (origin_id > 0),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (job_id, target_id, product_type_id)
);
CREATE INDEX IF NOT EXISTS pipeline_overrides_job_product
    ON pipeline_overrides (job_id, product_type_id, target_id);
