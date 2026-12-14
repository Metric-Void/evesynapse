-- Preserve the WebAuthn flags recorded at registration and updated at
-- assertion. In particular, backup eligibility is immutable and the
-- verifier compares it against the signed authenticator data at login.
--
-- Older rows did not retain these flags. Keep their previous zero-value
-- behavior: device-bound keys still work, but backup-eligible passkeys
-- must be re-enrolled. Do not infer eligibility from an unverified request.
ALTER TABLE webauthn_credentials
    ADD COLUMN IF NOT EXISTS credential_flags INTEGER NOT NULL DEFAULT 0
    CHECK (credential_flags BETWEEN 0 AND 255);
