package offsite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newStore(t *testing.T) (*Store, *Memory, *clock) {
	t.Helper()
	c := &clock{time.Date(2026, 12, 21, 21, 15, 0, 0, time.UTC)}
	box, err := crypto.NewBox(config.DevKey("encryption-master"))
	if err != nil {
		t.Fatal(err)
	}
	b := NewMemory(c.now)
	return &Store{Bucket: b, Box: box, Now: c.now}, b, c
}

func TestDumpsAreEncryptedAndRoundTrip(t *testing.T) {
	s, b, _ := newStore(t)
	ctx := context.Background()
	dump := []byte("INSERT INTO accounts VALUES ('Asha', '+919812345678');")
	key, err := s.PushDump(ctx, "daily", "siliconics-20261221-2115.sql.gz", dump)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := b.Get(ctx, key)
	if bytes.Contains(raw, []byte("919812345678")) || bytes.Contains(raw, []byte("Asha")) {
		t.Fatal("personal data readable in the bucket")
	}
	got, err := s.Get(ctx, key)
	if err != nil || !bytes.Equal(got, dump) {
		t.Fatalf("round trip: %v", err)
	}
	// A copy cannot be renamed to pass for another dump.
	_ = b.Put(ctx, "db/daily/other.sql.gz.enc", raw)
	if _, err := s.Get(ctx, "db/daily/other.sql.gz.enc"); err == nil {
		t.Fatal("opened a copy under another name")
	}
	for _, bad := range []struct{ kind, name string }{{"weekly", "x"}, {"daily", "../x"}, {"daily", ""}} {
		if _, err := s.PushDump(ctx, bad.kind, bad.name, dump); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestPruneKeepsRetentionAndTheNewest(t *testing.T) {
	s, b, c := newStore(t)
	ctx := context.Background()
	start := c.t
	for i := 0; i < 40; i++ { // 40 nightly dumps
		c.t = start.Add(time.Duration(i) * 24 * time.Hour)
		if _, err := s.PushDump(ctx, "daily", c.t.Format("20060102"), []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4*72; i++ { // 72 hours of 15-minute dumps
		c.t = start.Add(39*24*time.Hour + time.Duration(i)*15*time.Minute)
		_, _ = s.PushDump(ctx, "frequent", c.t.Format("20060102-1504"), []byte("x"))
	}
	if _, err := s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	// Exactly the copies inside their retention remain.
	for kind, keep := range Retention {
		got, _ := b.List(ctx, "db/"+kind+"/")
		for _, o := range got {
			if c.t.Sub(o.Modified) > keep {
				t.Fatalf("%s copy %s is %s old, past %s", kind, o.Key, c.t.Sub(o.Modified), keep)
			}
		}
		want := map[string]int{"daily": 28, "frequent": 4*48 + 1}[kind] // day 42: nights 12-39; 48 h of 15-minute dumps
		if len(got) != want {
			t.Fatalf("%s kept %d, want %d", kind, len(got), want)
		}
	}

	// A stopped job never empties the bucket: the newest copy stays.
	c.t = c.t.Add(365 * 24 * time.Hour)
	_, _ = s.Prune(ctx)
	if l, _ := s.Latest(ctx, "daily"); l.Key == "" {
		t.Fatal("the newest daily dump was pruned")
	}
}

func TestFilesSyncIncrementallyAndRestore(t *testing.T) {
	s, b, c := newStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("products/2026/a.webp", "image a")
	write("kyc/seller-1/pan.pdf", "PAN ABCDE1234F")
	if r, err := s.SyncFiles(ctx, dir); err != nil || r.Uploaded != 2 {
		t.Fatalf("first sync: %+v %v", r, err)
	}
	raw, _ := b.Get(ctx, "files/kyc/seller-1/pan.pdf.enc")
	if bytes.Contains(raw, []byte("ABCDE1234F")) {
		t.Fatal("KYC document readable in the bucket")
	}
	if r, _ := s.SyncFiles(ctx, dir); r.Uploaded != 0 || r.Unchanged != 2 {
		t.Fatalf("second sync re-uploaded: %+v", r)
	}
	write("products/2026/a.webp", "image a, edited")
	_ = os.Remove(filepath.Join(dir, "kyc/seller-1/pan.pdf"))
	if r, _ := s.SyncFiles(ctx, dir); r.Uploaded != 1 || r.MarkedDeleted != 1 {
		t.Fatalf("change and delete: %+v", r)
	}
	if _, err := b.Get(ctx, "files/kyc/seller-1/pan.pdf.enc"); err != nil {
		t.Fatal("deleted file's copy removed before the grace period")
	}
	c.t = c.t.Add(FileGrace + time.Hour)
	if r, _ := s.SyncFiles(ctx, dir); r.Removed != 1 {
		t.Fatalf("after the grace period: %+v", r)
	}

	out := t.TempDir()
	if n, err := s.RestoreFiles(ctx, out); err != nil || n != 1 {
		t.Fatalf("restore: %d %v", n, err)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "products/2026/a.webp")); string(got) != "image a, edited" {
		t.Fatalf("restored %q", got)
	}
}
