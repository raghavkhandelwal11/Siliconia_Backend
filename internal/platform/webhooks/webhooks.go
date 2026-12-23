// Package webhooks applies each provider event once, however often the
// provider sends it.
package webhooks

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Once runs apply the first time an event arrives and does nothing for a
// repeat. It runs in the caller's transaction, so if apply fails the event is
// not remembered and the provider's retry is applied.
func Once(ctx context.Context, q *store.Queries, provider, eventID string, payload []byte, apply func() error) error {
	_, err := q.RecordWebhook(ctx, store.RecordWebhookParams{Provider: provider, EventID: eventID, Payload: payload})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := apply(); err != nil {
		return err
	}
	return q.MarkWebhookProcessed(ctx, store.MarkWebhookProcessedParams{Provider: provider, EventID: eventID})
}

// Claim reports whether this is the first time an event of ours is handled;
// Release forgets it so that it can be tried again. For work that cannot run
// inside a transaction, such as sending an email.
func Claim(ctx context.Context, q *store.Queries, kind, eventID string) (bool, error) {
	n, err := q.ClaimAlert(ctx, store.ClaimAlertParams{Provider: kind, EventID: eventID})
	return n > 0, err
}

// Release undoes Claim.
func Release(ctx context.Context, q *store.Queries, kind, eventID string) error {
	return q.ReleaseAlert(ctx, store.ReleaseAlertParams{Provider: kind, EventID: eventID})
}
