package search_test

import (
	"context"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/search"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// TestSpeedAt20kProducts measures uncached listings on the catalogue from
// scripts/perf-catalogue.sql (make perf-search). The M9 target is 100 ms.
func TestSpeedAt20kProducts(t *testing.T) {
	dsn := os.Getenv("PERF_DATABASE_URL")
	if dsn == "" {
		t.Skip("PERF_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := &search.Service{Pool: pool, Q: store.New(pool)}
	for _, q := range []string{
		"", "sort=popular&inStock=true&pageSize=10", "sort=newest", "sort=price_asc&page=100", "category=smartphones", "category=mobiles-tablets&sort=rating",
		"category=smartphones&brand=nova&spec.ram_gb=6..40", "q=phone", "q=nova", "q=laptop&sort=price_asc", "q=nova+pro+1234", "q=no", "q=smartfone",
	} {
		v, _ := url.ParseQuery(q)
		var took []time.Duration
		var total int64
		for range 7 {
			p, err := search.ParseParams(v)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			r, err := svc.Search(ctx, p)
			if err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			took, total = append(took, time.Since(start)), r.Total
		}
		slices.Sort(took)
		t.Logf("%-52q median %6.1f ms  worst %6.1f ms  total %d", q, ms(took[3]), ms(took[6]), total)
		if took[3] > 100*time.Millisecond {
			t.Errorf("%q: median %v is over 100 ms", q, took[3])
		}
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
