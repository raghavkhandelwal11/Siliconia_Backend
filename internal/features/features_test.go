package features

import (
	"testing"

	"github.com/google/uuid"
)

func TestRules(t *testing.T) {
	me, other := uuid.New(), uuid.New()
	for _, c := range []struct {
		raw              string
		me, other, guest bool
	}{
		{`{"mode":"on"}`, true, true, true},
		{`{"mode":"off"}`, false, false, false},
		{`{"mode":"accounts","accounts":["` + me.String() + `"]}`, true, false, false},
		{`{"mode":"accounts"}`, false, false, false},
		{`{"mode":"percent","percent":0}`, false, false, false},
		{`{"mode":"percent","percent":100}`, true, true, true},
	} {
		r, err := Parse([]byte(c.raw))
		if err != nil {
			t.Fatal(err)
		}
		if r.On("x", &me) != c.me || r.On("x", &other) != c.other || r.On("x", nil) != c.guest {
			t.Errorf("%s: %v %v %v", c.raw, r.On("x", &me), r.On("x", &other), r.On("x", nil))
		}
	}
	for _, bad := range []string{``, `true`, `{}`, `{"mode":"maybe"}`, `{"mode":"percent","percent":101}`, `{"mode":"on","extra":1}`, `{"mode":"accounts","accounts":["bob"]}`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestShareGrowsWithoutMovingAnyone(t *testing.T) {
	at20, at50 := 0, 0
	for range 5000 {
		id := uuid.New()
		a, b := Rule{Mode: "percent", Percent: 20}.On("x", &id), Rule{Mode: "percent", Percent: 50}.On("x", &id)
		if a && !b {
			t.Fatal("raising the share took the feature away from someone")
		}
		if a {
			at20++
		}
		if b {
			at50++
		}
	}
	if at20 < 850 || at20 > 1150 || at50 < 2300 || at50 > 2700 {
		t.Fatalf("shares are off: %d and %d of 5000", at20, at50)
	}
	if s := (*Service)(nil); !s.On(t.Context(), "x", nil) {
		t.Fatal("without the service everything is on")
	}
}
