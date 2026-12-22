package launch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/webapi"
)

// Handler serves launch deals.
type Handler struct {
	Service *Service
	Redis   *redis.Client
}

// PublicRoutes need no session.
func (h *Handler) PublicRoutes(r chi.Router) {
	r.Get("/launches", h.listLaunches(false))
	r.Get("/launches/{id}/stream", h.stream)
}

// ViewerRoutes read the session when there is one (mounted with Authenticate only).
func (h *Handler) ViewerRoutes(r chi.Router) {
	r.Get("/launches/{id}", h.getLaunch)
}

// Routes need a session and CSRF.
func (h *Handler) Routes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RoleBuyer))
		r.Post("/launches/{id}/reserve", h.reserve)
		r.Post("/launches/{id}/queue", h.joinQueue)
		r.Get("/launches/{id}/queue", h.queueStatus)
		r.Delete("/launch-claims/{id}", h.releaseClaim)
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin(true))
		r.Get("/admin/launches", h.listLaunches(true))
		r.Post("/admin/launches/preview", h.preview)
		r.Post("/admin/launches", h.createLaunch)
		r.Post("/admin/launches/{id}/schedule", h.schedule)
		r.Post("/admin/launches/{id}/cancel", h.cancelLaunch)
	})
}

func (h *Handler) listLaunches(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := h.Service.List(r.Context(), r.URL.Query().Get("status"), admin)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		if !admin {
			w.Header().Set("Cache-Control", "public, max-age=5")
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list})
	}
}

func (h *Handler) getLaunch(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	var viewer *uuid.UUID
	if c, ok := auth.ClaimsFrom(r.Context()); ok {
		viewer = &c.Subject
	}
	v, err := h.Service.Get(r.Context(), id, viewer)
	webapi.Reply(w, r, http.StatusOK, v, err)
}

// stream pushes {status, dealRemaining, held, normalAvailable} whenever it
// changes, plus a heartbeat (LLD 7.5).
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.Service.Get(r.Context(), id, nil)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	sub := h.Redis.Subscribe(r.Context(), "launch:"+id.String()+":updates")
	defer sub.Close()
	if _, err := sub.Receive(r.Context()); err != nil {
		httpx.WriteError(w, r, httpx.ErrUnavailable)
		return
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	first, _ := json.Marshal(Live{Status: v.Status, DealRemaining: v.DealRemaining, Held: v.Held, NormalAvailable: v.NormalAvailable})
	fmt.Fprintf(w, "retry: 3000\nevent: live\ndata: %s\n\n", first)
	_ = rc.Flush()
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	done := time.After(15 * time.Minute)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			return
		case <-beat.C:
			fmt.Fprint(w, ": keep-alive\n\n")
		case m, ok := <-sub.Channel():
			if !ok {
				return
			}
			fmt.Fprintf(w, "event: live\ndata: %s\n\n", m.Payload)
		}
		if rc.Flush() != nil {
			return
		}
	}
}

func (h *Handler) reserve(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Qty            int32  `json:"qty"`
		AdmissionToken string `json:"admissionToken"`
	}
	if !webapi.Decode(w, r, 8<<10, &in) {
		return
	}
	c, err := h.Service.Reserve(r.Context(), webapi.Subject(r), id, in.Qty, in.AdmissionToken)
	webapi.Reply(w, r, http.StatusCreated, c, err)
}

func (h *Handler) joinQueue(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	st, err := h.Service.Join(r.Context(), webapi.Subject(r), id)
	webapi.Reply(w, r, http.StatusOK, st, err)
}

func (h *Handler) queueStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	st, err := h.Service.QueueStatus(r.Context(), webapi.Subject(r), id)
	webapi.Reply(w, r, http.StatusOK, st, err)
}

func (h *Handler) releaseClaim(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	if err := h.Service.Release(r.Context(), webapi.Subject(r), id); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) preview(w http.ResponseWriter, r *http.Request) {
	var d Draft
	if !webapi.Decode(w, r, 8<<10, &d) {
		return
	}
	p, err := h.Service.Calculate(r.Context(), d)
	webapi.Reply(w, r, http.StatusOK, p, err)
}

func (h *Handler) createLaunch(w http.ResponseWriter, r *http.Request) {
	var d Draft
	if !webapi.Decode(w, r, 8<<10, &d) {
		return
	}
	l, err := h.Service.Create(r.Context(), webapi.Subject(r), d)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	webapi.Reply(w, r, http.StatusCreated, map[string]any{"id": l.ID, "dealUnits": l.DealUnits, "dealPricePaise": l.DealPricePaise, "status": l.Status}, nil)
}

func (h *Handler) schedule(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	if err := h.Service.Schedule(r.Context(), id); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) cancelLaunch(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	if err := h.Service.Cancel(r.Context(), id); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
