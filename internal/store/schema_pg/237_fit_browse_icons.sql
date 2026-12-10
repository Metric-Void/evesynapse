-- Schema step 237: each Browse tree group names a type whose icon
-- stands for it, so the explorer draws a picture beside the group.
-- The rows are rebuilt from the stored static data when the tree's
-- builder changes (app.ensureFitBrowse), so existing rows fill in
-- without a new import.
ALTER TABLE fit_browse_groups ADD COLUMN IF NOT EXISTS icon_type_id BIGINT NOT NULL DEFAULT 0;
