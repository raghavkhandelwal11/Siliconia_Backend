package search

import (
	"context"
	"regexp"
	"strings"
)

var wordPattern = regexp.MustCompile(`[\p{L}\p{N}]+`)

// didYouMean suggests a spelling for a search that found nothing: each word
// the catalogue does not know is replaced by the closest one it does. Empty
// when there is no close word.
func (s *Service) didYouMean(ctx context.Context, q string) (string, error) {
	q = strings.ToLower(q)
	words := wordPattern.FindAllString(q, 8)
	if len(words) == 0 {
		return "", nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT q.word, w.word FROM unnest($1::text[]) AS q(word)
		JOIN search_words w ON length(w.word) BETWEEN length(q.word) - 2 AND length(q.word) + 2 ORDER BY w.word`, words)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type match struct {
		word     string
		distance int
	}
	best := map[string]match{}
	for rows.Next() {
		var typed, known string
		if err := rows.Scan(&typed, &known); err != nil {
			return "", err
		}
		d := editDistance(typed, known)
		if d == 2 && []rune(typed)[0] != []rune(known)[0] {
			continue // people rarely miss the first letter: "samsng" is not "gaming"
		}
		if b, ok := best[typed]; !ok || d < b.distance {
			best[typed] = match{known, d}
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	changed := false
	fixed := wordPattern.ReplaceAllStringFunc(q, func(w string) string {
		b, ok := best[w]
		allowed := 1 // one slip in a short word, two in a longer one
		if len([]rune(w)) >= 5 {
			allowed = 2
		}
		if !ok || b.distance == 0 || b.distance > allowed || len([]rune(w)) < 3 {
			return w
		}
		changed = true
		return b.word
	})
	if !changed {
		return "", nil
	}
	return fixed, nil
}

// editDistance counts the letters to add, drop, change or swap with their
// neighbour to turn a into b.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
}
