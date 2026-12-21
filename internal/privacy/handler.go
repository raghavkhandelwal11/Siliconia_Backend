package privacy

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
)

// Handler serves the data-rights endpoints.
type Handler struct {
	Svc *Service
	// SignOut clears the session cookies once the account is deleted.
	SignOut func(http.ResponseWriter)
}

// Routes mounts the endpoints (inside the authenticated group).
func (h *Handler) Routes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAuth, auth.RequireAdminMFAWhenAdmin)
		r.Get("/me/export", h.export)
		r.Get("/me/deletion", h.deletion)
		r.Post("/me/delete", h.deleteAccount)
		r.Get("/me/grievances", h.myGrievances)
		r.Post("/me/grievances", h.raiseGrievance)
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin(true))
		r.Get("/admin/grievances", h.adminGrievances)
		r.Post("/admin/grievances/{id}", h.answerGrievance)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		httpx.WriteError(w, r, httpx.ErrValidation.WithDetail("The request body is not valid JSON for this endpoint"))
		return false
	}
	return true
}

// deletion says whether the account can be deleted now, and if not, why.
func (h *Handler) deletion(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.ClaimsFrom(r.Context())
	blockers, err := h.Svc.Blockers(r.Context(), c.Subject)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var signedIn time.Time
	if err := h.Svc.Pool.QueryRow(r.Context(), `SELECT created_at FROM sessions WHERE id = $1`, c.SessionID).Scan(&signedIn); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"blockers":        blockers,
		"signInAgain":     time.Since(signedIn) > RecentSignIn,
		"allowed":         c.Role != auth.RoleAdmin,
		"retainedRecords": "Orders, invoices, payments and the ledger are kept without your name or contact details, as tax law requires. A seller's PAN and GSTIN stay on their invoices.",
	})
}

func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.ClaimsFrom(r.Context())
	var body struct {
		Confirm string `json:"confirm"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := h.Svc.Delete(r.Context(), c.Subject, c.SessionID, body.Confirm); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if h.SignOut != nil {
		h.SignOut(w)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) myGrievances(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.ClaimsFrom(r.Context())
	items, err := h.Svc.MyGrievances(r.Context(), c.Subject)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) raiseGrievance(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.ClaimsFrom(r.Context())
	var body struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	if !decode(w, r, &body) {
		return
	}
	g, err := h.Svc.RaiseGrievance(r.Context(), c.Subject, body.Subject, body.Body)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, g)
}

func (h *Handler) adminGrievances(w http.ResponseWriter, r *http.Request) {
	items, err := h.Svc.OpenGrievances(r.Context(), r.URL.Query().Get("all") == "true")
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) answerGrievance(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.ClaimsFrom(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteError(w, r, httpx.ErrNotFound)
		return
	}
	var body struct {
		Status     string `json:"status"`
		Resolution string `json:"resolution"`
	}
	if !decode(w, r, &body) {
		return
	}
	g, err := h.Svc.AnswerGrievance(r.Context(), c.Subject, id, body.Status, body.Resolution)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, g)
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
