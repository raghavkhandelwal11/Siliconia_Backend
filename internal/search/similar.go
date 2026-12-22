package search

import (
	"context"

	"github.com/google/uuid"
)

// Similar returns live products from the same sub-category, closest in price
// first (FR-PDP-08, FR-DIS-04). Recommendations from co-purchases come later.
func (s *Service) Similar(ctx context.Context, productID uuid.UUID, limit int) ([]Card, error) {
	s.fresh(ctx)
	sql := `WITH me AS (SELECT category_id, price_paise FROM product_listings WHERE product_id = $1)
		SELECT l.product_id, l.slug, l.name, l.brand, l.cover, l.price_paise, l.mrp_paise, l.available,
		       l.rating_avg, l.rating_count, l.is_local, l.verified_tag, '{}'::text[]
		FROM product_listings l, me
		WHERE l.category_id = me.category_id AND l.product_id <> $1
		ORDER BY abs(l.price_paise - me.price_paise), l.sold DESC, l.product_id
		LIMIT $2`
	rows, err := s.Pool.Query(ctx, sql, productID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Card{}
	for rows.Next() {
		var c Card
		if _, err := scanCard(rows, &c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
