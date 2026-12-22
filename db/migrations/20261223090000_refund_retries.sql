-- +goose Up
-- T10.1: a refund is recorded with the change that caused it and sent after
-- the commit. If the gateway is down the worker retries; after three failed
-- attempts an admin is alerted (LLD 10).
ALTER TABLE refunds ADD COLUMN attempts int NOT NULL DEFAULT 0;
CREATE INDEX refunds_unsent_idx ON refunds (updated_at) WHERE status IN ('REQUESTED', 'FAILED');

-- +goose Down
DROP INDEX refunds_unsent_idx;
ALTER TABLE refunds DROP COLUMN attempts;
