-- Schema step 195: the item types ESI refused market history for.
--
-- The lane asks only about published types in a market group, read
-- from the SDE. A few such types ESI still refuses ("Type not tradable
-- on market", a game flag the SDE does not carry), and the refusal is
-- the same in every region. One refusal marks the type here with its
-- SDE published flag and market group at that moment; the mark holds
-- while the SDE still says the same, so no region asks again until an
-- SDE import changes that type.

CREATE TABLE IF NOT EXISTS market_history_untradable (
    type_id         BIGINT PRIMARY KEY,
    published       BIGINT NOT NULL DEFAULT 0,
    market_group_id BIGINT NOT NULL DEFAULT 0,
    detail          TEXT NOT NULL DEFAULT '',
    marked_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Per-region refusals recorded before this step are no longer read.
DELETE FROM market_fetch_state WHERE kind LIKE 'history\_%' AND state = 'dead';
