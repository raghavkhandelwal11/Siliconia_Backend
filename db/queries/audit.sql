-- The audit log, written by any module through platform/audit.

-- name: InsertAudit :exec
INSERT INTO audit_log (id, actor_id, acting_as_role, action, target_type, target_id, before, after, ip)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);
