-- Schema step 212: evidence-gated contract deals and retirement of
-- legacy blueprint median tables.
--
-- pub_contracts.deal_evidence stores the weakest pricing evidence rank
-- across all priced lines of the contract ('order_book',
-- 'confirmed_sale', 'likely_sale', 'ask_only', 'estimate', 'abyssal', or '' when
-- not appraised). The default Deals filter requires strong evidence
-- ('order_book', 'confirmed_sale', 'likely_sale', 'abyssal'); weaker
-- deals show as Estimated deal outside the default Deals filter. Abyssal lines never
-- weaken a deal; a contract priced only by abyssal lines stores
-- 'abyssal', a strong rank.
--
-- Live deals appraised before this step carry no evidence, so they show
-- no deal until repriced. Their appraisal stamps move back past the
-- 3-hour refresh age, ahead of every other contract, so the appraisal
-- pass reprices them within minutes instead of over its 3-hour round.
-- Other contracts take their evidence on that normal round.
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
      AND deal_evidence IN ('order_book', 'confirmed_sale', 'likely_sale', 'abyssal');

UPDATE pub_contracts SET priced_at = NOW() - INTERVAL '5 hours'
WHERE departed_at IS NULL AND deal_ratio <= 0.85 AND deal_evidence = '';

DROP TABLE IF EXISTS blueprint_copy_medians;
DROP TABLE IF EXISTS blueprint_research_medians;
