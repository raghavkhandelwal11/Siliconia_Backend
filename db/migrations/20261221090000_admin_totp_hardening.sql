-- +goose Up
-- Admin authenticator hardening (T7.4, assessment L4).
-- totp_setup_hash: HMAC of a one-time setup code printed by `admin create` or
--   `admin setup-code`; the first authenticator enrolment needs it, so an SMS
--   code alone can no longer enrol an attacker's authenticator.
-- totp_last_step: the last 30-second step accepted, so a code cannot be reused.
ALTER TABLE accounts
  ADD COLUMN totp_setup_hash bytea,
  ADD COLUMN totp_setup_expires_at timestamptz,
  ADD COLUMN totp_last_step bigint;

-- +goose Down
ALTER TABLE accounts
  DROP COLUMN totp_last_step,
  DROP COLUMN totp_setup_expires_at,
  DROP COLUMN totp_setup_hash;
