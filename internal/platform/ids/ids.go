// Package ids makes identifiers: random IDs for records other people may see,
// and short, readable reference numbers for people to quote, e.g.
// RT-261126-K7Q2M. Uniqueness is enforced by the database.
package ids

import (
	"crypto/rand"
	"math/big"
	"time"

	"github.com/google/uuid"
)

// New returns a random ID (UUIDv4). Use it for accounts and for anything that
// belongs to a person, such as orders, returns and reviews: a UUIDv7 starts
// with the time it was made, so whoever sees the ID learns when that person
// signed up or ordered. Keep UUIDv7 for internal rows that are read in the
// order they were written (ledger, events, messages, audit).
func New() uuid.UUID { return uuid.New() }

// alphabet avoids look-alike characters (0/O, 1/I).
const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

var ist = time.FixedZone("IST", 19800)

// Readable returns prefix-yymmdd-XXXXX with the date in IST.
func Readable(prefix string, t time.Time) string {
	b := make([]byte, 5)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		b[i] = alphabet[n.Int64()]
	}
	return prefix + "-" + t.In(ist).Format("060102") + "-" + string(b)
}
