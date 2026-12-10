-- Schema step 238: each Browse tree group counts its types per slot
-- family, so Fittable only can keep the groups that hold a family with
-- a free slot and drop the rest. The rows are rebuilt from the stored
-- static data when the tree's builder changes (app.ensureFitBrowse).
ALTER TABLE fit_browse_groups ADD COLUMN IF NOT EXISTS family_counts JSONB NOT NULL DEFAULT '{}';
