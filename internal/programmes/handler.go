package programmes

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/features"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/whsig"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/payout"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/webapi"
)

// Handler serves creators, demos, creator reviews, reward pools, cash-out and promoters.
type Handler struct {
	Service  *Service
	Features *features.Service // nil: everything is on
}

// PublicRoutes need no session.
func (h *Handler) PublicRoutes(r chi.Router) {
	r.Get("/products/{id}/promoters", h.promoters)
	r.Post("/webhooks/payout", h.payoutWebhook)
}

// ViewerRoutes read the session when there is one (mounted with Authenticate only).
func (h *Handler) ViewerRoutes(r chi.Router) {
	r.Get("/products/{id}/creator-reviews", h.creatorReviews)
}

// Routes need a session and CSRF.
func (h *Handler) Routes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RoleBuyer))
		r.Post("/creator-reviews/{id}/vote", h.vote)
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RoleCreator))
		r.Get("/creator/application", h.getCreator)
		r.Put("/creator/application", h.saveCreator)
		r.Post("/creator/application/submit", h.submitCreator)
		r.Post("/creator/kyc", h.kyc)
		r.Post("/creator/demo-requests", h.requestDemo)
		r.Get("/creator/demo-requests", h.creatorDemos)
		r.Post("/creator/reviews", h.postCreatorReview)
		r.Patch("/creator/reviews/{id}", h.editCreatorReview)
		r.Get("/creator/reviews", h.myCreatorReviews)
		r.Get("/creator/earnings", h.earnings)
		r.Post("/creator/cashouts", h.cashout)
		r.Get("/creator/cashouts", h.cashouts)
		r.Delete("/creator/cashouts/{id}", h.cancelCashout)
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RolePromoter))
		r.Put("/promoter/application", h.savePromoter)
		r.Get("/promoter/dashboard", h.promoterDashboard)
		r.Post("/promoter/investments", h.addInvestment)
		r.Put("/promoter/products/{id}/promotion", h.promote(true))
		r.Delete("/promoter/products/{id}/promotion", h.promote(false))
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireRole(auth.RoleSeller))
		r.Get("/seller/demo-requests", h.sellerDemos)
		r.Post("/seller/demo-requests/{id}/decision", h.decideDemo)
		r.Get("/seller/promoters", h.sellerPromoters)
		r.Post("/seller/promoters/{id}/confirm", h.confirmPromoter)
		r.Put("/seller/products/{id}/promoter-reward", h.rewardRule)
	})
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin(true))
		r.Get("/admin/approvals/{role}", h.queue)
		r.Post("/admin/approvals/{role}/{id}/decision", h.decide)
		r.Put("/admin/reward-pools", h.setPool)
		r.Get("/admin/reward-pools", h.pools)
	})
}

// open answers 403 when a feature is switched off for the caller.
func (h *Handler) open(w http.ResponseWriter, r *http.Request, key string) bool {
	me := webapi.Subject(r)
	if h.Features.On(r.Context(), key, &me) {
		return true
	}
	httpx.WriteError(w, r, features.ErrOff)
	return false
}

func (h *Handler) getCreator(w http.ResponseWriter, r *http.Request) {
	a, err := h.Service.GetCreator(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, a, err)
}

func (h *Handler) saveCreator(w http.ResponseWriter, r *http.Request) {
	var in CreatorApplication
	if webapi.Decode(w, r, 32<<10, &in) {
		a, err := h.Service.SaveCreator(r.Context(), webapi.Subject(r), in)
		webapi.Reply(w, r, http.StatusOK, a, err)
	}
}

func (h *Handler) submitCreator(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AcceptTerms bool `json:"acceptTerms"`
	}
	if webapi.Decode(w, r, 32<<10, &in) && h.open(w, r, features.CreatorApplications) {
		a, err := h.Service.SubmitCreator(r.Context(), webapi.Subject(r), in.AcceptTerms)
		webapi.Reply(w, r, http.StatusOK, a, err)
	}
}

func (h *Handler) kyc(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PAN     string `json:"pan"`
		Account string `json:"account"`
		IFSC    string `json:"ifsc"`
	}
	if webapi.Decode(w, r, 32<<10, &in) {
		a, err := h.Service.VerifyKYC(r.Context(), webapi.Subject(r), in.PAN, in.Account, in.IFSC)
		webapi.Reply(w, r, http.StatusOK, a, err)
	}
}

func (h *Handler) requestDemo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProductID uuid.UUID `json:"productId"`
		Note      string    `json:"note"`
	}
	if webapi.Decode(w, r, 32<<10, &in) {
		d, err := h.Service.RequestDemo(r.Context(), webapi.Subject(r), in.ProductID, in.Note)
		webapi.Reply(w, r, http.StatusCreated, d, err)
	}
}

func (h *Handler) creatorDemos(w http.ResponseWriter, r *http.Request) {
	me := webapi.Subject(r)
	list, err := h.Service.Demos(r.Context(), &me, nil)
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) sellerDemos(w http.ResponseWriter, r *http.Request) {
	me := webapi.Subject(r)
	list, err := h.Service.Demos(r.Context(), nil, &me)
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) decideDemo(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.DecideDemo(r.Context(), webapi.Subject(r), id, in.Approve, in.Reason))
	}
}

func (h *Handler) postCreatorReview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProductID uuid.UUID `json:"productId"`
		CreatorReviewInput
	}
	if webapi.Decode(w, r, 32<<10, &in) {
		cr, err := h.Service.PostCreatorReview(r.Context(), webapi.Subject(r), in.ProductID, in.CreatorReviewInput)
		webapi.Reply(w, r, http.StatusCreated, cr, err)
	}
}

func (h *Handler) editCreatorReview(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in CreatorReviewInput
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		cr, err := h.Service.EditCreatorReview(r.Context(), webapi.Subject(r), id, in)
		webapi.Reply(w, r, http.StatusOK, cr, err)
	}
}

func (h *Handler) myCreatorReviews(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Q.MyCreatorReviews(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) creatorReviews(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	var viewer *uuid.UUID
	if c, ok := auth.ClaimsFrom(r.Context()); ok {
		viewer = &c.Subject
	}
	list, err := h.Service.CreatorReviews(r.Context(), id, viewer)
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) vote(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Value int32 `json:"value"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.Vote(r.Context(), webapi.Subject(r), id, in.Value))
	}
}

func (h *Handler) earnings(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Q.CreatorEarnings(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) cashout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Electrons int32 `json:"electrons"`
	}
	if webapi.Decode(w, r, 32<<10, &in) {
		c, err := h.Service.RequestCashout(r.Context(), webapi.Subject(r), in.Electrons)
		webapi.Reply(w, r, http.StatusCreated, c, err)
	}
}

func (h *Handler) cashouts(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Q.ListCashouts(r.Context(), webapi.Subject(r))
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) cancelCashout(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if ok {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.CancelCashout(r.Context(), webapi.Subject(r), id))
	}
}

func (h *Handler) payoutWebhook(w http.ResponseWriter, r *http.Request) {
	if err := h.Service.HandlePayoutWebhook(r); err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		status := http.StatusInternalServerError
		if errors.Is(err, whsig.ErrBadSignature) || errors.Is(err, payout.ErrMalformed) {
			status = http.StatusBadRequest
		}
		http.Error(w, `{"error":"`+http.StatusText(status)+`"}`, status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) queue(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Queue(r.Context(), roleParam(r))
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		if roleParam(r) == "" {
			httpx.WriteError(w, r, httpx.ErrNotFound)
			return
		}
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.Decide(r.Context(), id, in.Approve, in.Reason))
	}
}

func (h *Handler) setPool(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProductID uuid.UUID `json:"productId"`
		Period    string    `json:"period"`
		Size      int32     `json:"size"`
	}
	if webapi.Decode(w, r, 32<<10, &in) {
		p, err := h.Service.SetPool(r.Context(), in.ProductID, in.Period, in.Size)
		webapi.Reply(w, r, http.StatusOK, p, err)
	}
}

func (h *Handler) pools(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Q.ListPools(r.Context())
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) savePromoter(w http.ResponseWriter, r *http.Request) {
	var in PromoterProfile
	if webapi.Decode(w, r, 32<<10, &in) && h.open(w, r, features.PromoterApplications) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.SavePromoter(r.Context(), webapi.Subject(r), in))
	}
}

func (h *Handler) promoterDashboard(w http.ResponseWriter, r *http.Request) {
	me := webapi.Subject(r)
	ctx := r.Context()
	a, err := h.Service.Q.GetAccountApproval(ctx, me)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out := map[string]any{"approval": a.Approval, "reason": a.ApprovalReason}
	if p, err := h.Service.Q.GetPromoterProfile(ctx, me); err == nil {
		out["profile"] = p
	}
	inv, err := h.Service.Q.ListInvestments(ctx, storeInvParams(&me, nil))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	prods, err := h.Service.Q.PromotableProducts(ctx, me)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out["investments"], out["products"] = inv, prods
	webapi.Reply(w, r, http.StatusOK, out, nil)
}

func (h *Handler) addInvestment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SellerID uuid.UUID `json:"sellerId"`
		Proof    string    `json:"proof"`
	}
	if webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.AddInvestment(r.Context(), webapi.Subject(r), in.SellerID, in.Proof))
	}
}

func (h *Handler) promote(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := webapi.PathID(w, r)
		if ok {
			webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.SetPromotion(r.Context(), webapi.Subject(r), id, on))
		}
	}
}

func (h *Handler) promoters(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	if !ok {
		return
	}
	list, err := h.Service.Q.ProductPromoters(r.Context(), id)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.Public(w, time.Minute, 5*time.Minute)
	httpx.WriteJSON(w, http.StatusOK, webapi.Items(list))
}

func (h *Handler) sellerPromoters(w http.ResponseWriter, r *http.Request) {
	me := webapi.Subject(r)
	list, err := h.Service.Q.ListInvestments(r.Context(), storeInvParams(nil, &me))
	webapi.Reply(w, r, http.StatusOK, webapi.Items(list), err)
}

func (h *Handler) confirmPromoter(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.DecideInvestment(r.Context(), webapi.Subject(r), id, in.Confirm))
	}
}

func (h *Handler) rewardRule(w http.ResponseWriter, r *http.Request) {
	id, ok := webapi.PathID(w, r)
	var in struct {
		ElectronsPerUnit int32 `json:"electronsPerUnit"`
	}
	if ok && webapi.Decode(w, r, 32<<10, &in) {
		webapi.Reply(w, r, http.StatusNoContent, nil, h.Service.SetRewardRule(r.Context(), webapi.Subject(r), id, in.ElectronsPerUnit))
	}
}

func storeInvParams(promoter, seller *uuid.UUID) store.ListInvestmentsParams {
	return store.ListInvestmentsParams{PromoterID: promoter, SellerID: seller}
}

// roleParam maps /admin/approvals/creators|promoters to the account role.
func roleParam(r *http.Request) string {
	switch chi.URLParam(r, "role") {
	case "creators":
		return "CREATOR"
	case "promoters":
		return "PROMOTER"
	}
	return ""
}
