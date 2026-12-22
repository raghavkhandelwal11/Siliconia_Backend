package checkout

// Quote: what an order would cost and how it would be split and delivered.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/membership"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/shipping"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Delivery is the delivery estimate for the chosen address.
type Delivery struct {
	Deliverable bool       `json:"deliverable"`
	ETADays     int        `json:"etaDays,omitempty"`
	EstimatedBy *time.Time `json:"estimatedBy,omitempty"`
}

// QuoteLine is one product at checkout.
type QuoteLine struct {
	VariantID      uuid.UUID         `json:"variantId"`
	Name           string            `json:"name"`
	Slug           string            `json:"slug"`
	CoverURL       string            `json:"coverUrl,omitempty"`
	Attrs          map[string]string `json:"attrs"`
	Qty            int32             `json:"qty"`
	UnitPricePaise int64             `json:"unitPricePaise"`
	UnitMrpPaise   int64             `json:"unitMrpPaise"`
	LineTotalPaise int64             `json:"lineTotalPaise"`
	Problem        string            `json:"problem,omitempty"`
}

// QuoteGroup is one seller's part of the order (a sub-order).
type QuoteGroup struct {
	StoreName     string      `json:"storeName"`
	Lines         []QuoteLine `json:"lines"`
	SubtotalPaise int64       `json:"subtotalPaise"`
}

// Quote is the checkout summary the buyer confirms.
type Quote struct {
	Groups             []QuoteGroup `json:"groups"`
	ItemCount          int32        `json:"itemCount"`
	ItemTotalPaise     int64        `json:"itemTotalPaise"`
	MrpTotalPaise      int64        `json:"mrpTotalPaise"`
	SavingsPaise       int64        `json:"savingsPaise"`
	ShippingPaise      int64        `json:"shippingPaise"`
	PayablePaise       int64        `json:"payablePaise"`
	CODEligible        bool         `json:"codEligible"`
	CODLimitPaise      int64        `json:"codLimitPaise"`
	CODReason          string       `json:"codReason,omitempty"` // NOT_MEMBER, LAUNCH_DEAL, OVER_LIMIT, PIN_NO_COD
	IsMember           bool         `json:"isMember"`
	ElectronsAvailable int32        `json:"electronsAvailable"`
	ElectronsMax       int32        `json:"electronsMax"`
	ElectronsUsed      int32        `json:"electronsUsed"`
	ElectronsEarn      int64        `json:"electronsEarn"`
	ElectronsOnly      bool         `json:"electronsOnly"`
	LaunchDeal         bool         `json:"launchDeal"`
	Delivery           *Delivery    `json:"delivery,omitempty"`
	ElectronsNonMember int64        `json:"electronsNonMember"`
	ElectronsMember    int64        `json:"electronsMember"`
	QuoteHash          string       `json:"quoteHash"`
	CanPlace           bool         `json:"canPlace"`
	Address            *Address     `json:"address,omitempty"`
}

type built struct {
	quote Quote
	rows  []store.CheckoutLinesRow
}

// build prices the cart lines. Shipping is free in the prototype (the BRD
// sets no delivery fee); serviceability arrives with sim-ship (T2.4).
// opts are the buyer-specific inputs to a quote.
type opts struct {
	member     bool
	balance    int32
	electrons  int32
	launchDeal bool
	claim      string // claim or launch id, part of the quote hash
}

// ErrTooManyElectrons means the buyer asked to use more than allowed.
var ErrTooManyElectrons = httpx.NewError(http.StatusUnprocessableEntity, "ELECTRONS_TOO_MANY", "You can use up to your available Electrons and the order total")

func (s *Service) build(ctx context.Context, q *store.Queries, rows []store.CheckoutLinesRow, addr *store.Address, payMethod string, rules Rules, o opts) built {
	var sv *shipping.Serviceability
	if addr != nil {
		v := s.pin(ctx, addr.Pincode)
		sv = &v
	}
	out := Quote{Groups: []QuoteGroup{}, CODLimitPaise: rules.CODMaxPaise}
	ok := len(rows) > 0
	h := sha256.New()
	var lastSeller uuid.UUID
	for _, r := range rows {
		l := QuoteLine{VariantID: r.VariantID, Name: r.Name, Slug: r.Slug, Qty: r.Qty, UnitPricePaise: r.PricePaise, UnitMrpPaise: r.MrpPaise,
			LineTotalPaise: r.PricePaise * int64(r.Qty), Attrs: map[string]string{}}
		_ = json.Unmarshal(r.Attrs, &l.Attrs)
		if r.Cover != "" {
			l.CoverURL = "/api/v1/media/" + r.Cover
		}
		switch {
		case r.Buyable == nil || !*r.Buyable || r.LotID == nil:
			l.Problem = "UNAVAILABLE"
		case r.Available <= 0:
			l.Problem = "OUT_OF_STOCK"
		case r.Available < r.Qty:
			l.Problem = "LOW_STOCK"
		}
		if l.Problem != "" {
			ok = false
		}
		if len(out.Groups) == 0 || r.SellerID != lastSeller {
			out.Groups = append(out.Groups, QuoteGroup{StoreName: r.StoreName, Lines: []QuoteLine{}})
			lastSeller = r.SellerID
		}
		g := &out.Groups[len(out.Groups)-1]
		g.Lines = append(g.Lines, l)
		g.SubtotalPaise += l.LineTotalPaise
		out.ItemTotalPaise += l.LineTotalPaise
		out.MrpTotalPaise += r.MrpPaise * int64(r.Qty)
		out.ItemCount += r.Qty
		h.Write([]byte(r.VariantID.String() + ":" + strconv.Itoa(int(r.Qty)) + ":" + strconv.FormatInt(r.PricePaise, 10) + ";"))
	}
	out.SavingsPaise = out.MrpTotalPaise - out.ItemTotalPaise
	out.IsMember, out.LaunchDeal, out.ElectronsAvailable = o.member, o.launchDeal, o.balance
	out.ElectronsMax = int32(min(int64(o.balance), out.ItemTotalPaise/100))
	out.ElectronsUsed = min(o.electrons, out.ElectronsMax)
	out.PayablePaise = out.ItemTotalPaise - int64(out.ElectronsUsed)*100 + out.ShippingPaise
	out.ElectronsOnly = out.PayablePaise == 0 && out.ItemTotalPaise > 0
	out.ElectronsEarn = rules.Electrons.Earn(out.ItemTotalPaise-int64(out.ElectronsUsed)*100, o.member)
	// COD (LLD 9.3): members only, within the limit, no launch deals, and the PIN must allow it.
	switch {
	case !o.member:
		out.CODReason = "NOT_MEMBER"
	case o.launchDeal:
		out.CODReason = "LAUNCH_DEAL"
	case out.PayablePaise <= 0 || out.PayablePaise > rules.CODMaxPaise:
		out.CODReason = "OVER_LIMIT"
	default:
		out.CODEligible = true
	}
	deliverable := true
	if sv != nil && sv.Known {
		d := &Delivery{Deliverable: sv.Deliverable}
		if sv.Deliverable {
			d.ETADays = sv.ETADays
			by := time.Now().In(ist).AddDate(0, 0, sv.ETADays)
			d.EstimatedBy = &by
		}
		out.Delivery, deliverable = d, sv.Deliverable
		if out.CODEligible && !sv.COD {
			out.CODEligible, out.CODReason = false, "PIN_NO_COD"
		}
	} else if sv != nil && out.CODEligible {
		// The courier service did not answer: no promise of cash on delivery.
		out.CODEligible, out.CODReason = false, "PIN_NO_COD"
	}
	out.ElectronsNonMember = rules.Electrons.Earn(out.ItemTotalPaise, false)
	out.ElectronsMember = rules.Electrons.Earn(out.ItemTotalPaise, true)
	if addr != nil {
		a := addressView(*addr)
		out.Address = &a
		h.Write([]byte(addr.ID.String()))
	}
	h.Write([]byte(payMethod + "|" + strconv.Itoa(int(out.ElectronsUsed)) + "|" + o.claim))
	out.QuoteHash = hex.EncodeToString(h.Sum(nil))[:24]
	out.CanPlace = ok && addr != nil && deliverable && (out.ElectronsOnly || payMethod != PayCOD || out.CODEligible)
	return built{quote: out, rows: rows}
}

// QuoteInput chooses the address and how to pay. With a launch claim (deal
// units) or a launch id and quantity (launch stock at the normal price) the
// order is that item alone instead of the cart.
type QuoteInput struct {
	AddressID     *uuid.UUID `json:"addressId"`
	PayMethod     string     `json:"payMethod"`
	Electrons     int32      `json:"electrons"`
	LaunchClaimID *uuid.UUID `json:"launchClaimId"`
	LaunchID      *uuid.UUID `json:"launchId"`
	Qty           int32      `json:"qty"`
}

// source is where an order's lines come from.
type source struct {
	rows     []store.CheckoutLinesRow
	cartID   *uuid.UUID
	launchID *uuid.UUID
	claim    *store.LaunchClaim
	deal     bool
	key      string
}

var (
	ErrClaimGone   = httpx.NewError(http.StatusConflict, "CLAIM_EXPIRED", "Your reserved deal has expired. Reserve again if units are left")
	ErrLaunchState = httpx.NewError(http.StatusConflict, "LAUNCH_NOT_ON_SALE", "Launch units are not on sale right now")
)

// lines loads the cart, a held launch claim, or launch-normal units.
func (s *Service) lines(ctx context.Context, q *store.Queries, buyer uuid.UUID, in QuoteInput, lock bool) (source, error) {
	launchRow := func(id uuid.UUID, deal bool, qty int32) (store.CheckoutLinesRow, error) {
		l, err := q.LaunchLine(ctx, id)
		if err != nil {
			return store.CheckoutLinesRow{}, err
		}
		price, lot, avail := l.NormalPricePaise, l.NormalLotID, l.NormalAvailable
		if deal {
			price, lot, avail = l.DealPricePaise, l.DealLotID, qty
		}
		yes := true
		return store.CheckoutLinesRow{VariantID: l.VariantID, Qty: qty, PricePaise: price, MrpPaise: l.MrpPaise, Attrs: l.Attrs, ProductID: l.ProductID,
			Name: l.Name, Slug: l.Slug, SellerID: l.SellerID, StoreName: l.StoreName, GstRateBps: l.GstRateBps, Hsn: l.Hsn, CommissionBps: l.CommissionBps,
			Buyable: &yes, LotID: lot, Available: avail, Cover: l.Cover}, nil
	}
	switch {
	case in.LaunchClaimID != nil:
		c, err := q.GetClaimForUpdate(ctx, *in.LaunchClaimID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && c.AccountID != buyer) {
			return source{}, httpx.ErrNotFound
		}
		if err != nil {
			return source{}, err
		}
		if c.Status != "HELD" || time.Now().After(c.HeldUntil) {
			return source{}, ErrClaimGone
		}
		row, err := launchRow(c.LaunchID, true, c.Qty)
		if err != nil {
			return source{}, err
		}
		return source{rows: []store.CheckoutLinesRow{row}, launchID: &c.LaunchID, claim: &c, deal: true, key: "claim:" + c.ID.String()}, nil
	case in.LaunchID != nil:
		if in.Qty < 1 || in.Qty > 10 {
			return source{}, httpx.ErrValidation.WithDetail("Quantity must be 1 to 10")
		}
		l, err := q.GetLaunch(ctx, *in.LaunchID)
		if errors.Is(err, pgx.ErrNoRows) {
			return source{}, httpx.ErrNotFound
		}
		if err != nil {
			return source{}, err
		}
		if l.Status != store.LaunchStatusNORMALONSALE {
			return source{}, ErrLaunchState
		}
		row, err := launchRow(l.ID, false, in.Qty)
		if err != nil {
			return source{}, err
		}
		return source{rows: []store.CheckoutLinesRow{row}, launchID: &l.ID, key: "launch:" + l.ID.String() + ":" + strconv.Itoa(int(in.Qty))}, nil
	}
	var cart store.Cart
	var err error
	if lock {
		cart, err = q.LockCart(ctx, &buyer)
	} else {
		cart, err = q.GetCartByAccount(ctx, &buyer)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return source{}, ErrCartEmpty
	}
	if err != nil {
		return source{}, err
	}
	rows, err := q.CheckoutLines(ctx, cart.ID)
	if err != nil {
		return source{}, err
	}
	if len(rows) == 0 {
		return source{}, ErrCartEmpty
	}
	return source{rows: rows, cartID: &cart.ID}, nil
}

func (s *Service) buyerOpts(ctx context.Context, q *store.Queries, buyer uuid.UUID, src source, electronsWanted int32) (opts, error) {
	if electronsWanted < 0 {
		return opts{}, ErrTooManyElectrons
	}
	bal, err := q.Balance(ctx, buyer)
	if err != nil {
		return opts{}, err
	}
	if electronsWanted > bal.Available {
		return opts{}, ErrTooManyElectrons
	}
	return opts{member: membership.IsMember(ctx, q, buyer), balance: bal.Available, electrons: electronsWanted, launchDeal: src.deal, claim: src.key}, nil
}

func checkMethod(m string) (string, error) {
	switch m {
	case "", PayOnline:
		return PayOnline, nil
	case PayCOD:
		return PayCOD, nil
	}
	return "", httpx.ErrValidation.WithDetail("Choose online payment or cash on delivery")
}

// Quote prices the buyer's cart for an address and pay method.
func (s *Service) Quote(ctx context.Context, buyer uuid.UUID, in QuoteInput) (Quote, error) {
	method, err := checkMethod(in.PayMethod)
	if err != nil {
		return Quote{}, err
	}
	var addr *store.Address
	if in.AddressID != nil {
		a, err := s.Q.GetAddress(ctx, store.GetAddressParams{ID: *in.AddressID, AccountID: buyer})
		if errors.Is(err, pgx.ErrNoRows) {
			return Quote{}, httpx.ErrValidation.WithDetail("Choose one of your saved addresses")
		}
		if err != nil {
			return Quote{}, err
		}
		addr = &a
	}
	src, err := s.lines(ctx, s.Q, buyer, in, false)
	if err != nil {
		return Quote{}, err
	}
	o, err := s.buyerOpts(ctx, s.Q, buyer, src, in.Electrons)
	if err != nil {
		return Quote{}, err
	}
	return s.build(ctx, s.Q, src.rows, addr, method, s.rules(ctx, s.Q), o).quote, nil
}
