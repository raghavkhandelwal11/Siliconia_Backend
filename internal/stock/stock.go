// Package stock is the only code that changes how many units of a lot are
// reserved and sold, so "never oversell" is decided in one place (LLD 8.3).
// Every function runs in the caller's transaction.
package stock

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// ErrOut means someone else took the units first.
var ErrOut = errors.New("not enough stock")

// Reserve holds units for an order that is not paid yet, or returns ErrOut.
func Reserve(ctx context.Context, q *store.Queries, lot uuid.UUID, qty int32) error {
	_, err := q.ReserveStock(ctx, store.ReserveStockParams{ID: lot, Qty: qty})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOut
	}
	return err
}

// Sell turns reserved units into sold ones once the order is confirmed.
func Sell(ctx context.Context, q *store.Queries, lot uuid.UUID, qty int32) error {
	return q.CommitReservedStock(ctx, store.CommitReservedStockParams{ID: lot, Qty: qty})
}

// Release puts reserved units back on sale (the order was not paid).
func Release(ctx context.Context, q *store.Queries, lot uuid.UUID, qty int32) error {
	return q.ReleaseReservedStock(ctx, store.ReleaseReservedStockParams{ID: lot, Qty: qty})
}

// Restock puts sold units back on sale (cancelled, undelivered or returned).
func Restock(ctx context.Context, q *store.Queries, lot uuid.UUID, qty int32) error {
	return q.ReturnSoldStock(ctx, store.ReturnSoldStockParams{ID: lot, Qty: qty})
}

// SetOnHand sets how many units a seller has of a variant. The database refuses
// fewer than are already reserved or sold.
func SetOnHand(ctx context.Context, q *store.Queries, p store.SetSellerStockParams) error {
	return q.SetSellerStock(ctx, p)
}

// AddLaunchLot puts the units bought for a launch on sale as their own lot.
func AddLaunchLot(ctx context.Context, q *store.Queries, p store.CreateLaunchLotParams) (uuid.UUID, error) {
	l, err := q.CreateLaunchLot(ctx, p)
	return l.ID, err
}
