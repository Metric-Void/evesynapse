-- NULL inherits the job's copied default; zero explicitly uses no decryptor.
ALTER TABLE pipeline_targets
    ADD COLUMN IF NOT EXISTS decryptor_override BIGINT
    CHECK (decryptor_override >= 0);
