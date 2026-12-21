-- +goose Up
-- Grievances (T8.7, DPDP Act 2023 section 13): a person can complain about how
-- their data is handled; it is acknowledged at once and must be answered by
-- due_at. account_id is NULL for complaints from people without an account.
CREATE TABLE grievances (
  id               uuid PRIMARY KEY,
  number           text NOT NULL UNIQUE,
  account_id       uuid REFERENCES accounts(id),
  contact          text NOT NULL,
  subject          text NOT NULL CHECK (length(subject) BETWEEN 3 AND 120),
  body             text NOT NULL CHECK (length(body) BETWEEN 10 AND 4000),
  status           text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'IN_PROGRESS', 'RESOLVED')),
  resolution       text,
  resolved_by      uuid REFERENCES accounts(id),
  resolved_at      timestamptz,
  acknowledged_at  timestamptz NOT NULL DEFAULT now(),
  due_at           timestamptz NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  CHECK ((status = 'RESOLVED') = (resolved_at IS NOT NULL))
);
CREATE INDEX ix_grievances_account ON grievances (account_id, created_at DESC);
CREATE INDEX ix_grievances_open ON grievances (due_at) WHERE status <> 'RESOLVED';

-- +goose Down
DROP TABLE grievances;
