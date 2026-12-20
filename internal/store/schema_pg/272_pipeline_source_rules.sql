-- Stable hierarchical source rules extend the root hangar cells and
-- installer selections. The existing pipeline_hangar_sources and
-- pipeline_job_sources tables stay compatible as the root selection; branch
-- rules refine personal descendants and production rules refine
-- owner -> installer -> facility/output. Zero IDs are wildcards at the
-- higher level. One-off job inclusion/exclusion stays separate from hangar
-- selection.
CREATE TABLE IF NOT EXISTS pipeline_asset_branches (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('character', 'corporation')),
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    location_id BIGINT NOT NULL CHECK (location_id > 0),
    branch_id BIGINT NOT NULL CHECK (branch_id > 0),
    included BOOLEAN NOT NULL,
    PRIMARY KEY (user_id, owner_kind, owner_id, location_id, branch_id)
);

CREATE TABLE IF NOT EXISTS pipeline_job_rules (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('character', 'corporation')),
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    installer_id BIGINT NOT NULL DEFAULT 0 CHECK (installer_id >= 0),
    facility_id BIGINT NOT NULL DEFAULT 0 CHECK (facility_id >= 0),
    output_id BIGINT NOT NULL DEFAULT 0 CHECK (output_id >= 0),
    included BOOLEAN NOT NULL,
    CHECK (owner_kind <> 'character' OR installer_id = 0 OR owner_id = installer_id),
    PRIMARY KEY (user_id, owner_kind, owner_id, installer_id, facility_id, output_id)
);

CREATE TABLE IF NOT EXISTS pipeline_job_inclusions (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('character', 'corporation')),
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    job_id BIGINT NOT NULL CHECK (job_id > 0),
    PRIMARY KEY (user_id, owner_kind, owner_id, job_id)
);
