-- Schema step 228: blueprint materials by material. The item page's
-- "Used in" list and the market page's reaction line look formulas up
-- by the material they consume; without this index each read scans
-- every blueprint's materials. The table is small static data, so the
-- build holds its lock for a moment only.

CREATE INDEX IF NOT EXISTS sde_blueprint_materials_material_idx ON sde_blueprint_materials (material_type_id);
