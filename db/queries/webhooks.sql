-- Provider events, each applied once (platform/webhooks).

-- name: RecordWebhook :one
-- Returns a row only the first time an event arrives (dedupe).
INSERT INTO webhook_events (provider, event_id, payload) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING
RETURNING provider;

-- name: MarkWebhookProcessed :exec
UPDATE webhook_events SET processed_at = now() WHERE provider = $1 AND event_id = $2;

-- name: ClaimAlert :execrows
-- One alert email per event (same table as webhook de-duplication).
INSERT INTO webhook_events (provider, event_id, payload, processed_at) VALUES ($1, $2, '{}', now()) ON CONFLICT DO NOTHING;

-- name: ReleaseAlert :exec
DELETE FROM webhook_events WHERE provider = $1 AND event_id = $2;
