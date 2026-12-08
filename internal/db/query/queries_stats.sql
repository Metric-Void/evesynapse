-- Admin analytics (097): the recorder's writes and the Analytics
-- section's reads. Comments stay ASCII-only (sqlc parser).

-- ---------------------------------------------------------------------
-- Recorder flush: one transaction per minute, upserts only.
-- ---------------------------------------------------------------------

-- name: UpsertStatsRequest :exec
INSERT INTO stats_requests_minute (minute, route_group, status_class, requests)
VALUES (sqlc.arg(minute)::timestamptz, sqlc.arg(route_group), sqlc.arg(status_class)::smallint, sqlc.arg(requests))
ON CONFLICT (minute, route_group, status_class)
DO UPDATE SET requests = stats_requests_minute.requests + excluded.requests;

-- name: UpsertStatsDuration :exec
INSERT INTO stats_durations_minute (minute, route_group, bucket, hits)
VALUES (sqlc.arg(minute)::timestamptz, sqlc.arg(route_group), sqlc.arg(bucket)::smallint, sqlc.arg(hits))
ON CONFLICT (minute, route_group, bucket)
DO UPDATE SET hits = stats_durations_minute.hits + excluded.hits;

-- name: UpsertStatsESI :exec
INSERT INTO stats_esi_minute (minute, family, calls, errors)
VALUES (sqlc.arg(minute)::timestamptz, sqlc.arg(family), sqlc.arg(calls), sqlc.arg(errors))
ON CONFLICT (minute, family)
DO UPDATE SET calls = stats_esi_minute.calls + excluded.calls,
              errors = stats_esi_minute.errors + excluded.errors;

-- name: UpsertStatsEvent :exec
INSERT INTO stats_events_minute (minute, kind, count)
VALUES (sqlc.arg(minute)::timestamptz, sqlc.arg(kind), sqlc.arg(count))
ON CONFLICT (minute, kind)
DO UPDATE SET count = stats_events_minute.count + excluded.count;

-- name: UpsertStatsUsage :exec
INSERT INTO stats_usage_minute (minute, route_group, audience, requests, errors)
VALUES (sqlc.arg(minute)::timestamptz, sqlc.arg(route_group), sqlc.arg(audience), sqlc.arg(requests), sqlc.arg(errors))
ON CONFLICT (minute, route_group, audience)
DO UPDATE SET
    requests = stats_usage_minute.requests + excluded.requests,
    errors = stats_usage_minute.errors + excluded.errors;

-- name: UpsertStatsHost :exec
INSERT INTO stats_host_minute (
    minute, load1, load5, load15, mem_used_bytes, mem_total_bytes, app_rss_bytes, goroutines,
    disk_used_bytes, disk_total_bytes, cpu_pct, app_cpu_pct, mem_cache_bytes,
    swap_used_bytes, swap_total_bytes, heap_inuse_bytes,
    net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps
)
VALUES (
    sqlc.arg(minute)::timestamptz, sqlc.arg(load1), sqlc.arg(load5), sqlc.arg(load15),
    sqlc.arg(mem_used_bytes), sqlc.arg(mem_total_bytes), sqlc.arg(app_rss_bytes), sqlc.arg(goroutines),
    sqlc.arg(disk_used_bytes), sqlc.arg(disk_total_bytes),
    sqlc.arg(cpu_pct), sqlc.arg(app_cpu_pct), sqlc.arg(mem_cache_bytes),
    sqlc.arg(swap_used_bytes), sqlc.arg(swap_total_bytes), sqlc.arg(heap_inuse_bytes),
    sqlc.arg(net_rx_bps), sqlc.arg(net_tx_bps), sqlc.arg(disk_read_bps), sqlc.arg(disk_write_bps)
)
ON CONFLICT (minute) DO UPDATE SET
    load1 = excluded.load1, load5 = excluded.load5, load15 = excluded.load15,
    mem_used_bytes = excluded.mem_used_bytes, mem_total_bytes = excluded.mem_total_bytes,
    app_rss_bytes = excluded.app_rss_bytes, goroutines = excluded.goroutines,
    disk_used_bytes = excluded.disk_used_bytes, disk_total_bytes = excluded.disk_total_bytes,
    cpu_pct = excluded.cpu_pct, app_cpu_pct = excluded.app_cpu_pct,
    mem_cache_bytes = excluded.mem_cache_bytes,
    swap_used_bytes = excluded.swap_used_bytes, swap_total_bytes = excluded.swap_total_bytes,
    heap_inuse_bytes = excluded.heap_inuse_bytes,
    net_rx_bps = excluded.net_rx_bps, net_tx_bps = excluded.net_tx_bps,
    disk_read_bps = excluded.disk_read_bps, disk_write_bps = excluded.disk_write_bps;

-- name: InsertStatsCycle :exec
INSERT INTO stats_cycles (at, took_ms, fetches, budget, deferred, characters, esi_state)
VALUES (sqlc.arg(at)::timestamptz, sqlc.arg(took_ms), sqlc.arg(fetches), sqlc.arg(budget), sqlc.arg(deferred), sqlc.arg(characters), sqlc.arg(esi_state))
ON CONFLICT (at) DO NOTHING;

-- name: InsertStatsCyclePhase :exec
INSERT INTO stats_cycle_phases (cycle_at, phase, took_ms)
VALUES (sqlc.arg(cycle_at)::timestamptz, sqlc.arg(phase), sqlc.arg(took_ms))
ON CONFLICT (cycle_at, phase) DO UPDATE SET took_ms = excluded.took_ms;

-- name: UpsertStatsInventory :exec
INSERT INTO stats_inventory (hour, name, rows_est, size_bytes)
VALUES (sqlc.arg(hour)::timestamptz, sqlc.arg(name), sqlc.arg(rows_est), sqlc.arg(size_bytes))
ON CONFLICT (hour, name) DO UPDATE SET rows_est = excluded.rows_est, size_bytes = excluded.size_bytes;

-- name: InsertStatsBacklog :exec
INSERT INTO stats_backlogs (cycle_at, backlog, depth)
VALUES (sqlc.arg(cycle_at)::timestamptz, sqlc.arg(backlog), sqlc.arg(depth))
ON CONFLICT (cycle_at, backlog) DO UPDATE SET depth = excluded.depth;

-- The backlog depths the flush records at the end of a cycle,
-- counted from the tables that own each backlog. The killmail
-- count is the merge pass's own work list (ListESIKillsToMerge)
-- without its cap; the record counts ride the drain indexes on
-- (state, ...).

-- name: CountKillmailsToMerge :one
SELECT count(*)::bigint AS n FROM killmail_details d
WHERE NOT EXISTS (SELECT 1 FROM kills k WHERE k.killmail_id = d.killmail_id);

-- name: CountPendingPilotRecords :one
SELECT count(*)::bigint AS n FROM pilot_records WHERE state = 'pending';

-- name: CountPendingCorporationRecords :one
SELECT count(*)::bigint AS n FROM corporation_records WHERE state = 'pending';

-- (The inventory snapshot's pg_class reads live in stats_recorder.go
-- as raw SQL: sqlc's schema input has no pg_catalog.)

-- ---------------------------------------------------------------------
-- Rollup and retention. Each rollup runs with its delete in one
-- transaction (the recorder does), so a crash cannot double-count:
-- rolled minutes are gone before the transaction commits.
-- ---------------------------------------------------------------------

-- name: RollupStatsRequests :exec
INSERT INTO stats_requests_hourly (hour, route_group, status_class, requests)
SELECT date_trunc('hour', minute), route_group, status_class, sum(requests)
FROM stats_requests_minute WHERE minute < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2, 3
ON CONFLICT (hour, route_group, status_class)
DO UPDATE SET requests = stats_requests_hourly.requests + excluded.requests;

-- name: DeleteStatsRequestsRolled :exec
DELETE FROM stats_requests_minute WHERE minute < sqlc.arg(cutoff)::timestamptz;

-- name: RollupStatsDurations :exec
INSERT INTO stats_durations_hourly (hour, route_group, bucket, hits)
SELECT date_trunc('hour', minute), route_group, bucket, sum(hits)
FROM stats_durations_minute WHERE minute < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2, 3
ON CONFLICT (hour, route_group, bucket)
DO UPDATE SET hits = stats_durations_hourly.hits + excluded.hits;

-- name: DeleteStatsDurationsRolled :exec
DELETE FROM stats_durations_minute WHERE minute < sqlc.arg(cutoff)::timestamptz;

-- name: RollupStatsESI :exec
INSERT INTO stats_esi_hourly (hour, family, calls, errors)
SELECT date_trunc('hour', minute), family, sum(calls), sum(errors)
FROM stats_esi_minute WHERE minute < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2
ON CONFLICT (hour, family)
DO UPDATE SET calls = stats_esi_hourly.calls + excluded.calls,
              errors = stats_esi_hourly.errors + excluded.errors;

-- name: DeleteStatsESIRolled :exec
DELETE FROM stats_esi_minute WHERE minute < sqlc.arg(cutoff)::timestamptz;

-- name: UpsertStatsESIRoutes :exec
-- One minute's ESI calls per route and answer (schema 210), in one write.
INSERT INTO stats_esi_route_minute (minute, route, status, calls)
SELECT sqlc.arg(minute)::timestamptz, unnest(sqlc.arg(routes)::text[]),
       unnest(sqlc.arg(statuses)::int[]), unnest(sqlc.arg(calls)::bigint[])
ON CONFLICT (minute, route, status)
DO UPDATE SET calls = stats_esi_route_minute.calls + excluded.calls;

-- name: RollupStatsESIRoutes :exec
INSERT INTO stats_esi_route_hourly (hour, route, status, calls)
SELECT date_trunc('hour', minute), route, status, sum(calls)
FROM stats_esi_route_minute WHERE minute < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2, 3
ON CONFLICT (hour, route, status)
DO UPDATE SET calls = stats_esi_route_hourly.calls + excluded.calls;

-- name: DeleteStatsESIRoutesRolled :exec
DELETE FROM stats_esi_route_minute WHERE minute < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsESIRoutesHourly :exec
DELETE FROM stats_esi_route_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: StatsESIRoutesWindowMinutes :many
SELECT route, status, sum(calls)::bigint AS calls
FROM stats_esi_route_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1, 2 ORDER BY 3 DESC LIMIT 1000;

-- name: StatsESIRoutesWindowHours :many
SELECT route, status, sum(calls)::bigint AS calls
FROM stats_esi_route_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1, 2 ORDER BY 3 DESC LIMIT 1000;

-- name: ListUnnamedIDs :many
-- IDs POST /universe/names/ answered 404 for on their own since the
-- cutoff (schema 210): left out of later batches.
SELECT id FROM esi_unnamed_ids
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND checked_at >= sqlc.arg(since)::timestamptz;

-- name: RememberUnnamedID :exec
INSERT INTO esi_unnamed_ids (id, checked_at) VALUES ($1, $2)
ON CONFLICT (id) DO UPDATE SET checked_at = excluded.checked_at;

-- name: RollupStatsEvents :exec
INSERT INTO stats_events_hourly (hour, kind, count)
SELECT date_trunc('hour', minute), kind, sum(count)
FROM stats_events_minute WHERE minute < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2
ON CONFLICT (hour, kind)
DO UPDATE SET count = stats_events_hourly.count + excluded.count;

-- name: DeleteStatsEventsRolled :exec
DELETE FROM stats_events_minute WHERE minute < sqlc.arg(cutoff)::timestamptz;

-- name: RollupStatsUsage :exec
INSERT INTO stats_usage_hourly (hour, route_group, audience, requests, errors)
SELECT date_trunc('hour', minute), route_group, audience, sum(requests), sum(errors)
FROM stats_usage_minute WHERE minute < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2, 3
ON CONFLICT (hour, route_group, audience)
DO UPDATE SET
    requests = stats_usage_hourly.requests + excluded.requests,
    errors = stats_usage_hourly.errors + excluded.errors;

-- name: DeleteStatsUsageRolled :exec
DELETE FROM stats_usage_minute WHERE minute < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsUsageHourly :exec
DELETE FROM stats_usage_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: RollupStatsHost :exec
INSERT INTO stats_host_hourly (
    hour, samples, load1_sum, load1_max, load5_sum, load15_sum,
    mem_used_sum, mem_used_max, mem_total_bytes, app_rss_sum, goroutines_max,
    disk_used_bytes, disk_total_bytes,
    cpu_pct_sum, cpu_pct_max, app_cpu_pct_sum, mem_cache_sum,
    swap_used_sum, swap_total_bytes, heap_inuse_sum,
    net_rx_bps_sum, net_tx_bps_sum, disk_read_bps_sum, disk_write_bps_sum
)
SELECT date_trunc('hour', minute), count(*), sum(load1), max(load1), sum(load5), sum(load15),
       sum(mem_used_bytes), max(mem_used_bytes), max(mem_total_bytes),
       sum(app_rss_bytes), max(goroutines), max(disk_used_bytes), max(disk_total_bytes),
       sum(cpu_pct), max(cpu_pct), sum(app_cpu_pct), sum(mem_cache_bytes),
       sum(swap_used_bytes), max(swap_total_bytes), sum(heap_inuse_bytes),
       sum(net_rx_bps), sum(net_tx_bps), sum(disk_read_bps), sum(disk_write_bps)
FROM stats_host_minute WHERE minute < sqlc.arg(cutoff)::timestamptz
GROUP BY 1
ON CONFLICT (hour) DO UPDATE SET
    samples = stats_host_hourly.samples + excluded.samples,
    load1_sum = stats_host_hourly.load1_sum + excluded.load1_sum,
    load1_max = GREATEST(stats_host_hourly.load1_max, excluded.load1_max),
    load5_sum = stats_host_hourly.load5_sum + excluded.load5_sum,
    load15_sum = stats_host_hourly.load15_sum + excluded.load15_sum,
    mem_used_sum = stats_host_hourly.mem_used_sum + excluded.mem_used_sum,
    mem_used_max = GREATEST(stats_host_hourly.mem_used_max, excluded.mem_used_max),
    mem_total_bytes = excluded.mem_total_bytes,
    app_rss_sum = stats_host_hourly.app_rss_sum + excluded.app_rss_sum,
    goroutines_max = GREATEST(stats_host_hourly.goroutines_max, excluded.goroutines_max),
    disk_used_bytes = excluded.disk_used_bytes,
    disk_total_bytes = excluded.disk_total_bytes,
    cpu_pct_sum = stats_host_hourly.cpu_pct_sum + excluded.cpu_pct_sum,
    cpu_pct_max = GREATEST(stats_host_hourly.cpu_pct_max, excluded.cpu_pct_max),
    app_cpu_pct_sum = stats_host_hourly.app_cpu_pct_sum + excluded.app_cpu_pct_sum,
    mem_cache_sum = stats_host_hourly.mem_cache_sum + excluded.mem_cache_sum,
    swap_used_sum = stats_host_hourly.swap_used_sum + excluded.swap_used_sum,
    swap_total_bytes = excluded.swap_total_bytes,
    heap_inuse_sum = stats_host_hourly.heap_inuse_sum + excluded.heap_inuse_sum,
    net_rx_bps_sum = stats_host_hourly.net_rx_bps_sum + excluded.net_rx_bps_sum,
    net_tx_bps_sum = stats_host_hourly.net_tx_bps_sum + excluded.net_tx_bps_sum,
    disk_read_bps_sum = stats_host_hourly.disk_read_bps_sum + excluded.disk_read_bps_sum,
    disk_write_bps_sum = stats_host_hourly.disk_write_bps_sum + excluded.disk_write_bps_sum;

-- name: DeleteStatsHostRolled :exec
DELETE FROM stats_host_minute WHERE minute < sqlc.arg(cutoff)::timestamptz;

-- name: RollupStatsCycles :exec
INSERT INTO stats_cycles_hourly (hour, cycles, took_sum_ms, took_max_ms, fetches_sum, deferred_sum)
SELECT date_trunc('hour', at), count(*), sum(took_ms), max(took_ms), sum(fetches), sum(deferred)
FROM stats_cycles WHERE at < sqlc.arg(cutoff)::timestamptz
GROUP BY 1
ON CONFLICT (hour) DO UPDATE SET
    cycles = stats_cycles_hourly.cycles + excluded.cycles,
    took_sum_ms = stats_cycles_hourly.took_sum_ms + excluded.took_sum_ms,
    took_max_ms = GREATEST(stats_cycles_hourly.took_max_ms, excluded.took_max_ms),
    fetches_sum = stats_cycles_hourly.fetches_sum + excluded.fetches_sum,
    deferred_sum = stats_cycles_hourly.deferred_sum + excluded.deferred_sum;

-- name: DeleteStatsCyclesRolled :exec
DELETE FROM stats_cycles WHERE at < sqlc.arg(cutoff)::timestamptz;

-- name: RollupStatsCyclePhases :exec
INSERT INTO stats_cycle_phases_hourly (hour, phase, took_sum_ms, samples)
SELECT date_trunc('hour', cycle_at), phase, sum(took_ms), count(*)
FROM stats_cycle_phases WHERE cycle_at < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2
ON CONFLICT (hour, phase) DO UPDATE SET
    took_sum_ms = stats_cycle_phases_hourly.took_sum_ms + excluded.took_sum_ms,
    samples = stats_cycle_phases_hourly.samples + excluded.samples;

-- name: DeleteStatsCyclePhasesRolled :exec
DELETE FROM stats_cycle_phases WHERE cycle_at < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsRequestsHourly :exec
DELETE FROM stats_requests_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsDurationsHourly :exec
DELETE FROM stats_durations_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsESIHourly :exec
DELETE FROM stats_esi_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsEventsHourly :exec
DELETE FROM stats_events_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsHostHourly :exec
DELETE FROM stats_host_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsCyclesHourly :exec
DELETE FROM stats_cycles_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsCyclePhasesHourly :exec
DELETE FROM stats_cycle_phases_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsInventory :exec
DELETE FROM stats_inventory WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: RollupStatsBacklogs :exec
INSERT INTO stats_backlogs_hourly (hour, backlog, depth_avg, depth_max, samples)
SELECT date_trunc('hour', cycle_at), backlog, avg(depth)::float8, max(depth), count(*)
FROM stats_backlogs WHERE cycle_at < sqlc.arg(cutoff)::timestamptz
GROUP BY 1, 2
ON CONFLICT (hour, backlog) DO UPDATE SET
    depth_avg = (stats_backlogs_hourly.depth_avg * stats_backlogs_hourly.samples
                 + excluded.depth_avg * excluded.samples)
                / (stats_backlogs_hourly.samples + excluded.samples),
    depth_max = GREATEST(stats_backlogs_hourly.depth_max, excluded.depth_max),
    samples = stats_backlogs_hourly.samples + excluded.samples;

-- name: DeleteStatsBacklogsRolled :exec
DELETE FROM stats_backlogs WHERE cycle_at < sqlc.arg(cutoff)::timestamptz;

-- name: PruneStatsBacklogsHourly :exec
DELETE FROM stats_backlogs_hourly WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- ---------------------------------------------------------------------
-- Analytics reads: minute tables for the 24h and 7d ranges, hourly
-- rollups for 30d. Bucket steps arrive in seconds; bucketing is
-- epoch math so one query serves every range.
-- ---------------------------------------------------------------------

-- name: StatsTrafficMinutes :many
SELECT (to_timestamp(floor(extract(epoch FROM minute) / sqlc.arg(step_seconds)::float8) * sqlc.arg(step_seconds)::float8))::timestamptz AS bucket,
       status_class, sum(requests)::bigint AS requests
FROM stats_requests_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1, 2 ORDER BY 1, 2;

-- name: StatsTrafficHours :many
SELECT (to_timestamp(floor(extract(epoch FROM hour) / sqlc.arg(step_seconds)::float8) * sqlc.arg(step_seconds)::float8))::timestamptz AS bucket,
       status_class, sum(requests)::bigint AS requests
FROM stats_requests_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1, 2 ORDER BY 1, 2;

-- name: StatsTopGroupsMinutes :many
SELECT route_group, sum(requests)::bigint AS requests
FROM stats_requests_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 2 DESC LIMIT sqlc.arg(lim);

-- name: StatsTopGroupsHours :many
SELECT route_group, sum(requests)::bigint AS requests
FROM stats_requests_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 2 DESC LIMIT sqlc.arg(lim);

-- name: StatsDurationsForGroupsMinutes :many
SELECT route_group, bucket, sum(hits)::bigint AS hits
FROM stats_durations_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
  AND route_group = ANY(sqlc.arg(groups)::text[])
GROUP BY 1, 2;

-- name: StatsDurationsForGroupsHours :many
SELECT route_group, bucket, sum(hits)::bigint AS hits
FROM stats_durations_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
  AND route_group = ANY(sqlc.arg(groups)::text[])
GROUP BY 1, 2;

-- name: StatsDurationsAllMinutes :many
SELECT bucket, sum(hits)::bigint AS hits
FROM stats_durations_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsDurationsAllHours :many
SELECT bucket, sum(hits)::bigint AS hits
FROM stats_durations_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsESIWindowMinutes :many
SELECT family, sum(calls)::bigint AS calls, sum(errors)::bigint AS errors
FROM stats_esi_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 2 DESC LIMIT sqlc.arg(lim);

-- name: StatsESIWindowHours :many
SELECT family, sum(calls)::bigint AS calls, sum(errors)::bigint AS errors
FROM stats_esi_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 2 DESC LIMIT sqlc.arg(lim);

-- name: StatsEventsWindowMinutes :many
SELECT kind, sum(count)::bigint AS count
FROM stats_events_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsEventsWindowHours :many
SELECT kind, sum(count)::bigint AS count
FROM stats_events_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsCycleSeries :many
SELECT (to_timestamp(floor(extract(epoch FROM at) / sqlc.arg(step_seconds)::float8) * sqlc.arg(step_seconds)::float8))::timestamptz AS bucket,
       avg(took_ms)::float8 AS avg_ms, count(*)::bigint AS cycles
FROM stats_cycles
WHERE at >= sqlc.arg(from_ts)::timestamptz AND at < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: StatsCycleSeriesHours :many
SELECT hour AS bucket,
       (sum(took_sum_ms) / NULLIF(sum(cycles), 0))::float8 AS avg_ms,
       sum(cycles)::bigint AS cycles
FROM stats_cycles_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: StatsCycleSummary :one
SELECT count(*)::bigint AS cycles,
       coalesce(avg(took_ms), 0)::float8 AS avg_ms,
       coalesce(max(took_ms), 0)::bigint AS max_ms,
       coalesce((percentile_cont(0.95) WITHIN GROUP (ORDER BY took_ms))::float8, 0::float8) AS p95_ms,
       coalesce(sum(fetches), 0)::bigint AS fetches,
       coalesce(sum(deferred), 0)::bigint AS deferred
FROM stats_cycles
WHERE at >= sqlc.arg(from_ts)::timestamptz AND at < sqlc.arg(to_ts)::timestamptz;

-- name: StatsCycleSummaryHours :one
SELECT coalesce(sum(cycles), 0)::bigint AS cycles,
       coalesce((sum(took_sum_ms) / NULLIF(sum(cycles), 0))::float8, 0::float8) AS avg_ms,
       coalesce(max(took_max_ms), 0)::bigint AS max_ms,
       coalesce(sum(fetches_sum), 0)::bigint AS fetches,
       coalesce(sum(deferred_sum), 0)::bigint AS deferred
FROM stats_cycles_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz;

-- name: StatsCyclePhasesWindow :many
SELECT phase, sum(took_ms)::bigint AS took_sum_ms, count(*)::bigint AS samples
FROM stats_cycle_phases
WHERE cycle_at >= sqlc.arg(from_ts)::timestamptz AND cycle_at < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsCyclePhasesHours :many
SELECT phase, sum(took_sum_ms)::bigint AS took_sum_ms, sum(samples)::bigint AS samples
FROM stats_cycle_phases_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsHostSeries :many
SELECT (to_timestamp(floor(extract(epoch FROM minute) / sqlc.arg(step_seconds)::float8) * sqlc.arg(step_seconds)::float8))::timestamptz AS bucket,
       avg(load1)::float8 AS load1, max(load1)::float8 AS load1_max,
       avg(mem_used_bytes)::float8 AS mem_used_bytes, max(mem_used_bytes)::bigint AS mem_used_max,
       max(mem_total_bytes)::bigint AS mem_total_bytes,
       avg(app_rss_bytes)::float8 AS app_rss_bytes,
       avg(heap_inuse_bytes)::float8 AS heap_inuse_bytes,
       avg(cpu_pct)::float8 AS cpu_pct, max(cpu_pct)::float8 AS cpu_pct_max,
       avg(app_cpu_pct)::float8 AS app_cpu_pct,
       avg(mem_cache_bytes)::float8 AS mem_cache_bytes,
       avg(net_rx_bps)::float8 AS net_rx_bps, avg(net_tx_bps)::float8 AS net_tx_bps,
       avg(disk_read_bps)::float8 AS disk_read_bps, avg(disk_write_bps)::float8 AS disk_write_bps
FROM stats_host_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: StatsHostSeriesHours :many
SELECT hour AS bucket,
       (sum(load1_sum) / NULLIF(sum(samples), 0))::float8 AS load1,
       GREATEST(max(load1_max), max(load1_sum / NULLIF(samples, 0)))::float8 AS load1_max,
       (sum(mem_used_sum) / NULLIF(sum(samples), 0))::float8 AS mem_used_bytes,
       max(mem_used_max)::bigint AS mem_used_max,
       max(mem_total_bytes)::bigint AS mem_total_bytes,
       (sum(app_rss_sum) / NULLIF(sum(samples), 0))::float8 AS app_rss_bytes,
       (sum(heap_inuse_sum) / NULLIF(sum(samples), 0))::float8 AS heap_inuse_bytes,
       (sum(cpu_pct_sum) / NULLIF(sum(samples), 0))::float8 AS cpu_pct,
       max(cpu_pct_max)::float8 AS cpu_pct_max,
       (sum(app_cpu_pct_sum) / NULLIF(sum(samples), 0))::float8 AS app_cpu_pct,
       (sum(mem_cache_sum) / NULLIF(sum(samples), 0))::float8 AS mem_cache_bytes,
       (sum(net_rx_bps_sum) / NULLIF(sum(samples), 0))::float8 AS net_rx_bps,
       (sum(net_tx_bps_sum) / NULLIF(sum(samples), 0))::float8 AS net_tx_bps,
       (sum(disk_read_bps_sum) / NULLIF(sum(samples), 0))::float8 AS disk_read_bps,
       (sum(disk_write_bps_sum) / NULLIF(sum(samples), 0))::float8 AS disk_write_bps
FROM stats_host_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: StatsHostLatest :one
SELECT minute, load1, load5, load15, mem_used_bytes, mem_total_bytes, app_rss_bytes, goroutines,
       disk_used_bytes, disk_total_bytes, cpu_pct, app_cpu_pct, mem_cache_bytes,
       swap_used_bytes, swap_total_bytes, heap_inuse_bytes,
       net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps
FROM stats_host_minute
ORDER BY minute DESC LIMIT 1;

-- ---------------------------------------------------------------------
-- Site usage split by audience (signed, public, bot): powers the
-- Admin Usage tab without bot or blocked-traffic pollution.
-- ---------------------------------------------------------------------

-- name: StatsUsageAudienceTotalsMinutes :many
SELECT audience, sum(requests)::bigint AS requests, sum(errors)::bigint AS errors
FROM stats_usage_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsUsageAudienceTotalsHours :many
SELECT audience, sum(requests)::bigint AS requests, sum(errors)::bigint AS errors
FROM stats_usage_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
GROUP BY 1;

-- name: StatsUsageByHourOfDayMinutes :many
SELECT extract(hour FROM minute AT TIME ZONE 'UTC')::int AS utc_hour,
       audience, sum(requests)::bigint AS requests
FROM stats_usage_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
  AND audience IN ('signed', 'public')
GROUP BY 1, 2 ORDER BY 1, 2;

-- name: StatsUsageByHourOfDayHours :many
SELECT extract(hour FROM hour AT TIME ZONE 'UTC')::int AS utc_hour,
       audience, sum(requests)::bigint AS requests
FROM stats_usage_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
  AND audience IN ('signed', 'public')
GROUP BY 1, 2 ORDER BY 1, 2;

-- name: StatsUsageErrorRoutesMinutes :many
SELECT route_group,
       sum(CASE WHEN audience = 'signed' THEN errors ELSE 0 END)::bigint AS signed_errors,
       sum(CASE WHEN audience = 'public' THEN errors ELSE 0 END)::bigint AS public_errors,
       sum(errors)::bigint AS total_errors,
       sum(requests)::bigint AS total_requests
FROM stats_usage_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
  AND audience IN ('signed', 'public')
  AND errors > 0
GROUP BY 1
ORDER BY total_errors DESC, route_group
LIMIT sqlc.arg(lim);

-- name: StatsUsageErrorRoutesHours :many
SELECT route_group,
       sum(CASE WHEN audience = 'signed' THEN errors ELSE 0 END)::bigint AS signed_errors,
       sum(CASE WHEN audience = 'public' THEN errors ELSE 0 END)::bigint AS public_errors,
       sum(errors)::bigint AS total_errors,
       sum(requests)::bigint AS total_requests
FROM stats_usage_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
  AND audience IN ('signed', 'public')
  AND errors > 0
GROUP BY 1
ORDER BY total_errors DESC, route_group
LIMIT sqlc.arg(lim);

-- name: StatsUsageSignInRoutesMinutes :many
SELECT route_group, sum(requests)::bigint AS requests
FROM stats_usage_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
  AND audience = 'signin'
GROUP BY 1
ORDER BY requests DESC, route_group
LIMIT sqlc.arg(lim);

-- name: StatsUsageSignInRoutesHours :many
SELECT route_group, sum(requests)::bigint AS requests
FROM stats_usage_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
  AND audience = 'signin'
GROUP BY 1
ORDER BY requests DESC, route_group
LIMIT sqlc.arg(lim);

-- name: StatsSlowRoutesMinutes :many
SELECT route_group, bucket, sum(hits)::bigint AS hits
FROM stats_durations_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
  AND route_group != 'unmatched'
  AND route_group NOT LIKE '/static/%'
  AND route_group NOT LIKE '/api/%'
  AND route_group NOT LIKE '/live/%'
GROUP BY 1, 2;

-- name: StatsSlowRoutesHours :many
SELECT route_group, bucket, sum(hits)::bigint AS hits
FROM stats_durations_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
  AND route_group != 'unmatched'
  AND route_group NOT LIKE '/static/%'
  AND route_group NOT LIKE '/api/%'
  AND route_group NOT LIKE '/live/%'
GROUP BY 1, 2;

-- name: StatsUsageSeriesMinutes :many
SELECT (to_timestamp(floor(extract(epoch FROM minute) / sqlc.arg(step_seconds)::float8) * sqlc.arg(step_seconds)::float8))::timestamptz AS bucket,
       audience, sum(requests)::bigint AS requests
FROM stats_usage_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
  AND audience IN ('signed', 'public')
GROUP BY 1, 2 ORDER BY 1, 2;

-- name: StatsUsageSeriesHours :many
SELECT (to_timestamp(floor(extract(epoch FROM hour) / sqlc.arg(step_seconds)::float8) * sqlc.arg(step_seconds)::float8))::timestamptz AS bucket,
       audience, sum(requests)::bigint AS requests
FROM stats_usage_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
  AND audience IN ('signed', 'public')
GROUP BY 1, 2 ORDER BY 1, 2;

-- name: StatsUsageTopRoutesMinutes :many
SELECT route_group,
       sum(CASE WHEN audience = 'signed' THEN requests ELSE 0 END)::bigint AS signed_requests,
       sum(CASE WHEN audience = 'public' THEN requests ELSE 0 END)::bigint AS public_requests,
       sum(requests)::bigint AS total_requests
FROM stats_usage_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
  AND (
      (sqlc.arg(audience)::text = 'together' AND audience IN ('signed', 'public'))
      OR audience = sqlc.arg(audience)::text
  )
GROUP BY 1
ORDER BY total_requests DESC, route_group
LIMIT sqlc.arg(lim);

-- name: StatsUsageTopRoutesHours :many
SELECT route_group,
       sum(CASE WHEN audience = 'signed' THEN requests ELSE 0 END)::bigint AS signed_requests,
       sum(CASE WHEN audience = 'public' THEN requests ELSE 0 END)::bigint AS public_requests,
       sum(requests)::bigint AS total_requests
FROM stats_usage_hourly
WHERE hour >= sqlc.arg(from_ts)::timestamptz AND hour < sqlc.arg(to_ts)::timestamptz
  AND (
      (sqlc.arg(audience)::text = 'together' AND audience IN ('signed', 'public'))
      OR audience = sqlc.arg(audience)::text
  )
GROUP BY 1
ORDER BY total_requests DESC, route_group
LIMIT sqlc.arg(lim);

-- name: StatsSignupsCountWindow :one
SELECT count(*)::bigint AS signups
FROM users
WHERE created_at >= sqlc.arg(from_ts)::timestamptz AND created_at < sqlc.arg(to_ts)::timestamptz;

-- name: StatsActiveAccountsWindow :one
SELECT count(*)::bigint AS active
FROM users
WHERE last_seen_at >= sqlc.arg(from_ts)::timestamptz;

-- name: StatsInventoryLatest :many
SELECT name, rows_est, size_bytes
FROM stats_inventory
WHERE hour = (SELECT max(hour) FROM stats_inventory)
ORDER BY size_bytes DESC LIMIT sqlc.arg(lim);

-- ---------------------------------------------------------------------
-- Growth, activity and freshness: single aggregate reads over the
-- owning tables, each with an indexed window predicate.
-- ---------------------------------------------------------------------

-- name: StatsSignupsByDay :many
SELECT date_trunc('day', created_at)::timestamptz AS day, count(*)::bigint AS signups
FROM users
WHERE created_at >= sqlc.arg(from_ts)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: StatsActiveSessions :one
SELECT count(*)::bigint AS active FROM sessions WHERE expiry > now();

-- name: CountIntelReportsWindow :one
SELECT count(*)::bigint AS n FROM intel_reports
WHERE created_at >= sqlc.arg(from_ts)::timestamptz AND created_at < sqlc.arg(to_ts)::timestamptz;

-- name: CountAppraisalsWindow :one
SELECT count(*)::bigint AS n FROM user_appraisals
WHERE created_at >= sqlc.arg(from_ts)::timestamptz AND created_at < sqlc.arg(to_ts)::timestamptz;

-- name: CountFitsSavedWindow :one
SELECT count(*)::bigint AS n FROM local_fittings
WHERE created_at >= sqlc.arg(from_ts)::timestamptz AND created_at < sqlc.arg(to_ts)::timestamptz;

-- name: CountCharactersLinkedWindow :one
SELECT count(*)::bigint AS n FROM characters
WHERE created_at >= sqlc.arg(from_ts)::timestamptz AND created_at < sqlc.arg(to_ts)::timestamptz;

-- name: StatsRegionSweepsByRegions :many
SELECT region_id, swept_at FROM market_region_sweeps
WHERE region_id = ANY(sqlc.arg(regions)::bigint[]);

-- name: StatsMarketHistoryLatest :one
SELECT max(attempted_at) AS latest FROM market_fetch_state WHERE starts_with(kind, 'history_');

-- name: StatsPubContractSweeps :many
SELECT region_id, updated_at FROM pub_contract_sweep_state
WHERE region_id = ANY(sqlc.arg(regions)::bigint[]);

-- name: StatsPubContractsDeparted :one
SELECT count(*) AS departed FROM pub_contracts WHERE departed_at IS NOT NULL;

-- name: StatsTrueValuesLatest :one
SELECT max(computed_at) AS latest FROM true_values;

-- name: StatsIntelLatest :one
SELECT max(created_at) AS latest FROM intel_reports;

-- name: StatsSwarmLastApplied :one
SELECT max(applied_at) AS latest FROM swarm_applied;

-- ---------------------------------------------------------------------
-- ESI Details tab reads: the right-now strip over stats_esi_minute
-- and the backlog snapshots. Range-independent; always the minute
-- table, always bounded.
-- ---------------------------------------------------------------------

-- name: StatsESITotalsWindow :one
SELECT coalesce(sum(calls), 0)::bigint AS calls, coalesce(sum(errors), 0)::bigint AS errors
FROM stats_esi_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz;

-- name: StatsESISeries :many
SELECT minute, sum(calls)::bigint AS calls, sum(errors)::bigint AS errors
FROM stats_esi_minute
WHERE minute >= sqlc.arg(from_ts)::timestamptz AND minute < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: StatsBacklogsRecent :many
SELECT b.backlog AS backlog, s.cycle_at AS cycle_at, s.depth AS depth
FROM (SELECT DISTINCT backlog FROM stats_backlogs) b
JOIN LATERAL (
    SELECT cycle_at, depth FROM stats_backlogs
    WHERE backlog = b.backlog ORDER BY cycle_at DESC
    LIMIT sqlc.arg(per_kind)
) s ON true
ORDER BY b.backlog, s.cycle_at;
