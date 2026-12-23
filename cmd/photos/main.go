// Command photos swaps the demo store's product pictures for real photos and
// can put the earlier ones back. Photos arrive on stdin as a tar file, so they
// never have to live in this public repository:
//
//	tar -cf - photos.json *.jpg | photos apply > undo.json
//	photos undo < undo.json
//
// photos.json maps each product name to its pictures in display order.
// Earlier uploads are kept in storage, which is what makes undo possible.
package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/storage"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/product"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

const (
	demoPhone = "+919999900099" // the demo store made by cmd/demo
	maxFile   = 8 << 20
	maxFiles  = 200
)

type photo struct {
	File string `json:"file"`
	Alt  string `json:"alt"`
}

// list is one product's pictures: what apply prints and undo reads.
type list struct {
	ProductID uuid.UUID            `json:"productId"`
	Name      string               `json:"name"`
	Images    []product.ImageInput `json:"images"`
}

func main() {
	if len(os.Args) != 2 || (os.Args[1] != "apply" && os.Args[1] != "undo") {
		fmt.Fprintln(os.Stderr, "usage: photos apply < photos.tar > undo.json | photos undo < undo.json")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "photos:", err)
		os.Exit(1)
	}
}

func run(action string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	q := store.New(pool)
	media, err := storage.Open(ctx, storage.Options{Driver: cfg.StorageDriver, Dir: cfg.StorageDir, S3: storage.S3Config{
		Endpoint: cfg.StorageEndpoint, AccessKey: cfg.StorageAccessKey, SecretKey: cfg.StorageSecretKey,
		Bucket: cfg.StorageBucketMedia, Region: cfg.StorageRegion, UseSSL: cfg.StorageUseSSL,
	}})
	if err != nil {
		return err
	}
	acc, err := auth.ByPhone(ctx, q, demoPhone, store.AccountRoleSELLER)
	if err != nil {
		return fmt.Errorf("demo store: %w", err)
	}
	// Progress goes to stderr; stdout carries only the undo file.
	svc := &product.Service{Pool: pool, Q: q, Store: media, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	if action == "undo" {
		return undo(ctx, svc, acc.ID, os.Stdin)
	}
	return apply(ctx, svc, acc.ID, os.Stdin, os.Stdout)
}

// apply checks every product and stores every photo before changing any
// product, and writes the undo file first.
func apply(ctx context.Context, svc *product.Service, seller uuid.UUID, in io.Reader, out io.Writer) error {
	want, files, err := read(in)
	if err != nil {
		return err
	}
	before := make([]list, 0, len(want))
	for name := range want {
		l := list{Name: name, Images: []product.ImageInput{}}
		err := svc.Pool.QueryRow(ctx, `SELECT id FROM products WHERE seller_id = $1 AND name = $2`, seller, name).Scan(&l.ProductID)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no demo product called %q", name)
		} else if err != nil {
			return err
		}
		rows, err := svc.Pool.Query(ctx, `SELECT upload_id, alt FROM product_images WHERE product_id = $1 ORDER BY position`, l.ProductID)
		if err != nil {
			return err
		}
		if l.Images, err = pgx.AppendRows(l.Images, rows, func(r pgx.CollectableRow) (im product.ImageInput, err error) {
			err = r.Scan(&im.UploadID, &im.Alt)
			return im, err
		}); err != nil {
			return err
		}
		before = append(before, l)
	}
	after := make([]list, 0, len(before))
	for _, l := range before {
		n := list{ProductID: l.ProductID, Name: l.Name}
		for _, p := range want[l.Name] {
			up, err := svc.UploadImage(ctx, seller, files[p.File])
			if err != nil {
				return fmt.Errorf("%s: %w", p.File, err)
			}
			n.Images = append(n.Images, product.ImageInput{UploadID: up.ID, Alt: p.Alt})
		}
		after = append(after, n)
	}
	if err := json.NewEncoder(out).Encode(before); err != nil {
		return fmt.Errorf("undo file: %w", err)
	}
	return save(ctx, svc, seller, after)
}

func undo(ctx context.Context, svc *product.Service, seller uuid.UUID, in io.Reader) error {
	var before []list
	if err := json.NewDecoder(in).Decode(&before); err != nil {
		return fmt.Errorf("undo file: %w", err)
	}
	return save(ctx, svc, seller, before)
}

func save(ctx context.Context, svc *product.Service, seller uuid.UUID, ls []list) error {
	n := 0
	for _, l := range ls {
		if _, err := svc.SaveImages(ctx, seller, l.ProductID, l.Images); err != nil {
			return fmt.Errorf("%s: %w", l.Name, err)
		}
		n += len(l.Images)
	}
	fmt.Fprintf(os.Stderr, "%d products now show %d pictures\n", len(ls), n)
	return nil
}

// read unpacks the tar in memory and checks that the list and files agree.
func read(in io.Reader) (map[string][]photo, map[string][]byte, error) {
	files := map[string][]byte{}
	tr := tar.NewReader(in)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, nil, fmt.Errorf("tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxFile || len(files) >= maxFiles {
			return nil, nil, fmt.Errorf("%s: too large, or too many files", h.Name)
		}
		if files[h.Name], err = io.ReadAll(tr); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", h.Name, err)
		}
	}
	var want map[string][]photo
	if err := json.Unmarshal(files["photos.json"], &want); err != nil {
		return nil, nil, fmt.Errorf("photos.json: %w", err)
	}
	for name, ps := range want {
		if len(ps) == 0 || len(ps) > product.MaxImages {
			return nil, nil, fmt.Errorf("%s: list 1 to %d photos", name, product.MaxImages)
		}
		if i := slices.IndexFunc(ps, func(p photo) bool { return len(files[p.File]) == 0 }); i >= 0 {
			return nil, nil, fmt.Errorf("%s: %s is not in the tar file", name, ps[i].File)
		}
	}
	if len(want) == 0 {
		return nil, nil, errors.New("photos.json lists no products")
	}
	return want, files, nil
}
