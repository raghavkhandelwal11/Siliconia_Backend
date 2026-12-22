-- name: AdminOverview :one
SELECT
  (SELECT count(*) FROM orders WHERE placed_at >= date_trunc('day', now() AT TIME ZONE 'Asia/Kolkata') AT TIME ZONE 'Asia/Kolkata' AND status = 'CONFIRMED' AND NOT is_synthetic)::int AS orders_today,
  (SELECT coalesce(sum(payable_paise), 0) FROM orders WHERE placed_at >= date_trunc('day', now() AT TIME ZONE 'Asia/Kolkata') AT TIME ZONE 'Asia/Kolkata' AND status = 'CONFIRMED' AND NOT is_synthetic)::bigint AS revenue_today,
  (SELECT count(*) FROM accounts WHERE approval IN ('SUBMITTED', 'UNDER_REVIEW'))::int AS approvals_waiting,
  (SELECT count(*) FROM issues WHERE status IN ('OPEN', 'IN_PROGRESS') AND first_response_at IS NULL AND created_at < now() - interval '24 hours')::int AS issues_overdue,
  (SELECT count(*) FROM issues WHERE status IN ('OPEN', 'IN_PROGRESS'))::int AS issues_open,
  (SELECT count(*) FROM return_requests WHERE status = 'REQUESTED')::int AS returns_waiting,
  (SELECT count(*) FROM incidents WHERE resolved_at IS NULL)::int AS open_incidents,
  (SELECT count(*) FROM payout_batches WHERE status = 'DRAFT')::int AS batches_waiting;

-- name: SearchAccounts :many
SELECT id, role, name, phone_e164, email, status, approval, created_at FROM accounts
WHERE (@search::text = '' OR name ILIKE '%' || @search || '%' OR phone_e164 LIKE '%' || @search || '%' OR id::text = @search)
  AND (sqlc.narg(role)::account_role IS NULL OR role = sqlc.narg(role)::account_role)
ORDER BY created_at DESC LIMIT 50;

-- name: SetAccountStatus :one
UPDATE accounts SET status = $2, version = version + 1 WHERE id = $1 AND role <> 'ADMIN' RETURNING id, status;

-- name: RevokeAccountSessions :exec
UPDATE sessions SET revoked_at = now() WHERE account_id = $1 AND revoked_at IS NULL;

-- name: AdminOrders :many
SELECT o.id, o.number, o.status, o.pay_method, o.payable_paise, o.placed_at, o.is_synthetic, a.name AS buyer_name, a.phone_e164 AS buyer_phone
FROM orders o JOIN accounts a ON a.id = o.buyer_id
WHERE (@search::text = '' OR o.number ILIKE '%' || @search || '%' OR a.phone_e164 LIKE '%' || @search || '%')
ORDER BY o.placed_at DESC LIMIT 100;

-- name: AdminReturns :many
SELECT r.id, r.number, r.type, r.reason, r.status, r.created_at, i.product_name, o.number AS order_number
FROM return_requests r JOIN order_items i ON i.id = r.order_item_id JOIN sub_orders s ON s.id = r.sub_order_id JOIN orders o ON o.id = s.order_id
ORDER BY r.created_at DESC LIMIT 100;

-- name: InsertAdminAudit :exec
INSERT INTO audit_log (id, actor_id, acting_as_role, action, target_type, target_id, before, after) VALUES ($1, $2, 'ADMIN', $3, $4, $5, $6, $7);

-- name: ListAudit :many
SELECT l.*, a.name AS actor_name FROM audit_log l LEFT JOIN accounts a ON a.id = l.actor_id
WHERE (@target_type::text = '' OR l.target_type = @target_type) ORDER BY l.at DESC LIMIT 200;

-- name: GetConfigForUpdate :one
SELECT * FROM config WHERE key = $1 FOR UPDATE;

-- name: SetConfig :exec
UPDATE config SET value = $2, version = version + 1, updated_by = $3, updated_at = now() WHERE key = $1;

-- name: AddConfigHistory :exec
INSERT INTO config_history (key, version, value, changed_by) VALUES ($1, $2, $3, $4);

-- name: ConfigHistory :many
SELECT h.*, a.name AS changed_by_name FROM config_history h LEFT JOIN accounts a ON a.id = h.changed_by
WHERE h.key = $1 ORDER BY h.changed_at DESC LIMIT 50;

-- name: UpdateCategoryRates :one
UPDATE categories SET commission_bps = $2, gst_rate_bps = $3, hsn = $4 WHERE id = $1 RETURNING id, name, commission_bps, gst_rate_bps, hsn;

-- name: AdminCategories :many
SELECT id, parent_id, slug, name, commission_bps, gst_rate_bps, hsn FROM categories ORDER BY parent_id NULLS FIRST, name;

-- name: RequestAdjustment :one
INSERT INTO ledger_adjustment_requests (id, account_id, amount, reason, requested_by, status) VALUES ($1, $2, $3, $4, $5, 'REQUESTED') RETURNING *;

-- name: GetAdjustmentForUpdate :one
SELECT * FROM ledger_adjustment_requests WHERE id = $1 FOR UPDATE;

-- name: DecideAdjustment :exec
UPDATE ledger_adjustment_requests SET status = $2, approved_by = $3, decided_at = now() WHERE id = $1;

-- name: ListAdjustments :many
SELECT r.*, a.name AS account_name FROM ledger_adjustment_requests r JOIN accounts a ON a.id = r.account_id ORDER BY r.created_at DESC LIMIT 100;
