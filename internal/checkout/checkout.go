// Package checkout quotes the cart, places orders with stock reservations and
// idempotency keys, hands online payments to the payment provider, confirms
// orders when payment is captured and expires unpaid orders (LLD 8.3,
// UI-BUY-02..04, FR-CHK, FR-ORD-01).
package checkout

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/electrons"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/launch"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/payment"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/shipping"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Pay methods a buyer can choose at checkout.
const (
	PayOnline        = "ONLINE"
	PayCOD           = "COD"
	PayElectronsOnly = "ELECTRONS_ONLY"
)

var (
	ErrCartEmpty     = httpx.NewError(http.StatusConflict, "CART_EMPTY", "Your cart is empty")
	ErrCartProblems  = httpx.NewError(http.StatusConflict, "CART_PROBLEMS", "Some items in your cart need attention first")
	ErrQuoteChanged  = httpx.NewError(http.StatusConflict, "QUOTE_CHANGED", "Prices or stock changed. Review your order again")
	ErrStockChanged  = httpx.NewError(http.StatusConflict, "STOCK_INSUFFICIENT", "Someone just bought the last units of an item. Review your order again")
	ErrCODNotAllowed = httpx.NewError(http.StatusUnprocessableEntity, "COD_NOT_ALLOWED", "Cash on delivery is not available for this order")
	ErrNoDelivery    = httpx.NewError(http.StatusConflict, "NOT_SERVICEABLE", "We don't deliver to this PIN code yet. Choose another address")
	ErrPhoneRequired = httpx.NewError(http.StatusUnprocessableEntity, "PHONE_REQUIRED", "Verify your mobile number before placing an order")
	ErrIdemConflict  = httpx.NewError(http.StatusUnprocessableEntity, "IDEMPOTENCY_CONFLICT", "This request key was already used for a different order")
	ErrIdemPending   = httpx.NewError(http.StatusConflict, "IN_PROGRESS", "This order is still being placed")
	ErrNotPending    = httpx.NewError(http.StatusConflict, "NOT_AWAITING_PAYMENT", "This order is not waiting for payment")
)

// PinChecker answers PIN serviceability (the shipping module).
type PinChecker interface {
	Check(ctx context.Context, pin string) shipping.Serviceability
}

// Service runs checkout.
type Service struct {
	Shipping  PinChecker // nil: every PIN is served with COD (unit tests)
	Launches  *launch.Service
	Pool      *pgxpool.Pool
	Q         *store.Queries
	Payments  *payment.Service
	PublicURL string // where the payment page sends shoppers back to
	Log       *slog.Logger
}

// Rules are the settings an order snapshots (LLD 4.7).
type Rules struct {
	Electrons   electrons.Rules `json:"electrons"`
	CODMaxPaise int64           `json:"codMaxPaise"`
	HoldMinutes int64           `json:"holdMinutes"`
	ReturnDays  int64           `json:"returnDays"`
}

func (s *Service) rules(ctx context.Context, q *store.Queries) Rules {
	r := Rules{Electrons: electrons.LoadRules(ctx, q), CODMaxPaise: 800000, HoldMinutes: 10, ReturnDays: 7}
	for key, dst := range map[string]*int64{"cod.max_order_paise": &r.CODMaxPaise, "checkout.hold_minutes": &r.HoldMinutes, "returns.window_days": &r.ReturnDays} {
		if c, err := q.GetConfig(ctx, key); err == nil {
			var n int64
			if json.Unmarshal(c.Value, &n) == nil && n > 0 {
				*dst = n
			}
		}
	}
	return r
}

func (s *Service) pin(ctx context.Context, pin string) shipping.Serviceability {
	if s.Shipping == nil {
		return shipping.Serviceability{Pincode: pin, Deliverable: true, COD: true, ETADays: 4, Known: true}
	}
	return s.Shipping.Check(ctx, pin)
}

// orderNumber is a short random reference, SX-K7Q2M9XA (no 0/O/1/I): 32^8
// (about 10^12) values, so numbers cannot be guessed or counted, and unlike
// the old SX-YYMMDD-XXXXX they carry no date (T8.8).
func orderNumber() string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	b := make([]byte, 8)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		b[i] = alphabet[n.Int64()]
	}
	return "SX-" + string(b)
}

// orderNumberPattern matches new and old order numbers.
var orderNumberPattern = regexp.MustCompile(`^SX-([2-9A-HJ-NP-Z]{8}|[0-9]{6}-[2-9A-HJ-NP-Z]{5})$`)

func ptr32(n int32) *int32 { return &n }
