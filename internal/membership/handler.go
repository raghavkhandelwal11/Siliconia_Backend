package membership

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/webapi"
)

// Handler serves Electra Membership.
type Handler struct {
	Service *Service
}

// Routes need a session and CSRF.
func (h *Handler) Routes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RoleBuyer))
		r.Get("/membership", h.getMembership)
		r.Post("/membership/purchase", h.purchase)
		r.Patch("/membership", h.patchMembership)
	})
}

func (h *Handler) getMembership(w http.ResponseWriter, r *http.Request) {
	v, err := h.Service.Get(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, v, err)
}

func (h *Handler) purchase(w http.ResponseWriter, r *http.Request) {
	in := struct {
		Electrons int32 `json:"electrons"`
		AutoRenew *bool `json:"autoRenew"`
	}{}
	if !webapi.Decode(w, r, 8<<10, &in) {
		return
	}
	auto := in.AutoRenew == nil || *in.AutoRenew // on by default (LLD 8.8)
	co, err := h.Service.Purchase(r.Context(), webapi.Subject(r), in.Electrons, auto)
	webapi.Reply(w, r, http.StatusOK, co, err)
}

func (h *Handler) patchMembership(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AutoRenew bool `json:"autoRenew"`
	}
	if !webapi.Decode(w, r, 8<<10, &in) {
		return
	}
	v, err := h.Service.SetAutoRenew(r.Context(), webapi.Subject(r), in.AutoRenew)
	webapi.Reply(w, r, http.StatusOK, v, err)
}
