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
