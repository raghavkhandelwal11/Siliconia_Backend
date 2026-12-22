-- name: SettleableSubOrders :many
-- Delivered sub-orders whose return window has closed, not yet in a payout;
-- platform launch stock and free replacements are excluded (LLD 8.10).
SELECT s.id, s.seller_id,
  coalesce(sum(i.line_total_paise) FILTER (WHERE i.status = 'ACTIVE'), 0)::bigint AS gross,
  coalesce(sum(i.line_total_paise * i.commission_bps / 10000) FILTER (WHERE i.status = 'ACTIVE'), 0)::bigint AS commission
FROM sub_orders s
JOIN order_items i ON i.sub_order_id = s.id
JOIN orders o ON o.id = s.order_id
JOIN seller_profiles sp ON sp.account_id = s.seller_id
WHERE s.status = 'DELIVERED' AND s.return_window_ends_at < now() AND s.settled_at IS NULL AND s.replaces_item_id IS NULL
  AND NOT sp.is_platform AND NOT o.is_synthetic
  AND NOT EXISTS (SELECT 1 FROM payout_claims c WHERE c.sub_order_id = s.id)
GROUP BY s.id, s.seller_id ORDER BY s.seller_id, s.id;

-- name: CreateBatch :one
INSERT INTO payout_batches (id, week_ending, status) VALUES ($1, $2, 'DRAFT') RETURNING *;

-- name: CreatePayout :one
INSERT INTO payouts (id, batch_id, seller_id, gross_paise, commission_paise, tds_paise, net_paise, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'DRAFT') RETURNING *;

-- name: AddPayoutLine :exec
INSERT INTO payout_lines (payout_id, sub_order_id, gross_paise, commission_paise) VALUES ($1, $2, $3, $4);

-- name: ClaimSubOrder :exec
INSERT INTO payout_claims (sub_order_id, payout_id) VALUES ($1, $2);

-- name: ListBatches :many
SELECT b.*, count(p.id)::int AS payouts, coalesce(sum(p.net_paise), 0)::bigint AS net_paise,
  count(p.id) FILTER (WHERE p.status = 'PAID')::int AS paid, count(p.id) FILTER (WHERE p.status = 'FAILED')::int AS failed
FROM payout_batches b LEFT JOIN payouts p ON p.batch_id = b.id GROUP BY b.id ORDER BY b.created_at DESC LIMIT 50;

-- name: GetBatchForUpdate :one
SELECT * FROM payout_batches WHERE id = $1 FOR UPDATE;

-- name: SetBatchStatus :exec
UPDATE payout_batches SET status = $2, approved_by = coalesce(sqlc.narg(approved_by), approved_by),
  released_by = coalesce(sqlc.narg(released_by), released_by), updated_at = now() WHERE id = $1;

-- name: BatchPayouts :many
SELECT p.*, sp.store_name, sp.bank_enc, sp.ifsc FROM payouts p JOIN seller_profiles sp ON sp.account_id = p.seller_id
WHERE p.batch_id = $1 ORDER BY sp.store_name;

-- name: SetPayoutSent :exec
UPDATE payouts SET status = 'PROCESSING', provider_ref = $2, updated_at = now() WHERE id = $1;

-- name: SetPayoutFailedToSend :exec
UPDATE payouts SET status = 'FAILED', failure_reason = $2, updated_at = now() WHERE id = $1;

-- name: GetPayoutByRefForUpdate :one
SELECT * FROM payouts WHERE provider_ref = $1 FOR UPDATE;

-- name: FinishPayout :exec
UPDATE payouts SET status = $2, bank_ref = $3, failure_reason = $4, updated_at = now() WHERE id = $1;

-- name: SettlePayoutSubOrders :exec
UPDATE sub_orders SET settled_at = now() WHERE id IN (SELECT sub_order_id FROM payout_lines WHERE payout_id = $1);

-- name: ReleasePayoutClaims :exec
DELETE FROM payout_claims WHERE payout_id = $1;

-- name: SellerPayouts :many
SELECT * FROM payouts WHERE seller_id = $1 AND status <> 'DRAFT' ORDER BY created_at DESC LIMIT 100;

-- name: PayoutStatement :many
SELECT l.*, o.number, s.delivered_at FROM payout_lines l JOIN payouts p ON p.id = l.payout_id
JOIN sub_orders s ON s.id = l.sub_order_id JOIN orders o ON o.id = s.order_id
WHERE l.payout_id = @payout_id AND (p.seller_id = @seller_id OR @admin::bool) ORDER BY o.number;

-- name: GetPayout :one
SELECT * FROM payouts WHERE id = $1;

-- name: RefreshVerifiedTags :execrows
-- Rolling 12-month delivered, kept sales; verified at ₹4,00,000 (A-13).
UPDATE seller_profiles sp SET rolling_12m_sales_paise = t.sales, verified_tag = t.sales >= @threshold::bigint
FROM (SELECT p.account_id, coalesce((SELECT sum(i.line_total_paise) FROM sub_orders s JOIN order_items i ON i.sub_order_id = s.id
        WHERE s.seller_id = p.account_id AND s.status = 'DELIVERED' AND i.status IN ('ACTIVE', 'REPLACED') AND s.delivered_at > now() - interval '365 days'), 0)::bigint AS sales
      FROM seller_profiles p) t
WHERE sp.account_id = t.account_id AND (sp.rolling_12m_sales_paise <> t.sales OR sp.verified_tag <> (t.sales >= @threshold::bigint));

-- name: CapturedOn :many
SELECT ref, amount_paise FROM payments WHERE status = 'CAPTURED' AND captured_at >= @day_start AND captured_at < @day_end;

-- name: AddReconIssue :exec
INSERT INTO recon_issues (id, day, kind, ref, detail) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING;

-- name: ReconIssues :many
SELECT * FROM recon_issues ORDER BY created_at DESC LIMIT 100;
