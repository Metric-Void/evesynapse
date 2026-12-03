-- Schema step 216: re-appraise open contracts on the cost to buy.
--
-- The deal ratio now compares a contract's ask against what buying the
-- same items on the market costs (offered_cost), not their estimated
-- value. Clearing offered_cost marks every open, stored contract due:
-- the appraisal pass treats a NULL offered_cost as due and rewrites the
-- ratio, its evidence and the cost within a few cycles, while the
-- pages keep showing the estimated value meanwhile.

UPDATE pub_contracts SET offered_cost = NULL
WHERE departed_at IS NULL AND items_state = 'stored' AND offered_cost IS NOT NULL;
