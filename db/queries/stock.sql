-- Units on sale. Only the stock module changes what is reserved and sold.

-- name: ReserveStock :one
-- Never oversells: 0 rows means someone else took the stock (LLD 8.3).
UPDATE inventory_lots SET reserved = reserved + @qty::int
WHERE id = @id AND quantity - reserved - sold >= @qty::int
RETURNING id;

-- name: CommitReservedStock :exec
UPDATE inventory_lots SET reserved = reserved - @qty::int, sold = sold + @qty::int WHERE id = @id;

-- name: ReleaseReservedStock :exec
UPDATE inventory_lots SET reserved = greatest(reserved - @qty::int, 0) WHERE id = @id;

-- name: ReturnSoldStock :exec
UPDATE inventory_lots SET sold = sold - @qty::int WHERE id = @id AND sold >= @qty::int;

-- name: SetSellerStock :exec
-- Sets on-hand quantity; the CHECK refuses going below what is reserved or sold.
INSERT INTO inventory_lots (id, variant_id, owner_seller_id, kind, quantity)
VALUES ($1, $2, $3, 'SELLER', $4)
ON CONFLICT (variant_id) WHERE kind = 'SELLER' DO UPDATE SET quantity = EXCLUDED.quantity;

-- name: CreateLaunchLot :one
INSERT INTO inventory_lots (id, variant_id, owner_seller_id, kind, launch_id, quantity, unit_cost_paise)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;
