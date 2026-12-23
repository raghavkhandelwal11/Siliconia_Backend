package checkout

// Place: turning a quote into an order, once, with stock held.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/cart"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/electrons"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/launch"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/orders"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/ids"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/outbox"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/stock"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// PlaceInput is what the buyer confirms.
type PlaceInput struct {
	AddressID     uuid.UUID  `json:"addressId"`
	PayMethod     string     `json:"payMethod"`
	QuoteHash     string     `json:"quoteHash"`
	Electrons     int32      `json:"electrons"`
	LaunchClaimID *uuid.UUID `json:"launchClaimId"`
	LaunchID      *uuid.UUID `json:"launchId"`
	Qty           int32      `json:"qty"`
}

// Buyer is who places the order.
type Buyer struct {
	ID        uuid.UUID
	Synthetic bool // an admin viewing as a buyer: test orders only (LLD 4.2)
}

const placeRoute = "POST /orders"

// Place creates the order. The same Idempotency-Key returns the same order.
func (s *Service) Place(ctx context.Context, b Buyer, key string, in PlaceInput) (OrderView, error) {
	method, err := checkMethod(in.PayMethod)
	if err != nil {
		return OrderView{}, err
	}
	if l := len(key); l < 8 || l > 100 {
		return OrderView{}, httpx.ErrValidation.WithDetail("Send an Idempotency-Key header (8 to 100 characters)")
	}
	acc, err := auth.Account(ctx, s.Q, b.ID)
	if err != nil {
		return OrderView{}, err
	}
	if acc.PhoneVerifiedAt == nil {
		return OrderView{}, ErrPhoneRequired
	}
	reqHash := sha256.Sum256([]byte(in.AddressID.String() + "|" + method + "|" + in.QuoteHash + "|" + strconv.Itoa(int(in.Electrons))))
	qin := QuoteInput{AddressID: &in.AddressID, PayMethod: method, Electrons: in.Electrons, LaunchClaimID: in.LaunchClaimID, LaunchID: in.LaunchID, Qty: in.Qty}

	var orderID uuid.UUID
	var replay bool
	err = db.InTx(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		// Idempotency: the key row commits or rolls back with the order.
		if _, err := q.BeginIdempotency(ctx, store.BeginIdempotencyParams{AccountID: b.ID, Route: placeRoute, Key: key, RequestHash: reqHash[:]}); errors.Is(err, pgx.ErrNoRows) {
			prev, err := q.GetIdempotency(ctx, store.GetIdempotencyParams{AccountID: b.ID, Route: placeRoute, Key: key})
			if err != nil {
				return err
			}
			if string(prev.RequestHash) != string(reqHash[:]) {
				return ErrIdemConflict
			}
			var stored struct {
				OrderID uuid.UUID `json:"orderId"`
			}
			if prev.Response == nil || json.Unmarshal(prev.Response, &stored) != nil {
				return ErrIdemPending
			}
			orderID, replay = stored.OrderID, true
			return nil
		} else if err != nil {
			return err
		}

		addr, err := q.GetAddress(ctx, store.GetAddressParams{ID: in.AddressID, AccountID: b.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrValidation.WithDetail("Choose one of your saved addresses")
		}
		if err != nil {
			return err
		}
		src, err := s.lines(ctx, q, b.ID, qin, true)
		if err != nil {
			return err
		}
		rows := src.rows
		bo, err := s.buyerOpts(ctx, q, b.ID, src, in.Electrons)
		if err != nil {
			return err
		}
		rules := s.rules(ctx, q)
		bq := s.build(ctx, q, rows, &addr, method, rules, bo)
		if bq.quote.ElectronsUsed != in.Electrons {
			return ErrTooManyElectrons
		}
		switch {
		case bq.quote.Delivery != nil && !bq.quote.Delivery.Deliverable:
			return ErrNoDelivery
		case !bq.quote.CanPlace && method == PayCOD && !bq.quote.CODEligible:
			return ErrCODNotAllowed
		case !bq.quote.CanPlace:
			return ErrCartProblems
		case bq.quote.QuoteHash != in.QuoteHash:
			return ErrQuoteChanged
		}
		for _, r := range rows { // never oversell
			if err := stock.Reserve(ctx, q, *r.LotID, r.Qty); errors.Is(err, stock.ErrOut) {
				return ErrStockChanged
			} else if err != nil {
				return err
			}
		}

		orderID = ids.New()
		now := time.Now()
		status, subStatus := "PENDING_PAYMENT", store.SubStatusPENDINGPAYMENT
		var confirmed *time.Time
		if bq.quote.ElectronsOnly {
			method = PayElectronsOnly
		}
		if method == PayCOD || method == PayElectronsOnly {
			status, subStatus, confirmed = "CONFIRMED", store.SubStatusCONFIRMED, &now
		}
		if err := orders.ActAs(ctx, q, "BUYER", ""); err != nil {
			return err
		}
		addrJSON, _ := json.Marshal(addressView(addr))
		rulesJSON, _ := json.Marshal(rules)
		order, err := q.CreateOrder(ctx, store.CreateOrderParams{
			ID: orderID, Number: orderNumber(), BuyerID: b.ID, Address: addrJSON, Status: status,
			ItemTotalPaise: bq.quote.ItemTotalPaise, MrpTotalPaise: bq.quote.MrpTotalPaise, ShippingPaise: bq.quote.ShippingPaise,
			PayablePaise: bq.quote.PayablePaise, PayMethod: method, RulesSnapshot: rulesJSON,
			ExpiresAt: now.Add(time.Duration(rules.HoldMinutes) * time.Minute), ConfirmedAt: confirmed, IsSynthetic: b.Synthetic,
		})
		if err != nil {
			return err
		}
		if err := q.SetOrderExtras(ctx, store.SetOrderExtrasParams{ID: orderID, ElectronsUsed: bq.quote.ElectronsUsed,
			IsMemberAtOrder: bo.member, ContainsLaunchDeal: src.deal}); err != nil {
			return err
		}
		if err := electrons.Spend(ctx, q, b.ID, bq.quote.ElectronsUsed, "SPEND_ORDER", electrons.RefOrder, orderID); err != nil {
			return err
		}
		weights := make([]int64, len(rows))
		for i, r := range rows {
			weights[i] = r.PricePaise * int64(r.Qty)
		}
		spent := electrons.Split(int64(bq.quote.ElectronsUsed), weights)
		subs := map[uuid.UUID]uuid.UUID{}
		for i, r := range rows {
			subID, ok := subs[r.SellerID]
			if !ok {
				subID = ids.New()
				var subtotal int64
				for _, x := range rows {
					if x.SellerID == r.SellerID {
						subtotal += x.PricePaise * int64(x.Qty)
					}
				}
				if _, err := q.CreateSubOrder(ctx, store.CreateSubOrderParams{ID: subID, OrderID: orderID, SellerID: r.SellerID, Status: subStatus, SubtotalPaise: subtotal}); err != nil {
					return err
				}
				subs[r.SellerID] = subID
			}
			itemID, _ := uuid.NewV7()
			commission := int32(0) // per category once agreed (TRS Q-01)
			if r.CommissionBps != nil {
				commission = *r.CommissionBps
			}
			if err := q.CreateOrderItem(ctx, store.CreateOrderItemParams{
				ID: itemID, SubOrderID: subID, VariantID: r.VariantID, LotID: *r.LotID, ProductName: r.Name, ProductSlug: r.Slug,
				VariantAttrs: r.Attrs, CoverKey: r.Cover, Qty: r.Qty, UnitMrpPaise: r.MrpPaise, UnitPricePaise: r.PricePaise,
				LineTotalPaise: r.PricePaise * int64(r.Qty), GstRateBps: r.GstRateBps, Hsn: r.Hsn, CommissionBps: commission,
			}); err != nil {
				return err
			}
			if spent[i] > 0 {
				if err := q.SetItemElectrons(ctx, store.SetItemElectronsParams{ID: itemID, ElectronsSpent: int32(spent[i])}); err != nil {
					return err
				}
			}
			if src.launchID != nil {
				priceType := "LAUNCH_NORMAL"
				var claimID *uuid.UUID
				if src.claim != nil {
					priceType, claimID = "LAUNCH_DEAL", src.claim
				}
				if err := q.SetItemLaunch(ctx, store.SetItemLaunchParams{ID: itemID, PriceType: priceType, LaunchID: src.launchID, LaunchClaimID: claimID}); err != nil {
					return err
				}
			}
			if status == "CONFIRMED" {
				if err := stock.Sell(ctx, q, *r.LotID, r.Qty); err != nil {
					return err
				}
			}
		}
		if src.cartID != nil {
			if err := cart.Empty(ctx, q, *src.cartID); err != nil {
				return err
			}
		}
		if src.claim != nil {
			if err := launch.Ordered(ctx, q, *src.claim, orderID, order.ExpiresAt); err != nil {
				return err
			}
		}
		if status == "CONFIRMED" {
			if err := confirmExtras(ctx, q, orderID); err != nil {
				return err
			}
		}
		evt := map[string]any{"orderId": orderID, "number": order.Number, "buyerId": b.ID, "payMethod": method, "payablePaise": order.PayablePaise}
		if _, err := outbox.Add(ctx, tx, "order.placed", order.Number, evt); err != nil {
			return err
		}
		if status == "CONFIRMED" {
			if _, err := outbox.Add(ctx, tx, "order.confirmed", order.Number, evt); err != nil {
				return err
			}
		}
		resp, _ := json.Marshal(map[string]any{"orderId": orderID})
		return q.FinishIdempotency(ctx, store.FinishIdempotencyParams{AccountID: b.ID, Route: placeRoute, Key: key, StatusCode: ptr32(201), Response: resp})
	})
	if err != nil {
		return OrderView{}, err
	}
	_ = replay
	if method == PayOnline {
		if _, err := s.StartPayment(ctx, b.ID, orderID); err != nil {
			s.Log.Warn("payment hand-off failed; the buyer can retry", "order", orderID, "err", err)
		}
	}
	return s.Order(ctx, b.ID, orderID)
}
