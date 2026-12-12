-- Never infer a corporation snapshot's owner from a character's current
-- membership: the character can have moved since this payload was fetched.
ALTER TABLE character_snapshots ADD COLUMN IF NOT EXISTS corporation_id BIGINT;
ALTER TABLE character_corporations ADD COLUMN IF NOT EXISTS membership_generation BIGINT NOT NULL DEFAULT 0;

-- Preserve the last definitive authorization outcome separately from
-- transient fetch errors. A successful direct fetch is the only grant.
CREATE TABLE IF NOT EXISTS corp_snapshot_access (
    character_id BIGINT NOT NULL REFERENCES characters(character_id) ON DELETE CASCADE,
    corporation_id BIGINT NOT NULL,
    kind TEXT NOT NULL,
    allowed BOOLEAN NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (character_id, corporation_id, kind)
);

-- A leave-and-return must not revive an older authorization or payload.
CREATE OR REPLACE FUNCTION bump_corp_membership_generation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.corporation_id IS DISTINCT FROM NEW.corporation_id THEN
        NEW.membership_generation := OLD.membership_generation + 1;
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS character_corp_generation ON character_corporations;
CREATE TRIGGER character_corp_generation
BEFORE UPDATE OF corporation_id ON character_corporations
FOR EACH ROW EXECUTE FUNCTION bump_corp_membership_generation();

CREATE OR REPLACE FUNCTION invalidate_moved_corp_snapshots() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.corporation_id IS DISTINCT FROM NEW.corporation_id THEN
        DELETE FROM corp_snapshot_access WHERE character_id = NEW.character_id;
        UPDATE character_snapshots SET corporation_id = NULL
        WHERE character_id = NEW.character_id AND corporation_id IS NOT NULL;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS character_corp_snapshot_invalidate ON character_corporations;
CREATE TRIGGER character_corp_snapshot_invalidate
AFTER UPDATE OF corporation_id ON character_corporations
FOR EACH ROW EXECUTE FUNCTION invalidate_moved_corp_snapshots();
