package launch

// What checkout and product pages may ask of launches.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

var (
	ErrClaimGone = httpx.NewError(http.StatusConflict, "CLAIM_EXPIRED", "Your reserved deal has expired. Reserve again if units are left")
	ErrNotOnSale = httpx.NewError(http.StatusConflict, "LAUNCH_NOT_ON_SALE", "Launch units are not on sale right now")
)

// Units is what an order line needs to know about launch units.
type Units struct {
	store.LaunchLineRow
	Qty        int32
	PricePaise int64
	LotID      *uuid.UUID
	Available  int32
	Claim      *uuid.UUID // set for deal units
}

// Claimed returns the deal units a buyer holds, or ErrClaimGone when the hold
// has run out. The claim is locked for the rest of the transaction.
func Claimed(ctx context.Context, q *store.Queries, claim, buyer uuid.UUID) (Units, error) {
	c, err := q.GetClaimForUpdate(ctx, claim)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && c.AccountID != buyer) {
		return Units{}, httpx.ErrNotFound
	}
	if err != nil {
		return Units{}, err
	}
	if c.Status != "HELD" || time.Now().After(c.HeldUntil) {
		return Units{}, ErrClaimGone
	}
	l, err := q.LaunchLine(ctx, c.LaunchID)
	return Units{LaunchLineRow: l, Qty: c.Qty, PricePaise: l.DealPricePaise, LotID: l.DealLotID, Available: c.Qty, Claim: &c.ID}, err
}

// Normal returns units at the launch's normal price, on sale once the deal
// units are gone.
func Normal(ctx context.Context, q *store.Queries, id uuid.UUID, qty int32) (Units, error) {
	l, err := q.GetLaunch(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Units{}, httpx.ErrNotFound
	}
	if err != nil {
		return Units{}, err
	}
	if l.Status != store.LaunchStatusNORMALONSALE {
		return Units{}, ErrNotOnSale
	}
	line, err := q.LaunchLine(ctx, id)
	return Units{LaunchLineRow: line, Qty: qty, PricePaise: line.NormalPricePaise, LotID: line.NormalLotID, Available: line.NormalAvailable}, err
}

// Ordered ties a held claim to the order placed with it.
func Ordered(ctx context.Context, q *store.Queries, claim, order uuid.UUID, until time.Time) error {
	return q.SetClaimOrdered(ctx, store.SetClaimOrderedParams{ID: claim, OrderID: &order, HeldUntil: until})
}

// Paid marks an order's claims as paid.
func Paid(ctx context.Context, q *store.Queries, order uuid.UUID) error {
	return q.SetClaimsPaid(ctx, &order)
}

// Next returns a product's scheduled or running launch, or nil.
func Next(ctx context.Context, q *store.Queries, product uuid.UUID) *store.ActiveLaunchForProductRow {
	l, err := q.ActiveLaunchForProduct(ctx, product)
	if err != nil {
		return nil
	}
	return &l
}
