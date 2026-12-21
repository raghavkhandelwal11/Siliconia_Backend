package privacy

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
)

// RecentSignIn is how fresh the session must be to delete the account.
const RecentSignIn = 15 * time.Minute

var (
	ErrReauth = httpx.NewError(http.StatusForbidden, "REAUTH_REQUIRED",
		"For your safety, sign in again (within the last 15 minutes) before deleting your account")
	ErrAdminDelete = httpx.NewError(http.StatusForbidden, "ROLE_NOT_ALLOWED",
		"Admin accounts are removed by the server operator, not from the account page")
	ErrConfirm = httpx.NewError(http.StatusBadRequest, "VALIDATION_FAILED", `Type DELETE to confirm`)
)

// SessionDenier stops revoked sessions' access tokens at once.
type SessionDenier interface {
	DenySessions(ctx context.Context, ids []uuid.UUID)
}

// blockers are what must finish before an account can go: money or parcels
// still on their way to or from someone.
var blockers = []struct{ sql, reason string }{
	{`SELECT count(*) FROM sub_orders so JOIN orders o ON o.id = so.order_id WHERE o.buyer_id = $1
	    AND so.status IN ('PENDING_PAYMENT','CONFIRMED','PACKED','SHIPPED','OUT_FOR_DELIVERY')`, "orders still on their way to you"},
	{`SELECT count(*) FROM return_requests WHERE buyer_id = $1
	    AND status IN ('REQUESTED','PICKUP_SCHEDULED','PICKED_UP','RECEIVED','REFUND_PENDING')`, "returns or refunds in progress"},
	{`SELECT count(*) FROM sub_orders WHERE seller_id = $1
	    AND status IN ('CONFIRMED','PACKED','SHIPPED','OUT_FOR_DELIVERY')`, "orders you still have to deliver"},
	{`SELECT count(*) FROM return_requests WHERE seller_id = $1
	    AND status IN ('REQUESTED','PICKUP_SCHEDULED','PICKED_UP','RECEIVED','REFUND_PENDING')`, "returns from your customers in progress"},
	{`SELECT count(*) FROM payouts WHERE seller_id = $1 AND status IN ('DRAFT','PROCESSING')`, "payouts still being paid to you"},
	{`SELECT count(*) FROM cashout_requests WHERE creator_id = $1 AND status IN ('REQUESTED','IN_BATCH')`, "cash-outs still being paid to you"},
}

// Blockers lists what stops the account from being deleted now.
func (s *Service) Blockers(ctx context.Context, accountID uuid.UUID) ([]string, error) {
	out := []string{} // [] in JSON, never null
	for _, b := range blockers {
		var n int
		if err := s.Pool.QueryRow(ctx, b.sql, accountID).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, b.reason)
		}
	}
	return out, nil
}

// Delete erases the person from the account and signs it out everywhere
// (T8.7). Orders, invoices, payments, the ledger and the seller's PAN and
// GSTIN stay, without the person's name or contact details, because tax and
// accounting law requires them to be kept; addresses typed on past orders
// stay on those orders for the same reason.
func (s *Service) Delete(ctx context.Context, accountID, sessionID uuid.UUID, confirm string) error {
	if strings.TrimSpace(confirm) != "DELETE" {
		return ErrConfirm
	}
	var role string
	var signedIn time.Time
	err := s.Pool.QueryRow(ctx, `SELECT a.role, s.created_at FROM accounts a JOIN sessions s ON s.account_id = a.id
	    WHERE a.id = $1 AND s.id = $2 AND s.revoked_at IS NULL AND a.status <> 'DELETED'`, accountID, sessionID).Scan(&role, &signedIn)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrReauth
	}
	if err != nil {
		return err
	}
	if role == "ADMIN" {
		return ErrAdminDelete
	}
	if s.now().Sub(signedIn) > RecentSignIn {
		return ErrReauth
	}
	if b, err := s.Blockers(ctx, accountID); err != nil {
		return err
	} else if len(b) > 0 {
		return httpx.NewError(http.StatusConflict, "ACCOUNT_HAS_OPEN_ITEMS",
			"Your account can be deleted once these are finished: "+strings.Join(b, "; "))
	}

	var sessions []uuid.UUID
	err = db.InTx(ctx, s.Pool, func(tx pgx.Tx) error {
		steps := []string{
			// Anonymise the account; the google_sub stand-in satisfies "phone or Google".
			`UPDATE accounts SET status = 'DELETED', name = 'Deleted user', email = NULL, phone_e164 = NULL,
			   phone_verified_at = NULL, google_sub = 'deleted:' || id::text, totp_secret_enc = NULL,
			   totp_setup_hash = NULL, approval_reason = NULL, version = version + 1 WHERE id = $1`,
			`DELETE FROM addresses WHERE account_id = $1`,
			`DELETE FROM cart_items WHERE cart_id IN (SELECT id FROM carts WHERE account_id = $1)`,
			`DELETE FROM carts WHERE account_id = $1`,
			`DELETE FROM wishlist_items WHERE account_id = $1`,
			`DELETE FROM notification_prefs WHERE account_id = $1`,
			`DELETE FROM notifications WHERE account_id = $1`,
			`DELETE FROM otp_challenges WHERE account_id = $1`,
			`DELETE FROM helpful_votes WHERE account_id = $1`,
			// Business records stay for tax; bank details go.
			`UPDATE seller_profiles SET bank_enc = NULL, bank_last4 = NULL, ifsc = NULL, account_holder = NULL WHERE account_id = $1`,
			`UPDATE creator_profiles SET bank_enc = NULL, bank_last4 = NULL, bio = NULL WHERE account_id = $1`,
			`DELETE FROM creator_socials WHERE account_id = $1`,
			`UPDATE promoter_profiles SET display_name = 'Deleted user' WHERE account_id = $1`,
			`UPDATE grievances SET contact = 'deleted' WHERE account_id = $1`,
		}
		for _, q := range steps {
			if _, err := tx.Exec(ctx, q, accountID); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `UPDATE sessions SET revoked_at = now() WHERE account_id = $1 AND revoked_at IS NULL RETURNING id`, accountID)
		if err != nil {
			return err
		}
		sessions, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		auditID, _ := uuid.NewV7()
		_, err = tx.Exec(ctx, `INSERT INTO audit_log (id, actor_id, action, target_type, target_id, before, after)
		    VALUES ($1, $2, 'account.deleted_by_owner', 'account', $3, '{}', '{"status":"DELETED"}')`, auditID, accountID, accountID.String())
		return err
	})
	if err != nil {
		return err
	}
	if s.Sessions != nil {
		s.Sessions.DenySessions(ctx, sessions)
	}
	return nil
}
