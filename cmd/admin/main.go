// Command admin manages admin accounts from the server (FR-ROLE-06). Admins
// cannot sign up on the website; at most 3 may be active.
//
//	admin create --phone 9876543210 --name "Asha Admin"
//	admin setup-code --phone 9876543210
//
// Both print a one-time setup code (valid 48 hours). The admin enters it on
// the website once, when adding the authenticator app; an SMS code alone is
// not enough (assessment L4). setup-code also removes the admin's current
// authenticator, which is how an admin who lost their phone is recovered.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/auth"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/keyrotate"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/logx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/storage"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/product"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

const usage = `usage:
  admin create --phone <10-digit mobile> --name <name>
  admin setup-code --phone <10-digit mobile>
  admin key-fingerprint             fingerprint of ENCRYPTION_MASTER_KEY, to check the escrow copy
  admin rotate-key [--dry-run]      re-encrypt all values under ENCRYPTION_MASTER_KEY
  admin resize-images               make the missing smaller copies of product and review photos`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "create", "setup-code":
	case "key-fingerprint", "rotate-key":
		keys(os.Args[1], os.Args[2:])
		return
	case "resize-images":
		resizeImages()
		return
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	phone := fs.String("phone", "", "10-digit Indian mobile number")
	name := fs.String("name", "", "display name (create only)")
	_ = fs.Parse(os.Args[2:])
	if *phone == "" || (cmd == "create" && *name == "") {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}

	cfg, err := config.Load()
	if err != nil {
		fail(err)
	}
	pepper, err := auth.DecodeKey(cfg.OTPPepper)
	if err != nil {
		fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		fail(err)
	}
	defer pool.Close()
	q := store.New(pool)
	svc := &auth.Service{Pool: pool, Q: q, Pepper: pepper}

	var acc store.Account
	if cmd == "create" {
		if acc, err = svc.CreateAdmin(ctx, *phone, *name); err != nil {
			fail(err)
		}
		fmt.Printf("admin created: %s (%s)\n", acc.ID, auth.MaskPhone(*acc.PhoneE164))
	} else {
		e164, ok := auth.NormalizeIndianPhone(*phone)
		if !ok {
			fail(auth.ErrPhoneInvalid)
		}
		acc, err = q.GetAccountByPhoneRole(ctx, store.GetAccountByPhoneRoleParams{PhoneE164: &e164, Role: store.AccountRoleADMIN})
		if errors.Is(err, pgx.ErrNoRows) {
			fail(errors.New("no admin with that number"))
		} else if err != nil {
			fail(err)
		}
	}
	code, err := svc.IssueSetupCode(ctx, acc.ID)
	if err != nil {
		fail(err)
	}
	fmt.Printf("one-time setup code: %s (valid %s)\n", code, auth.SetupCodeTTL)
	fmt.Println("Sign in on the website with this number, then enter the code when adding the authenticator app.")
}

// keys handles key-fingerprint and rotate-key (T8.3).
func keys(cmd string, args []string) {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	dry := fs.Bool("dry-run", false, "only count values under an old key")
	_ = fs.Parse(args)
	cfg, err := config.Load()
	if err != nil {
		fail(err)
	}
	box, err := crypto.NewBox(cfg.EncryptionMasterKey, cfg.EncryptionPreviousKeys...)
	if err != nil {
		fail(err)
	}
	fmt.Printf("current key fingerprint: %s\n", box.KeyID())
	if cmd == "key-fingerprint" {
		fmt.Println("The escrow copy is right if the same key gives the same fingerprint.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		fail(err)
	}
	defer pool.Close()
	counts, err := keyrotate.Run(ctx, pool, box, *dry)
	left := 0
	for _, c := range counts {
		fmt.Printf("  %-30s %4d values, %4d under an old key, %4d re-encrypted\n", c.Column, c.Total, c.Old, c.Rotated)
		left += c.Old - c.Rotated
	}
	if err != nil {
		fail(err)
	}
	switch {
	case *dry:
		fmt.Printf("dry run: %d values would be re-encrypted\n", left)
	case left > 0:
		fail(fmt.Errorf("%d values changed during the run; run rotate-key again", left))
	default:
		fmt.Println("all values are under the current key; ENCRYPTION_PREVIOUS_KEYS can be removed after a backup is taken")
	}
}

// resizeImages runs once after T9.4 is deployed, and after restoring files.
func resizeImages() {
	cfg, err := config.Load()
	if err != nil {
		fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		fail(err)
	}
	defer pool.Close()
	files, err := storage.Open(ctx, storage.Options{Driver: cfg.StorageDriver, Dir: cfg.StorageDir, S3: storage.S3Config{
		Endpoint: cfg.StorageEndpoint, AccessKey: cfg.StorageAccessKey, SecretKey: cfg.StorageSecretKey,
		Bucket: cfg.StorageBucketMedia, Region: cfg.StorageRegion, UseSSL: cfg.StorageUseSSL,
	}})
	if err != nil {
		fail(err)
	}
	svc := &product.Service{Pool: pool, Q: store.New(pool), Store: files, Log: logx.New("admin")}
	done, failed, err := svc.BackfillSizes(ctx)
	fmt.Printf("resized %d images, %d failed\n", done, failed)
	if err == nil && failed > 0 {
		err = errors.New("some images could not be resized; see the warnings above")
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "admin:", err)
	os.Exit(1)
}
