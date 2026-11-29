-- Schema step 196: ranked movers are kept for the five hubs and the
-- global PLEX market only. Rows for any other region were written by
-- the wanted-types refresh and nothing reads them.
DELETE FROM market_movers_ranked
WHERE region_id NOT IN (10000002, 10000043, 10000032, 10000030, 10000042, 19000001);
