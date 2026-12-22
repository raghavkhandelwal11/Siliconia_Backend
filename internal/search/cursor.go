package search

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// errCursor is shown when a cursor was changed, cut short or made for another sort.
var errCursor = errors.New("cursor is not valid for this listing; start again from the first page")

// sortKey is one column of a listing order. Every order ends with the product
// ID, so no two products tie and a position is exact.
type sortKey struct {
	expr string
	cast string // PostgreSQL type of expr
	desc bool
}

func sortKeys(sort, qArg string) []sortKey {
	id := sortKey{"l.product_id", "uuid", false}
	switch sort {
	case "price_asc":
		return []sortKey{{"l.price_paise", "bigint", false}, id}
	case "price_desc":
		return []sortKey{{"l.price_paise", "bigint", true}, id}
	case "newest":
		return []sortKey{{"l.created_at", "timestamptz", true}, id}
	case "rating":
		return []sortKey{{"l.rating_avg", "float8", true}, {"l.rating_count", "int", true}, id}
	case "popular":
		return []sortKey{{"l.sold", "int", true}, {"l.rating_count", "int", true}, id}
	}
	if qArg != "" {
		return []sortKey{{"(ts_rank(l.doc, websearch_to_tsquery('english', " + qArg + ")) + similarity(l.name, " + qArg + "))::float8", "float8", true}, id}
	}
	return []sortKey{{"l.sold", "int", true}, {"l.created_at", "timestamptz", true}, id} // relevance without text: popular, then new
}

func orderBy(keys []sortKey) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.expr
		if k.desc {
			out[i] += " DESC"
		}
	}
	return strings.Join(out, ", ")
}

// cursor is a position in a listing: the sort values of the last product
// shown. The next page starts right after it, so it costs the same however
// deep it is, and products added meanwhile cause no repeats or gaps.
type cursor struct {
	Sort  string   `json:"s"`
	After []string `json:"a"`
	Page  int      `json:"p"` // page this cursor opens
	Total int64    `json:"t"` // products in the listing, counted on the first page
}

func (c cursor) String() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func parseCursor(s, sort string) (*cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, errCursor
	}
	var c cursor
	if json.Unmarshal(b, &c) != nil || c.Sort != sort || len(c.After) == 0 || c.Page < 2 || c.Total < 0 {
		return nil, errCursor
	}
	return &c, nil
}

// after adds the condition "comes after the cursor" in the given order.
func (c *cursor) after(b *builder, keys []sortKey) error {
	if len(c.After) != len(keys) {
		return errCursor
	}
	var ors []string
	same := ""
	for i, k := range keys {
		v := b.arg(c.After[i]) + "::text::" + k.cast
		op := " > "
		if k.desc {
			op = " < "
		}
		ors = append(ors, "("+same+k.expr+op+v+")")
		same += k.expr + " = " + v + " AND "
	}
	b.where("(" + strings.Join(ors, " OR ") + ")")
	return nil
}
