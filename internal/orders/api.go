package orders

// What other modules may ask of orders. They pass their transaction's queries
// and never touch the order tables themselves; checkout, which creates and
// confirms orders, is the one exception (db/queries/orders.sql).

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/ids"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// ActAs names who changes orders in this transaction; the history shown to
// buyers and sellers is written with it.
func ActAs(ctx context.Context, q *store.Queries, actor, note string) error {
	return q.SetActor(ctx, store.SetActorParams{Actor: actor, Note: note})
}

// Get returns an order.
func Get(ctx context.Context, q *store.Queries, id uuid.UUID) (store.Order, error) {
	return q.GetOrder(ctx, id)
}

// ItemsOf returns every item of an order.
func ItemsOf(ctx context.Context, q *store.Queries, order uuid.UUID) ([]store.OrderItem, error) {
	return q.ListOrderItems(ctx, order)
}

// PartsOf returns an order's sub-orders, one for each seller and replacement.
func PartsOf(ctx context.Context, q *store.Queries, order uuid.UUID) ([]store.ListSubOrdersRow, error) {
	return q.ListSubOrders(ctx, order)
}

// HistoryOf returns the status changes of an order's sub-orders, oldest first.
func HistoryOf(ctx context.Context, q *store.Queries, order uuid.UUID) ([]store.ListSubOrderEventsRow, error) {
	return q.ListSubOrderEvents(ctx, order)
}

// Part returns a sub-order with its order, buyer and seller.
func Part(ctx context.Context, q *store.Queries, subOrder uuid.UUID) (store.GetSubOrderDetailRow, error) {
	return q.GetSubOrderDetail(ctx, subOrder)
}

// DeliveredTo returns the address a sub-order was sent to.
func DeliveredTo(ctx context.Context, q *store.Queries, subOrder uuid.UUID) (Address, error) {
	d, err := q.GetSubOrderDetail(ctx, subOrder)
	if err != nil {
		return Address{}, err
	}
	var a Address
	_ = json.Unmarshal(d.Address, &a)
	return a, nil
}

// Owner returns the seller of a sub-order.
func Owner(ctx context.Context, q *store.Queries, subOrder uuid.UUID) (uuid.UUID, error) {
	so, err := q.GetSubOrder(ctx, subOrder)
	return so.SellerID, err
}

// Shipped moves a confirmed or packed sub-order to SHIPPED.
func Shipped(ctx context.Context, q *store.Queries, subOrder uuid.UUID, awb string) error {
	if err := ActAs(ctx, q, "SELLER", "AWB "+awb); err != nil {
		return err
	}
	_, err := q.TransitionSubOrder(ctx, store.TransitionSubOrderParams{ID: subOrder, ToStatus: store.SubStatusSHIPPED,
		FromStatus: []string{"CONFIRMED", "PACKED"}})
	return err
}

// Scan is what the courier reported about a sub-order.
type Scan struct {
	Status     store.SubStatus
	Location   string
	At         time.Time
	CODPaise   int64 // cash collected when delivered
	ReturnDays int64 // the return window opens on delivery
}

// Moved is what a scan changed.
type Moved struct {
	OrderID uuid.UUID
	// Items and WindowEnds are set when the scan delivered the sub-order.
	Items      []uuid.UUID
	WindowEnds time.Time
}

// ApplyScan moves a sub-order to the scanned status. It returns nil when the
// sub-order is already there or finished, so a late scan changes nothing.
func ApplyScan(ctx context.Context, q *store.Queries, subOrder uuid.UUID, s Scan) (*Moved, error) {
	so, err := q.GetSubOrder(ctx, subOrder)
	if err != nil {
		return nil, err
	}
	switch so.Status {
	case s.Status, store.SubStatusDELIVERED, store.SubStatusRTO, store.SubStatusCANCELLED:
		return nil, nil
	}
	if err := ActAs(ctx, q, "COURIER", s.Location); err != nil {
		return nil, err
	}
	out := &Moved{OrderID: so.OrderID}
	if s.Status != store.SubStatusDELIVERED {
		_, err := q.SetSubOrderStatus(ctx, store.SetSubOrderStatusParams{ID: subOrder, Status: s.Status})
		return out, err
	}
	out.WindowEnds = s.At.Add(time.Duration(s.ReturnDays) * 24 * time.Hour)
	if _, err := q.MarkSubOrderDelivered(ctx, store.MarkSubOrderDeliveredParams{ID: subOrder, DeliveredAt: &s.At,
		ReturnWindowEndsAt: &out.WindowEnds, CodCollectedPaise: s.CODPaise}); err != nil {
		return nil, err
	}
	items, err := q.ListSubOrderItems(ctx, subOrder)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		out.Items = append(out.Items, it.ID)
	}
	return out, nil
}

// Replace adds a free sub-order that sends one item again and marks the
// original as replaced.
func Replace(ctx context.Context, q *store.Queries, order, seller, item uuid.UUID) (uuid.UUID, error) {
	id := ids.New()
	if _, err := q.CreateReplacementSubOrder(ctx, store.CreateReplacementSubOrderParams{ID: id, OrderID: order, SellerID: seller, ReplacesItemID: &item}); err != nil {
		return id, err
	}
	if err := q.CopyItemAsReplacement(ctx, store.CopyItemAsReplacementParams{NewID: ids.New(), SubOrderID: id, ItemID: item}); err != nil {
		return id, err
	}
	return id, q.SetOrderItemStatus(ctx, store.SetOrderItemStatusParams{ID: item, Status: "REPLACED"})
}

// Returned marks an item as returned.
func Returned(ctx context.Context, q *store.Queries, item uuid.UUID) error {
	return q.SetOrderItemStatus(ctx, store.SetOrderItemStatusParams{ID: item, Status: "RETURNED"})
}

// Settled marks the sub-orders of a payout as paid to the seller.
func Settled(ctx context.Context, q *store.Queries, payout uuid.UUID) error {
	return q.SettlePayoutSubOrders(ctx, payout)
}
