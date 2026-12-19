-- Source provenance for exact corporation structure rig slot observations
-- (schema 265). Slot rows carry the source snapshot stamps and reporting
-- character, and use the real source stamp (not now()) as updated_at.
ALTER TABLE corp_structure_rig_slots
    ADD COLUMN IF NOT EXISTS source_character_id BIGINT,
    ADD COLUMN IF NOT EXISTS structures_fetched_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS assets_fetched_at TIMESTAMPTZ;

-- Per-corporation observation watermark. It survives empty replacements
-- and access-loss cleanup so an older authorized snapshot pair cannot
-- resurrect observations a newer pair or a cleanup already removed.
CREATE TABLE IF NOT EXISTS corp_structure_rig_slot_state (
    corp_id               BIGINT PRIMARY KEY,
    structures_fetched_at TIMESTAMPTZ NOT NULL,
    assets_fetched_at     TIMESTAMPTZ NOT NULL,
    source_character_id   BIGINT NOT NULL,
    updated_at            TIMESTAMPTZ NOT NULL
);

-- Joint structures+assets reader validity for exact rig observations:
-- current corporation membership, working link, recorded allowed access
-- for both kinds, verified snapshots for both kinds, current OAuth grants
-- (empty recorded grants remain unknown, not locked) and current role
-- snapshot (absent/unreadable roles remain unknown, not locked).
CREATE OR REPLACE FUNCTION corp_scope_text_has(raw TEXT, scope TEXT) RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE AS $$
    SELECT raw IS NOT NULL AND btrim(raw) <> ''
       AND scope = ANY(regexp_split_to_array(btrim(raw), '\s+'));
$$;

CREATE OR REPLACE FUNCTION corp_roles_payload_allows_rig_reader(raw TEXT) RETURNS BOOLEAN
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    parsed JSONB;
BEGIN
    IF raw IS NULL OR btrim(raw) = '' THEN
        RETURN TRUE;
    END IF;
    BEGIN
        parsed := raw::jsonb;
    EXCEPTION WHEN others THEN
        RETURN TRUE;
    END;
    IF jsonb_typeof(parsed) = 'null' THEN
        RETURN FALSE;
    END IF;
    IF jsonb_typeof(parsed) <> 'object' THEN
        RETURN TRUE;
    END IF;
    IF NOT (parsed ? 'roles') THEN
        RETURN FALSE;
    END IF;
    IF jsonb_typeof(parsed -> 'roles') <> 'array' THEN
        RETURN TRUE;
    END IF;
    -- Joint structures + assets observation requires Director (assets
    -- needs Director; Director also satisfies structures).
    RETURN EXISTS (
        SELECT 1
        FROM jsonb_array_elements_text(parsed -> 'roles') AS held(role)
        WHERE held.role = 'Director'
    );
END;
$$;

CREATE OR REPLACE FUNCTION corp_rig_slots_has_valid_reader(p_corp_id BIGINT) RETURNS BOOLEAN
LANGUAGE sql STABLE AS $$
    SELECT p_corp_id IS NOT NULL AND p_corp_id > 0 AND EXISTS (
        SELECT 1
        FROM characters c
        JOIN character_corporations m
          ON m.character_id = c.character_id AND m.corporation_id = p_corp_id
        JOIN corp_snapshot_access a_st
          ON a_st.character_id = c.character_id
         AND a_st.corporation_id = p_corp_id
         AND a_st.kind = 'corp_structures' AND a_st.allowed
        JOIN corp_snapshot_access a_as
          ON a_as.character_id = c.character_id
         AND a_as.corporation_id = p_corp_id
         AND a_as.kind = 'corp_assets' AND a_as.allowed
        JOIN character_snapshots st
          ON st.character_id = c.character_id
         AND st.corporation_id = p_corp_id AND st.kind = 'corp_structures'
        JOIN character_snapshots ast
          ON ast.character_id = c.character_id
         AND ast.corporation_id = p_corp_id AND ast.kind = 'corp_assets'
        LEFT JOIN character_snapshots r
          ON r.character_id = c.character_id AND r.kind = 'corp_roles'
        WHERE c.link_state = 'ok'
          AND (btrim(c.scopes) = '' OR (
              corp_scope_text_has(c.scopes, 'esi-corporations.read_structures.v1')
              AND corp_scope_text_has(c.scopes, 'esi-assets.read_corporation_assets.v1')
          ))
          AND corp_roles_payload_allows_rig_reader(r.payload)
    );
$$;

CREATE OR REPLACE FUNCTION cleanup_unreadable_corp_rig_slots(p_corp_id BIGINT) RETURNS VOID
LANGUAGE plpgsql AS $$
BEGIN
    IF p_corp_id IS NULL OR p_corp_id <= 0 THEN
        RETURN;
    END IF;
    -- Serialize with the worker's per-corporation replacement transaction.
    PERFORM pg_advisory_xact_lock(hashtextextended('corp-structure-rig-slots:' || p_corp_id::text, 0));
    IF NOT corp_rig_slots_has_valid_reader(p_corp_id) THEN
        DELETE FROM corp_structure_rig_slots WHERE corp_id = p_corp_id;
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION trigger_corp_rig_cleanup_access() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.kind IN ('corp_structures', 'corp_assets') THEN
            PERFORM cleanup_unreadable_corp_rig_slots(OLD.corporation_id);
        END IF;
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF OLD.kind IN ('corp_structures', 'corp_assets') THEN
            PERFORM cleanup_unreadable_corp_rig_slots(OLD.corporation_id);
        END IF;
        IF NEW.kind IN ('corp_structures', 'corp_assets') AND NEW.corporation_id IS DISTINCT FROM OLD.corporation_id THEN
            PERFORM cleanup_unreadable_corp_rig_slots(NEW.corporation_id);
        END IF;
        RETURN NULL;
    END IF;
    IF NEW.kind IN ('corp_structures', 'corp_assets') THEN
        PERFORM cleanup_unreadable_corp_rig_slots(NEW.corporation_id);
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS corp_snapshot_access_corp_rig_cleanup ON corp_snapshot_access;
CREATE TRIGGER corp_snapshot_access_corp_rig_cleanup
AFTER INSERT OR UPDATE OR DELETE ON corp_snapshot_access
FOR EACH ROW EXECUTE FUNCTION trigger_corp_rig_cleanup_access();

CREATE OR REPLACE FUNCTION trigger_corp_rig_cleanup_character() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
DECLARE
    member RECORD;
BEGIN
    -- A grant removed from a re-link revokes the previously recorded
    -- access immediately, even when the new scope string is empty (which
    -- otherwise means legacy-unknown, not locked).
    IF OLD.scopes IS DISTINCT FROM NEW.scopes THEN
        IF corp_scope_text_has(OLD.scopes, 'esi-corporations.read_structures.v1')
           AND NOT corp_scope_text_has(NEW.scopes, 'esi-corporations.read_structures.v1') THEN
            UPDATE corp_snapshot_access SET allowed = false, checked_at = now()
            WHERE character_id = NEW.character_id AND kind = 'corp_structures' AND allowed;
        END IF;
        IF corp_scope_text_has(OLD.scopes, 'esi-assets.read_corporation_assets.v1')
           AND NOT corp_scope_text_has(NEW.scopes, 'esi-assets.read_corporation_assets.v1') THEN
            UPDATE corp_snapshot_access SET allowed = false, checked_at = now()
            WHERE character_id = NEW.character_id AND kind = 'corp_assets' AND allowed;
        END IF;
    END IF;
    FOR member IN
        SELECT corporation_id FROM character_corporations WHERE character_id = NEW.character_id
    LOOP
        PERFORM cleanup_unreadable_corp_rig_slots(member.corporation_id);
    END LOOP;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS characters_corp_rig_cleanup ON characters;
CREATE TRIGGER characters_corp_rig_cleanup
AFTER UPDATE OF scopes, link_state ON characters
FOR EACH ROW
WHEN (OLD.scopes IS DISTINCT FROM NEW.scopes OR OLD.link_state IS DISTINCT FROM NEW.link_state)
EXECUTE FUNCTION trigger_corp_rig_cleanup_character();

CREATE OR REPLACE FUNCTION trigger_corp_rig_cleanup_membership() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM cleanup_unreadable_corp_rig_slots(OLD.corporation_id);
        RETURN NULL;
    END IF;
    IF OLD.corporation_id IS DISTINCT FROM NEW.corporation_id OR OLD.character_id IS DISTINCT FROM NEW.character_id THEN
        PERFORM cleanup_unreadable_corp_rig_slots(OLD.corporation_id);
        PERFORM cleanup_unreadable_corp_rig_slots(NEW.corporation_id);
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS character_corporations_corp_rig_cleanup ON character_corporations;
CREATE TRIGGER character_corporations_corp_rig_cleanup
AFTER UPDATE OR DELETE ON character_corporations
FOR EACH ROW EXECUTE FUNCTION trigger_corp_rig_cleanup_membership();

CREATE OR REPLACE FUNCTION trigger_corp_rig_cleanup_snapshot() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
DECLARE
    member RECORD;
    changed_character BIGINT;
    changed_kind TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        changed_character := OLD.character_id;
        changed_kind := OLD.kind;
        IF OLD.kind IN ('corp_structures', 'corp_assets') AND OLD.corporation_id IS NOT NULL THEN
            PERFORM cleanup_unreadable_corp_rig_slots(OLD.corporation_id);
        END IF;
    ELSIF TG_OP = 'INSERT' THEN
        changed_character := NEW.character_id;
        changed_kind := NEW.kind;
        IF NEW.kind IN ('corp_structures', 'corp_assets') AND NEW.corporation_id IS NOT NULL THEN
            PERFORM cleanup_unreadable_corp_rig_slots(NEW.corporation_id);
        END IF;
    ELSE
        changed_character := NEW.character_id;
        changed_kind := NEW.kind;
        IF OLD.kind IN ('corp_structures', 'corp_assets') AND OLD.corporation_id IS NOT NULL THEN
            PERFORM cleanup_unreadable_corp_rig_slots(OLD.corporation_id);
        END IF;
        IF NEW.kind IN ('corp_structures', 'corp_assets') AND NEW.corporation_id IS NOT NULL
           AND (OLD.kind IS DISTINCT FROM NEW.kind OR OLD.corporation_id IS DISTINCT FROM NEW.corporation_id
                OR OLD.payload IS DISTINCT FROM NEW.payload) THEN
            PERFORM cleanup_unreadable_corp_rig_slots(NEW.corporation_id);
        END IF;
    END IF;
    IF changed_kind = 'corp_roles' THEN
        FOR member IN
            SELECT corporation_id FROM character_corporations WHERE character_id = changed_character
        LOOP
            PERFORM cleanup_unreadable_corp_rig_slots(member.corporation_id);
        END LOOP;
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS character_snapshots_corp_rig_insert ON character_snapshots;
CREATE TRIGGER character_snapshots_corp_rig_insert
AFTER INSERT ON character_snapshots
FOR EACH ROW
WHEN (NEW.kind IN ('corp_structures', 'corp_assets', 'corp_roles'))
EXECUTE FUNCTION trigger_corp_rig_cleanup_snapshot();

DROP TRIGGER IF EXISTS character_snapshots_corp_rig_update ON character_snapshots;
CREATE TRIGGER character_snapshots_corp_rig_update
AFTER UPDATE ON character_snapshots
FOR EACH ROW
WHEN (OLD.kind IN ('corp_structures', 'corp_assets', 'corp_roles')
      OR NEW.kind IN ('corp_structures', 'corp_assets', 'corp_roles'))
EXECUTE FUNCTION trigger_corp_rig_cleanup_snapshot();

DROP TRIGGER IF EXISTS character_snapshots_corp_rig_delete ON character_snapshots;
CREATE TRIGGER character_snapshots_corp_rig_delete
AFTER DELETE ON character_snapshots
FOR EACH ROW
WHEN (OLD.kind IN ('corp_structures', 'corp_assets', 'corp_roles'))
EXECUTE FUNCTION trigger_corp_rig_cleanup_snapshot();
