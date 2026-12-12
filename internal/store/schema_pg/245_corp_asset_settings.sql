-- Personal accounting choices, not corporation-wide policy. A corporation
-- may be configured independently by each account with a linked member.
CREATE TABLE IF NOT EXISTS user_corp_asset_settings (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    corporation_id BIGINT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    settings JSONB NOT NULL DEFAULT '{}'::jsonb,
    revision BIGINT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, corporation_id)
);
