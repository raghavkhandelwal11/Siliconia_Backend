package privacy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/migrate"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/privacy"
)

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	box  *crypto.Box
	svc  *privacy.Service
}

func setup(t *testing.T) *env {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := migrate.Up(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	box, _ := crypto.NewBox(config.DevKey("encryption-master"))
	return &env{t: t, pool: pool, box: box, svc: &privacy.Service{Pool: pool, Box: box}}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

// seller makes a seller account with an address, a session and encrypted KYC.
func (e *env) seller() (uuid.UUID, string) {
	id := uuid.New()
	phone := fmt.Sprintf("+9193%08d", rand.IntN(100000000))
	e.exec(`INSERT INTO accounts (id, role, phone_e164, name, email, approval) VALUES ($1, 'SELLER', $2, 'Asha Rao', 'asha@example.com', 'APPROVED')`, id, phone)
	e.exec(`INSERT INTO addresses (id, account_id, name, phone, line1, city, state, pincode) VALUES ($1, $2, 'Asha Rao', $3, '12 MG Road', 'Bengaluru', 'KA', '560001')`, uuid.New(), id, phone)
	e.exec(`INSERT INTO sessions (id, account_id, family_id, refresh_hash, expires_at) VALUES ($1, $2, $1, $3, $4)`, uuid.New(), id, []byte("secret-refresh-"+phone), time.Now().Add(time.Hour))
	pan, _ := e.box.Seal([]byte("ABCDE1234F"), []byte(id.String()+":pan"))
	bank, _ := e.box.Seal([]byte("001122334455|HDFC0001234"), []byte(id.String()+":bank"))
	e.exec(`INSERT INTO seller_profiles (account_id, pan_enc, bank_enc) VALUES ($1, $2, $3)`, id, pan, bank)
	return id, phone
}

func TestExportHasEverythingButSecrets(t *testing.T) {
	e := setup(t)
	id, phone := e.seller()
	other, otherPhone := e.seller()

	out, err := e.svc.Export(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	js := string(raw)
	for _, want := range []string{"Asha Rao", "asha@example.com", "12 MG Road", "XXXXXX234F", "XXXXXXXX4455 | HDFC0001234", phone} {
		if !strings.Contains(js, want) {
			t.Errorf("export lacks %q", want)
		}
	}
	for _, leak := range []string{"refresh_hash", "totp_secret", "pan_enc", "bank_enc", "ABCDE1234F", "001122334455", other.String(), otherPhone} {
		if strings.Contains(js, leak) {
			t.Errorf("export contains %q", leak)
		}
	}
}

type denier struct{ ids []uuid.UUID }

func (d *denier) DenySessions(_ context.Context, ids []uuid.UUID) { d.ids = append(d.ids, ids...) }

func (e *env) session(id uuid.UUID, signedIn time.Time) uuid.UUID {
	sid := uuid.New()
	e.exec(`INSERT INTO sessions (id, account_id, family_id, refresh_hash, expires_at, created_at) VALUES ($1, $2, $1, $3, $4, $5)`,
		sid, id, []byte("refresh-"+sid.String()), time.Now().Add(time.Hour), signedIn)
	return sid
}

func TestDeleteAccountAnonymisesAndSignsOutEverywhere(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	d := &denier{}
	e.svc.Sessions = d
	id, phone := e.seller()
	old := e.session(id, time.Now().Add(-time.Hour))

	if err := e.svc.Delete(ctx, id, old, "DELETE"); err != privacy.ErrReauth {
		t.Fatalf("an hour-old sign-in deleted the account: %v", err)
	}
	fresh := e.session(id, time.Now())
	if err := e.svc.Delete(ctx, id, fresh, "yes"); err != privacy.ErrConfirm {
		t.Fatalf("without DELETE typed: %v", err)
	}

	// Money still on its way blocks deletion.
	if b, _ := e.svc.Blockers(ctx, id); b == nil || len(b) != 0 {
		t.Fatalf("blockers for a clean account: %v", b)
	}
	batch := uuid.New()
	e.exec(`INSERT INTO payout_batches (id, week_ending, status) VALUES ($1, current_date + (random() * 10000)::int, 'DRAFT')`, batch)
	e.exec(`INSERT INTO payouts (id, batch_id, seller_id, gross_paise, commission_paise, net_paise, status) VALUES ($1, $2, $3, 100, 10, 90, 'PROCESSING')`, uuid.New(), batch, id)
	if err := e.svc.Delete(ctx, id, fresh, "DELETE"); err == nil || !strings.Contains(err.Error(), "payouts") {
		t.Fatalf("a payout in progress did not block: %v", err)
	}
	e.exec(`UPDATE payouts SET status = 'PAID' WHERE seller_id = $1`, id)

	if err := e.svc.Delete(ctx, id, fresh, "DELETE"); err != nil {
		t.Fatal(err)
	}
	var status, name string
	var ph, email *string
	var bank []byte
	var pan []byte
	_ = e.pool.QueryRow(ctx, `SELECT a.status, a.name, a.phone_e164, a.email, s.bank_enc, s.pan_enc FROM accounts a JOIN seller_profiles s ON s.account_id = a.id WHERE a.id = $1`, id).
		Scan(&status, &name, &ph, &email, &bank, &pan)
	if status != "DELETED" || name != "Deleted user" || ph != nil || email != nil || bank != nil {
		t.Fatalf("not anonymised: %s %s %v %v bank=%v", status, name, ph, email, bank != nil)
	}
	if pan == nil {
		t.Fatal("PAN removed, but tax records need it")
	}
	var addresses, live int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM addresses WHERE account_id = $1`, id).Scan(&addresses)
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE account_id = $1 AND revoked_at IS NULL`, id).Scan(&live)
	if addresses != 0 || live != 0 {
		t.Fatalf("addresses %d, live sessions %d", addresses, live)
	}
	if len(d.ids) != 3 {
		t.Fatalf("denied %d sessions, want all 3", len(d.ids))
	}
	// The number is free for a new account of the same type.
	e.exec(`INSERT INTO accounts (id, role, phone_e164, name, approval) VALUES ($1, 'SELLER', $2, 'New', 'DRAFT')`, uuid.New(), phone)
}

func TestGrievanceIsAcknowledgedAndAnswered(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	id, _ := e.seller()
	admin := uuid.New()
	e.exec(`INSERT INTO accounts (id, role, phone_e164, name, approval) VALUES ($1, 'BUYER', $2, 'Admin stand-in', 'APPROVED')`, admin, fmt.Sprintf("+9192%08d", rand.IntN(100000000)))

	if _, err := e.svc.RaiseGrievance(ctx, id, "Hi", "short"); err == nil {
		t.Fatal("accepted an empty grievance")
	}
	g, err := e.svc.RaiseGrievance(ctx, id, "My data was shared", "I got marketing texts I never agreed to.")
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != "OPEN" || !strings.HasPrefix(g.Number, "GR-") || g.DueAt.Sub(g.AcknowledgedAt) != privacy.GrievanceDue {
		t.Fatalf("grievance: %+v", g)
	}
	open, _ := e.svc.OpenGrievances(ctx, false)
	found := false
	for _, o := range open {
		found = found || o.ID == g.ID
	}
	if !found {
		t.Fatal("not in the admin queue")
	}
	if _, err := e.svc.AnswerGrievance(ctx, admin, g.ID, "RESOLVED", ""); err == nil {
		t.Fatal("resolved without an answer")
	}
	done, err := e.svc.AnswerGrievance(ctx, admin, g.ID, "RESOLVED", "We stopped those texts and removed you from the list.")
	if err != nil || done.Status != "RESOLVED" || done.ResolvedAt == nil {
		t.Fatalf("resolve: %+v %v", done, err)
	}
	mine, _ := e.svc.MyGrievances(ctx, id)
	if len(mine) != 1 || mine[0].Resolution == nil {
		t.Fatalf("owner's list: %+v", mine)
	}
}
