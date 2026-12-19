-- Whether automatic facility selection may consider a saved facility.
-- Legacy tier-only rows are excluded separately by the selector; this flag
-- stores the user's explicit choice and defaults to eligible for existing rows.
ALTER TABLE user_industry_facilities
    ADD COLUMN IF NOT EXISTS eligible_for_auto BOOLEAN NOT NULL DEFAULT true;
