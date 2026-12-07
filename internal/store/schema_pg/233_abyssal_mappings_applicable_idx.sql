-- Covering index for listing mutaplasmids that apply to a base module
-- or drone on its item page without scanning abyssal_mappings.
CREATE INDEX IF NOT EXISTS abyssal_mappings_applicable_idx
    ON abyssal_mappings (applicable_type_id);
