package reviews

import (
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/features"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/product"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/webapi"
)

// Handler serves buyer reviews, feedback and discovery.
type Handler struct {
	Service  *Service
	Products *product.Service
	Features *features.Service // nil: everything is on
}

// PublicRoutes need no session.
func (h *Handler) PublicRoutes(r chi.Router) {
	r.Get("/products/{id}/reviews", h.listReviews)
	r.Get("/products/{id}/bought-together", h.boughtTogether)
	r.Get("/home/products-of-week", h.week)
}

// Routes need a session and CSRF.
func (h *Handler) Routes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RoleBuyer))
		r.Post("/uploads/review-images", h.uploadReviewImage)
		r.Post("/order-items/{id}/review", h.createReview)
		r.Get("/me/reviewed-items", h.reviewedItems)
		r.Post("/reviews/{id}/helpful", h.helpful)
		r.Post("/reviews/{id}/report", h.report)
		r.Post("/products/{id}/feedback", h.feedback)
		r.Get("/home/for-you", h.forYou)
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RoleSeller))
		r.Get("/seller/feedback", h.sellerFeedback)
		r.Post("/seller/feedback/{id}/reply", h.replyFeedback)
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin(true))
		r.Get("/admin/reviews/reported", h.reported)
		r.Post("/admin/reviews/{id}/moderate", h.moderate)
	})
}

func (h *Handler) uploadReviewImage(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 10<<20))
	if err != nil {
		httpx.WriteError(w, r, httpx.NewError(http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", "Images can be up to 10 MB"))
		return
	}
	up, err := h.Products.UploadReviewImage(r.Context(), webapi.Subject(r), data)
	webapi.Reply(w, r, http.StatusCreated, up, err)
}

func (h *Handler) createReview(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in Input
	if !ok || !webapi.Decode(w, r, 32<<10, &in) {
		return
	}
	rid, err := h.Service.Create(r.Context(), webapi.Subject(r), id, in)
	webapi.Reply(w, r, http.StatusCreated, map[string]any{"id": rid}, err)
}

func (h *Handler) reviewedItems(w http.ResponseWriter, r *http.Request) {
	ids, err := h.Service.Q.MyReviewItems(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, webapi.Items(ids), err)
}

func (h *Handler) listReviews(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	list, sum, err := h.Service.List(r.Context(), id, r.URL.Query().Get("sort"), int32(page))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.Public(w, 30*time.Second, 2*time.Minute)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list, "summary": sum})
}

func (h *Handler) helpful(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if ok {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.Helpful(r.Context(), webapi.Subject(r), id))
	}
}

func (h *Handler) report(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Reason string `json:"reason"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.Report(r.Context(), webapi.Subject(r), id, in.Reason))
	}
}

func (h *Handler) feedback(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Category string `json:"category"`
		Body     string `json:"body"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.Feedback(r.Context(), webapi.Subject(r), id, in.Category, in.Body))
	}
}

func (h *Handler) sellerFeedback(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Q.SellerFeedback(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) replyFeedback(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Reply string `json:"reply"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.Reply(r.Context(), webapi.Subject(r), id, in.Reply))
	}
}

func (h *Handler) reported(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Reported(r.Context())
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) moderate(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Publish bool `json:"publish"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.Moderate(r.Context(), id, in.Publish))
	}
}

func (h *Handler) week(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Week(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.Public(w, 5*time.Minute, 30*time.Minute)
	httpx.WriteJSON(w, http.StatusOK, webapi.Items(list))
}

func (h *Handler) boughtTogether(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	list := []Card{}
	if h.Features.On(r.Context(), features.Recommendations, nil) { // a shared copy: only when on for everyone
		var err error
		if list, err = h.Service.BoughtTogether(r.Context(), id); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	httpx.Public(w, 5*time.Minute, 30*time.Minute)
	httpx.WriteJSON(w, http.StatusOK, webapi.Items(list))
}

func (h *Handler) forYou(w http.ResponseWriter, r *http.Request) {
	me := webapi.Subject(r)
	if !h.Features.On(r.Context(), features.Recommendations, &me) {
		webapi.Reply(w, r, http.StatusOK, webapi.Items([]Card{}), nil)
		return
	}
	list, err := h.Service.ForYou(r.Context(), me)
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}
