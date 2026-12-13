-- Schema step 242: performance and scale indexes, unread notification
-- sort coverage, and retirement of superseded pub_contracts_pending_items_idx.
--
-- Note: pub_contracts_cost_due_idx (step 202) and pub_contracts_buy_due_idx
-- (step 205) are retained because ListPublicContractsDueAppraisal still
-- filters on (offered_cost IS NULL OR offered_buy IS NULL).

CREATE INDEX IF NOT EXISTS idx_sde_types_lower_name
    ON sde_types (lower(name));

CREATE INDEX IF NOT EXISTS idx_lp_offer_values_region_corp_sell
    ON lp_offer_values (region_id, corporation_id, isk_per_lp_sell DESC NULLS LAST);

CREATE INDEX IF NOT EXISTS idx_lp_offer_values_region_type
    ON lp_offer_values (region_id, type_id);

DROP INDEX IF EXISTS notifications_user_unread;
CREATE INDEX notifications_user_unread
    ON notifications (user_id, kind, id DESC)
    WHERE read_at IS NULL;

-- Superseded by pub_contracts_pending_newest_idx (step 060).
DROP INDEX IF EXISTS pub_contracts_pending_items_idx;
