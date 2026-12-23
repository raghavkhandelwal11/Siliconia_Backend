package checkout

// Payments: starting one, hearing the result, and releasing what was never paid.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/electrons"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/launch"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/orders"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/payment"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/outbox"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/stock"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// StartPayment creates (or re-uses) the payment for an unpaid order.
func (s *Service) StartPayment(ctx context.Context, buyer, orderID uuid.UUID) (string, error) {
	o, err := orders.Get(ctx, s.Q, orderID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && o.BuyerID != buyer) {
		return "", httpx.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if o.Status != "PENDING_PAYMENT" || time.Now().After(o.ExpiresAt) {
		return "", ErrNotPending
	}
	ret := strings.TrimRight(s.PublicURL, "/") + "/checkout/result?order=" + o.Number
	co, err := s.Payments.Start(ctx, "ORDER", o.Number, &buyer, o.PayablePaise, false, ret)
	if err != nil {
		return "", err
	}
	if o.PaymentID == nil {
		if err := s.Q.SetOrderPayment(ctx, store.SetOrderPaymentParams{ID: o.ID, PaymentID: &co.PaymentID}); err != nil {
			return "", err
		}
	}
	return co.CheckoutURL, nil
}

// OnPayment is the payment hook for orders: a capture confirms the order in
// the webhook's transaction; a capture for an expired order is refunded.
func (s *Service) OnPayment(ctx context.Context, tx pgx.Tx, q *store.Queries, p store.Payment) (func(context.Context), error) {
	if p.Status != "CAPTURED" {
		return nil, nil // a failed attempt can be retried until the order expires
	}
	o, err := q.GetOrderByNumberForUpdate(ctx, p.Ref)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch o.Status {
	case "PENDING_PAYMENT":
		if err := orders.ActAs(ctx, q, "SYSTEM", "Payment received"); err != nil {
			return nil, err
		}
		if err := q.ConfirmOrder(ctx, o.ID); err != nil {
			return nil, err
		}
		if err := q.SetSubOrdersStatus(ctx, store.SetSubOrdersStatusParams{OrderID: o.ID, Status: store.SubStatusCONFIRMED}); err != nil {
			return nil, err
		}
		items, err := orders.ItemsOf(ctx, q, o.ID)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if err := stock.Sell(ctx, q, it.LotID, it.Qty); err != nil {
				return nil, err
			}
		}
		if err := confirmExtras(ctx, q, o.ID); err != nil {
			return nil, err
		}
		_, err = outbox.Add(ctx, tx, "order.confirmed", o.Number, map[string]any{"orderId": o.ID, "number": o.Number, "buyerId": o.BuyerID, "payMethod": o.PayMethod, "payablePaise": o.PayablePaise})
		return nil, err
	case "EXPIRED": // money arrived too late: give it back automatically (LLD 8.3)
		r, err := payment.RequestRefund(ctx, q, p.ID, p.AmountPaise, 0, o.Number+"-LATE", "Payment arrived after the order expired")
		if err != nil {
			return nil, err
		}
		return s.Payments.AfterCommit(r), nil
	}
	return nil, nil
}

// Sweep expires unpaid orders past their hold and releases their stock.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	n := 0
	var afters []func(context.Context)
	err := db.InTx(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		ids, err := q.DueForExpiry(ctx)
		if err != nil {
			return err
		}
		if err := orders.ActAs(ctx, q, "SYSTEM", "Payment not completed in time"); err != nil {
			return err
		}
		for _, id := range ids {
			o, err := orders.Get(ctx, q, id)
			if err != nil {
				return err
			}
			if err := q.ExpireOrder(ctx, id); err != nil {
				return err
			}
			if err := q.SetSubOrdersStatus(ctx, store.SetSubOrdersStatusParams{OrderID: id, Status: store.SubStatusEXPIRED}); err != nil {
				return err
			}
			items, err := orders.ItemsOf(ctx, q, id)
			if err != nil {
				return err
			}
			for _, it := range items {
				if err := stock.Release(ctx, q, it.LotID, it.Qty); err != nil {
					return err
				}
			}
			if _, err := electrons.Restore(ctx, q, o.BuyerID, electrons.RefOrder, id, o.ElectronsUsed, "Order not paid in time"); err != nil {
				return err
			}
			if s.Launches != nil {
				fn, err := s.Launches.ReleaseForOrder(ctx, q, id)
				if err != nil {
					return err
				}
				afters = append(afters, fn)
			}
			if _, err := outbox.Add(ctx, tx, "order.expired", o.Number, map[string]any{"orderId": id, "number": o.Number, "buyerId": o.BuyerID}); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err == nil {
		for _, fn := range afters {
			fn(ctx)
		}
	}
	return n, err
}

// confirmExtras runs when an order is confirmed: Electrons are earned
// (pending until the return window closes) and launch claims are paid.
func confirmExtras(ctx context.Context, q *store.Queries, orderID uuid.UUID) error {
	if err := earn(ctx, q, orderID); err != nil {
		return err
	}
	return launch.Paid(ctx, q, orderID)
}

// earn gives the buyer the Electrons a confirmed order earns, at the rules in
// force when it was placed. Safe to call twice.
func earn(ctx context.Context, q *store.Queries, orderID uuid.UUID) error {
	o, err := orders.Get(ctx, q, orderID)
	if err != nil {
		return err
	}
	items, err := orders.ItemsOf(ctx, q, orderID)
	if err != nil || len(items) == 0 {
		return err
	}
	var rules Rules
	_ = json.Unmarshal(o.RulesSnapshot, &rules)
	p := electrons.Purchase{Buyer: o.BuyerID, Number: o.Number, Paise: o.ItemTotalPaise - int64(o.ElectronsUsed)*100,
		Member: o.IsMemberAtOrder, Rules: rules.Electrons, Synthetic: o.IsSynthetic}
	for _, it := range items {
		if it.ElectronsEarned > 0 {
			return nil // already earned
		}
		p.Items = append(p.Items, electrons.PurchaseItem{ID: it.ID, Paise: it.LineTotalPaise - int64(it.ElectronsSpent)*100})
	}
	earned, err := electrons.Earn(ctx, q, p)
	if err != nil {
		return err
	}
	for i, n := range earned {
		if n == 0 {
			continue
		}
		if err := q.SetItemEarned(ctx, store.SetItemEarnedParams{ID: items[i].ID, ElectronsEarned: n}); err != nil {
			return err
		}
	}
	return nil
}

var ist = time.FixedZone("IST", 19800)
