package programmes

// What the worker asks of the programmes.

import (
	"context"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// MarkOverdue flags demo units whose review is late.
func MarkOverdue(ctx context.Context, q *store.Queries) error { return q.OverdueDemos(ctx) }
