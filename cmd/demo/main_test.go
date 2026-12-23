package main

import (
	"slices"
	"testing"
)

// The loader skips products by name, and SKUs are unique per seller, so a
// repeated name or SKU would leave the demo store half loaded.
func TestDemoProductsAreDistinct(t *testing.T) {
	names, skus := map[string]bool{}, map[string]bool{}
	for _, d := range slices.Concat(products, more) {
		if names[d.name] {
			t.Errorf("name used twice: %s", d.name)
		}
		names[d.name] = true
		if len(d.variants) == 0 || d.desc == "" || len(d.specs) == 0 {
			t.Errorf("%s: needs a variant, a description and specs", d.name)
		}
		for _, v := range d.variants {
			if skus[v.sku] {
				t.Errorf("SKU used twice: %s", v.sku)
			}
			skus[v.sku] = true
			if v.price <= 0 || v.price > v.mrp {
				t.Errorf("%s: price %d must be positive and no more than the MRP %d", d.name, v.price, v.mrp)
			}
		}
	}
}
