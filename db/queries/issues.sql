-- name: CreateIssue :one
INSERT INTO issues (id, number, buyer_id, order_id, order_item_id, type, status) VALUES ($1, $2, $3, $4, $5, $6, 'OPEN')
RETURNING *;

-- name: AddIssueMessage :one
INSERT INTO issue_messages (id, issue_id, author_id, author_role, body) VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- name: GetIssue :one
SELECT i.*, o.number AS order_number FROM issues i JOIN orders o ON o.id = i.order_id WHERE i.id = $1;

-- name: GetIssueForUpdate :one
SELECT * FROM issues WHERE id = $1 FOR UPDATE;

-- name: ListIssueMessages :many
SELECT * FROM issue_messages WHERE issue_id = $1 ORDER BY created_at, id;

-- name: SetIssueStatus :one
UPDATE issues SET status = @to_status, updated_at = now(),
  first_response_at = CASE WHEN @support_reply::bool AND first_response_at IS NULL THEN now() ELSE first_response_at END,
  resolved_at = CASE WHEN @to_status = 'RESOLVED' THEN now() WHEN @to_status = 'IN_PROGRESS' THEN NULL ELSE resolved_at END,
  closed_at = CASE WHEN @to_status = 'CLOSED' THEN now() ELSE closed_at END
WHERE id = @id RETURNING *;

-- name: ListBuyerIssues :many
SELECT i.*, o.number AS order_number FROM issues i JOIN orders o ON o.id = i.order_id
WHERE i.buyer_id = $1 ORDER BY i.updated_at DESC LIMIT 100;

-- name: ListSupportIssues :many
SELECT i.*, o.number AS order_number FROM issues i JOIN orders o ON o.id = i.order_id
WHERE (sqlc.narg(status)::text IS NULL OR i.status = sqlc.narg(status)::text)
ORDER BY (i.status IN ('OPEN', 'IN_PROGRESS')) DESC, i.updated_at ASC LIMIT 200;

-- name: CloseResolvedIssues :execrows
UPDATE issues SET status = 'CLOSED', closed_at = now(), updated_at = now()
WHERE status = 'RESOLVED' AND resolved_at < now() - interval '7 days';
