-- name: InsertAdminAudit :exec
INSERT INTO admin_audit (at, action, user_id, character_id, character_name, target, detail)
VALUES (sqlc.arg(at), sqlc.arg(action), sqlc.arg(user_id), sqlc.arg(character_id), sqlc.arg(character_name), sqlc.arg(target), sqlc.arg(detail));

-- name: ListAdminAudit :many
-- The audit page: admin_audit and the notice trail as one list,
-- newest first, filtered and paged in SQL. An empty action, a zero
-- user_id and NULL bounds mean no filter; before_at with before_src
-- and before_id continues after the last row of the previous page.
SELECT e.src, e.id, e.at, e.action, e.user_id, e.character_id, e.character_name, e.target, e.detail
FROM (
    SELECT 1::int AS src, a.id, a.at, a.action, a.user_id, a.character_id, a.character_name, a.target, a.detail
    FROM admin_audit a
    UNION ALL
    SELECT 2::int AS src, n.id, n.at, ('notice.' || n.action)::text, n.user_id, n.character_id, n.character_name,
           n.title, n.severity
    FROM global_notice_audit n
) e
WHERE (sqlc.arg(action)::text = '' OR e.action = sqlc.arg(action)::text)
  AND (sqlc.arg(user_id)::bigint = 0 OR e.user_id = sqlc.arg(user_id)::bigint)
  AND (sqlc.narg(since)::timestamptz IS NULL OR e.at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(until)::timestamptz IS NULL OR e.at < sqlc.narg(until)::timestamptz)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (e.at, e.src, e.id) < (sqlc.narg(before_at)::timestamptz, sqlc.arg(before_src)::int, sqlc.arg(before_id)::bigint))
ORDER BY e.at DESC, e.src DESC, e.id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListAdminAuditActors :many
-- The audit page's admin filter: everyone in the newest entries of
-- both trails, with the character they last acted as.
SELECT e.user_id, (array_agg(e.character_name ORDER BY e.at DESC))[1]::text AS character_name
FROM (
    (SELECT a.user_id, a.character_name, a.at FROM admin_audit a ORDER BY a.at DESC LIMIT 2000)
    UNION ALL
    (SELECT n.user_id, n.character_name, n.at FROM global_notice_audit n ORDER BY n.at DESC LIMIT 2000)
) e
GROUP BY e.user_id
ORDER BY MAX(e.at) DESC
LIMIT 100;
