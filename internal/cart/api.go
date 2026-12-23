package cart

// What checkout may do with a cart.

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// ErrNone means the shopper has no cart yet.
var ErrNone = errors.New("no cart")

// Of returns the ID of a buyer's cart. With lock, nobody else can order from
// it until the transaction ends.
func Of(ctx context.Context, q *store.Queries, buyer uuid.UUID, lock bool) (uuid.UUID, error) {
	find := q.GetCartByAccount
	if lock {
		find = q.LockCart
	}
	c, err := find(ctx, &buyer)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNone
	}
	return c.ID, err
}

// Empty removes the lines that were just ordered.
func Empty(ctx context.Context, q *store.Queries, cart uuid.UUID) error {
	return q.ClearCart(ctx, cart)
}
