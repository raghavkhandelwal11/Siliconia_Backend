-- name: AddRun :exec
INSERT INTO synthetic_runs (id, check_name, ok, latency_ms, error) VALUES ($1, $2, $3, $4, $5);

-- name: RecentRuns :many
SELECT ok FROM synthetic_runs WHERE check_name = $1 ORDER BY at DESC LIMIT 2;

-- name: OpenIncident :execrows
INSERT INTO incidents (id, check_name, last_error) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: ResolveIncident :execrows
UPDATE incidents SET resolved_at = now() WHERE check_name = $1 AND resolved_at IS NULL;

-- name: HealthSummary :many
SELECT c.check_name,
  (SELECT ok FROM synthetic_runs r WHERE r.check_name = c.check_name ORDER BY at DESC LIMIT 1) AS last_ok,
  (SELECT error FROM synthetic_runs r WHERE r.check_name = c.check_name ORDER BY at DESC LIMIT 1) AS last_error,
  (SELECT max(at) FROM synthetic_runs r WHERE r.check_name = c.check_name)::timestamptz AS last_at,
  (SELECT coalesce(avg(latency_ms), 0) FROM synthetic_runs r WHERE r.check_name = c.check_name AND at > now() - interval '24 hours')::int AS avg_latency_ms,
  (SELECT coalesce(100.0 * count(*) FILTER (WHERE ok) / nullif(count(*), 0), 100) FROM synthetic_runs r WHERE r.check_name = c.check_name AND at > now() - interval '30 days')::float8 AS uptime_30d
FROM (SELECT DISTINCT check_name FROM synthetic_runs) c ORDER BY c.check_name;

-- name: OpenIncidents :many
SELECT * FROM incidents WHERE resolved_at IS NULL OR resolved_at > now() - interval '7 days' ORDER BY opened_at DESC LIMIT 50;

-- name: AdminIDs :many
SELECT id FROM accounts WHERE role = 'ADMIN' AND status = 'ACTIVE';

-- name: LedgerMismatches :many
-- Accounts whose balance-moving ledger total differs from their available lots.
SELECT a.account_id, a.ledger::int AS ledger, coalesce(l.avail, 0)::int AS available FROM
  (SELECT account_id, sum(amount) AS ledger FROM ledger_entries
   WHERE type NOT IN ('EARN_PURCHASE', 'EARN_CREATOR_POOL', 'EARN_PROMOTER', 'REVERSAL') GROUP BY account_id) a
LEFT JOIN (SELECT account_id, sum(remaining) AS avail FROM electron_lots WHERE status IN ('AVAILABLE', 'EXHAUSTED') GROUP BY account_id) l
  ON l.account_id = a.account_id
WHERE a.ledger <> coalesce(l.avail, 0);

