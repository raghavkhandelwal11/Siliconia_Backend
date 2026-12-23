package ids

import "testing"

// A version 7 ID starts with the time it was made; these must not.
func TestNewIsRandom(t *testing.T) {
	a, b := New(), New()
	if a == b || a.Version() != 4 || b.Version() != 4 {
		t.Fatalf("not random IDs: %s %s", a, b)
	}
}
