-- ---------------------------------------------------------------------
-- Exact corporation structure rig slot observations (schema 265).
-- Observed provenance only; never copy into user-defined facilities.
-- The worker writes observations directly with pgx and source stamps;
-- this query is the test/read listing surface.
-- ---------------------------------------------------------------------
-- name: ListCorpStructureRigSlots :many
SELECT structure_id, corp_id, slot, rig_type_id, updated_at
FROM corp_structure_rig_slots
WHERE structure_id = ANY(sqlc.arg(structure_ids)::bigint[])
ORDER BY structure_id, slot;
