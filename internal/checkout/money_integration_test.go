package checkout_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/orders"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/whsig"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/messaging"
	provider "github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/payment"
	simship "github.com/raghavkhandelwal11/Siliconia_Backend/internal/sim/ship"
)

// T10.1: the money and stock paths of orders, returns, membership and shipping.

// gateway is the payment provider with a switch to take it down.
type gateway struct {
	provider.Provider
	down    atomic.Bool
	created atomic.Int32 // checkout sessions opened
}

var errDown = errors.New("gateway down")

func (g *gateway) CreateOrder(ctx context.Context, ref string, amount int64, mandate bool, ret string) (provider.Order, error) {
	if g.down.Load() {
		return provider.Order{}, errDown
	}
	g.created.Add(1)
	return g.Provider.CreateOrder(ctx, ref, amount, mandate, ret)
}

func (g *gateway) Refund(ctx context.Context, id string, amount int64, ref string) (provider.Refund, error) {
	if g.down.Load() {
		return provider.Refund{}, errDown
	}
	return g.Provider.Refund(ctx, id, amount, ref)
}

func (g *gateway) ChargeMandate(ctx context.Context, id string, amount int64, ref string) (provider.Status, error) {
	if g.down.Load() {
		return provider.Status{}, errDown
	}
	return g.Provider.ChargeMandate(ctx, id, amount, ref)
}

// one reads a single value.
func one[T any](e *env, sql string, args ...any) T {
	e.t.Helper()
	var v T
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&v); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return v
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

// order puts one unit of each variant in the cart and places the order.
func (c *client) order(addr, method, key string, spend int, variants ...uuid.UUID) map[string]any {
	c.e.t.Helper()
	for _, v := range variants {
		c.do("PUT", "/cart/items/"+v.String(), map[string]int{"qty": 1}, true)
	}
	in := map[string]any{"addressId": addr, "payMethod": method, "electrons": spend}
	_, q := c.do("POST", "/checkout/quote", in, true)
	in["quoteHash"] = q["quoteHash"]
	st, o := c.doKey("POST", "/orders", in, true, key)
	if st != 201 {
		c.e.t.Fatalf("place: %d %v", st, o)
	}
	return o
}

func checkoutURL(o map[string]any) string {
	return o["payment"].(map[string]any)["checkoutUrl"].(string)
}

func subID(o map[string]any, i int) uuid.UUID {
	return uuid.MustParse(o["subOrders"].([]any)[i].(map[string]any)["id"].(string))
}

func (c *client) get(o map[string]any) map[string]any {
	_, out := c.do("GET", "/orders/"+o["id"].(string), nil, false)
	return out
}

// grant gives an account spendable Electrons.
func (e *env) grant(account uuid.UUID, amount int) {
	e.t.Helper()
	lot := uuid.New()
	e.exec(`INSERT INTO electron_lots (id, account_id, source, source_ref, amount, remaining, status, available_at, expires_at)
		VALUES ($1, $2, 'ADJUSTMENT', gen_random_uuid(), $3, $3, 'AVAILABLE', now(), now() + interval '1 year')`, lot, account, amount)
	e.exec(`INSERT INTO ledger_entries (id, account_id, type, amount, lot_id, ref_type, ref_id) VALUES (gen_random_uuid(), $1, 'MATURE', $2, $3, 'ADJUSTMENT', $3)`, account, amount, lot)
}

func TestPayTwiceOpensOneSession(t *testing.T) {
	e := setup(t)
	bank, _, _ := e.listed("Volt Store", "Volt Cell", 279900, 5)
	b, addr := e.buyer("9876511111")

	// The gateway is down while ordering: the order waits, and the buyer pays later.
	e.gate.down.Store(true)
	o := b.order(addr, "ONLINE", "key-pay-twice", 0, bank)
	path := "/orders/" + o["id"].(string) + "/pay"
	if o["status"] != "PENDING_PAYMENT" {
		t.Fatalf("order: %v", o)
	}
	if st, _ := b.do("POST", path, nil, true); st != 503 {
		t.Fatalf("gateway down: %d", st)
	}
	e.gate.down.Store(false)

	_, first := b.do("POST", path, nil, true)
	url, _ := first["checkoutUrl"].(string)
	if !strings.Contains(url, "/pay/checkout/") {
		t.Fatalf("session: %v", first)
	}
	var wg sync.WaitGroup
	for range 6 { // double clicks and a second tab
		wg.Add(1)
		go func() {
			defer wg.Done()
			if st, again := b.do("POST", path, nil, true); st != 200 || again["checkoutUrl"] != url {
				t.Errorf("second call: %d %v", st, again)
			}
		}()
	}
	wg.Wait()
	if n := e.gate.created.Load(); n != 1 {
		t.Fatalf("%d sessions opened at the gateway", n)
	}
	if n := one[int](e, `SELECT count(*) FROM payments WHERE ref = $1`, o["number"]); n != 1 {
		t.Fatalf("%d payments", n)
	}
	other, _ := e.buyer("9876533333")
	if st, _ := other.do("POST", path, nil, true); st != 404 {
		t.Fatalf("someone else's order: %d", st)
	}
	e.pay(url)
	if o = b.get(o); o["status"] != "CONFIRMED" {
		t.Fatalf("paid: %v", o)
	}
}

func TestPaymentRequestedTogetherIsOnePayment(t *testing.T) {
	e := setup(t)
	acc := uuid.New()
	e.exec(`INSERT INTO accounts (id, role, phone_e164, approval) VALUES ($1, 'BUYER', '+919800000001', 'APPROVED')`, acc)
	urls := make([]string, 8)
	var wg sync.WaitGroup
	for i := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			co, err := e.pays.Start(e.ctx, "ORDER", "SX-TOGETHER", &acc, 5000, false, "http://shop.test")
			if err != nil {
				t.Errorf("start: %v", err)
			}
			urls[i] = co.CheckoutURL
		}()
	}
	wg.Wait()
	for _, u := range urls {
		if u == "" || u != urls[0] {
			t.Fatalf("different sessions: %v", urls)
		}
	}
}

func TestUndeliveredParcelGivesEverythingBack(t *testing.T) {
	e := setup(t)
	bank, _, seller := e.listed("Volt Store", "Volt Cell", 279900, 5)
	e.pickup(seller)
	b, addr := e.buyerAt("9876511111", simship.PinRTO)
	me := e.accountID("9876511111")
	e.grant(me, 100)

	o := b.order(addr, "ONLINE", "key-rto-paid01", 40, bank)
	e.pay(checkoutURL(o))
	if avail, _, _ := e.available(me); avail != 60 {
		t.Fatalf("spent: %d left", avail)
	}
	if _, err := e.ship.Ship(e.ctx, seller, subID(o, 0), 0); err != nil {
		t.Fatal(err)
	}
	e.ships.Wait()
	e.sim.Wait()
	o = b.get(o)
	if subOrder(o)["status"] != "RTO" || item(o, 0)["status"] != "RETURNED" || item(o, 0)["canReturn"] != false {
		t.Fatalf("back with the seller: %v", subOrder(o))
	}
	if got := one[string](e, `SELECT status || ' ' || amount_paise FROM refunds WHERE ref = $1`, subID(o, 0).String()+"-RTO"); got != "REFUNDED 275900" {
		t.Fatalf("refund: %s", got) // ₹2,799 less the ₹40 paid with Electrons
	}
	if avail, pending, inv := e.available(me); avail != 100 || pending != 0 || inv != 100 {
		t.Fatalf("Electrons: %d available, %d pending, ledger %d", avail, pending, inv)
	}
	if r, s := e.lot(bank); r != 0 || s != 0 {
		t.Fatalf("back on sale: reserved=%d sold=%d", r, s)
	}

	// Cash on delivery: nothing was paid, so only the stock comes back.
	o = b.order(addr, "COD", "key-rto-cod001", 0, bank)
	if _, err := e.ship.Ship(e.ctx, seller, subID(o, 0), 0); err != nil {
		t.Fatal(err)
	}
	e.ships.Wait()
	if _, s := e.lot(bank); s != 0 || one[int](e, `SELECT count(*) FROM refunds`) != 1 {
		t.Fatalf("COD: sold=%d", s)
	}
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	if n := one[int](e, `SELECT count(*) FROM notifications WHERE account_id = $1 AND template = 'order_rto' AND body LIKE '%Your refund is on its way.'`, me); n != 1 {
		t.Fatalf("only the prepaid buyer is told of a refund: %d", n)
	}
}

func TestRefundWaitsOutAGatewayOutage(t *testing.T) {
	e := setup(t)
	bank, _, _ := e.listed("Volt Store", "Volt Cell", 279900, 5)
	b, addr := e.buyer("9876511111")
	admin := e.console()
	e.admin()
	o := b.order(addr, "ONLINE", "key-outage-01", 0, bank)
	e.pay(checkoutURL(o))

	e.gate.down.Store(true)
	if res, _ := b.raw("POST", "/sub-orders/"+subID(o, 0).String()+"/cancel", map[string]string{"reason": "Changed my mind"}); res.StatusCode != 204 {
		t.Fatalf("the cancellation still works: %d", res.StatusCode)
	}
	state := func() string { return one[string](e, `SELECT status || ' ' || attempts FROM refunds`) }
	if s := state(); s != "REQUESTED 1" {
		t.Fatalf("recorded: %s", s)
	}
	if n, err := e.pays.RetryRefunds(e.ctx); err != nil || n != 0 || state() != "REQUESTED 1" {
		t.Fatalf("too soon to retry: %d %v %s", n, err, state())
	}
	age := func() { e.exec(`UPDATE refunds SET updated_at = now() - interval '61 minutes'`) }
	for range 2 {
		if n, _ := admin.CheckRefunds(e.ctx); n != 0 {
			t.Fatalf("not stuck yet: %s", state())
		}
		age()
		_, _ = e.pays.RetryRefunds(e.ctx)
	}
	for range 2 { // the job runs every 2 minutes but alerts once
		if n, err := admin.CheckRefunds(e.ctx); err != nil || n != 1 {
			t.Fatalf("stuck after three attempts: %d %v (%s)", n, err, state())
		}
	}
	if n := e.outbox("health.incident_opened"); n != 1 {
		t.Fatalf("%d alerts", n)
	}

	e.gate.down.Store(false)
	age()
	if n, err := e.pays.RetryRefunds(e.ctx); err != nil || n != 1 {
		t.Fatalf("retry: %d %v", n, err)
	}
	e.sim.Wait()
	if s := state(); s != "REFUNDED 3" {
		t.Fatalf("paid at last: %s", s)
	}
	if n, _ := admin.CheckRefunds(e.ctx); n != 0 || one[int](e, `SELECT count(*) FROM incidents WHERE resolved_at IS NULL`) != 0 {
		t.Fatal("the incident closes itself")
	}

	// A person is told by real email: once when it opens and once when it is over (T10.3).
	mail := &recorder{fail: map[messaging.Channel]bool{messaging.Email: true}}
	e.note.Alerts, e.note.AlertTo = mail, "ops@example.test"
	if err := e.drain(); err == nil {
		t.Fatal("a failed alert must be retried")
	}
	mail.fail = nil
	for range 2 {
		if err := e.drain(); err != nil {
			t.Fatal(err)
		}
	}
	if len(mail.msgs) != 2 || !strings.Contains(mail.msgs[0].Subject, "Problem: refunds") || !strings.Contains(mail.msgs[1].Subject, "Recovered: refunds") {
		t.Fatalf("alert emails: %+v", mail.msgs)
	}
}

func TestReturnOneOfTwoItems(t *testing.T) {
	e := setup(t)
	bank, _, seller := e.listed("Volt Store", "Volt Cell", 279900, 5)
	cable, _ := e.product(seller, "Volt Cable", 50000, 5)
	e.pickup(seller)
	b, addr := e.buyer("9876511111")
	me := e.accountID("9876511111")
	e.grant(me, 100)
	o := b.order(addr, "ONLINE", "key-partial-01", 100, bank, cable)
	e.pay(checkoutURL(o))
	if _, err := e.ship.Ship(e.ctx, seller, subID(o, 0), 0); err != nil {
		t.Fatal(err)
	}
	e.ships.Wait()

	lines := subOrder(b.get(o))["items"].([]any)
	if len(lines) != 2 {
		t.Fatalf("one parcel, two items: %v", lines)
	}
	sendBack := func(line any, reason string) string {
		t.Helper()
		id := line.(map[string]any)["id"].(string)
		st, r := b.do("POST", "/order-items/"+id+"/returns", map[string]string{"type": "RETURN", "reason": reason}, true)
		if st != 201 {
			t.Fatalf("return: %d %v", st, r)
		}
		rid := r["id"].(string)
		if err := e.ret.Decide(e.ctx, seller, uuid.MustParse(rid), true, ""); err != nil {
			t.Fatal(err)
		}
		e.ships.Wait()
		e.sim.Wait()
		return rid
	}
	owed := func(line any) int64 {
		return one[int64](e, `SELECT line_total_paise - electrons_spent * 100 FROM order_items WHERE id = $1`, line.(map[string]any)["id"])
	}
	refunded := func() int64 {
		return one[int64](e, `SELECT coalesce(sum(amount_paise), 0)::bigint FROM refunds WHERE status = 'REFUNDED'`)
	}

	sendBack(lines[0], "NO_LONGER_NEEDED")
	if got := refunded(); got != owed(lines[0]) || got == 0 {
		t.Fatalf("only the returned item is refunded: %d, owed %d", got, owed(lines[0]))
	}
	after := subOrder(b.get(o))["items"].([]any)
	if after[0].(map[string]any)["status"] != "RETURNED" || after[1].(map[string]any)["status"] != "ACTIVE" || after[1].(map[string]any)["canReturn"] != true {
		t.Fatalf("the other item is untouched: %v", after)
	}
	sendBack(lines[1], "DAMAGED")
	if got := refunded(); got != 279900+50000-10000 {
		t.Fatalf("both returned: %d refunded", got)
	}
	if avail, pending, inv := e.available(me); avail != 100 || pending != 0 || inv != 100 {
		t.Fatalf("Electrons: %d available, %d pending, ledger %d", avail, pending, inv)
	}
	sold := one[int](e, `SELECT sum(sold)::int FROM inventory_lots`)
	if sold != 1 { // the damaged unit is not put back on sale
		t.Fatalf("sold=%d", sold)
	}
}

func TestReplacementOutOfStockIsRefunded(t *testing.T) {
	e := setup(t)
	bank, _, seller := e.listed("Volt Store", "Volt Cell", 279900, 1)
	e.pickup(seller)
	b, addr := e.buyer("9876511111")
	_, itemID := e.delivered(b, addr, bank, seller, "ONLINE", "key-nostock-1")
	_, r := b.do("POST", "/order-items/"+itemID+"/returns", map[string]string{"type": "REPLACE", "reason": "DEFECTIVE"}, true)
	if err := e.ret.Decide(e.ctx, seller, uuid.MustParse(r["id"].(string)), true, ""); err != nil {
		t.Fatal(err)
	}
	e.ships.Wait()
	e.sim.Wait()
	_, mine := b.do("GET", "/returns", nil, false)
	got := mine["items"].([]any)[0].(map[string]any)
	if got["status"] != "REFUNDED" || !strings.HasPrefix(got["outcomeNote"].(string), "Replacement was out of stock.") {
		t.Fatalf("refund instead: %v", got)
	}
	if n := one[int64](e, `SELECT amount_paise FROM refunds WHERE status = 'REFUNDED'`); n != 279900 {
		t.Fatalf("refunded %d", n)
	}
	sel := e.sellerClient(seller)
	if st, l := sel.do("GET", "/seller/returns?status=REFUNDED", nil, false); st != 200 || len(l["items"].([]any)) != 1 {
		t.Fatalf("seller list: %d %v", st, l)
	}
}

// sellerClient signs in as an existing seller.
func (e *env) sellerClient(seller uuid.UUID) *client {
	e.t.Helper()
	e.exec(`UPDATE accounts SET phone_e164 = '+919811122233' WHERE id = $1`, seller)
	c := e.browser()
	c.signIn("9811122233", "SELLER")
	return c
}

func TestCancelOneSellersPart(t *testing.T) {
	e := setup(t)
	bank, _, s1 := e.listed("Volt Store", "Volt Cell", 279900, 5)
	slim, _, s2 := e.listed("Orbit Store", "Orbit Slim", 109900, 5)
	b, addr := e.buyer("9876511111")
	o := b.order(addr, "ONLINE", "key-part-can1", 0, bank, slim)
	e.pay(checkoutURL(o))
	mine, theirs := s1, s2
	first := subID(o, 0)
	if one[uuid.UUID](e, `SELECT seller_id FROM sub_orders WHERE id = $1`, first) != s1 {
		mine, theirs = s2, s1
	}
	if err := e.ord.Cancel(e.ctx, orders.Actor{ID: theirs, Role: "SELLER"}, first, "Not my order"); err == nil {
		t.Fatal("another seller cannot cancel it")
	}
	if err := e.ord.Cancel(e.ctx, orders.Actor{ID: mine, Role: "SELLER"}, first, "Out of stock"); err != nil {
		t.Fatal(err)
	}
	if err := e.ord.Cancel(e.ctx, orders.Actor{ID: mine, Role: "SELLER"}, first, "Out of stock"); err == nil {
		t.Fatal("cancelled once only")
	}
	e.sim.Wait()
	o = b.get(o)
	subs := o["subOrders"].([]any)
	if subs[0].(map[string]any)["status"] != "CANCELLED" || subs[1].(map[string]any)["status"] != "CONFIRMED" {
		t.Fatalf("the other seller still ships: %v", subs)
	}
	if n := one[int64](e, `SELECT sum(amount_paise)::bigint FROM refunds`); float64(n) != subs[0].(map[string]any)["subtotalPaise"].(float64) {
		t.Fatalf("refunded %d", n)
	}
	if n := one[int](e, `SELECT sum(sold)::int FROM inventory_lots`); n != 1 {
		t.Fatalf("sold=%d", n)
	}
}

func TestMembershipPaymentEdges(t *testing.T) {
	e := setup(t)
	b := e.browser()
	b.signIn("9876544441", "BUYER")
	me := e.accountID("9876544441")
	e.grant(me, 700)
	buy := func(spend int, renew bool) (int, map[string]any) {
		return b.do("POST", "/membership/purchase", map[string]any{"electrons": spend, "autoRenew": renew}, true)
	}
	status := func() string {
		_, m := b.do("GET", "/membership", nil, false)
		return m["status"].(string)
	}
	if st, _ := buy(-1, false); st < 400 {
		t.Fatalf("negative Electrons: %d", st)
	}
	if st, _ := buy(651, false); st < 400 {
		t.Fatalf("more than the fee: %d", st)
	}

	// Part Electrons, part money. Asking again returns the same payment page.
	_, co := buy(200, false)
	if _, again := buy(0, true); again["checkoutUrl"] != co["checkoutUrl"] || again["purchaseId"] != co["purchaseId"] {
		t.Fatalf("one purchase at a time: %v %v", co, again)
	}
	if avail, _, _ := e.available(me); avail != 500 {
		t.Fatalf("held: %d left", avail)
	}
	_ = e.mem.Sweep(e.ctx)
	if avail, _, _ := e.available(me); avail != 500 {
		t.Fatal("the sweep must leave a fresh purchase alone")
	}
	expire := func() {
		e.exec(`UPDATE membership_purchases SET created_at = now() - interval '31 minutes' WHERE status = 'PENDING'`)
		if err := e.mem.Sweep(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	if avail, _, inv := e.available(me); avail != 700 || inv != 700 {
		t.Fatalf("given back: %d, ledger %d", avail, inv)
	}
	// They pay on the old page: the money is not the whole fee any more, so it goes back too.
	e.pay(co["checkoutUrl"].(string))
	e.sim.Wait()
	if s := status(); s != "NONE" {
		t.Fatalf("no membership at a discount: %s", s)
	}
	if n := one[int64](e, `SELECT amount_paise FROM refunds WHERE status = 'REFUNDED'`); n != 45000 {
		t.Fatalf("refunded %d", n)
	}

	// A late payment of the whole fee still buys the year.
	_, co = buy(0, false)
	expire()
	e.pay(co["checkoutUrl"].(string))
	if s := status(); s != "ACTIVE" {
		t.Fatalf("paid in full: %s", s)
	}
	first := one[time.Time](e, `SELECT expires_at FROM memberships WHERE account_id = $1`, me)

	// Renewing early with Electrons only adds a year to what is left.
	if st, co := buy(650, true); st != 200 || co["status"] != "ACTIVE" {
		t.Fatalf("Electrons only: %d %v", st, co)
	}
	second := one[time.Time](e, `SELECT expires_at FROM memberships WHERE account_id = $1`, me)
	if d := second.Sub(first); d < 364*24*time.Hour {
		t.Fatalf("extended by %v", d)
	}
	if avail, _, inv := e.available(me); avail != 50 || inv != 50 {
		t.Fatalf("after: %d, ledger %d", avail, inv)
	}
}

func TestRenewalNoticeRetriesAndLapse(t *testing.T) {
	e := setup(t)
	b := e.browser()
	b.signIn("9876544441", "BUYER")
	me := e.accountID("9876544441")
	_, co := b.do("POST", "/membership/purchase", map[string]any{"electrons": 0, "autoRenew": true}, true)
	e.pay(co["checkoutUrl"].(string))

	// Two days ahead: one notice, no charge, however often the job runs.
	e.exec(`UPDATE memberships SET expires_at = now() + interval '1 day' WHERE account_id = $1`, me)
	for range 2 {
		if c, l, err := e.mem.Renew(e.ctx); err != nil || c != 0 || l != 0 {
			t.Fatalf("before expiry: %d %d %v", c, l, err)
		}
	}
	if n := e.outbox("membership.predebit"); n != 1 {
		t.Fatalf("%d notices", n)
	}
	e.exec(`UPDATE memberships SET expires_at = now() - interval '1 minute' WHERE account_id = $1`, me)
	e.gate.down.Store(true)
	for i := range 3 {
		if c, l, err := e.mem.Renew(e.ctx); err != nil || c != 0 || l != 0 {
			t.Fatalf("attempt %d: %d %d %v", i+1, c, l, err)
		}
	}
	if _, l, _ := e.mem.Renew(e.ctx); l != 1 || e.outbox("membership.lapsed") != 1 {
		t.Fatalf("lapses after three attempts: %d", l)
	}
}

// scan sends a signed courier webhook.
func (e *env) scan(id, awb, status string, at time.Time, secret string) int {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"id": id, "type": "shipment.status", "data": map[string]string{
		"awb": awb, "status": status, "location": "Test hub", "at": at.UTC().Format(time.RFC3339)}})
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/webhooks/shipping", strings.NewReader(string(body)))
	req.Header.Set(whsig.Header, whsig.Sign([]byte(secret), body, time.Now()))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestCourierEventsApplyOnceAndInOrder(t *testing.T) {
	e := setup(t)
	bank, _, seller := e.listed("Volt Store", "Volt Cell", 279900, 5)
	e.pickup(seller)
	b, addr := e.buyerAt("9876511111", simship.PinFailedThenOK)
	o := b.order(addr, "COD", "key-courier-01", 0, bank)
	if _, err := e.ship.Ship(e.ctx, seller, subID(o, 0), 0); err != nil {
		t.Fatal(err)
	}
	e.ships.Wait()
	so := subOrder(b.get(o))
	missed := false
	for _, ev := range so["shipment"].(map[string]any)["events"].([]any) {
		missed = missed || ev.(map[string]any)["status"] == "FAILED_ATTEMPT"
	}
	if so["status"] != "DELIVERED" || !missed {
		t.Fatalf("missed once, then delivered: %v", so)
	}

	awb := one[string](e, `SELECT awb FROM shipments`)
	last := one[time.Time](e, `SELECT last_event_at FROM shipments`)
	events := func() int { return one[int](e, `SELECT count(*) FROM tracking_events`) }
	changes := func() int { return e.outbox("suborder.status_changed") }
	n, c := events(), changes()
	if st := e.scan("evt-forged", awb, "RTO_DELIVERED", last.Add(time.Hour), "wrong"); st != 400 {
		t.Fatalf("bad signature: %d", st)
	}
	if st := e.scan("evt-unknown", "NOSUCHAWB", "DELIVERED", last, "ship-secret"); st != 500 {
		t.Fatalf("unknown parcel must be sent again, not accepted: %d", st)
	}
	if events() != n {
		t.Fatal("neither event belongs to this parcel")
	}
	// An old scan arriving late is kept in the history but changes nothing.
	for range 2 {
		if st := e.scan("evt-late", awb, "IN_TRANSIT", last.Add(-time.Hour), "ship-secret"); st != 200 {
			t.Fatalf("late scan: %d", st)
		}
	}
	if events() != n+1 || changes() != c {
		t.Fatalf("late scan recorded once: %d events, %d changes", events()-n, changes()-c)
	}
	// Delivered is final: a wrong "returned to origin" must not refund or restock.
	if st := e.scan("evt-after", awb, "RTO_DELIVERED", last.Add(2*time.Hour), "ship-secret"); st != 200 {
		t.Fatalf("scan after delivery: %d", st)
	}
	if so := subOrder(b.get(o)); so["status"] != "DELIVERED" || changes() != c {
		t.Fatalf("delivered is final: %v", so["status"])
	}
	if _, sold := e.lot(bank); sold != 1 {
		t.Fatalf("sold=%d", sold)
	}
}
