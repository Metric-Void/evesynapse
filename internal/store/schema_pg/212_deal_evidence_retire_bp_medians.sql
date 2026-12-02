-- Schema step 212: evidence-gated contract deals and retirement of
-- legacy blueprint median tables.
--
-- pub_contracts.deal_evidence stores the weakest pricing evidence rank
-- across all priced lines of the contract ('order_book',
-- 'confirmed_sale', 'likely_sale', 'ask_only', 'estimate', or '' when
-- not appraised). The default Deals filter requires strong evidence
-- ('order_book', 'confirmed_sale', 'likely_sale'); weaker deals show as
-- Estimated deal outside the default Deals filter.
--
-- Blueprint copy and researched-original pricing moved to
-- market_blueprint_prices and blueprint_formula_inputs in step 211;
-- drop the superseded legacy median tables.

ALTER TABLE pub_contracts
    ADD COLUMN IF NOT EXISTS deal_evidence TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS pub_contracts_strong_deal_idx
    ON pub_contracts (deal_ratio)
    WHERE departed_at IS NULL
      AND deal_ratio IS NOT NULL
      AND deal_evidence IN ('order_book', 'confirmed_sale', 'likely_sale');

DROP TABLE IF EXISTS blueprint_copy_medians;
DROP TABLE IF EXISTS blueprint_research_medians;
