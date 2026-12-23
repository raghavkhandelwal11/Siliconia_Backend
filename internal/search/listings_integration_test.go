package search_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/search"
)

// Every kind of change that shows in a listing must reach the read model
// (T9.1): after each one, product_listings equals its source view exactly.
func TestListingsFollowEveryChange(t *testing.T) {
	f := setup(t)
	s := f.seller("9833333333")
	specs := map[string]any{"os": "Android", "ram_gb": 8.0, "storage_gb": 128.0, "display_in": 6.5, "battery_mah": 5000.0, "has_5g": true}
	a := f.add(s, item{"smartphones", "Nova One", "Nova", true, specs, 1000000, 10, true})
	b := f.add(s, item{"smartphones", "Nova Two", "Nova", false, specs, 2000000, 10, true})

	steps := []struct {
		name, sql string
		arg       any
		want      int64 // products listed afterwards
	}{
		{"nothing", `SELECT $1::uuid`, a, 2},
		{"price", `UPDATE variants SET price_paise = 900000 WHERE product_id = $1`, a, 2},
		{"cheaper variant", `INSERT INTO variants (id, product_id, sku, mrp_paise, price_paise, position) VALUES (gen_random_uuid(), $1, 'X2', 800000, 700000, 1)`, a, 2},
		{"new stock", `INSERT INTO inventory_lots (id, variant_id, owner_seller_id, kind, quantity) SELECT gen_random_uuid(), v.id, p.seller_id, 'SELLER', 5 FROM variants v JOIN products p ON p.id = v.product_id WHERE v.product_id = $1 AND v.sku = 'X2'`, a, 2},
		{"reserved and sold", `UPDATE inventory_lots SET reserved = 2, sold = 3 WHERE variant_id IN (SELECT id FROM variants WHERE product_id = $1)`, a, 2},
		{"variant removed", `DELETE FROM variants WHERE product_id = $1 AND sku = 'X2'`, a, 2},
		{"rating", `UPDATE products SET rating_avg = 4.5, rating_count = 12 WHERE id = $1`, a, 2},
		{"photo removed", `DELETE FROM product_images WHERE product_id = $1`, a, 2},
		{"paused", `UPDATE products SET status = 'PAUSED' WHERE id = $1`, a, 1},
		{"live again", `UPDATE products SET status = 'ACTIVE' WHERE id = $1`, a, 2},
		{"verified seller", `UPDATE seller_profiles SET verified_tag = NOT verified_tag WHERE account_id = $1`, s, 2},
		{"sub-category renamed", `UPDATE categories SET name = 'Handsets' WHERE slug = 'smartphones' AND $1::uuid IS NOT NULL`, a, 2},
		{"parent renamed", `UPDATE categories SET name = 'Pocket things' WHERE slug = 'mobiles-tablets' AND $1::uuid IS NOT NULL`, a, 2},
		{"seller suspended", `UPDATE accounts SET approval = 'SUSPENDED' WHERE id = $1`, s, 0},
		{"seller back", `UPDATE accounts SET approval = 'APPROVED' WHERE id = $1`, s, 2},
		{"product deleted", `DELETE FROM products WHERE id = $1`, b, 1},
	}
	for _, st := range steps {
		if _, err := f.pool.Exec(f.ctx, st.sql, st.arg); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if _, r := f.get(""); r.Total != st.want {
			t.Errorf("%s: %d listed, want %d", st.name, r.Total, st.want)
		}
		var wrong, waiting int
		if err := f.pool.QueryRow(f.ctx, `SELECT
			(SELECT count(*) FROM (SELECT to_jsonb(s) AS j FROM product_listing_source s) a FULL JOIN (SELECT to_jsonb(l) AS j FROM product_listings l) b ON a.j = b.j WHERE a.j IS NULL OR b.j IS NULL),
			(SELECT count(*) FROM listing_dirty)`).Scan(&wrong, &waiting); err != nil {
			t.Fatal(err)
		}
		if wrong != 0 || waiting != 0 {
			t.Errorf("%s: %d listing rows differ from the source, %d changes still waiting", st.name, wrong, waiting)
		}
	}
	if _, r := f.get("q=pocket"); names(r) != "Nova One" {
		t.Errorf("search by the new category name: %q", names(r))
	}
}

// The API's database role owns nothing; it must still be able to refresh.
func TestAppRoleRefreshesListings(t *testing.T) {
	f := setup(t)
	s := f.seller("9844444444")
	f.add(s, item{"laptops", "Aero 14", "Aero", false, map[string]any{"processor": "X1", "ram_gb": 16.0, "storage_gb": 512.0, "display_in": 14.0}, 6999900, 3, true})
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `SET LOCAL ROLE siliconia_app`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `UPDATE variants SET price_paise = price_paise - 100`); err != nil {
		t.Fatal(err)
	}
	var taken, price int64
	if err := tx.QueryRow(f.ctx, `SELECT refresh_product_listings()`).Scan(&taken); err != nil || taken == 0 {
		t.Fatalf("refresh as the app role: %d %v", taken, err)
	}
	var id uuid.UUID
	if err := tx.QueryRow(f.ctx, `SELECT product_id, price_paise FROM product_listings`).Scan(&id, &price); err != nil || price != 6999800 {
		t.Fatalf("price %d %v", price, err)
	}
}

// After a bulk load the first search refreshes the table's statistics itself
// (assessment v2, N1), and the app's role, which owns nothing, may do so.
func TestBulkLoadRefreshesStatistics(t *testing.T) {
	f := setup(t)
	s := f.seller("9866666666")
	f.add(s, item{"laptops", "Bulk 0", "Aero", false, map[string]any{"processor": "X1", "ram_gb": 16.0, "storage_gb": 512.0, "display_in": 14.0}, 6999900, 3, true})
	for _, q := range []string{
		`INSERT INTO products (id, seller_id, category_id, slug, name, brand, model, description, specs, status, published_at)
		 SELECT gen_random_uuid(), p.seller_id, p.category_id, 'bulk-' || i, 'Bulk ' || i, p.brand, p.model, p.description, p.specs, 'ACTIVE', now()
		 FROM products p, generate_series(1, 1200) i WHERE p.name = 'Bulk 0'`,
		`INSERT INTO variants (id, product_id, sku, mrp_paise, price_paise, position)
		 SELECT gen_random_uuid(), id, 'V-' || slug, 200000, 100000, 1 FROM products WHERE name <> 'Bulk 0'`,
	} {
		if _, err := f.pool.Exec(f.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, r := f.get("q=bulk"); r.Total != 1201 {
		t.Fatalf("total %d", r.Total)
	}
	var rows float64
	if err := f.pool.QueryRow(f.ctx, `SELECT reltuples FROM pg_class WHERE relname = 'product_listings'`).Scan(&rows); err != nil || rows != 1201 {
		t.Fatalf("statistics know %v rows, want 1201: %v", rows, err)
	}
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `SET LOCAL ROLE siliconia_app`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `SELECT tune_product_listings()`); err != nil {
		t.Fatalf("as the app role: %v", err)
	}
}

// Walking a listing by cursor shows every product once, in the same order as
// one long page, for every sort and with ties; bad cursors are refused.
func TestCursorPaging(t *testing.T) {
	f := setup(t)
	s := f.seller("9855555555")
	specs := map[string]any{"processor": "X1", "ram_gb": 16.0, "storage_gb": 512.0, "display_in": 14.0}
	for i, n := range []string{"Aero Red", "Aero Blue", "Aero Green", "Aero Gold", "Aero Grey", "Aero Pink", "Aero"} {
		f.add(s, item{"laptops", n, "Aero", false, specs, 5000000 + int64(i%3)*100, 3, true}) // three prices, so many ties
	}
	for _, sort := range search.Sorts {
		for _, base := range []string{"sort=" + sort, "q=aero&brand=Aero&sort=" + sort} {
			_, all := f.get(base + "&pageSize=48")
			var walked []string
			query, pages := base+"&pageSize=2", 0
			for query != "" {
				st, r := f.get(query)
				if pages++; st != 200 || pages > 5 || r.Total != 7 || r.Page != pages {
					t.Fatalf("%s page %d: %d %+v", base, pages, st, r)
				}
				if pages > 1 && len(r.Facets.Brands) != 0 {
					t.Fatalf("%s: facets counted again on page %d", base, pages)
				}
				walked, query = append(walked, names(r)), ""
				if r.NextCursor != "" {
					query = base + "&pageSize=2&cursor=" + r.NextCursor
				}
			}
			if got := strings.Join(walked, ","); got != names(all) || pages != 4 {
				t.Errorf("%s: walked %d pages %s, want %s", base, pages, got, names(all))
			}
		}
	}
	_, first := f.get("sort=newest&pageSize=2")
	forged := base64.RawURLEncoding.EncodeToString([]byte(`{"s":"newest","a":["'; DROP TABLE products","x"],"p":2,"t":7}`))
	for name, q := range map[string]string{"garbage": "cursor=%25%25", "another sort": "sort=price_asc&cursor=" + first.NextCursor, "forged": "sort=newest&cursor=" + forged} {
		if st, _ := f.get(q); st != 400 {
			t.Errorf("%s cursor: %d", name, st)
		}
	}
}

func TestDidYouMean(t *testing.T) {
	f := setup(t)
	s := f.seller("9866666666")
	f.add(s, item{"laptops", "Aero Thinbook 14", "Aero", false, map[string]any{"processor": "X1", "ram_gb": 16.0, "storage_gb": 512.0, "display_in": 14.0}, 6999900, 3, true})
	for q, want := range map[string]string{"lptop": "laptops", "Areo+thnibook": "aero thinbook", "laptop": "", "haptosp": "", "zzzzqqq": "", "aero": ""} {
		if _, r := f.get("q=" + q); r.DidYouMean != want {
			t.Errorf("%s: suggested %q, want %q (%d found)", q, r.DidYouMean, want, r.Total)
		}
	}
}
