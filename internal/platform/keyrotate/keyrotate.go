// Package keyrotate re-encrypts every envelope-encrypted column under the
// current master key (T8.3, assessment D3). Run it after putting a new key in
// ENCRYPTION_MASTER_KEY and the old one in ENCRYPTION_PREVIOUS_KEYS:
// `run.sh admin rotate-key`. It is safe to run again; values already under the
// current key are left alone.
package keyrotate

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
)

// Column is one encrypted column and how its values are bound to their row.
// A new encrypted column must be added here, or rotation will miss it.
type Column struct {
	Table, Key, Name string
	AAD              func(id uuid.UUID) []byte
}

// Columns lists every encrypted column (the aad must match the code that seals it).
var Columns = []Column{
	{"accounts", "id", "totp_secret_enc", func(id uuid.UUID) []byte { return id[:] }},
	{"seller_profiles", "account_id", "pan_enc", func(id uuid.UUID) []byte { return []byte(id.String() + ":pan") }},
	{"seller_profiles", "account_id", "bank_enc", func(id uuid.UUID) []byte { return []byte(id.String() + ":bank") }},
	{"creator_profiles", "account_id", "pan_enc", func(id uuid.UUID) []byte { return []byte("creator-pan:" + id.String()) }},
	{"creator_profiles", "account_id", "bank_enc", func(id uuid.UUID) []byte { return []byte("creator-bank:" + id.String()) }},
}

// Count is the state of one column.
type Count struct {
	Column  string
	Total   int // values present
	Old     int // not under the current key (before rotating)
	Rotated int // re-encrypted by this run
}

// Run re-encrypts (or with dryRun only counts) values not under box's current key.
func Run(ctx context.Context, pool *pgxpool.Pool, box *crypto.Box, dryRun bool) ([]Count, error) {
	out := make([]Count, 0, len(Columns))
	for _, c := range Columns {
		n := Count{Column: c.Table + "." + c.Name}
		rows, err := pool.Query(ctx, fmt.Sprintf(`SELECT %s, %s FROM %s WHERE %s IS NOT NULL`, c.Key, c.Name, c.Table, c.Name))
		if err != nil {
			return out, fmt.Errorf("keyrotate: read %s: %w", n.Column, err)
		}
		type row struct {
			id  uuid.UUID
			val []byte
		}
		var todo []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.val); err != nil {
				rows.Close()
				return out, err
			}
			n.Total++
			if box.NeedsRotation(r.val) {
				todo = append(todo, r)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
		n.Old = len(todo)
		for _, r := range todo {
			if dryRun {
				continue
			}
			plain, err := box.Open(r.val, c.AAD(r.id))
			if err != nil {
				return append(out, n), fmt.Errorf("keyrotate: %s row %s: %w", n.Column, r.id, err)
			}
			sealed, err := box.Seal(plain, c.AAD(r.id))
			if err != nil {
				return append(out, n), err
			}
			// Compare-and-swap: a value changed meanwhile is left for the next run.
			tag, err := pool.Exec(ctx, fmt.Sprintf(`UPDATE %s SET %s = $1 WHERE %s = $2 AND %s = $3`, c.Table, c.Name, c.Key, c.Name), sealed, r.id, r.val)
			if err != nil {
				return append(out, n), fmt.Errorf("keyrotate: write %s: %w", n.Column, err)
			}
			n.Rotated += int(tag.RowsAffected())
		}
		out = append(out, n)
	}
	return out, nil
}
