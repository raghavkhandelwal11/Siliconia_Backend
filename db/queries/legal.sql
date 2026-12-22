-- name: LatestLegal :many
SELECT DISTINCT ON (kind) * FROM legal_docs ORDER BY kind, version DESC;

-- name: LatestLegalOf :one
SELECT * FROM legal_docs WHERE kind = $1 ORDER BY version DESC LIMIT 1;

-- name: PublishLegal :one
INSERT INTO legal_docs (id, kind, version, title, body_md, published_by)
VALUES ($1, $2, (SELECT coalesce(max(version), 0) + 1 FROM legal_docs WHERE kind = $2), $3, $4, $5) RETURNING *;

-- name: AcceptLegal :exec
INSERT INTO legal_acceptances (account_id, doc_id, ip) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: PendingLegal :many
-- Latest TERMS and PRIVACY versions the account has not accepted.
SELECT d.* FROM (SELECT DISTINCT ON (kind) * FROM legal_docs WHERE kind IN ('TERMS', 'PRIVACY') ORDER BY kind, version DESC) d
WHERE NOT EXISTS (SELECT 1 FROM legal_acceptances a WHERE a.account_id = $1 AND a.doc_id = d.id);
