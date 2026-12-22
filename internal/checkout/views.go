package checkout

// Views: an order as its buyer sees it.

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// ItemView is an order line from the snapshot.
type ItemView struct {
	ID             uuid.UUID         `json:"id"`
	Status         string            `json:"status"`
	Return         *ItemReturn       `json:"return,omitempty"`
	CanReturn      bool              `json:"canReturn"`
	Name           string            `json:"name"`
	Slug           string            `json:"slug"`
	CoverURL       string            `json:"coverUrl,omitempty"`
	Attrs          map[string]string `json:"attrs"`
	Qty            int32             `json:"qty"`
	UnitPricePaise int64             `json:"unitPricePaise"`
	UnitMrpPaise   int64             `json:"unitMrpPaise"`
	LineTotalPaise int64             `json:"lineTotalPaise"`
}

// SubOrderView is one seller's part of the order.
type SubOrderView struct {
	ID                 uuid.UUID     `json:"id"`
	StoreName          string        `json:"storeName"`
	Status             string        `json:"status"`
	SubtotalPaise      int64         `json:"subtotalPaise"`
	Items              []ItemView    `json:"items"`
	DeliveredAt        *time.Time    `json:"deliveredAt,omitempty"`
	ReturnWindowEndsAt *time.Time    `json:"returnWindowEndsAt,omitempty"`
	Shipment           *ShipmentView `json:"shipment,omitempty"`
	Events             []Event       `json:"events"`
	CancelReason       string        `json:"cancelReason,omitempty"`
	CancelledBy        string        `json:"cancelledBy,omitempty"`
	CanCancel          bool          `json:"canCancel"`
	HasInvoice         bool          `json:"hasInvoice"`
	IsReplacement      bool          `json:"isReplacement"`
}

// ItemReturn is the latest return or replacement asked for an item.
type ItemReturn struct {
	ID     uuid.UUID `json:"id"`
	Number string    `json:"number"`
	Type   string    `json:"type"`
	Status string    `json:"status"`
}

// Event is one step in a sub-order's history (the buyer timeline).
type Event struct {
	Status string    `json:"status"`
	Actor  string    `json:"actor"`
	Note   string    `json:"note,omitempty"`
	At     time.Time `json:"at"`
}

// ShipmentView is the forward shipment with its tracking scans.
type ShipmentView struct {
	AWB     string          `json:"awb"`
	Courier string          `json:"courier"`
	Status  string          `json:"status"`
	ETA     *time.Time      `json:"eta,omitempty"`
	Events  []TrackingEvent `json:"events"`
}

// TrackingEvent is one courier scan.
type TrackingEvent struct {
	Status   string    `json:"status"`
	Location string    `json:"location"`
	At       time.Time `json:"at"`
}

// PaymentView is the payment state shown on the order.
type PaymentView struct {
	Status      string `json:"status"`
	FailureCode string `json:"failureCode,omitempty"`
	CheckoutURL string `json:"checkoutUrl,omitempty"`
}

// OrderView is the order as the buyer sees it.
type OrderView struct {
	ID             uuid.UUID      `json:"id"`
	Number         string         `json:"number"`
	Status         string         `json:"status"`
	PayMethod      string         `json:"payMethod"`
	PlacedAt       time.Time      `json:"placedAt"`
	ExpiresAt      time.Time      `json:"expiresAt"`
	Address        Address        `json:"address"`
	ItemTotalPaise int64          `json:"itemTotalPaise"`
	MrpTotalPaise  int64          `json:"mrpTotalPaise"`
	ShippingPaise  int64          `json:"shippingPaise"`
	PayablePaise   int64          `json:"payablePaise"`
	SubOrders      []SubOrderView `json:"subOrders"`
	Payment        *PaymentView   `json:"payment,omitempty"`
}

// Order returns one of the buyer's orders.
func (s *Service) Order(ctx context.Context, buyer, id uuid.UUID) (OrderView, error) {
	o, err := s.Q.GetOrder(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && o.BuyerID != buyer) {
		return OrderView{}, httpx.ErrNotFound
	}
	if err != nil {
		return OrderView{}, err
	}
	v := OrderView{ID: o.ID, Number: o.Number, Status: o.Status, PayMethod: o.PayMethod, PlacedAt: o.PlacedAt, ExpiresAt: o.ExpiresAt,
		ItemTotalPaise: o.ItemTotalPaise, MrpTotalPaise: o.MrpTotalPaise, ShippingPaise: o.ShippingPaise, PayablePaise: o.PayablePaise, SubOrders: []SubOrderView{}}
	_ = json.Unmarshal(o.Address, &v.Address)
	subs, err := s.Q.ListSubOrders(ctx, id)
	if err != nil {
		return OrderView{}, err
	}
	items, err := s.Q.ListOrderItems(ctx, id)
	if err != nil {
		return OrderView{}, err
	}
	shipments, err := s.Q.ListOrderShipments(ctx, id)
	if err != nil {
		return OrderView{}, err
	}
	tracking, err := s.Q.ListOrderTracking(ctx, id)
	if err != nil {
		return OrderView{}, err
	}
	events, err := s.Q.ListSubOrderEvents(ctx, id)
	if err != nil {
		return OrderView{}, err
	}
	rets, err := s.Q.ListOrderReturns(ctx, id)
	if err != nil {
		return OrderView{}, err
	}
	for _, sub := range subs {
		sv := SubOrderView{ID: sub.ID, StoreName: sub.StoreName, Status: string(sub.Status), SubtotalPaise: sub.SubtotalPaise, Items: []ItemView{},
			DeliveredAt: sub.DeliveredAt, ReturnWindowEndsAt: sub.ReturnWindowEndsAt, Events: []Event{},
			CanCancel:     sub.Status == store.SubStatusCONFIRMED || sub.Status == store.SubStatusPACKED,
			IsReplacement: sub.ReplacesItemID != nil,
			HasInvoice: sub.ReplacesItemID == nil && (sub.Status == store.SubStatusSHIPPED || sub.Status == store.SubStatusOUTFORDELIVERY ||
				sub.Status == store.SubStatusDELIVERED || sub.Status == store.SubStatusRTO)}
		if sub.CancelReason != nil {
			sv.CancelReason = *sub.CancelReason
		}
		if sub.CancelledBy != nil {
			sv.CancelledBy = *sub.CancelledBy
		}
		for _, e := range events {
			if e.SubOrderID == sub.ID {
				// The courier's location is shown with its scans; keep notes for people.
				note := e.Note
				if e.Actor == "COURIER" {
					note = ""
				}
				sv.Events = append(sv.Events, Event{Status: string(e.Status), Actor: e.Actor, Note: note, At: e.At})
			}
		}
		for _, sh := range shipments {
			if sh.SubOrderID == nil || *sh.SubOrderID != sub.ID || sh.Kind != "FORWARD" || sh.Status == "CANCELLED" {
				continue
			}
			view := &ShipmentView{AWB: sh.Awb, Courier: sh.Provider, Status: sh.Status, ETA: sh.Eta, Events: []TrackingEvent{}}
			for _, t := range tracking {
				if t.ShipmentID == sh.ID {
					view.Events = append(view.Events, TrackingEvent{Status: t.Status, Location: t.Location, At: t.At})
				}
			}
			sv.Shipment = view
		}
		for _, it := range items {
			if it.SubOrderID != sub.ID {
				continue
			}
			iv := ItemView{ID: it.ID, Status: it.Status, Name: it.ProductName, Slug: it.ProductSlug, Qty: it.Qty, UnitPricePaise: it.UnitPricePaise, UnitMrpPaise: it.UnitMrpPaise,
				LineTotalPaise: it.LineTotalPaise, Attrs: map[string]string{}}
			_ = json.Unmarshal(it.VariantAttrs, &iv.Attrs)
			for _, rr := range rets { // newest last wins
				if rr.OrderItemID == it.ID {
					iv.Return = &ItemReturn{ID: rr.ID, Number: rr.Number, Type: rr.Type, Status: rr.Status}
				}
			}
			open := iv.Return != nil && iv.Return.Status != "REJECTED"
			iv.CanReturn = it.Status == "ACTIVE" && !open && sub.Status == store.SubStatusDELIVERED &&
				sub.ReturnWindowEndsAt != nil && time.Now().Before(*sub.ReturnWindowEndsAt)
			if it.CoverKey != "" {
				iv.CoverURL = "/api/v1/media/" + it.CoverKey
			}
			sv.Items = append(sv.Items, iv)
		}
		v.SubOrders = append(v.SubOrders, sv)
	}
	if o.PaymentID != nil {
		p, err := s.Q.GetPayment(ctx, *o.PaymentID)
		if err == nil {
			pv := &PaymentView{Status: p.Status}
			if p.FailureCode != nil {
				pv.FailureCode = *p.FailureCode
			}
			if o.Status == "PENDING_PAYMENT" && time.Now().Before(o.ExpiresAt) && p.CheckoutUrl != nil {
				pv.CheckoutURL = *p.CheckoutUrl
			}
			v.Payment = pv
		}
	}
	return v, nil
}

// OrderSummary is a row of the order list.
type OrderSummary struct {
	ID           uuid.UUID `json:"id"`
	Number       string    `json:"number"`
	Status       string    `json:"status"`
	PayablePaise int64     `json:"payablePaise"`
	PlacedAt     time.Time `json:"placedAt"`
	ItemCount    int32     `json:"itemCount"`
	CoverURL     string    `json:"coverUrl,omitempty"`
}

// Orders lists the buyer's orders, newest first.
func (s *Service) Orders(ctx context.Context, buyer uuid.UUID) ([]OrderSummary, error) {
	rows, err := s.Q.ListOrders(ctx, buyer)
	if err != nil {
		return nil, err
	}
	out := make([]OrderSummary, len(rows))
	for i, r := range rows {
		out[i] = OrderSummary{ID: r.ID, Number: r.Number, Status: r.Status, PayablePaise: r.PayablePaise, PlacedAt: r.PlacedAt, ItemCount: r.ItemCount}
		if r.CoverKey != "" {
			out[i].CoverURL = "/api/v1/media/" + r.CoverKey
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PlacedAt.After(out[j].PlacedAt) })
	return out, nil
}
