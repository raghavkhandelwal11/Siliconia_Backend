package returns

// What other modules may ask of returns.

import (
	"context"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Latest returns the newest return of each item in an order.
func Latest(ctx context.Context, q *store.Queries, order uuid.UUID) (map[uuid.UUID]store.ReturnRequest, error) {
	rows, err := q.ListOrderReturns(ctx, order) // oldest first
	out := make(map[uuid.UUID]store.ReturnRequest, len(rows))
	for _, r := range rows {
		out[r.OrderItemID] = r
	}
	return out, err
}

// ReplacementShipped completes a return when its replacement is sent; other
// sub-orders are left alone (shipping.Service.OnShipped).
func ReplacementShipped(ctx context.Context, q *store.Queries, subOrder uuid.UUID) error {
	return q.MarkReplacementShipped(ctx, &subOrder)
}
