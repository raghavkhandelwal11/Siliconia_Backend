package offsite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
)

// Runs against a real S3 service when OFFSITE_TEST_ENDPOINT is set, e.g.
//
//	OFFSITE_TEST_ENDPOINT=127.0.0.1:18333 OFFSITE_TEST_ACCESS_KEY=... OFFSITE_TEST_SECRET_KEY=...
func TestAgainstRealS3(t *testing.T) {
	ep := os.Getenv("OFFSITE_TEST_ENDPOINT")
	if ep == "" {
		t.Skip("OFFSITE_TEST_ENDPOINT not set")
	}
	ctx := context.Background()
	cfg := S3Config{Endpoint: ep, Region: "us-east-1", Bucket: "offsite-test-" + time.Now().Format("150405"),
		AccessKey: os.Getenv("OFFSITE_TEST_ACCESS_KEY"), SecretKey: os.Getenv("OFFSITE_TEST_SECRET_KEY")}
	admin, err := minio.New(ep, &minio.Options{Creds: credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""), BucketLookup: minio.BucketLookupPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{Region: cfg.Region}); err != nil {
		t.Fatal(err)
	}
	b, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := crypto.NewBox(config.DevKey("encryption-master"))
	s := &Store{Bucket: b, Box: box}

	if _, err := s.Get(ctx, "db/daily/missing.enc"); err != ErrNotFound {
		t.Fatalf("missing object: %v", err)
	}
	if _, err := s.Latest(ctx, "daily"); err != ErrNotFound {
		t.Fatalf("empty bucket latest: %v", err)
	}
	dump := bytes.Repeat([]byte("row\n"), 100000)
	key, err := s.PushDump(ctx, "daily", "siliconics-20261221-2115.sql.gz", dump)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := s.Latest(ctx, "daily"); err != nil || l.Key != key {
		t.Fatalf("latest: %+v %v", l, err)
	}
	if got, err := s.Get(ctx, key); err != nil || !bytes.Equal(got, dump) {
		t.Fatalf("round trip: %v", err)
	}

	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "products/x"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "products/x/a.webp"), []byte("img"), 0o644)
	if r, err := s.SyncFiles(ctx, dir); err != nil || r.Uploaded != 1 {
		t.Fatalf("sync: %+v %v", r, err)
	}
	if r, err := s.SyncFiles(ctx, dir); err != nil || r.Unchanged != 1 {
		t.Fatalf("second sync: %+v %v", r, err)
	}
	out := t.TempDir()
	if n, err := s.RestoreFiles(ctx, out); err != nil || n != 1 {
		t.Fatalf("restore: %d %v", n, err)
	}
	if n, err := s.Prune(ctx); err != nil || n != 0 {
		t.Fatalf("prune: %d %v", n, err)
	}
}
