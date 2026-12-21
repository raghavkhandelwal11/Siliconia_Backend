package privacy

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
)

// Handler serves the data-rights endpoints.
type Handler struct{ Svc *Service }

// Routes mounts the endpoints (inside the authenticated group).
func (h *Handler) Routes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAuth, auth.RequireAdminMFAWhenAdmin)
		r.Get("/me/export", h.export)
	})
}

func (h *Handler) export(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.ClaimsFrom(r.Context())
	if h.Svc.Limiter != nil {
		if res, err := h.Svc.Limiter.Allow(r.Context(), "data-export", c.Subject.String(), 5, time.Hour); err == nil && !res.Allowed {
			httpx.WriteError(w, r, httpx.ErrRateLimited.WithDetail("You can download your data 5 times an hour"))
			return
		}
	}
	out, err := h.Svc.Export(r.Context(), c.Subject)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="siliconics-my-data-%s.json"`, time.Now().UTC().Format("2006-01-02")))
	httpx.WriteJSON(w, http.StatusOK, out)
}
