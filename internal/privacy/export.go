// Package privacy gives each person their rights over their data under the
// DPDP Act 2023: see and export it (T8.6), delete the account, and raise a
// grievance (T8.7). Correcting it uses the existing /me, /me/phone and
// /me/addresses endpoints.
package privacy

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/keyrotate"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/ratelimit"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/messaging"
)

// Service implements the data rights.
type Service struct {
	Pool     *pgxpool.Pool
	Box      *crypto.Box
	Limiter  *ratelimit.Limiter
	Messages messaging.Messenger
	Sessions SessionDenier
	Now      func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// section is one part of the export: rows of one table that belong to the
// person, minus secrets (code and token hashes, encrypted values).
type section struct {
	name, table, where string
	drop               []string
}

// $1 is the account id in every filter.
var sections = []section{
	{name: "account", table: "accounts", where: "id = $1", drop: []string{"totp_secret_enc", "totp_setup_hash"}},
	{name: "addresses", table: "addresses", where: "account_id = $1"},
	{name: "sessions", table: "sessions", where: "account_id = $1", drop: []string{"refresh_hash", "prev_refresh_hash"}},
	{name: "legalAcceptances", table: "legal_acceptances", where: "account_id = $1"},
	{name: "notificationPreferences", table: "notification_prefs", where: "account_id = $1"},
	{name: "notifications", table: "notifications", where: "account_id = $1"},
	{name: "cart", table: "carts", where: "account_id = $1"},
	{name: "cartItems", table: "cart_items", where: "cart_id IN (SELECT id FROM carts WHERE account_id = $1)"},
	{name: "wishlist", table: "wishlist_items", where: "account_id = $1"},
	{name: "orders", table: "orders", where: "buyer_id = $1"},
	{name: "orderParcels", table: "sub_orders", where: "order_id IN (SELECT id FROM orders WHERE buyer_id = $1)"},
	{name: "orderItems", table: "order_items", where: "sub_order_id IN (SELECT so.id FROM sub_orders so JOIN orders o ON o.id = so.order_id WHERE o.buyer_id = $1)"},
	{name: "payments", table: "payments", where: "account_id = $1"},
	{name: "returns", table: "return_requests", where: "buyer_id = $1"},
	{name: "issues", table: "issues", where: "buyer_id = $1"},
	{name: "issueMessages", table: "issue_messages", where: "author_id = $1"},
	{name: "reviews", table: "reviews", where: "account_id = $1"},
	{name: "helpfulVotes", table: "helpful_votes", where: "account_id = $1"},
	{name: "reviewReports", table: "review_reports", where: "account_id = $1"},
	{name: "productFeedback", table: "product_feedback", where: "buyer_id = $1"},
	{name: "memberships", table: "memberships", where: "account_id = $1"},
	{name: "membershipPurchases", table: "membership_purchases", where: "account_id = $1"},
	{name: "electrons", table: "electron_lots", where: "account_id = $1"},
	{name: "ledger", table: "ledger_entries", where: "account_id = $1"},
	{name: "launchClaims", table: "launch_claims", where: "account_id = $1"},
	{name: "uploads", table: "uploads", where: "owner_id = $1"},
	{name: "sellerProfile", table: "seller_profiles", where: "account_id = $1", drop: []string{"pan_enc", "bank_enc"}},
	{name: "kyc", table: "kyc_records", where: "account_id = $1"},
	{name: "sellerParcels", table: "sub_orders", where: "seller_id = $1"},
	{name: "payouts", table: "payouts", where: "seller_id = $1"},
	{name: "creatorProfile", table: "creator_profiles", where: "account_id = $1", drop: []string{"pan_enc", "bank_enc"}},
	{name: "creatorReviews", table: "creator_reviews", where: "creator_id = $1"},
	{name: "creatorVotes", table: "creator_votes", where: "buyer_id = $1"},
	{name: "cashouts", table: "cashout_requests", where: "creator_id = $1"},
	{name: "promoterProfile", table: "promoter_profiles", where: "account_id = $1"},
	{name: "promoterInvestments", table: "promoter_investments", where: "promoter_id = $1"},
	{name: "promotions", table: "promotions", where: "promoter_id = $1"},
	{name: "grievances", table: "grievances", where: "account_id = $1"},
}

// Export is everything stored about one account, as JSON-ready data.
// Encrypted identifiers (PAN, bank account) appear masked.
func (s *Service) Export(ctx context.Context, accountID uuid.UUID) (map[string]any, error) {
	out := map[string]any{
		"exportedAt": s.now().UTC(),
		"about": "Everything Siliconics stores about this account (Digital Personal Data Protection Act 2023, section 11). " +
			"PAN and bank details are shown masked; security secrets (code and token hashes) are left out.",
	}
	data := map[string]json.RawMessage{}
	for _, sec := range sections {
		var exists bool
		if err := s.Pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, sec.table).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		proj := "to_jsonb(t)"
		for _, col := range sec.drop {
			proj += " - '" + col + "'"
		}
		var raw json.RawMessage
		q := fmt.Sprintf(`SELECT coalesce(jsonb_agg(%s), '[]'::jsonb) FROM %s t WHERE %s`, proj, sec.table, sec.where)
		if err := s.Pool.QueryRow(ctx, q, accountID).Scan(&raw); err != nil {
			return nil, fmt.Errorf("privacy: export %s: %w", sec.name, err)
		}
		data[sec.name] = raw
	}
	out["data"] = data
	masked, err := s.maskedSecrets(ctx, accountID)
	if err != nil {
		return nil, err
	}
	out["maskedIdentifiers"] = masked
	return out, nil
}

// maskedSecrets opens the encrypted PAN and bank values and keeps the last 4.
func (s *Service) maskedSecrets(ctx context.Context, accountID uuid.UUID) (map[string]string, error) {
	out := map[string]string{}
	for _, c := range keyrotate.Columns {
		if c.Key != "account_id" {
			continue // the TOTP secret is a key, not personal data to show
		}
		var v []byte
		err := s.Pool.QueryRow(ctx, "SELECT "+c.Name+" FROM "+c.Table+" WHERE account_id = $1", accountID).Scan(&v)
		if err != nil || v == nil {
			continue
		}
		label := strings.TrimSuffix(c.Table, "_profiles") + "." + strings.TrimSuffix(c.Name, "_enc") // seller.pan
		plain, err := s.Box.Open(v, c.AAD(accountID))
		if err != nil {
			out[label] = "stored, cannot be shown"
			continue
		}
		out[label] = mask(string(plain))
	}
	return out, nil
}

// mask keeps the last 4 characters: "ABCDE1234F" -> "XXXXXX234F". Bank details
// are "account|IFSC": the account number is masked, the IFSC (a branch code) kept.
func mask(v string) string {
	parts := strings.Split(v, "|")
	r := []rune(parts[0])
	if len(r) <= 4 {
		parts[0] = "****"
	} else {
		parts[0] = strings.Repeat("X", len(r)-4) + string(r[len(r)-4:])
	}
	return strings.Join(parts, " | ")
}
