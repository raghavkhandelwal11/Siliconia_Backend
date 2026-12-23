-- name: GetSubOrderForShipping :one
-- Locks the sub-order while a shipment is booked for it.
SELECT s.id, s.status, s.seller_id, s.subtotal_paise, o.id AS order_id, o.number, o.address, o.pay_method,
       sp.store_name, sp.pickup_address, a.phone_e164 AS seller_phone
FROM sub_orders s
JOIN orders o ON o.id = s.order_id
JOIN seller_profiles sp ON sp.account_id = s.seller_id
JOIN accounts a ON a.id = s.seller_id
WHERE s.id = $1
FOR UPDATE OF s;

-- name: GetForwardShipment :one
SELECT * FROM shipments WHERE sub_order_id = $1 AND kind = 'FORWARD' AND status <> 'CANCELLED';

-- name: CreateShipment :one
INSERT INTO shipments (id, sub_order_id, kind, ref, provider, awb, status, eta, cod_amount_paise)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetShipmentByAWBForUpdate :one
SELECT * FROM shipments WHERE awb = $1 FOR UPDATE;

-- name: UpdateShipmentStatus :exec
UPDATE shipments SET status = $2, eta = coalesce(sqlc.narg(eta), eta), last_event_at = $3, updated_at = now() WHERE id = $1;

-- name: AddTrackingEvent :exec
INSERT INTO tracking_events (id, shipment_id, status, location, at, raw) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListOrderShipments :many
SELECT sh.* FROM shipments sh JOIN sub_orders s ON s.id = sh.sub_order_id
WHERE s.order_id = $1 ORDER BY sh.created_at;

-- name: ListOrderTracking :many
SELECT t.shipment_id, t.status, t.location, t.at FROM tracking_events t
JOIN shipments sh ON sh.id = t.shipment_id JOIN sub_orders s ON s.id = sh.sub_order_id
WHERE s.order_id = $1 ORDER BY t.at, t.id;

-- name: CreateDemoShipment :one
INSERT INTO shipments (id, demo_request_id, kind, ref, provider, awb, status, eta) VALUES ($1, $2, 'DEMO', $3, $4, $5, $6, $7) RETURNING *;
