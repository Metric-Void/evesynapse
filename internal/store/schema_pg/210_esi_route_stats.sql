-- Schema step 210: ESI calls per route and answer, and IDs ESI names
-- nothing for.
--
-- stats_esi_minute counts calls per endpoint family only, so a family
-- failing most of its calls could not say which route or why. These
-- count calls per route (IDs folded to {id}) and the HTTP status ESI
-- answered (0 when no answer came), rolled up and pruned like the
-- family counts: minutes for 7 days, hours for 90.
--
-- esi_unnamed_ids remembers IDs POST /universe/names/ answered 404 for
-- on their own. That endpoint fails a whole batch for one bad ID, and
-- finding it costs a split per level, so a remembered ID is left out
-- of later batches instead of being found again every cycle.

CREATE TABLE IF NOT EXISTS stats_esi_route_minute (
    minute TIMESTAMPTZ NOT NULL,
    route  TEXT NOT NULL,
    status INTEGER NOT NULL,
    calls  BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (minute, route, status)
);

CREATE TABLE IF NOT EXISTS stats_esi_route_hourly (
    hour   TIMESTAMPTZ NOT NULL,
    route  TEXT NOT NULL,
    status INTEGER NOT NULL,
    calls  BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (hour, route, status)
);

CREATE TABLE IF NOT EXISTS esi_unnamed_ids (
    id         BIGINT PRIMARY KEY,
    checked_at TIMESTAMPTZ NOT NULL
);
