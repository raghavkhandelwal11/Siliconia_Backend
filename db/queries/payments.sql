-- name: CreatePayment :one
-- Two requests can ask for the same ref at once; both get the one row.
INSERT INTO payments (id, purpose, ref, account_id, provider, amount_paise)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (ref) DO UPDATE SET updated_at = now()
RETURNING *;

-- name: SetProviderOrder :exec
UPDATE payments SET provider_order_id = $2, updated_at = now() WHERE id = $1;

-- name: GetPayment :one
SELECT * FROM payments WHERE id = $1;

-- name: GetPaymentForUpdate :one
SELECT * FROM payments WHERE id = $1 FOR UPDATE;

-- name: GetPaymentByRef :one
SELECT * FROM payments WHERE ref = $1;

-- name: GetPaymentByProviderOrder :one
SELECT * FROM payments WHERE provider_order_id = $1 FOR UPDATE;

-- name: MarkPaymentCaptured :one
-- Final state wins: a late capture after a failure still captures (money moved).
UPDATE payments
SET status = 'CAPTURED', provider_payment_id = $2, method = $3, mandate_id = $4, captured_at = coalesce(captured_at, now()),
    failure_code = NULL, updated_at = now()
WHERE id = $1 AND status <> 'CAPTURED'
RETURNING *;

-- name: MarkPaymentFailed :one
UPDATE payments SET status = 'FAILED', provider_payment_id = $2, method = $3, failure_code = $4, updated_at = now()
WHERE id = $1 AND status IN ('CREATED', 'PENDING')
RETURNING *;

-- name: CreateRefund :one
INSERT INTO refunds (id, payment_id, ref, amount_paise, electrons, reason)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: SetRefundProvider :exec
UPDATE refunds SET provider_refund_id = $2, status = 'PROCESSING', updated_at = now() WHERE id = $1 AND status = 'REQUESTED';

-- name: BumpRefundAttempt :exec
UPDATE refunds SET attempts = attempts + 1, updated_at = now() WHERE id = $1;

-- name: RefundsToRetry :many
-- Refunds the gateway never accepted: tried again after 2 minutes, then less often, up to hourly.
SELECT * FROM refunds WHERE status = 'REQUESTED' AND updated_at < now() - least(2 + attempts * 5, 60) * interval '1 minute'
ORDER BY created_at LIMIT 50;

-- name: StuckRefunds :many
-- Refunds a person must look at: three failed attempts, or refused by the bank.
SELECT * FROM refunds WHERE status = 'FAILED' OR (status = 'REQUESTED' AND attempts >= 3) ORDER BY created_at LIMIT 100;

-- name: MarkRefundDone :one
UPDATE refunds SET status = $2, updated_at = now() WHERE provider_refund_id = $1 AND status <> 'REFUNDED'
RETURNING *;

-- name: RefundedTotal :one
SELECT coalesce(sum(amount_paise), 0)::bigint FROM refunds WHERE payment_id = $1 AND status <> 'FAILED';

-- name: RecordWebhook :one
-- Returns a row only the first time an event arrives (dedupe).
INSERT INTO webhook_events (provider, event_id, payload) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING
RETURNING provider;

-- name: MarkWebhookProcessed :exec
UPDATE webhook_events SET processed_at = now() WHERE provider = $1 AND event_id = $2;

-- name: GetRefundByProviderID :one
SELECT * FROM refunds WHERE provider_refund_id = $1;

-- name: ClaimAlert :execrows
-- One alert email per event (same table as webhook de-duplication).
INSERT INTO webhook_events (provider, event_id, payload, processed_at) VALUES ($1, $2, '{}', now()) ON CONFLICT DO NOTHING;

-- name: ReleaseAlert :exec
DELETE FROM webhook_events WHERE provider = $1 AND event_id = $2;
