package search

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/catalogue"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Card is a product in a listing.
type Card struct {
	ID             uuid.UUID `json:"id"`
	Slug           string    `json:"slug"`
	Name           string    `json:"name"`
	Brand          string    `json:"brand"`
	CoverURL       string    `json:"coverUrl,omitempty"`
	PricePaise     int64     `json:"pricePaise"`
	MrpPaise       int64     `json:"mrpPaise"`
	DiscountPct    int       `json:"discountPct"`
	InStock        bool      `json:"inStock"`
	RatingAvg      float64   `json:"ratingAvg"`
	RatingCount    int32     `json:"ratingCount"`
	IsLocal        bool      `json:"isLocal"`
	VerifiedSeller bool      `json:"verifiedSeller"`
}

// Count is one facet value.
type Count struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
	Count int64  `json:"count"`
}

// SpecFacet is a category spec filter with its options or range.
type SpecFacet struct {
	Key     string              `json:"key"`
	Label   string              `json:"label"`
	Type    catalogue.FieldType `json:"type"`
	Unit    string              `json:"unit,omitempty"`
	Options []Count             `json:"options,omitempty"`
	Min     *float64            `json:"min,omitempty"`
	Max     *float64            `json:"max,omitempty"`
}

// Facets describe what the shopper can narrow by.
type Facets struct {
	Categories []Count     `json:"categories"`
	Brands     []Count     `json:"brands"`
	Price      *[2]int64   `json:"price,omitempty"`
	Specs      []SpecFacet `json:"specs"`
}

// CategoryInfo names the listed category.
type CategoryInfo struct {
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	Icon       string `json:"icon,omitempty"`
	ParentSlug string `json:"parentSlug,omitempty"`
	ParentName string `json:"parentName,omitempty"`
}

// Result is one page of a listing.
type Result struct {
	Items    []Card        `json:"items"`
	Total    int64         `json:"total"`
	Page     int           `json:"page"`
	PageSize int           `json:"pageSize"`
	Facets   Facets        `json:"facets"`
	Category *CategoryInfo `json:"category,omitempty"`
	Ignored  []string      `json:"ignoredFilters,omitempty"`
	// NextCursor opens the next page; empty on the last one.
	NextCursor string `json:"nextCursor,omitempty"`
	// DidYouMean is a corrected search text, when this one found nothing.
	DidYouMean string `json:"didYouMean,omitempty"`
}

// Service runs listing queries.
type Service struct {
	Pool  *pgxpool.Pool
	Q     *store.Queries
	Cache *Cache // optional
}

// fresh brings the read model (product_listings, T9.1) up to date with changes
// made since the last search. Usually there is nothing to do and this is one
// index lookup. If it fails, search still answers from the rows it has.
func (s *Service) fresh(ctx context.Context) {
	const (
		batch = 5000
		bulk  = 1000 // from here the table's statistics are out of date
	)
	changed := 0
	defer func() {
		if changed < bulk {
			return
		}
		if _, err := s.Pool.Exec(ctx, "SELECT tune_product_listings()"); err != nil {
			slog.WarnContext(ctx, "listing statistics", "err", err)
		}
	}()
	for range 20 {
		var taken int
		err := s.Pool.QueryRow(ctx, "SELECT CASE WHEN EXISTS (SELECT 1 FROM listing_dirty) THEN refresh_product_listings($1) ELSE 0 END", batch).Scan(&taken)
		if err != nil {
			slog.WarnContext(ctx, "listing refresh", "err", err)
			return
		}
		changed += taken
		if taken < batch {
			return
		}
	}
}

// Search returns one page: the first (or a numbered) page with facets, or the
// page after a cursor with products only.
func (s *Service) Search(ctx context.Context, p Params) (Result, error) {
	if s.Cache == nil {
		return s.search(ctx, p)
	}
	return s.Cache.do(ctx, p.key(), func(ctx context.Context) (Result, error) { return s.search(ctx, p) })
}

func (s *Service) search(ctx context.Context, p Params) (Result, error) {
	s.fresh(ctx)
	res := Result{Items: []Card{}, Page: p.Page, PageSize: p.PageSize, Facets: Facets{Categories: []Count{}, Brands: []Count{}, Specs: []SpecFacet{}}}
	var schema *catalogue.SpecSchema
	var categoryIDs []uuid.UUID
	if p.Category != "" {
		info, ids, sch, err := s.category(ctx, p.Category)
		if err != nil {
			return res, err
		}
		res.Category, categoryIDs, schema = info, ids, sch
	}
	if schema != nil {
		if err := p.checkSpecs(*schema); err != nil {
			return res, httpx.ErrValidation.WithDetail(err.Error())
		}
	} else {
		for k := range p.Specs {
			p.unknownSpecs = append(p.unknownSpecs, k)
		}
		for k := range p.SpecRanges {
			p.unknownSpecs = append(p.unknownSpecs, k)
		}
		p.Specs, p.SpecRanges = map[string][]string{}, map[string][2]*float64{}
	}
	slices.Sort(p.unknownSpecs)
	res.Ignored = p.unknownSpecs

	// base: category, text, price, rating, local, stock, verified (B).
	base := &builder{}
	if categoryIDs != nil {
		base.where("l.category_id = ANY(" + base.arg(categoryIDs) + ")")
	}
	var qArg string
	if p.Q != "" {
		qArg = base.arg(p.Q)
		like := base.arg("%" + escapeLike(p.Q) + "%")
		// Category names count too, so "power bank" or "tv" finds those products.
		match := "l.doc @@ websearch_to_tsquery('english', " + qArg + ") OR l.search_text ILIKE " + like
		if len([]rune(p.Q)) > 2 { // similarity needs three letters to mean anything
			match += " OR l.name % " + qArg
		}
		base.where("(" + match + ")")
	}
	if p.PriceMin > 0 {
		base.where("l.price_paise >= " + base.arg(p.PriceMin))
	}
	if p.PriceMax > 0 {
		base.where("l.price_paise <= " + base.arg(p.PriceMax))
	}
	if p.MinRating > 0 {
		base.where("l.rating_avg >= " + base.arg(p.MinRating))
	}
	if p.Local {
		base.where("l.is_local")
	}
	if p.InStock {
		base.where("l.available > 0")
	}
	if p.Verified {
		base.where("l.verified_tag")
	}

	// The brand and spec choices, as conditions: the page needs both; each
	// group of facets leaves out its own.
	brandOK, specsOK := "TRUE", "TRUE"
	if len(p.Brands) > 0 {
		lower := make([]string, len(p.Brands))
		for i, x := range p.Brands {
			lower[i] = strings.ToLower(x)
		}
		brandOK = "lower(l.brand) = ANY(" + base.arg(lower) + ")"
	}
	if len(p.Specs)+len(p.SpecRanges) > 0 {
		specsOK = specConditions(base, p, schema)
	}

	keys := sortKeys(p.Sort, qArg)
	var cur *cursor
	if p.Cursor != "" {
		var err error
		if cur, err = parseCursor(p.Cursor, p.Sort); err != nil {
			return res, httpx.ErrValidation.WithDetail(err.Error())
		}
		res.Page, res.Total = cur.Page, cur.Total
	}
	page := base.clone()
	page.where(brandOK)
	page.where(specsOK)
	last, more, err := s.page(ctx, &res, p, page, keys, cur)
	if err != nil {
		return res, err
	}
	if cur == nil {
		if err := s.facets(ctx, &res, base, brandOK, specsOK, schema); err != nil {
			return res, err
		}
	}
	if more {
		res.NextCursor = cursor{Sort: p.Sort, After: last, Page: res.Page + 1, Total: res.Total}.String()
	}
	if res.Total == 0 && p.Q != "" && cur == nil {
		if err := s.suggestSpelling(ctx, &res, p); err != nil {
			return res, err
		}
	}
	return res, nil
}

// suggestSpelling fills DidYouMean if the corrected text finds something.
func (s *Service) suggestSpelling(ctx context.Context, res *Result, p Params) error {
	fixed, err := s.didYouMean(ctx, p.Q)
	if err != nil || fixed == "" {
		return err
	}
	retry := Params{Q: fixed, Category: p.Category, Sort: "relevance", Page: 1, PageSize: 1}
	found, err := s.search(ctx, retry)
	if err == nil && found.Total > 0 {
		res.DidYouMean = fixed
	}
	return err
}

// specConditions is the category's own filters as one condition.
func specConditions(b *builder, p Params, schema *catalogue.SpecSchema) string {
	var conds []string
	for k, vals := range p.Specs {
		key := b.arg(k)
		switch fieldOf(schema, k).Type {
		case catalogue.TypeMulti:
			conds = append(conds, "(l.specs -> "+key+") ?| "+b.arg(vals))
		default: // enum, boolean (stored true/false → 'true'/'false')
			conds = append(conds, "(l.specs ->> "+key+") = ANY("+b.arg(vals)+")")
		}
	}
	for k, r := range p.SpecRanges {
		key := b.arg(k)
		num := "CASE WHEN jsonb_typeof(l.specs -> " + key + ") = 'number' THEN (l.specs ->> " + key + ")::numeric END"
		if r[0] != nil {
			conds = append(conds, num+" >= "+b.arg(*r[0]))
		}
		if r[1] != nil {
			conds = append(conds, num+" <= "+b.arg(*r[1]))
		}
	}
	if len(conds) == 0 {
		return "TRUE"
	}
	return "coalesce(" + strings.Join(conds, " AND ") + ", FALSE)"
}

// page reads one page of products into res. It returns the last product's
// sort values and whether more products follow.
func (s *Service) page(ctx context.Context, res *Result, p Params, b *builder, keys []sortKey, cur *cursor) ([]string, bool, error) {
	offset := (p.Page - 1) * p.PageSize
	if cur != nil {
		offset = 0
		if err := cur.after(b, keys); err != nil {
			return nil, false, httpx.ErrValidation.WithDetail(err.Error())
		}
	}
	position := make([]string, len(keys))
	for i, k := range keys {
		position[i] = "(" + k.expr + ")::text"
	}
	// One more than the page, to know whether another page follows.
	sql := "SELECT l.product_id, l.slug, l.name, l.brand, l.cover, l.price_paise, l.mrp_paise, l.available, " +
		"l.rating_avg, l.rating_count, l.is_local, l.verified_tag, ARRAY[" + strings.Join(position, ", ") + "] FROM product_listings l WHERE " + b.clause() +
		" ORDER BY " + orderBy(keys) + " LIMIT " + b.arg(p.PageSize+1) + " OFFSET " + b.arg(offset)
	rows, err := s.Pool.Query(ctx, sql, b.args...)
	if err != nil {
		return nil, false, cursorError(cur, err)
	}
	defer rows.Close()
	var last []string
	more := false
	for rows.Next() {
		if len(res.Items) == p.PageSize {
			more = true
			continue
		}
		var c Card
		if last, err = scanCard(rows, &c); err != nil {
			return nil, false, err
		}
		res.Items = append(res.Items, c)
	}
	return last, more, cursorError(cur, rows.Err())
}

// cursorError turns "bad value" errors from a hand-made cursor into a 400.
func cursorError(cur *cursor, err error) error {
	var pg *pgconn.PgError
	if cur != nil && errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22") {
		return httpx.ErrValidation.WithDetail(errCursor.Error())
	}
	return err
}

// scanCard reads the card columns and the position array.
func scanCard(rows pgx.Rows, c *Card) ([]string, error) {
	var cover string
	var available int32
	var position []string
	if err := rows.Scan(&c.ID, &c.Slug, &c.Name, &c.Brand, &cover, &c.PricePaise, &c.MrpPaise, &available,
		&c.RatingAvg, &c.RatingCount, &c.IsLocal, &c.VerifiedSeller, &position); err != nil {
		return nil, err
	}
	if cover != "" {
		c.CoverURL = "/api/v1/media/" + cover
	}
	c.InStock = available > 0
	if c.MrpPaise > c.PricePaise {
		c.DiscountPct = int((c.MrpPaise - c.PricePaise) * 100 / c.MrpPaise)
	}
	return position, nil
}

// facets counts everything the filter panel shows in one pass over the
// matching products (T9.2): the total, brands (ignoring the brand choice),
// the price range (ignoring both), categories, and spec values (ignoring the
// spec choices).
func (s *Service) facets(ctx context.Context, res *Result, base *builder, brandOK, specsOK string, schema *catalogue.SpecSchema) error {
	b := base.clone()
	specCol := ""
	var specKeys []string
	if schema != nil {
		for _, f := range schema.Fields {
			if f.Filter {
				specKeys = append(specKeys, f.Key)
			}
		}
	}
	if len(specKeys) > 0 {
		specCol = ", l.specs"
	}
	sql := "WITH m AS MATERIALIZED (SELECT l.brand, l.category_id, l.price_paise, " + brandOK + " AS b, " + specsOK + " AS s" + specCol +
		" FROM product_listings l WHERE " + b.clause() + ")" +
		" SELECT 'total', '', '', count(*) FILTER (WHERE b AND s), min(price_paise)::float8, max(price_paise)::float8 FROM m" +
		" UNION ALL (SELECT 'brand', brand, '', count(*), NULL, NULL FROM m WHERE s AND brand <> '' GROUP BY brand ORDER BY count(*) DESC, brand LIMIT 30)" +
		" UNION ALL (SELECT 'category', c.slug, c.name, x.n, NULL, NULL FROM (SELECT category_id, count(*) AS n FROM m WHERE b AND s GROUP BY 1) x" +
		" JOIN categories c ON c.id = x.category_id ORDER BY x.n DESC, c.name LIMIT 20)"
	if len(specKeys) > 0 {
		kv := "(SELECT e.key, e.value FROM m, jsonb_each(m.specs) e WHERE m.b AND e.key = ANY(" + b.arg(specKeys) + ")) kv"
		sql += " UNION ALL SELECT 'spec', key, value #>> '{}', count(*), NULL, NULL FROM " + kv + " WHERE jsonb_typeof(value) IN ('string', 'boolean') GROUP BY 2, 3" +
			" UNION ALL SELECT 'spec', kv.key, x, count(*), NULL, NULL FROM " + kv + ", jsonb_array_elements_text(CASE jsonb_typeof(kv.value) WHEN 'array' THEN kv.value ELSE '[]' END) x GROUP BY 2, 3" +
			" UNION ALL SELECT 'range', key, '', count(*), min((value #>> '{}')::float8), max((value #>> '{}')::float8) FROM " + kv + " WHERE jsonb_typeof(value) = 'number' GROUP BY 2"
	}
	rows, err := s.Pool.Query(ctx, sql, b.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := map[string]map[string]int64{}
	ranges := map[string][2]float64{}
	for rows.Next() {
		var kind, value, label string
		var n int64
		var lo, hi *float64
		if err := rows.Scan(&kind, &value, &label, &n, &lo, &hi); err != nil {
			return err
		}
		switch kind {
		case "total":
			res.Total = n
			if lo != nil && hi != nil {
				res.Facets.Price = &[2]int64{int64(*lo), int64(*hi)}
			}
		case "brand":
			res.Facets.Brands = append(res.Facets.Brands, Count{Value: value, Count: n})
		case "category":
			res.Facets.Categories = append(res.Facets.Categories, Count{Value: value, Label: label, Count: n})
		case "spec":
			if counts[value] == nil {
				counts[value] = map[string]int64{}
			}
			counts[value][label] = n
		case "range":
			if lo != nil && hi != nil {
				ranges[value] = [2]float64{*lo, *hi}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if schema != nil {
		res.Facets.Specs = specFacets(*schema, counts, ranges)
	}
	return nil
}

// specFacets lists the category's filters that have values, in schema order.
func specFacets(schema catalogue.SpecSchema, counts map[string]map[string]int64, ranges map[string][2]float64) []SpecFacet {
	out := []SpecFacet{}
	for _, f := range schema.Fields {
		if !f.Filter {
			continue
		}
		sf := SpecFacet{Key: f.Key, Label: f.Label, Type: f.Type, Unit: f.Unit}
		switch f.Type {
		case catalogue.TypeNumber:
			r, ok := ranges[f.Key]
			if !ok {
				continue
			}
			sf.Min, sf.Max = &r[0], &r[1]
		case catalogue.TypeBoolean:
			if n := counts[f.Key]["true"]; n > 0 {
				sf.Options = []Count{{Value: "true", Label: "Yes", Count: n}}
			}
		default:
			for _, o := range f.Options { // schema order, values that occur
				if n := counts[f.Key][o]; n > 0 {
					sf.Options = append(sf.Options, Count{Value: o, Count: n})
				}
			}
		}
		if sf.Options != nil || sf.Min != nil {
			out = append(out, sf)
		}
	}
	return out
}

// category resolves a slug to the IDs to list (a top-level category lists
// its sub-categories) and, for a sub-category, its spec schema.
func (s *Service) category(ctx context.Context, slug string) (*CategoryInfo, []uuid.UUID, *catalogue.SpecSchema, error) {
	c, err := s.Q.GetCategoryBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}
	info := &CategoryInfo{Slug: c.Slug, Name: c.Name, Icon: c.Icon}
	if c.ParentID != nil {
		parent, err := s.Q.GetCategory(ctx, *c.ParentID)
		if err != nil {
			return nil, nil, nil, err
		}
		if parent.Status != "ACTIVE" {
			return nil, nil, nil, httpx.ErrNotFound
		}
		info.ParentSlug, info.ParentName, info.Icon = parent.Slug, parent.Name, parent.Icon
		var schema catalogue.SpecSchema
		_ = json.Unmarshal(c.SpecSchema, &schema)
		return info, []uuid.UUID{c.ID}, &schema, nil
	}
	all, err := s.Q.ListActiveCategories(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	ids := []uuid.UUID{}
	for _, x := range all {
		if x.ParentID != nil && *x.ParentID == c.ID {
			ids = append(ids, x.ID)
		}
	}
	return info, ids, nil, nil
}

func fieldOf(schema *catalogue.SpecSchema, key string) catalogue.SpecField {
	if schema != nil {
		for _, f := range schema.Fields {
			if f.Key == key {
				return f
			}
		}
	}
	return catalogue.SpecField{}
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
