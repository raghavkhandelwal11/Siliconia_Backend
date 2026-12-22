-- name: PurgeOTP :execrows
DELETE FROM otp_challenges WHERE created_at < now() - interval '30 days';

-- name: PurgeWebhooks :execrows
DELETE FROM webhook_events WHERE received_at < now() - interval '90 days' AND processed_at IS NOT NULL;

-- name: PurgeNotifications :execrows
DELETE FROM notifications WHERE read_at IS NOT NULL AND created_at < now() - interval '180 days';

-- name: PurgeRuns :execrows
DELETE FROM synthetic_runs WHERE at < now() - interval '35 days';

-- name: PurgeSessions :execrows
DELETE FROM sessions WHERE (revoked_at IS NOT NULL OR expires_at < now()) AND created_at < now() - interval '30 days';

-- name: PurgeOutbox :execrows
DELETE FROM outbox WHERE published_at IS NOT NULL AND published_at < now() - interval '30 days';
