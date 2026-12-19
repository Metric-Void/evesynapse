-- Saved service settings are planning assumptions, never observations of
-- a corporation structure or evidence that a service is online.
ALTER TABLE user_industry_facilities
    ADD COLUMN IF NOT EXISTS service_fit_mode TEXT NOT NULL DEFAULT 'unknown'
    CHECK (service_fit_mode IN ('unknown', 'assumed'));

CREATE TABLE IF NOT EXISTS industry_facility_services (
    facility_id BIGINT NOT NULL REFERENCES user_industry_facilities(id) ON DELETE CASCADE,
    slot SMALLINT NOT NULL CHECK (slot BETWEEN 0 AND 7),
    service_type_id BIGINT NOT NULL CHECK (service_type_id > 0),
    PRIMARY KEY (facility_id, slot)
);
