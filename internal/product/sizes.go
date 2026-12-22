package product

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/imaging"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/storage"
)

// One image at a time: resizing a large photo takes tens of megabytes and the
// server has one gigabyte.
var resizing = make(chan struct{}, 1)

// storeSizes makes and stores the smaller copies of an image (T9.4).
func storeSizes(ctx context.Context, st storage.Store, key string, data []byte) error {
	select {
	case resizing <- struct{}{}:
		defer func() { <-resizing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	sizes, err := imaging.Sizes(data)
	if err != nil {
		return err
	}
	for width, b := range sizes {
		if err := st.Put(ctx, imaging.SizeKey(key, width), "image/webp", b); err != nil {
			return err
		}
	}
	return nil
}

// BackfillSizes makes the missing smaller copies of every stored product and
// review photo: those uploaded before T9.4, or after a restore. Safe to run
// again. It returns how many images were resized and how many had failed.
func (s *Service) BackfillSizes(ctx context.Context) (done, failed int, err error) {
	rows, err := s.Pool.Query(ctx, `SELECT storage_key FROM uploads WHERE purpose IN ('PRODUCT_IMAGE', 'REVIEW_IMAGE') ORDER BY created_at DESC`)
	if err != nil {
		return 0, 0, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return 0, 0, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	for _, key := range keys {
		if ctx.Err() != nil {
			return done, failed, ctx.Err()
		}
		made, err := s.backfillOne(ctx, key)
		switch {
		case err != nil:
			failed++
			s.Log.Warn("resize", "key", key, "err", err)
		case made:
			done++
		}
	}
	return done, failed, nil
}

func (s *Service) backfillOne(ctx context.Context, key string) (bool, error) {
	missing := false
	for _, w := range imaging.Widths {
		o, err := s.Store.Get(ctx, imaging.SizeKey(key, w))
		if errors.Is(err, storage.ErrNotFound) {
			missing = true
			break
		}
		if err != nil {
			return false, err
		}
		_ = o.Body.Close()
	}
	if !missing {
		return false, nil
	}
	o, err := s.Store.Get(ctx, key)
	if err != nil {
		return false, fmt.Errorf("original: %w", err)
	}
	defer o.Body.Close()
	data, err := io.ReadAll(o.Body)
	if err != nil {
		return false, err
	}
	return true, storeSizes(ctx, s.Store, key, data)
}
