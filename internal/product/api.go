package product

// What product pages may ask: published products only.

import (
	"context"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Published returns a product shoppers can open, by its address.
func Published(ctx context.Context, q *store.Queries, slug string) (store.GetPublicProductRow, error) {
	return q.GetPublicProduct(ctx, slug)
}

// PublishedByID returns a product shoppers can open.
func PublishedByID(ctx context.Context, q *store.Queries, id uuid.UUID) (store.GetPublicProductByIDRow, error) {
	return q.GetPublicProductByID(ctx, id)
}

// VariantsOf returns a product's variants with prices and stock.
func VariantsOf(ctx context.Context, q *store.Queries, id uuid.UUID) ([]store.ListVariantsRow, error) {
	return q.ListVariants(ctx, id)
}

// ImagesOf returns a product's photos in order.
func ImagesOf(ctx context.Context, q *store.Queries, id uuid.UUID) ([]store.ListProductImagesRow, error) {
	return q.ListProductImages(ctx, id)
}

// RefreshRating recalculates a product's rating after its reviews changed.
func RefreshRating(ctx context.Context, q *store.Queries, id uuid.UUID) error {
	return q.RefreshProductRating(ctx, id)
}
