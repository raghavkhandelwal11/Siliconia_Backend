// Package audit records who changed what, in the transaction of the change.
package audit

import (
	"context"
	"encoding/json"
	"net/netip"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Entry is one line of the audit log. Before and After are stored as JSON.
type Entry struct {
	Actor         uuid.UUID
	ActingAs      *string // the role used, when it matters
	Action        string
	TargetType    string
	TargetID      string
	Before, After any
	IP            *netip.Addr
}

// Record adds the entry.
func Record(ctx context.Context, q *store.Queries, e Entry) error {
	before, err := json.Marshal(e.Before)
	if err != nil {
		return err
	}
	after, err := json.Marshal(e.After)
	if err != nil {
		return err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	return q.InsertAudit(ctx, store.InsertAuditParams{ID: id, ActorID: &e.Actor, ActingAsRole: e.ActingAs, Action: e.Action, TargetType: e.TargetType,
		TargetID: e.TargetID, Before: before, After: after, Ip: e.IP})
}
