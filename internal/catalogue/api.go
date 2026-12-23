package catalogue

// What other modules may ask about categories.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Place is a category with its parent (nil for a top-level one).
type Place struct {
	store.Category
	Parent *store.Category
}

// Schema returns the category's specification fields.
func (p Place) Schema() SpecSchema {
	var s SpecSchema
	_ = json.Unmarshal(p.SpecSchema, &s)
	return s
}

// Get returns a category and its parent.
func Get(ctx context.Context, q *store.Queries, id uuid.UUID) (Place, error) {
	c, err := q.GetCategory(ctx, id)
	if err != nil {
		return Place{}, err
	}
	return withParent(ctx, q, c)
}

// BySlug returns a category shoppers can open, or not found.
func BySlug(ctx context.Context, q *store.Queries, slug string) (Place, error) {
	c, err := q.GetCategoryBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return Place{}, httpx.ErrNotFound
	}
	if err != nil {
		return Place{}, err
	}
	p, err := withParent(ctx, q, c)
	if err == nil && p.Parent != nil && p.Parent.Status != "ACTIVE" {
		return Place{}, httpx.ErrNotFound
	}
	return p, err
}

func withParent(ctx context.Context, q *store.Queries, c store.Category) (Place, error) {
	p := Place{Category: c}
	if c.ParentID == nil {
		return p, nil
	}
	parent, err := q.GetCategory(ctx, *c.ParentID)
	if err != nil {
		return p, err
	}
	p.Parent = &parent
	return p, nil
}

// Within returns the IDs of the categories a listing covers: a top-level
// category stands for its active sub-categories.
func Within(ctx context.Context, q *store.Queries, p Place) ([]uuid.UUID, error) {
	if p.Parent != nil {
		return []uuid.UUID{p.ID}, nil
	}
	all, err := q.ListActiveCategories(ctx)
	if err != nil {
		return nil, err
	}
	ids := []uuid.UUID{}
	for _, c := range all {
		if c.ParentID != nil && *c.ParentID == p.ID {
			ids = append(ids, c.ID)
		}
	}
	return ids, nil
}

// SetRates changes a category's commission, GST and HSN code.
func SetRates(ctx context.Context, q *store.Queries, p store.UpdateCategoryRatesParams) (store.UpdateCategoryRatesRow, error) {
	return q.UpdateCategoryRates(ctx, p)
}
