package checkout_test

import (
	"bufio"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
)

// T10.2: reviews, creators, promoters, launches, issues and notification
// settings through the API, as the apps call them.

// adminClient signs in an administrator, authenticator code included.
func (e *env) adminClient() *client {
	e.t.Helper()
	id := uuid.New()
	e.exec(`INSERT INTO accounts (id, role, phone_e164, approval) VALUES ($1, 'ADMIN', '+919700000001', 'APPROVED')`, id)
	code, err := e.auth.IssueSetupCode(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	c := e.browser()
	c.signIn("9700000001", "ADMIN")
	_, setup := c.do("POST", "/auth/totp/setup", map[string]string{"setupCode": code}, true)
	secret, _ := setup["secret"].(string)
	totp, _ := auth.TOTPCode(secret, time.Now())
	if st, o := c.do("POST", "/auth/totp/verify", map[string]string{"code": totp}, true); st != 204 {
		e.t.Fatalf("admin sign-in: %d %v", st, o)
	}
	return c
}

// want calls the API and checks the status.
func (c *client) want(status int, method, path string, body any) map[string]any {
	c.e.t.Helper()
	st, o := c.do(method, path, body, true)
	if st != status {
		c.e.t.Fatalf("%s %s: %d, want %d: %v", method, path, st, status, o)
	}
	return o
}

func rows(o map[string]any) []map[string]any {
	list, _ := o["items"].([]any)
	out := make([]map[string]any, len(list))
	for i, x := range list {
		out[i], _ = x.(map[string]any)
	}
	return out
}

// creator signs up, is approved by the admin and has a published review of
// the product.
func (e *env) creator(admin, seller *client, phone string, product uuid.UUID) (*client, uuid.UUID, string) {
	e.t.Helper()
	c := e.browser()
	c.signIn(phone, "CREATOR")
	id := one[uuid.UUID](e, `SELECT id FROM accounts WHERE phone_e164 = $1 AND role = 'CREATOR'`, "+91"+phone)
	c.want(200, "PUT", "/creator/application", map[string]any{"niche": "Gadgets", "bio": "Honest reviews", "socials": []map[string]any{
		{"platform": "YOUTUBE", "url": "https://youtube.com/@x", "followers": 5000}}})
	c.want(200, "POST", "/creator/application/submit", map[string]bool{"acceptTerms": true})
	if q := rows(admin.want(200, "GET", "/admin/approvals/creators", nil)); len(q) != 1 {
		e.t.Fatalf("approval queue: %v", q)
	}
	admin.want(204, "POST", "/admin/approvals/creators/"+id.String()+"/decision", map[string]any{"approve": true})
	if a := c.want(200, "GET", "/creator/application", nil); a["approval"] != "APPROVED" {
		e.t.Fatalf("application: %v", a)
	}
	e.exec(`INSERT INTO addresses (id, account_id, name, phone, line1, city, state, pincode, is_default)
		VALUES (gen_random_uuid(), $1, 'Kiran', '9876522221', '5 Film Nagar', 'Hyderabad', 'Telangana', '500033', true)`, id)
	c.want(201, "POST", "/creator/demo-requests", map[string]any{"productId": product, "note": "For a video"})
	for _, d := range rows(seller.want(200, "GET", "/seller/demo-requests", nil)) {
		if d["status"] == "REQUESTED" {
			seller.want(204, "POST", "/seller/demo-requests/"+d["id"].(string)+"/decision", map[string]any{"approve": true})
		}
	}
	e.ships.Wait()
	r := c.want(201, "POST", "/creator/reviews", map[string]any{"productId": product, "rating": 5, "body": "Great battery, honest numbers."})
	return c, id, r["id"].(string)
}

func TestRewardPoolSharesFollowTheRules(t *testing.T) {
	e := setup(t)
	bank, product, sellerID := e.listed("Volt Store", "Volt Cell", 279900, 10)
	e.pickup(sellerID)
	admin, seller := e.adminClient(), e.sellerClient(sellerID)
	c1, id1, r1 := e.creator(admin, seller, "9876522221", product)
	_, id2, r2 := e.creator(admin, seller, "9876522222", product)

	// Three buyers with the product: one agrees with both, one with the first
	// only, and one returned it. A fourth never bought it.
	vote := func(b *client, review string, v, status int) {
		t.Helper()
		b.want(status, "POST", "/creator-reviews/"+review+"/vote", map[string]int{"value": v})
	}
	var buyers []*client
	var items []string
	for i, phone := range []string{"9876511111", "9876511112", "9876511113"} {
		b, addr := e.buyer(phone)
		_, item := e.delivered(b, addr, bank, sellerID, "ONLINE", fmt.Sprintf("key-pool-%04d", i))
		buyers, items = append(buyers, b), append(items, item)
	}
	stranger, _ := e.buyer("9876511114")
	vote(buyers[0], r1, 1, 204)
	vote(buyers[0], r2, 1, 204)
	vote(buyers[1], r1, 1, 204)
	vote(buyers[1], r1, 1, 204) // counted once
	vote(buyers[1], r2, -1, 204)
	vote(buyers[2], r2, 1, 204)
	vote(stranger, r2, 1, 204)
	vote(stranger, r2, 5, 400)
	vote(stranger, uuid.NewString(), 1, 404)
	vote(buyers[1], r2, 0, 204) // withdrawn
	ret := buyers[2].want(201, "POST", "/order-items/"+items[2]+"/returns", map[string]string{"type": "RETURN", "reason": "DAMAGED"})
	seller.want(204, "POST", "/seller/returns/"+ret["id"].(string)+"/decision", map[string]any{"approve": true})
	e.ships.Wait()
	list := rows(stranger.want(200, "GET", "/products/"+product.String()+"/creator-reviews", nil))
	if len(list) != 2 || list[0]["rank"].(float64) != 1 || list[0]["agrees"].(float64) != 2 || list[1]["agrees"].(float64) != 3 || list[1]["disagrees"].(float64) != 0 {
		t.Fatalf("votes shown: %v", list)
	}

	period := time.Now().In(time.FixedZone("IST", 19800)).Format("2006-01")
	pool := func(size int, p string, status int) {
		t.Helper()
		admin.want(status, "PUT", "/admin/reward-pools", map[string]any{"productId": product, "period": p, "size": size})
	}
	pool(100, "2026-13", 400)
	pool(-1, period, 400)
	pool(1000, period, 200)
	buyers[0].want(403, "PUT", "/admin/reward-pools", map[string]any{"productId": product, "period": period, "size": 1})
	// The setting the admin sees decides the split: rank 1 counts four times rank 2.
	e.exec(`INSERT INTO config (key, value) VALUES ('creator.pool.weights', '[1.0, 0.25]') ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
	if n, err := e.prog.Settle(e.ctx, period); err != nil || n != 2 {
		t.Fatalf("settle: %d %v", n, err)
	}
	// Agrees that count: 2 for the first review and 1 for the second, so 2×100 to 1×25.
	share := func(id uuid.UUID) int {
		return one[int](e, `SELECT share FROM pool_settlements WHERE creator_id = $1`, id)
	}
	if a, b := share(id1), share(id2); a != 889 || b != 111 {
		t.Fatalf("shares: %d and %d", a, b)
	}
	if n, err := e.prog.Settle(e.ctx, period); err != nil || n != 0 {
		t.Fatalf("a pool pays once: %d %v", n, err)
	}
	pool(5, period, 409)
	if got := rows(c1.want(200, "GET", "/creator/earnings", nil)); len(got) != 1 || got[0]["share"].(float64) != 889 {
		t.Fatalf("earnings: %v", got)
	}
	if got := rows(admin.want(200, "GET", "/admin/reward-pools", nil)); len(got) != 1 || got[0]["settledAt"] == nil {
		t.Fatalf("pools: %v", got)
	}

	// The creator edits their review; nobody else can.
	edit := map[string]any{"rating": 4, "body": "Still great after a month of use."}
	c1.want(200, "PATCH", "/creator/reviews/"+r1, edit)
	c1.want(404, "PATCH", "/creator/reviews/"+r2, edit)
	if mine := rows(c1.want(200, "GET", "/creator/reviews", nil)); len(mine) != 1 || mine[0]["rating"].(float64) != 4 || mine[0]["rank"].(float64) != 1 {
		t.Fatalf("my reviews: %v", mine)
	}

	// A cash-out can be cancelled until the weekly batch takes it.
	if _, err := e.led.Mature(e.ctx); err != nil {
		t.Fatal(err)
	}
	c1.want(200, "POST", "/creator/kyc", map[string]string{"pan": "ABCDE1234F", "account": "123456789012", "ifsc": "HDFC0000001"})
	c1.want(409, "POST", "/creator/cashouts", map[string]int{"electrons": 5000})
	co := c1.want(201, "POST", "/creator/cashouts", map[string]int{"electrons": 300})
	c1.want(204, "DELETE", "/creator/cashouts/"+co["id"].(string), nil)
	c1.want(409, "DELETE", "/creator/cashouts/"+co["id"].(string), nil)
	if avail, _, inv := e.available(id1); avail != 889 || inv != 889 {
		t.Fatalf("given back: %d, ledger %d", avail, inv)
	}
	if n, err := e.prog.Batch(e.ctx); err != nil || n != 0 {
		t.Fatalf("a cancelled cash-out is not paid: %d %v", n, err)
	}
}

func TestReviewModerationAndDiscovery(t *testing.T) {
	e := setup(t)
	bank, product, sellerID := e.listed("Volt Store", "Volt Cell", 279900, 10)
	cable, cableID := e.product(sellerID, "Volt Cable", 50000, 10)
	_, dockID := e.product(sellerID, "Volt Dock", 90000, 10)
	e.pickup(sellerID)
	admin, seller := e.adminClient(), e.sellerClient(sellerID)
	b, addr := e.buyer("9876511111")
	o := b.order(addr, "COD", "key-discover-1", 0, bank, cable)
	if _, err := e.ship.Ship(e.ctx, sellerID, subID(o, 0), 0); err != nil {
		t.Fatal(err)
	}
	e.ships.Wait()

	if got := rows(b.want(200, "GET", "/products/"+product.String()+"/bought-together", nil)); len(got) != 1 || got[0]["id"] != cableID.String() {
		t.Fatalf("bought together: %v", got)
	}
	if got := rows(b.want(200, "GET", "/home/for-you", nil)); len(got) != 1 || got[0]["id"] != dockID.String() {
		t.Fatalf("for you leaves out what they own: %v", got)
	}

	var item string
	for _, l := range subOrder(b.get(o))["items"].([]any) {
		if l.(map[string]any)["name"] == "Volt Cell" {
			item = l.(map[string]any)["id"].(string)
		}
	}
	b.want(400, "POST", "/order-items/"+item+"/review", map[string]any{"rating": 6})
	rid := b.want(201, "POST", "/order-items/"+item+"/review", map[string]any{"rating": 2, "title": "Hot", "body": "It runs hot."})["id"].(string)
	if n := len(b.want(200, "GET", "/me/reviewed-items", nil)["items"].([]any)); n != 1 {
		t.Fatalf("%d reviewed items", n)
	}
	other, _ := e.buyer("9876511112")
	other.want(204, "POST", "/reviews/"+rid+"/report", map[string]string{"reason": "Rude"})
	if got := rows(admin.want(200, "GET", "/admin/reviews/reported", nil)); len(got) != 1 {
		t.Fatalf("reported: %v", got)
	}
	seller.want(403, "POST", "/admin/reviews/"+rid+"/moderate", map[string]bool{"publish": false})
	admin.want(204, "POST", "/admin/reviews/"+rid+"/moderate", map[string]bool{"publish": false})
	if n := one[int](e, `SELECT rating_count FROM products WHERE id = $1`, product); n != 0 {
		t.Fatalf("a hidden review still counts: %d", n)
	}
	admin.want(204, "POST", "/admin/reviews/"+rid+"/moderate", map[string]bool{"publish": true})
	if n := one[int](e, `SELECT rating_count FROM products WHERE id = $1`, product); n != 1 {
		t.Fatalf("published again: %d", n)
	}

	b.want(400, "POST", "/products/"+product.String()+"/feedback", map[string]string{"category": "PRICE", "body": "Too expensive"})
	b.want(204, "POST", "/products/"+product.String()+"/feedback", map[string]string{"category": "QUALITY", "body": "Add a heat sink"})
	fb := rows(seller.want(200, "GET", "/seller/feedback", nil))
	if len(fb) != 1 {
		t.Fatalf("feedback: %v", fb)
	}
	seller.want(204, "POST", "/seller/feedback/"+fb[0]["id"].(string)+"/reply", map[string]string{"reply": "In the next batch"})
	seller.want(404, "POST", "/seller/feedback/"+uuid.NewString()+"/reply", map[string]string{"reply": "Nobody"})
}

func TestPromoterThroughTheAPI(t *testing.T) {
	e := setup(t)
	_, product, sellerID := e.listed("Volt Store", "Volt Cell", 279900, 10)
	admin, seller := e.adminClient(), e.sellerClient(sellerID)
	p := e.browser()
	p.signIn("9876533331", "PROMOTER")
	id := one[uuid.UUID](e, `SELECT id FROM accounts WHERE role = 'PROMOTER'`)
	p.want(204, "PUT", "/promoter/application", map[string]string{"type": "INDIVIDUAL", "displayName": "Angel Ravi"})

	admin.want(404, "POST", "/admin/approvals/wizards/"+id.String()+"/decision", map[string]any{"approve": true})
	admin.want(400, "POST", "/admin/approvals/promoters/"+id.String()+"/decision", map[string]any{"approve": false})
	admin.want(204, "POST", "/admin/approvals/promoters/"+id.String()+"/decision", map[string]any{"approve": false, "reason": "Add a website"})
	if d := p.want(200, "GET", "/promoter/dashboard", nil); d["approval"] != "REJECTED" || d["reason"] != "Add a website" {
		t.Fatalf("told why: %v", d)
	}
	p.want(204, "PUT", "/promoter/application", map[string]string{"type": "INDIVIDUAL", "displayName": "Angel Ravi"})
	admin.want(204, "POST", "/admin/approvals/promoters/"+id.String()+"/decision", map[string]any{"approve": true})

	p.want(204, "POST", "/promoter/investments", map[string]any{"sellerId": sellerID, "proof": "Seed round, March 2026"})
	inv := rows(seller.want(200, "GET", "/seller/promoters", nil))
	if len(inv) != 1 {
		t.Fatalf("investments: %v", inv)
	}
	confirm := "/seller/promoters/" + inv[0]["id"].(string) + "/confirm"
	promote := "/promoter/products/" + product.String() + "/promotion"
	seller.want(204, "POST", confirm, map[string]bool{"confirm": false})
	p.want(403, "PUT", promote, nil)
	seller.want(204, "POST", confirm, map[string]bool{"confirm": true})
	seller.want(204, "PUT", "/seller/products/"+product.String()+"/promoter-reward", map[string]int{"electronsPerUnit": 15})
	seller.want(404, "PUT", "/seller/products/"+uuid.NewString()+"/promoter-reward", map[string]int{"electronsPerUnit": 15})
	p.want(204, "PUT", promote, nil)
	d := p.want(200, "GET", "/promoter/dashboard", nil)
	prods, _ := d["products"].([]any)
	if len(prods) != 1 || prods[0].(map[string]any)["promoted"] != true || prods[0].(map[string]any)["rewardPerUnit"].(float64) != 15 {
		t.Fatalf("dashboard: %v", d)
	}
	p.want(204, "DELETE", promote, nil)
	if got := rows(p.want(200, "GET", "/products/"+product.String()+"/promoters", nil)); len(got) != 0 {
		t.Fatalf("stopped promoting: %v", got)
	}
}

func TestLaunchThroughTheAPI(t *testing.T) {
	e := setup(t)
	variant, product, sellerID := e.listed("Siliconics Launch Store", "Nova Launch", 2000000, 5)
	e.exec(`UPDATE seller_profiles SET is_platform = true WHERE account_id = $1`, sellerID)
	admin := e.adminClient()
	b, _ := e.buyer("9876511111")
	draft := map[string]any{"productId": product, "variantId": variant, "sellerId": sellerID, "unitsBought": 3, "unitCostPaise": 100,
		"normalPricePaise": 2000000, "dealDiscountBps": 8000, "perMemberLimit": 1, "startsAt": time.Now().Add(time.Hour)}
	b.want(403, "POST", "/admin/launches/preview", draft)
	if p := admin.want(200, "POST", "/admin/launches/preview", draft); p["dealUnits"].(float64) != 3 || p["dealPricePaise"].(float64) != 400000 {
		t.Fatalf("preview: %v", p)
	}
	l := admin.want(201, "POST", "/admin/launches", draft)
	id := l["id"].(string)
	admin.want(204, "POST", "/admin/launches/"+id+"/schedule", nil)

	// The live stream starts with the current state and follows changes.
	res, err := (&http.Client{Jar: b.jar, Timeout: 5 * time.Second}).Get(e.srv.URL + "/api/v1/launches/" + id + "/stream")
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %v %v", res, err)
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	data := func() string {
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				return d
			}
		}
		t.Fatalf("stream ended: %v", sc.Err())
		return ""
	}
	if d := data(); !strings.Contains(d, `"dealRemaining":3`) {
		t.Fatalf("first event: %s", d)
	}
	e.rdb.Publish(e.ctx, "launch:"+id+":updates", `{"dealRemaining":2}`)
	if d := data(); d != `{"dealRemaining":2}` {
		t.Fatalf("change: %s", d)
	}
	admin.want(204, "POST", "/admin/launches/"+id+"/cancel", nil)
	if got := rows(b.want(200, "GET", "/launches", nil)); len(got) != 0 {
		t.Fatalf("a cancelled launch is not shown: %v", got)
	}
	admin.want(404, "POST", "/admin/launches/not-an-id/cancel", nil)
	if bal := b.want(200, "GET", "/electrons", nil); bal["available"] == nil {
		t.Fatalf("balance: %v", bal)
	}
}

func TestIssueReachesSupportAndNotificationChoices(t *testing.T) {
	e := setup(t)
	bank, _, _ := e.listed("Volt Store", "Volt Cell", 279900, 5)
	admin := e.adminClient()
	b, addr := e.buyer("9876511111")
	me := e.accountID("9876511111")
	e.exec(`UPDATE accounts SET email = 'asha@example.test' WHERE id = $1`, me)
	o := b.order(addr, "COD", "key-support-01", 0, bank)
	is := b.want(201, "POST", "/issues", map[string]any{"orderId": o["id"], "type": "DAMAGED", "body": "Box was crushed"})
	path := "/issues/" + is["id"].(string)

	if q := rows(admin.want(200, "GET", "/admin/issues?status=OPEN", nil)); len(q) != 1 || q[0]["number"] != is["number"] {
		t.Fatalf("support queue: %v", q)
	}
	reply := func(body, status string, want int) {
		t.Helper()
		admin.want(want, "POST", "/admin"+path+"/messages", map[string]string{"body": body, "status": status})
	}
	reply("Hello", "CLOSED", 400)
	reply("Looking into it", "IN_PROGRESS", 200)

	// Defaults, then every optional channel off: only SMS and the inbox remain.
	p := b.want(200, "GET", "/me/notification-prefs", nil)
	if p["whatsapp"] != true || p["email"] != true || p["marketing"] != false {
		t.Fatalf("defaults: %v", p)
	}
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	e.sent.mu.Lock()
	e.sent.msgs = nil
	e.sent.mu.Unlock()
	b.want(200, "PUT", "/me/notification-prefs", map[string]bool{"whatsapp": false, "email": false, "marketing": false})
	if p = b.want(200, "GET", "/me/notification-prefs", nil); p["email"] != false {
		t.Fatalf("saved: %v", p)
	}
	reply("Please send a photo", "WAITING_CUSTOMER", 200)
	reply("Replacement arranged", "RESOLVED", 200)
	if err := e.drain(); err != nil {
		t.Fatal(err)
	}
	e.sent.mu.Lock()
	for _, m := range e.sent.msgs {
		if m.Channel == "EMAIL" || m.Channel == "WHATSAPP" {
			t.Errorf("sent on a channel they turned off: %+v", m)
		}
	}
	e.sent.mu.Unlock()
	inbox := b.want(200, "GET", "/me/notifications", nil)
	n := 0
	for _, it := range rows(inbox) {
		if it["template"] == "issue_update" {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("%d issue updates in the inbox: %v", n, inbox)
	}
	if got := b.want(200, "POST", "/me/notifications/read", map[string]any{"ids": []string{}}); got["unread"].(float64) != 0 {
		t.Fatalf("all read: %v", got)
	}
}

func TestFeatureSwitches(t *testing.T) {
	e := setup(t)
	admin := e.adminClient()
	b, _ := e.buyer("9876511111")
	c := e.browser()
	c.signIn("9876522221", "CREATOR")
	id := one[uuid.UUID](e, `SELECT id FROM accounts WHERE role = 'CREATOR'`)
	e.exec(`INSERT INTO config (key, value) VALUES ('features.creator_applications', '{"mode":"on"}'), ('features.recommendations', '{"mode":"on"}')`)
	version := 1
	set := func(value map[string]any, status int) {
		t.Helper()
		admin.want(status, "PUT", "/admin/config/features.creator_applications", map[string]any{"value": value, "version": version})
		if status == 204 {
			version++
		}
	}
	on := func(c *client) bool {
		t.Helper()
		f, _ := c.want(200, "GET", "/features", nil)["features"].(map[string]any)
		return f["creator_applications"] == true
	}
	apply := func(status int) {
		t.Helper()
		c.want(200, "PUT", "/creator/application", map[string]any{"niche": "Gadgets", "bio": "Honest reviews", "socials": []map[string]any{
			{"platform": "YOUTUBE", "url": "https://youtube.com/@x", "followers": 5000}}})
		c.want(status, "POST", "/creator/application/submit", map[string]bool{"acceptTerms": true})
	}
	set(map[string]any{"mode": "sometimes"}, 400)
	if !on(c) || !on(e.browser()) {
		t.Fatal("on for everyone, guests too")
	}
	set(map[string]any{"mode": "off"}, 204)
	if on(c) {
		t.Fatal("off")
	}
	apply(403)
	set(map[string]any{"mode": "accounts", "accounts": []uuid.UUID{id}}, 204)
	if !on(c) || on(b) || on(e.browser()) {
		t.Fatal("on for the listed account only")
	}
	apply(200)
	if n := one[int](e, `SELECT count(*) FROM config_history WHERE key = 'features.creator_applications'`); n < 2 {
		t.Fatalf("%d changes in the history", n)
	}
}
