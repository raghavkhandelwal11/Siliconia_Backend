package electrons

import (
	"context"
	"encoding/json"
	"math"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Rules are the earning rules from settings (BRD 4; config table).
type Rules struct {
	NonMemberMinPaise, NonMemberBps, MemberMinPaise, MemberBps int64
}

// Earn returns Electrons (1 = ₹1) for a price, rounded up, or 0 below the minimum.
func (r Rules) Earn(pricePaise int64, member bool) int64 {
	min, bps := r.NonMemberMinPaise, r.NonMemberBps
	if member {
		min, bps = r.MemberMinPaise, r.MemberBps
	}
	if pricePaise < min || bps <= 0 {
		return 0
	}
	return int64(math.Ceil(float64(pricePaise) * float64(bps) / 10000 / 100))
}

// LoadRules loads the Electron earning rules from settings, with BRD defaults.
func LoadRules(ctx context.Context, q *store.Queries) Rules {
	r := Rules{NonMemberMinPaise: 250000, NonMemberBps: 50, MemberMinPaise: 80000, MemberBps: 200}
	for key, dst := range map[string]*int64{
		"electrons.nonmember.min_paise": &r.NonMemberMinPaise, "electrons.nonmember.rate_bps": &r.NonMemberBps,
		"electrons.member.min_paise": &r.MemberMinPaise, "electrons.member.rate_bps": &r.MemberBps,
	} {
		if c, err := q.GetConfig(ctx, key); err == nil {
			var n int64
			if json.Unmarshal(c.Value, &n) == nil {
				*dst = n
			}
		}
	}
	return r
}
