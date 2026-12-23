-- name: GetItemForReturn :one
-- The item with its sub-order, locked while a return is requested.
SELECT i.id, i.status AS item_status, i.line_total_paise, i.electrons_spent, i.variant_id, i.lot_id, i.qty, i.product_name, i.variant_attrs, i.cover_key,
       s.id AS sub_order_id, s.status AS sub_status, s.return_window_ends_at, s.seller_id, s.order_id,
       o.buyer_id, o.pay_method, o.payment_id, o.number AS order_number
FROM order_items i
JOIN sub_orders s ON s.id = i.sub_order_id
JOIN orders o ON o.id = s.order_id
WHERE i.id = $1
FOR UPDATE OF i;

-- name: CreateReturn :one
INSERT INTO return_requests (id, number, order_item_id, sub_order_id, buyer_id, seller_id, type, reason, note, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'REQUESTED')
RETURNING *;

-- name: GetReturnForUpdate :one
SELECT * FROM return_requests WHERE id = $1 FOR UPDATE;

-- name: GetReturnByShipmentForUpdate :one
SELECT * FROM return_requests WHERE pickup_shipment_id = $1 FOR UPDATE;

-- name: SetReturnStatus :one
UPDATE return_requests SET status = @to_status, updated_at = now()
WHERE id = @id AND status = ANY(@from_status::text[])
RETURNING *;

-- name: RejectReturn :one
UPDATE return_requests SET status = 'REJECTED', reject_reason = $2, decided_at = now(), updated_at = now()
WHERE id = $1 AND status = 'REQUESTED' RETURNING *;

-- name: ScheduleReturnPickup :one
UPDATE return_requests SET status = 'PICKUP_SCHEDULED', pickup_shipment_id = $2, decided_at = now(), updated_at = now()
WHERE id = $1 AND status = 'REQUESTED' RETURNING *;

-- name: CompleteReturn :one
UPDATE return_requests SET status = @to_status, refund_amount_paise = @refund_amount_paise, outcome_note = @outcome_note,
  replacement_sub_order_id = sqlc.narg(replacement_sub_order_id), updated_at = now()
WHERE id = @id AND status IN ('PICKED_UP', 'PICKUP_SCHEDULED') RETURNING *;

-- name: MarkReplacementShipped :exec
UPDATE return_requests SET status = 'REPLACEMENT_SHIPPED', updated_at = now()
WHERE replacement_sub_order_id = $1 AND status = 'RECEIVED';

-- name: ListBuyerReturns :many
SELECT r.*, i.product_name, i.variant_attrs, i.cover_key, i.qty, o.number AS order_number, o.id AS order_id, sh.awb
FROM return_requests r
JOIN order_items i ON i.id = r.order_item_id
JOIN sub_orders s ON s.id = r.sub_order_id
JOIN orders o ON o.id = s.order_id
LEFT JOIN shipments sh ON sh.id = r.pickup_shipment_id
WHERE r.buyer_id = $1 ORDER BY r.created_at DESC LIMIT 100;

-- name: ListSellerReturns :many
SELECT r.*, i.product_name, i.variant_attrs, i.cover_key, i.qty, o.number AS order_number, o.id AS order_id, sh.awb
FROM return_requests r
JOIN order_items i ON i.id = r.order_item_id
JOIN sub_orders s ON s.id = r.sub_order_id
JOIN orders o ON o.id = s.order_id
LEFT JOIN shipments sh ON sh.id = r.pickup_shipment_id
WHERE r.seller_id = @seller_id AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status)::text)
ORDER BY r.created_at DESC LIMIT 200;

-- name: ListOrderReturns :many
SELECT * FROM return_requests WHERE sub_order_id IN (SELECT id FROM sub_orders WHERE order_id = $1) ORDER BY created_at;
