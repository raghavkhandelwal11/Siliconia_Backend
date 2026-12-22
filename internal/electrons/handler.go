package electrons

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/webapi"
)

// Handler serves balances and the ledger.
type Handler struct {
	Service *Service
}

// Routes need a session and CSRF.
func (h *Handler) Routes(r chi.Router) {
	r.With(auth.RequireAuth).Get("/electrons", h.balance)
	r.With(auth.RequireAuth).Get("/electrons/ledger", h.ledger)
}

func (h *Handler) balance(w http.ResponseWriter, r *http.Request) {
	b, err := h.Service.GetBalance(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, b, err)
}

func (h *Handler) ledger(w http.ResponseWriter, r *http.Request) {
	var before *time.Time
	if v := r.URL.Query().Get("before"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			httpx.WriteError(w, r, httpx.ErrValidation.WithDetail("before must be an RFC 3339 time"))
			return
		}
		before = &t
	}
	list, err := h.Service.History(r.Context(), webapi.Subject(r), before)
	webapi.Reply(w, r, http.StatusOK, map[string]any{"items": list}, err)
}
