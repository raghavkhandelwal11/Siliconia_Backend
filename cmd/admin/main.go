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
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

const usage = "usage:\n  admin create --phone <10-digit mobile> --name <name>\n  admin setup-code --phone <10-digit mobile>"

func main() {
	if len(os.Args) < 2 || (os.Args[1] != "create" && os.Args[1] != "setup-code") {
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

func fail(err error) {
	fmt.Fprintln(os.Stderr, "admin:", err)
	os.Exit(1)
}
