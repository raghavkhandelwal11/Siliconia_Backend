// Package features holds the switches an admin can turn in Settings (T10.5):
// on for everyone, nobody, a share of signed-in accounts, or a list of them.
// They are config rows named "features.<key>", so every change has a history.
package features

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// The switches. Add the config row in a migration when adding one.
const (
	Recommendations      = "recommendations"       // "Picked for you" and "Bought together"
	CreatorApplications  = "creator_applications"  // new creators can apply
	PromoterApplications = "promoter_applications" // new promoters can apply
)

// All lists every switch.
var All = []string{Recommendations, CreatorApplications, PromoterApplications}

// Prefix of the config keys.
const Prefix = "features."

// ErrOff is returned when something is switched off for this account.
var ErrOff = httpx.NewError(http.StatusForbidden, "FEATURE_OFF", "This is not available right now")

// Rule says who has a feature.
type Rule struct {
	Mode     string      `json:"mode"` // on, off, percent or accounts
	Percent  int         `json:"percent,omitempty"`
	Accounts []uuid.UUID `json:"accounts,omitempty"`
}

// Parse reads and checks a rule.
func Parse(raw []byte) (Rule, error) {
	var r Rule
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Rule{}, errors.New("a switch is {\"mode\": \"on\", \"off\", \"percent\" or \"accounts\"}")
	}
	switch r.Mode {
	case "on", "off":
	case "percent":
		if r.Percent < 0 || r.Percent > 100 {
			return Rule{}, errors.New("percent is 0 to 100")
		}
	case "accounts":
		if len(r.Accounts) > 200 {
			return Rule{}, errors.New("at most 200 accounts")
		}
	default:
		return Rule{}, errors.New("mode is on, off, percent or accounts")
	}
	return r, nil
}

// On decides for one account. Guests (nil) have only what is on for everyone:
// their pages are shared copies. A share always holds the same accounts, and
// raising it only adds more.
func (r Rule) On(key string, account *uuid.UUID) bool {
	switch r.Mode {
	case "on":
		return true
	case "percent":
		if account == nil {
			return r.Percent >= 100
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(key + ":" + account.String()))
		return int(h.Sum32()%100) < r.Percent
	case "accounts":
		for _, a := range r.Accounts {
			if account != nil && a == *account {
				return true
			}
		}
	}
	return false
}

// Service answers whether a feature is on.
type Service struct {
	Q   *store.Queries
	TTL time.Duration // how long rules are kept; a change shows within this time

	mu    sync.Mutex
	rules map[string]Rule
	until time.Time
}

func (s *Service) load(ctx context.Context) (map[string]Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rules != nil && time.Now().Before(s.until) {
		return s.rules, nil
	}
	rows, err := s.Q.ListConfig(ctx)
	if err != nil {
		if s.rules != nil {
			return s.rules, nil // the last known answer beats none
		}
		return nil, err
	}
	rules := map[string]Rule{}
	for _, c := range rows {
		if key, ok := strings.CutPrefix(c.Key, Prefix); ok {
			if r, err := Parse(c.Value); err == nil {
				rules[key] = r
			}
		}
	}
	s.rules, s.until = rules, time.Now().Add(s.TTL)
	return rules, nil
}

// On reports whether the feature is on for the account (nil: a guest). A
// feature nobody has set is on.
func (s *Service) On(ctx context.Context, key string, account *uuid.UUID) bool {
	if s == nil {
		return true
	}
	rules, err := s.load(ctx)
	if err != nil {
		return true
	}
	r, ok := rules[key]
	return !ok || r.On(key, account)
}

// List serves GET /features: every switch as it applies to the caller.
func (s *Service) List(w http.ResponseWriter, r *http.Request) {
	var account *uuid.UUID
	if c, ok := auth.ClaimsFrom(r.Context()); ok {
		account = &c.Subject
	}
	out := make(map[string]bool, len(All))
	for _, k := range All {
		out[k] = s.On(r.Context(), k, account)
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"features": out})
}
