-- Schema step 202: what a public contract's items cost to buy now.
--
-- offered_cost and want_cost are the offered and wanted sides priced
-- by walking The Forge's sell orders for each line's quantity, with
-- items that have no market at their estimates. The deal ratio is the
-- ask plus want_cost over offered_cost. offered_value and want_value
-- stay the worth-based values the pages show. NULL until the contract
-- is next appraised; the appraisal pass treats a NULL offered_cost as
-- due, so open contracts are re-appraised after the deploy without
-- losing the values they show meanwhile.

ALTER TABLE pub_contracts
    ADD COLUMN IF NOT EXISTS offered_cost DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS want_cost DOUBLE PRECISION;

-- The due query finds contracts still without a cost through this
-- index beside pub_contracts_appraisal_due_idx; it empties once the
-- open contracts are re-appraised.
CREATE INDEX IF NOT EXISTS pub_contracts_cost_due_idx
    ON pub_contracts (contract_id)
    WHERE items_state = 'stored' AND departed_at IS NULL AND offered_cost IS NULL;
