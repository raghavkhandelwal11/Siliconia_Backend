package product

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/imaging"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/storage"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// UploadView is a stored image ready to attach to a product.
type UploadView struct {
	ID     uuid.UUID `json:"id"`
	URL    string    `json:"url"`
	Width  int32     `json:"width"`
	Height int32     `json:"height"`
}

// UploadImage validates, normalises and stores a product image (60 an hour).
func (s *Service) UploadImage(ctx context.Context, sellerID uuid.UUID, data []byte) (UploadView, error) {
	if err := s.requireSeller(ctx, s.Q, sellerID); err != nil {
		return UploadView{}, err
	}
	return s.storeImage(ctx, sellerID, "PRODUCT_IMAGE", "products", data, 60)
}

// UploadReviewImage stores a buyer's review photo (20 an hour).
func (s *Service) UploadReviewImage(ctx context.Context, buyer uuid.UUID, data []byte) (UploadView, error) {
	return s.storeImage(ctx, buyer, "REVIEW_IMAGE", "reviews", data, 20)
}

func (s *Service) storeImage(ctx context.Context, owner uuid.UUID, purpose, prefix string, data []byte, perHour int) (UploadView, error) {
	sellerID := owner
	if s.Limiter != nil {
		if r, err := s.Limiter.Allow(ctx, "image-upload", sellerID.String(), perHour, time.Hour); err == nil && !r.Allowed {
			return UploadView{}, httpx.ErrRateLimited.WithDetail("Too many uploads. Try again later")
		}
	}
	img, err := imaging.Process(data)
	if err != nil {
		if errors.Is(err, imaging.ErrTooBig) {
			return UploadView{}, httpx.NewError(http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", err.Error())
		}
		return UploadView{}, httpx.NewError(http.StatusUnprocessableEntity, "IMAGE_REJECTED", "This image cannot be used").WithDetail(capitalise(err.Error()))
	}
	id, _ := uuid.NewV7()
	now := time.Now().UTC()
	key := fmt.Sprintf("%s/%04d/%02d/%s.jpg", prefix, now.Year(), now.Month(), id)
	if err := s.Store.Put(ctx, key, "image/jpeg", img.Data); err != nil {
		s.Log.Error("image store", "err", err)
		return UploadView{}, httpx.ErrUnavailable.WithDetail("Image storage is not responding. Try again in a minute")
	}
	up, err := s.Q.InsertUpload(ctx, store.InsertUploadParams{
		ID: id, OwnerID: sellerID, Purpose: purpose, StorageKey: key, ContentType: "image/jpeg",
		Bytes: int32(len(img.Data)), Width: int32(img.Width), Height: int32(img.Height),
	})
	if err != nil {
		_ = s.Store.Delete(ctx, key)
		return UploadView{}, err
	}
	// Without its smaller copies a photo still shows, only larger, so a failure
	// here does not fail the upload; BackfillSizes makes them later.
	if !s.NoSizes {
		if err := storeSizes(ctx, s.Store, key, img.Data); err != nil {
			s.Log.Error("image sizes", "key", key, "err", err)
		}
	}
	return UploadView{ID: up.ID, URL: MediaURL(key), Width: up.Width, Height: up.Height}, nil
}

// ServeMedia streams a public product image. Keys are immutable, so browsers
// and the CDN may cache them for a year.
func (s *Service) ServeMedia(w http.ResponseWriter, r *http.Request, key string) {
	if !(strings.HasPrefix(key, "products/") || strings.HasPrefix(key, "reviews/")) || strings.Contains(key, "..") {
		httpx.WriteError(w, r, httpx.ErrNotFound)
		return
	}
	cache := "public, max-age=31536000, immutable"
	obj, err := s.Store.Get(r.Context(), key)
	if errors.Is(err, storage.ErrNotFound) {
		// A smaller copy that was not made yet: send the original, and only
		// for a short time, so the copy is used once it exists.
		if original, ok := imaging.OriginalKey(key); ok {
			cache = "public, max-age=300"
			obj, err = s.Store.Get(r.Context(), original)
		}
	}
	if errors.Is(err, storage.ErrNotFound) {
		httpx.WriteError(w, r, httpx.ErrNotFound)
		return
	}
	if err != nil {
		s.Log.Error("media read", "key", key, "err", err)
		httpx.WriteError(w, r, httpx.ErrUnavailable)
		return
	}
	defer obj.Body.Close()
	w.Header().Set("Content-Type", obj.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(obj.Size, 10))
	w.Header().Set("Cache-Control", cache)
	_, _ = io.Copy(w, obj.Body)
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
