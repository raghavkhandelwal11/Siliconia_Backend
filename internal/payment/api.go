package payment

// What other modules may ask of payments.

import (
	"context"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Get returns a payment.
func Get(ctx context.Context, q *store.Queries, id uuid.UUID) (store.Payment, error) {
	return q.GetPayment(ctx, id)
}

// Stuck returns refunds a person must look at: refused by the bank, or not
// accepted after three attempts.
func Stuck(ctx context.Context, q *store.Queries) ([]store.Refund, error) {
	return q.StuckRefunds(ctx)
}
