-- Schema step 197: a recipe value says for each side whether it priced,
-- which item stopped it and whether the fallback spoke. The existing
-- priced, missing_type_id and fallback_used columns are the sell side.
-- Existing rows copy them until the next sweep rewrites them.
ALTER TABLE industry_recipe_values ADD COLUMN IF NOT EXISTS priced_buy BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE industry_recipe_values ADD COLUMN IF NOT EXISTS missing_buy_type_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE industry_recipe_values ADD COLUMN IF NOT EXISTS fallback_buy BOOLEAN NOT NULL DEFAULT false;
UPDATE industry_recipe_values
SET priced_buy = priced, missing_buy_type_id = missing_type_id, fallback_buy = fallback_used;
