package seller

// What other modules may ask about sellers.

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Pickup is where couriers collect from or return to a seller.
type Pickup struct {
	StoreName, Phone                   string
	Line1, Line2, City, State, Pincode string
}

// Known reports whether the seller has given a pickup address.
func (p Pickup) Known() bool { return p.Pincode != "" }

// PickupOf returns a seller's pickup address; the phone falls back to the
// account's own number.
func PickupOf(ctx context.Context, q *store.Queries, seller uuid.UUID) (Pickup, error) {
	row, err := q.GetSellerPickup(ctx, seller)
	if err != nil {
		return Pickup{}, err
	}
	var p Pickup
	if len(row.PickupAddress) > 0 && json.Unmarshal(row.PickupAddress, &p) != nil {
		p = Pickup{}
	}
	p.StoreName = row.StoreName
	if p.Phone == "" && row.PhoneE164 != nil {
		p.Phone = *row.PhoneE164
	}
	return p, nil
}

// NextInvoice returns the seller's next invoice number; numbers have no gaps
// because it runs in the transaction that issues the invoice.
func NextInvoice(ctx context.Context, q *store.Queries, seller uuid.UUID) (int32, error) {
	return q.NextInvoiceNumber(ctx, seller)
}

// RefreshVerified recalculates 12-month sales and the verified tag, and
// returns how many sellers changed.
func RefreshVerified(ctx context.Context, q *store.Queries, thresholdPaise int64) (int64, error) {
	return q.RefreshVerifiedTags(ctx, thresholdPaise)
}
