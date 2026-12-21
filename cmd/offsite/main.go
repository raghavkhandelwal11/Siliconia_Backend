// Command offsite copies backups to the off-site bucket and back (T8.1, T8.2,
// T8.4). Run on the server through run.sh; backup.sh and restore-check.sh use it.
//
//	offsite status                      newest copies and their age
//	offsite push-dump <daily|frequent> <name>   store the dump read from stdin
//	offsite sync-files <dir>            copy new and changed uploaded files
//	offsite prune                       delete copies past their retention
//	offsite latest <daily|frequent>     print the newest dump's name
//	offsite get <name>                  write a decrypted copy to stdout
//	offsite restore-files <dir>         write every file back into dir
//
// Exit status 3 means the bucket is not set up (OFFSITE_S3_* in .env).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/offsite"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
)

const maxDump = 2 << 30 // 2 GiB

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cfg, err := config.Load()
	if err != nil {
		fail(err)
	}
	s3cfg := offsite.S3Config{Endpoint: cfg.OffsiteEndpoint, Region: cfg.OffsiteRegion, Bucket: cfg.OffsiteBucket,
		AccessKey: cfg.OffsiteAccessKey, SecretKey: cfg.OffsiteSecretKey, UseSSL: cfg.OffsiteUseSSL}
	if !s3cfg.Configured() {
		fmt.Fprintln(os.Stderr, "offsite: not set up: set OFFSITE_S3_ENDPOINT, _REGION, _BUCKET, _ACCESS_KEY and _SECRET_KEY in .env")
		os.Exit(3)
	}
	bucket, err := offsite.NewS3(s3cfg)
	if err != nil {
		fail(err)
	}
	box, err := crypto.NewBox(cfg.EncryptionMasterKey, cfg.EncryptionPreviousKeys...)
	if err != nil {
		fail(err)
	}
	s := &offsite.Store{Bucket: bucket, Box: box}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	switch arg(1) {
	case "status":
		for _, kind := range []string{"daily", "frequent"} {
			l, err := s.Latest(ctx, kind)
			if errors.Is(err, offsite.ErrNotFound) {
				fmt.Printf("%-9s none yet\n", kind)
				continue
			} else if err != nil {
				fail(err)
			}
			fmt.Printf("%-9s %s (%d bytes, %s old)\n", kind, l.Key, l.Size, time.Since(l.Modified).Round(time.Minute))
		}
	case "push-dump":
		data, err := io.ReadAll(io.LimitReader(os.Stdin, maxDump))
		if err != nil {
			fail(err)
		}
		key, err := s.PushDump(ctx, arg(2), arg(3), data)
		if err != nil {
			fail(err)
		}
		fmt.Printf("stored %s (%d bytes)\n", key, len(data))
	case "sync-files":
		r, err := s.SyncFiles(ctx, need(2))
		if err != nil {
			fail(err)
		}
		fmt.Printf("files: %d uploaded, %d unchanged, %d gone from the server, %d old copies removed\n", r.Uploaded, r.Unchanged, r.MarkedDeleted, r.Removed)
	case "prune":
		n, err := s.Prune(ctx)
		if err != nil {
			fail(err)
		}
		fmt.Printf("pruned %d old dumps\n", n)
	case "latest":
		l, err := s.Latest(ctx, need(2))
		if err != nil {
			fail(err)
		}
		fmt.Println(l.Key)
	case "get":
		data, err := s.Get(ctx, need(2))
		if err != nil {
			fail(err)
		}
		_, _ = os.Stdout.Write(data)
	case "restore-files":
		n, err := s.RestoreFiles(ctx, need(2))
		if err != nil {
			fail(err)
		}
		fmt.Printf("restored %d files\n", n)
	default:
		usage()
	}
}

func arg(i int) string {
	if len(os.Args) > i {
		return os.Args[i]
	}
	return ""
}

func need(i int) string {
	if v := arg(i); v != "" {
		return v
	}
	usage()
	return ""
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: offsite status | push-dump <daily|frequent> <name> | sync-files <dir> | prune | latest <daily|frequent> | get <name> | restore-files <dir>")
	os.Exit(2)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "offsite:", err)
	os.Exit(1)
}
