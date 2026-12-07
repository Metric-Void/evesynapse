-- Index sde_stations by system_id so system and station pages read
-- a system's NPC stations without scanning the full table.
CREATE INDEX IF NOT EXISTS sde_stations_system_idx
    ON sde_stations (system_id);
