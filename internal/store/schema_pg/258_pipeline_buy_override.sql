-- Explicit buy must be distinguishable from an absent override when a
-- copied blueprint default says to make that product.
ALTER TABLE pipeline_recipe_choices
    ADD COLUMN IF NOT EXISTS make_product BOOLEAN NOT NULL DEFAULT TRUE;
