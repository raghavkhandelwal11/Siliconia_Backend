// Package offsite keeps encrypted copies of the database dumps and uploaded
// files in S3-compatible object storage away from the server (T8.1, T8.2,
// T8.4; assessment D1, D2, D4). On the prototype that is Oracle Object
// Storage's free 20 GB.
//
// Everything is sealed with the application's envelope key (crypto.Box, bound
// to the object's name), so the storage provider cannot read personal data,
// and a key rotation keeps old backups readable through
// ENCRYPTION_PREVIOUS_KEYS. Restoring therefore needs ENCRYPTION_MASTER_KEY
// from the escrow copy.
//
// Layout in the bucket:
//
//	db/daily/<name>.enc      nightly dumps, kept 30 days
//	db/frequent/<name>.enc   dumps every 15 minutes, kept 48 hours
//	files/<path>.enc         uploaded files (product images, KYC documents)
//	files.manifest.enc       hash of every file copied, so a sync uploads only changes
package offsite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
)

// Retention per kind of dump.
var Retention = map[string]time.Duration{
	"daily":    30 * 24 * time.Hour,
	"frequent": 48 * time.Hour,
}

// FileGrace is how long a copy of a file deleted on the server is kept.
const FileGrace = 30 * 24 * time.Hour

const manifestKey = "files.manifest.enc"

// ErrNotFound means the object does not exist.
var ErrNotFound = errors.New("offsite: not found")

// Info describes a stored object.
type Info struct {
	Key      string
	Size     int64
	Modified time.Time
}

// Bucket is the object storage the copies go to.
type Bucket interface {
	Put(ctx context.Context, key string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	List(ctx context.Context, prefix string) ([]Info, error)
	Delete(ctx context.Context, key string) error
}

// Store seals and opens copies in a bucket.
type Store struct {
	Bucket Bucket
	Box    *crypto.Box
	Now    func() time.Time
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func aad(key string) []byte { return []byte("offsite:" + key) }

func (s *Store) put(ctx context.Context, key string, plain []byte) error {
	sealed, err := s.Box.Seal(plain, aad(key))
	if err != nil {
		return err
	}
	return s.Bucket.Put(ctx, key, sealed)
}

// Get downloads and decrypts one object.
func (s *Store) Get(ctx context.Context, key string) ([]byte, error) {
	sealed, err := s.Bucket.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	plain, err := s.Box.Open(sealed, aad(key))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return plain, nil
}

func dumpPrefix(kind string) (string, error) {
	if _, ok := Retention[kind]; !ok {
		return "", fmt.Errorf("offsite: kind must be daily or frequent, not %q", kind)
	}
	return "db/" + kind + "/", nil
}

// PushDump stores one database dump under db/<kind>/<name>.enc.
func (s *Store) PushDump(ctx context.Context, kind, name string, dump []byte) (string, error) {
	prefix, err := dumpPrefix(kind)
	if err != nil {
		return "", err
	}
	if name == "" || strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("offsite: bad dump name %q", name)
	}
	if len(dump) == 0 {
		return "", errors.New("offsite: empty dump")
	}
	key := prefix + name + ".enc"
	return key, s.put(ctx, key, dump)
}

// Latest is the newest dump of a kind, or ErrNotFound.
func (s *Store) Latest(ctx context.Context, kind string) (Info, error) {
	prefix, err := dumpPrefix(kind)
	if err != nil {
		return Info{}, err
	}
	all, err := s.Bucket.List(ctx, prefix)
	if err != nil {
		return Info{}, err
	}
	if len(all) == 0 {
		return Info{}, ErrNotFound
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Modified.After(all[j].Modified) })
	return all[0], nil
}

// Prune deletes dumps older than their retention. It never deletes the
// newest dump of a kind, so a stopped backup job does not empty the bucket.
func (s *Store) Prune(ctx context.Context) (int, error) {
	n := 0
	for kind, keep := range Retention {
		prefix, _ := dumpPrefix(kind)
		all, err := s.Bucket.List(ctx, prefix)
		if err != nil {
			return n, err
		}
		sort.Slice(all, func(i, j int) bool { return all[i].Modified.After(all[j].Modified) })
		for i, o := range all {
			if i == 0 || s.now().Sub(o.Modified) <= keep {
				continue
			}
			if err := s.Bucket.Delete(ctx, o.Key); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// manifest records every copied file: its hash, and when it disappeared from
// the server (its copy is deleted FileGrace later).
type manifest struct {
	Files map[string]manifestEntry `json:"files"`
}

type manifestEntry struct {
	SHA256    string     `json:"sha256"`
	Size      int64      `json:"size"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

func (s *Store) loadManifest(ctx context.Context) (manifest, error) {
	m := manifest{Files: map[string]manifestEntry{}}
	raw, err := s.Get(ctx, manifestKey)
	if errors.Is(err, ErrNotFound) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("offsite: manifest: %w", err)
	}
	if m.Files == nil {
		m.Files = map[string]manifestEntry{}
	}
	return m, nil
}

// SyncResult counts what a file sync did.
type SyncResult struct{ Uploaded, Unchanged, MarkedDeleted, Removed int }

// SyncFiles copies new and changed files under dir to files/, marks files gone
// from dir, and removes copies of files gone for longer than FileGrace.
func (s *Store) SyncFiles(ctx context.Context, dir string) (SyncResult, error) {
	var res SyncResult
	m, err := s.loadManifest(ctx)
	if err != nil {
		return res, err
	}
	seen := map[string]bool{}
	save := func() error {
		raw, _ := json.Marshal(m)
		return s.put(ctx, manifestKey, raw)
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		seen[rel] = true
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		h := hex.EncodeToString(sum[:])
		if e, ok := m.Files[rel]; ok && e.SHA256 == h && e.DeletedAt == nil {
			res.Unchanged++
			return nil
		}
		if err := s.put(ctx, "files/"+rel+".enc", data); err != nil {
			return err
		}
		m.Files[rel] = manifestEntry{SHA256: h, Size: int64(len(data))}
		res.Uploaded++
		if res.Uploaded%200 == 0 { // keep progress if a long first sync stops
			return save()
		}
		return nil
	})
	if err != nil {
		_ = save()
		return res, err
	}
	now := s.now()
	for rel, e := range m.Files {
		switch {
		case seen[rel]:
		case e.DeletedAt == nil:
			t := now
			e.DeletedAt = &t
			m.Files[rel] = e
			res.MarkedDeleted++
		case now.Sub(*e.DeletedAt) > FileGrace:
			if err := s.Bucket.Delete(ctx, "files/"+rel+".enc"); err != nil && !errors.Is(err, ErrNotFound) {
				return res, err
			}
			delete(m.Files, rel)
			res.Removed++
		}
	}
	return res, save()
}

// RestoreFiles writes every file still on the server at the last sync into dir.
func (s *Store) RestoreFiles(ctx context.Context, dir string) (int, error) {
	m, err := s.loadManifest(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for rel, e := range m.Files {
		if e.DeletedAt != nil {
			continue
		}
		data, err := s.Get(ctx, "files/"+rel+".enc")
		if err != nil {
			return n, err
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != e.SHA256 {
			return n, fmt.Errorf("offsite: %s does not match its recorded hash", rel)
		}
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if !strings.HasPrefix(path, filepath.Clean(dir)+string(filepath.Separator)) {
			return n, fmt.Errorf("offsite: unsafe path %q", rel)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return n, err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// S3Config is the bucket's address and credentials.
type S3Config struct {
	Endpoint, Region, Bucket, AccessKey, SecretKey string
	UseSSL                                         bool
}

// Configured reports whether every required value is set.
func (c S3Config) Configured() bool {
	return c.Endpoint != "" && c.Bucket != "" && c.AccessKey != "" && c.SecretKey != ""
}

// S3 is a Bucket on any S3-compatible service (path-style addressing, which
// Oracle Object Storage's S3 endpoint needs).
type S3 struct {
	client *minio.Client
	bucket string
}

// NewS3 connects to an existing bucket.
func NewS3(c S3Config) (*S3, error) {
	client, err := minio.New(c.Endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(c.AccessKey, c.SecretKey, ""),
		Secure:       c.UseSSL,
		Region:       c.Region,
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("offsite: client: %w", err)
	}
	return &S3{client: client, bucket: c.Bucket}, nil
}

// Put implements Bucket.
func (b *S3) Put(ctx context.Context, key string, data []byte) error {
	_, err := b.client.PutObject(ctx, b.bucket, key, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return err
}

// Get implements Bucket.
func (b *S3) Get(ctx context.Context, key string) ([]byte, error) {
	obj, err := b.client.GetObject(ctx, b.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer obj.Close()
	data, err := io.ReadAll(obj)
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return data, nil
}

// List implements Bucket.
func (b *S3) List(ctx context.Context, prefix string) ([]Info, error) {
	var out []Info
	for o := range b.client.ListObjects(ctx, b.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if o.Err != nil {
			return nil, o.Err
		}
		out = append(out, Info{Key: o.Key, Size: o.Size, Modified: o.LastModified})
	}
	return out, nil
}

// Delete implements Bucket.
func (b *S3) Delete(ctx context.Context, key string) error {
	return b.client.RemoveObject(ctx, b.bucket, key, minio.RemoveObjectOptions{})
}

// Memory is a Bucket for tests.
type Memory struct {
	mu      sync.Mutex
	Now     func() time.Time
	objects map[string]memObject
}

type memObject struct {
	data     []byte
	modified time.Time
}

// NewMemory creates an empty in-memory bucket.
func NewMemory(now func() time.Time) *Memory {
	return &Memory{Now: now, objects: map[string]memObject{}}
}

// Put implements Bucket.
func (m *Memory) Put(_ context.Context, key string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = memObject{append([]byte(nil), data...), m.Now()}
	return nil
}

// Get implements Bucket.
func (m *Memory) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), o.data...), nil
}

// List implements Bucket.
func (m *Memory) List(_ context.Context, prefix string) ([]Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Info
	for k, o := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, Info{Key: k, Size: int64(len(o.data)), Modified: o.modified})
		}
	}
	return out, nil
}

// Delete implements Bucket.
func (m *Memory) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}
