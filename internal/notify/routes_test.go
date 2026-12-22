package notify

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestRupees(t *testing.T) {
	for paise, want := range map[int64]string{0: "₹0", 50: "₹0.50", 99900: "₹999", 100000: "₹1,000", 12345678: "₹1,23,456.78", 1000000000: "₹1,00,00,000"} {
		if got := rupees(paise); got != want {
			t.Errorf("rupees(%d) = %s, want %s", paise, got, want)
		}
	}
}

// Every event about a person produces the right notice, on a known template.
func TestRoutes(t *testing.T) {
	who, other := uuid.New(), uuid.New()
	cases := []struct {
		topic string
		in    map[string]any
		tmpl  string // "" means no notice
		says  string
	}{
		{"return.status_changed", map[string]any{"status": "REJECTED"}, "return_status", "wasn't approved"},
		{"return.status_changed", map[string]any{"status": "PICKUP_SCHEDULED"}, "return_status", "courier"},
		{"return.status_changed", map[string]any{"status": "REFUNDED"}, "return_status", "refund is on its way"},
		{"return.status_changed", map[string]any{"status": "REFUND_PENDING"}, "return_status", "bank account"},
		{"return.status_changed", map[string]any{"status": "UNHEARD_OF"}, "", ""},
		{"issue.updated", map[string]any{"by": "SUPPORT", "status": "WAITING_CUSTOMER", "number": "IS-1"}, "issue_update", "needs a reply"},
		{"issue.updated", map[string]any{"by": "SUPPORT", "status": "RESOLVED", "number": "IS-1"}, "issue_update", "resolved"},
		{"issue.updated", map[string]any{"by": "BUYER", "status": "OPEN"}, "", ""},
		{"account.approval_changed", map[string]any{"role": "SELLER", "approval": "APPROVED"}, "approval_result", "approved"},
		{"account.approval_changed", map[string]any{"role": "SELLER", "approval": "REJECTED"}, "approval_result", "re-apply"},
		{"account.approval_changed", map[string]any{"role": "CREATOR", "approval": "APPROVED"}, "approval_result", "creator"},
		{"account.approval_changed", map[string]any{"role": "PROMOTER", "approval": "REJECTED"}, "approval_result", "promoter"},
		{"account.approval_changed", map[string]any{"role": "PROMOTER", "approval": "SUBMITTED"}, "", ""},
		{"cashout.finished", map[string]any{"status": "PAID", "electrons": 600}, "cashout_paid", "₹600"},
		{"cashout.finished", map[string]any{"status": "FAILED"}, "cashout_paid", "back in your balance"},
		{"payout.finished", map[string]any{"status": "PAID", "net": 12345600}, "payout_paid", "₹1,23,456"},
		{"payout.finished", map[string]any{"status": "FAILED"}, "payout_paid", "retried"},
		{"membership.activated", nil, "membership_renewed", "active for a year"},
		{"membership.predebit", map[string]any{"amountPaise": 65000}, "membership_predebit", "₹650"},
		{"membership.lapsed", nil, "membership_lapsed", "ended"},
		{"electrons.lot_available", map[string]any{"amount": 56}, "electrons_available", "56 Electrons"},
		{"something.else", nil, "", ""},
	}
	for _, c := range cases {
		in := map[string]any{"accountId": who, "buyerId": who, "sellerId": other}
		for k, v := range c.in {
			in[k] = v
		}
		raw, _ := json.Marshal(in)
		got, err := route(context.Background(), nil, c.topic, raw)
		if err != nil {
			t.Fatal(err)
		}
		if c.tmpl == "" {
			if len(got) != 0 {
				t.Errorf("%s %v: unexpected %+v", c.topic, c.in, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Account != who || got[0].Template != c.tmpl || !strings.Contains(got[0].Body, c.says) || got[0].Link == "" {
			t.Errorf("%s %v: %+v", c.topic, c.in, got)
			continue
		}
		if _, ok := templates[c.tmpl]; !ok {
			t.Errorf("template %s has no channels", c.tmpl)
		}
		// Without a recipient there is nobody to tell.
		if got, err := route(context.Background(), nil, c.topic, []byte(`{"status":"PAID","by":"SUPPORT"}`)); err != nil || len(got) != 0 {
			t.Errorf("%s without an account: %+v %v", c.topic, got, err)
		}
	}
	if got, _ := route(context.Background(), nil, "return.status_changed", []byte(`{"status":"REQUESTED","buyerId":"`+who.String()+`","sellerId":"`+other.String()+`"}`)); len(got) != 1 || got[0].Account != other {
		t.Errorf("a new return goes to the seller: %+v", got)
	}
}
