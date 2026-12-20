-- Step 8: typed read-only projections of the currently stored ESI asset and
-- industry-job snapshots. They are views over the existing snapshot payloads,
-- never a second stock editor or a derived "available" total.
--
-- Each row keeps its reading source (character, kind, fetched_at and, for a
-- verified corporation snapshot, the current membership generation). Rows
-- from different readers are deliberately not merged: callers choose one
-- verified reader and deduplicate by item/job ID.
--
-- Access is checked at read time, not at selection time:
--   * the source character must have a working link and the endpoint's scope;
--   * a corporation snapshot must carry matching provenance, current
--     membership (a leave-and-return invalidates the old payload), recorded
--     allowed access and, when a roles snapshot is available, a role that
--     satisfies the endpoint;
--   * personal sources also respect a recorded refusal in snapshot_fetch_state;
--     corporation sources match the verified account reader and respect the
--     definitive corp_snapshot_access outcome (a refusal is recorded there);
--   * characters with no recorded grants are not granted access (same as the
--     application's characterHasScope check).
--
-- Parsing is defensive: empty payloads, malformed JSON, non-array payloads,
-- non-object elements and wrong-typed fields yield no row or a NULL field
-- instead of failing the view.

-- Parse one snapshot payload into JSON objects. Invalid/empty/non-array
-- payloads yield an empty set.
CREATE OR REPLACE FUNCTION pipeline_snapshot_objects(payload TEXT)
RETURNS SETOF JSONB
LANGUAGE plpgsql STABLE AS $$
DECLARE
    parsed JSONB;
BEGIN
    IF payload IS NULL OR btrim(payload) = '' THEN
        RETURN;
    END IF;
    BEGIN
        parsed := payload::jsonb;
    EXCEPTION WHEN others THEN
        RETURN;
    END;
    IF parsed IS NULL OR jsonb_typeof(parsed) <> 'array' THEN
        RETURN;
    END IF;
    RETURN QUERY
        SELECT element
        FROM jsonb_array_elements(parsed) AS items(element)
        WHERE jsonb_typeof(element) = 'object';
END;
$$;

-- Safe scalar extractors for JSON fields whose wrong type would otherwise
-- abort a view query. Numeric fields only accept JSON numbers in the signed
-- 64-bit range (18 digits covers every EVE identifier with margin).
CREATE OR REPLACE FUNCTION pipeline_safe_bigint(value JSONB)
RETURNS BIGINT
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN value IS NOT NULL
         AND jsonb_typeof(value) = 'number'
         AND (value #>> '{}') ~ '^-?[0-9]{1,18}$'
        THEN (value #>> '{}')::bigint
        ELSE NULL
    END;
$$;

CREATE OR REPLACE FUNCTION pipeline_safe_text(value JSONB)
RETURNS TEXT
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN value IS NOT NULL AND jsonb_typeof(value) = 'string'
        THEN value #>> '{}'
        ELSE NULL
    END;
$$;

CREATE OR REPLACE FUNCTION pipeline_safe_bool(value JSONB)
RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN value IS NOT NULL AND jsonb_typeof(value) = 'boolean'
        THEN (value #>> '{}')::boolean
        ELSE NULL
    END;
$$;

CREATE OR REPLACE FUNCTION pipeline_safe_timestamptz(value JSONB)
RETURNS TIMESTAMPTZ
LANGUAGE plpgsql STABLE AS $$
DECLARE
    raw TEXT;
BEGIN
    IF value IS NULL OR jsonb_typeof(value) <> 'string' THEN
        RETURN NULL;
    END IF;
    raw := value #>> '{}';
    IF btrim(raw) = '' THEN
        RETURN NULL;
    END IF;
    BEGIN
        RETURN raw::timestamptz;
    EXCEPTION WHEN others THEN
        RETURN NULL;
    END;
END;
$$;

CREATE OR REPLACE FUNCTION pipeline_safe_double(value JSONB)
RETURNS DOUBLE PRECISION
LANGUAGE plpgsql STABLE AS $$
DECLARE
    raw TEXT;
BEGIN
    IF value IS NULL OR jsonb_typeof(value) <> 'number' THEN
        RETURN NULL;
    END IF;
    raw := value #>> '{}';
    BEGIN
        RETURN raw::double precision;
    EXCEPTION WHEN others THEN
        RETURN NULL;
    END;
END;
$$;

-- Scopes are stored space-separated at sign-in (characters.scopes).
-- An empty/unknown grant set is not a grant for these ESI endpoints.
CREATE OR REPLACE FUNCTION pipeline_scope_has(raw TEXT, scope TEXT)
RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE AS $$
    SELECT raw IS NOT NULL AND btrim(raw) <> ''
       AND scope = ANY(regexp_split_to_array(btrim(raw), '\s+'));
$$;

-- A definitive refusal hides the stored payload immediately. Transient
-- fetch errors do not (the last good snapshot remains readable until ESI
-- answers again), matching the application readers.
CREATE OR REPLACE FUNCTION pipeline_fetch_refused(state TEXT, detail TEXT)
RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE AS $$
    SELECT COALESCE(state = 'role_missing', false)
        OR (state = 'error' AND (
            COALESCE(detail, '') LIKE 'ESI refused (401)%'
            OR COALESCE(detail, '') LIKE 'ESI refused (403)%'));
$$;

-- The roles endpoint is not provenance-tracked; an absent or unreadable
-- roles snapshot is unknown (do not lock out), while a readable roles list
-- must contain a role satisfying the endpoint.
CREATE OR REPLACE FUNCTION pipeline_corp_roles_permit(raw TEXT, kind TEXT)
RETURNS BOOLEAN
LANGUAGE plpgsql STABLE AS $$
DECLARE
    parsed JSONB;
    roles_value JSONB;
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
    roles_value := parsed -> 'roles';
    IF jsonb_typeof(roles_value) = 'null' THEN
        RETURN FALSE;
    END IF;
    IF jsonb_typeof(roles_value) <> 'array' THEN
        RETURN TRUE;
    END IF;
    IF EXISTS (
        SELECT 1
        FROM jsonb_array_elements(roles_value) AS held(value)
        WHERE jsonb_typeof(held.value) <> 'string'
    ) THEN
        RETURN TRUE;
    END IF;
    IF kind = 'corp_assets' THEN
        RETURN EXISTS (
            SELECT 1
            FROM jsonb_array_elements_text(roles_value) AS held(role)
            WHERE held.role = 'Director'
        );
    ELSIF kind = 'corp_industry_jobs' THEN
        RETURN EXISTS (
            SELECT 1
            FROM jsonb_array_elements_text(roles_value) AS held(role)
            WHERE held.role IN ('Director', 'Factory_Manager')
        );
    END IF;
    RETURN TRUE;
END;
$$;

-- Read snapshot timestamps through a function so migration replay (step 009
-- retypes these columns on old installs) is not blocked by a view column
-- dependency. The view still exposes typed timestamptz columns.
CREATE OR REPLACE FUNCTION pipeline_snapshot_bounds(p_character_id BIGINT, p_kind TEXT)
RETURNS TABLE(fetched_at TIMESTAMPTZ, cached_until TIMESTAMPTZ)
LANGUAGE plpgsql STABLE AS $$
BEGIN
    RETURN QUERY
        SELECT s.fetched_at, s.cached_until
        FROM character_snapshots s
        WHERE s.character_id = p_character_id AND s.kind = p_kind;
END;
$$;

CREATE OR REPLACE VIEW pipeline_asset_lots AS
WITH sources AS (
    SELECT
        s.kind AS snapshot_kind,
        s.character_id AS source_character_id,
        bounds.fetched_at::timestamptz AS source_fetched_at,
        bounds.cached_until::timestamptz AS source_cached_until,
        0::bigint AS source_membership_generation,
        'character'::text AS owner_kind,
        s.character_id AS owner_id,
        c.user_id AS account_user_id,
        s.payload
    FROM character_snapshots s
    JOIN LATERAL pipeline_snapshot_bounds(s.character_id, s.kind) AS bounds(fetched_at, cached_until) ON true
    JOIN characters c ON c.character_id = s.character_id
    LEFT JOIN snapshot_fetch_state f
      ON f.character_id = s.character_id AND f.kind = s.kind
    WHERE s.kind = 'assets'
      AND c.link_state IN ('', 'ok')
      AND pipeline_scope_has(c.scopes, 'esi-assets.read_assets.v1')
      AND NOT pipeline_fetch_refused(f.state, f.detail)
    UNION ALL
    SELECT
        s.kind,
        s.character_id,
        bounds.fetched_at::timestamptz,
        bounds.cached_until::timestamptz,
        m.membership_generation,
        'corporation'::text,
        s.corporation_id,
        c.user_id,
        s.payload
    FROM character_snapshots s
    JOIN LATERAL pipeline_snapshot_bounds(s.character_id, s.kind) AS bounds(fetched_at, cached_until) ON true
    JOIN character_corporations m
      ON m.character_id = s.character_id
     AND s.corporation_id IS NOT NULL
     AND m.corporation_id = s.corporation_id
    JOIN characters c ON c.character_id = s.character_id
    JOIN corp_snapshot_access a
      ON a.character_id = s.character_id
     AND a.corporation_id = s.corporation_id
     AND a.kind = s.kind
     AND a.allowed
    LEFT JOIN character_snapshots roles
      ON roles.character_id = s.character_id AND roles.kind = 'corp_roles'
    WHERE s.kind = 'corp_assets'
      AND c.link_state = 'ok'
      AND NOT (s.corporation_id >= 1000000 AND s.corporation_id < 2000000)
      AND pipeline_scope_has(c.scopes, 'esi-assets.read_corporation_assets.v1')
      AND pipeline_corp_roles_permit(roles.payload, s.kind)
)
SELECT
    s.snapshot_kind,
    s.source_character_id,
    s.source_fetched_at,
    s.source_cached_until,
    s.source_membership_generation,
    s.owner_kind,
    s.owner_id,
    s.account_user_id,
    lot.item_id,
    lot.type_id,
    lot.quantity,
    lot.location_id,
    lot.location_type,
    lot.location_flag,
    lot.is_singleton,
    lot.is_blueprint_copy
FROM sources s
CROSS JOIN LATERAL pipeline_snapshot_objects(s.payload) AS elem(value)
CROSS JOIN LATERAL (
    SELECT
        pipeline_safe_bigint(elem.value -> 'item_id') AS item_id,
        pipeline_safe_bigint(elem.value -> 'type_id') AS type_id,
        pipeline_safe_bigint(elem.value -> 'quantity') AS quantity,
        pipeline_safe_bigint(elem.value -> 'location_id') AS location_id,
        pipeline_safe_text(elem.value -> 'location_type') AS location_type,
        pipeline_safe_text(elem.value -> 'location_flag') AS location_flag,
        COALESCE(pipeline_safe_bool(elem.value -> 'is_singleton'), false)::boolean AS is_singleton,
        COALESCE(pipeline_safe_bool(elem.value -> 'is_blueprint_copy'), false)::boolean AS is_blueprint_copy
) lot
WHERE lot.item_id > 0
  AND lot.type_id > 0
  AND lot.quantity > 0
  AND lot.location_id > 0;

CREATE OR REPLACE VIEW pipeline_job_outputs AS
WITH sources AS (
    SELECT
        s.kind AS snapshot_kind,
        s.character_id AS source_character_id,
        bounds.fetched_at::timestamptz AS source_fetched_at,
        bounds.cached_until::timestamptz AS source_cached_until,
        0::bigint AS source_membership_generation,
        'character'::text AS owner_kind,
        s.character_id AS owner_id,
        c.user_id AS account_user_id,
        s.payload
    FROM character_snapshots s
    JOIN LATERAL pipeline_snapshot_bounds(s.character_id, s.kind) AS bounds(fetched_at, cached_until) ON true
    JOIN characters c ON c.character_id = s.character_id
    LEFT JOIN snapshot_fetch_state f
      ON f.character_id = s.character_id AND f.kind = s.kind
    WHERE s.kind = 'industry_jobs'
      AND c.link_state IN ('', 'ok')
      AND pipeline_scope_has(c.scopes, 'esi-industry.read_character_jobs.v1')
      AND NOT pipeline_fetch_refused(f.state, f.detail)
    UNION ALL
    SELECT
        s.kind,
        s.character_id,
        bounds.fetched_at::timestamptz,
        bounds.cached_until::timestamptz,
        m.membership_generation,
        'corporation'::text,
        s.corporation_id,
        c.user_id,
        s.payload
    FROM character_snapshots s
    JOIN LATERAL pipeline_snapshot_bounds(s.character_id, s.kind) AS bounds(fetched_at, cached_until) ON true
    JOIN character_corporations m
      ON m.character_id = s.character_id
     AND s.corporation_id IS NOT NULL
     AND m.corporation_id = s.corporation_id
    JOIN characters c ON c.character_id = s.character_id
    JOIN corp_snapshot_access a
      ON a.character_id = s.character_id
     AND a.corporation_id = s.corporation_id
     AND a.kind = s.kind
     AND a.allowed
    LEFT JOIN character_snapshots roles
      ON roles.character_id = s.character_id AND roles.kind = 'corp_roles'
    WHERE s.kind = 'corp_industry_jobs'
      AND c.link_state = 'ok'
      AND NOT (s.corporation_id >= 1000000 AND s.corporation_id < 2000000)
      AND pipeline_scope_has(c.scopes, 'esi-industry.read_corporation_jobs.v1')
      AND pipeline_corp_roles_permit(roles.payload, s.kind)
)
SELECT
    s.snapshot_kind,
    s.source_character_id,
    s.source_fetched_at,
    s.source_cached_until,
    s.source_membership_generation,
    s.owner_kind,
    s.owner_id,
    s.account_user_id,
    job.job_id,
    job.installer_id,
    job.blueprint_id,
    job.blueprint_type_id,
    job.blueprint_location_id,
    job.product_type_id,
    job.activity_id,
    job.runs,
    job.licensed_runs,
    job.successful_runs,
    job.status,
    job.facility_id,
    job.station_id,
    job.location_id,
    job.output_location_id,
    job.start_date,
    job.end_date,
    job.pause_date,
    job.completed_date,
    job.duration,
    job.cost,
    job.probability,
    job.completed_character_id
FROM sources s
CROSS JOIN LATERAL pipeline_snapshot_objects(s.payload) AS elem(value)
CROSS JOIN LATERAL (
    SELECT
        pipeline_safe_bigint(elem.value -> 'job_id') AS job_id,
        pipeline_safe_bigint(elem.value -> 'installer_id') AS installer_id,
        pipeline_safe_bigint(elem.value -> 'blueprint_id') AS blueprint_id,
        pipeline_safe_bigint(elem.value -> 'blueprint_type_id') AS blueprint_type_id,
        pipeline_safe_bigint(elem.value -> 'blueprint_location_id') AS blueprint_location_id,
        pipeline_safe_bigint(elem.value -> 'product_type_id') AS product_type_id,
        pipeline_safe_bigint(elem.value -> 'activity_id') AS activity_id,
        pipeline_safe_bigint(elem.value -> 'runs') AS runs,
        pipeline_safe_bigint(elem.value -> 'licensed_runs') AS licensed_runs,
        pipeline_safe_bigint(elem.value -> 'successful_runs') AS successful_runs,
        pipeline_safe_text(elem.value -> 'status') AS status,
        pipeline_safe_bigint(elem.value -> 'facility_id') AS facility_id,
        pipeline_safe_bigint(elem.value -> 'station_id') AS station_id,
        pipeline_safe_bigint(elem.value -> 'location_id') AS location_id,
        pipeline_safe_bigint(elem.value -> 'output_location_id') AS output_location_id,
        pipeline_safe_timestamptz(elem.value -> 'start_date') AS start_date,
        pipeline_safe_timestamptz(elem.value -> 'end_date') AS end_date,
        pipeline_safe_timestamptz(elem.value -> 'pause_date') AS pause_date,
        pipeline_safe_timestamptz(elem.value -> 'completed_date') AS completed_date,
        pipeline_safe_bigint(elem.value -> 'duration') AS duration,
        pipeline_safe_double(elem.value -> 'cost') AS cost,
        pipeline_safe_double(elem.value -> 'probability') AS probability,
        pipeline_safe_bigint(elem.value -> 'completed_character_id') AS completed_character_id
) job
WHERE job.job_id > 0
  AND job.status IN ('active', 'paused', 'ready', 'delivered', 'cancelled', 'reverted');
