package auth

// What other modules may ask about accounts.

import (
	"context"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Account returns an account.
func Account(ctx context.Context, q *store.Queries, id uuid.UUID) (store.Account, error) {
	return q.GetAccount(ctx, id)
}

// ByPhone returns the account a number (+91...) has in a role.
func ByPhone(ctx context.Context, q *store.Queries, e164 string, role store.AccountRole) (store.Account, error) {
	return q.GetAccountByPhoneRole(ctx, store.GetAccountByPhoneRoleParams{PhoneE164: &e164, Role: role})
}

// Admins returns the active admins.
func Admins(ctx context.Context, q *store.Queries) ([]uuid.UUID, error) { return q.AdminIDs(ctx) }

// MoveApproval changes whether an account may trade, only from one of the
// given states; it returns pgx.ErrNoRows from any other.
func MoveApproval(ctx context.Context, q *store.Queries, id uuid.UUID, to store.ApprovalStatus, reason *string, from ...string) (store.Account, error) {
	return q.SetApproval(ctx, store.SetApprovalParams{ID: id, Approval: to, ApprovalReason: reason, FromStates: from})
}

// SetApproval changes whether an account may trade; the caller has checked
// that the change is allowed.
func SetApproval(ctx context.Context, q *store.Queries, id uuid.UUID, to store.ApprovalStatus, reason *string) error {
	return q.SetAccountApproval(ctx, store.SetAccountApprovalParams{ID: id, Approval: to, ApprovalReason: reason})
}

// CreateApproved adds an account that needs no sign-up (the demo store).
func CreateApproved(ctx context.Context, q *store.Queries, a store.CreateAccountParams) (store.Account, error) {
	return q.CreateAccount(ctx, a)
}

// SetSuspended suspends or reactivates an account that is not an admin's, and
// signs a suspended one out everywhere. It returns pgx.ErrNoRows for others.
func SetSuspended(ctx context.Context, q *store.Queries, id uuid.UUID, suspend bool) error {
	status := "ACTIVE"
	if suspend {
		status = "SUSPENDED"
	}
	if _, err := q.SetAccountStatus(ctx, store.SetAccountStatusParams{ID: id, Status: status}); err != nil {
		return err
	}
	if !suspend {
		return nil
	}
	return q.RevokeAccountSessions(ctx, id)
}
