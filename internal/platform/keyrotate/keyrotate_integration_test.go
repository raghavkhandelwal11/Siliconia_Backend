package keyrotate_test

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/keyrotate"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/migrate"
)

// D3 in the assessment: a lost or leaked master key had no way out. After a
// rotation every value opens with the new key alone.
func TestRotateMovesEveryValueToTheNewKey(t *testing.T) {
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
	defer pool.Close()
	if _, err := pool.Exec(ctx, `SET session_replication_role = replica; TRUNCATE accounts, seller_profiles, creator_profiles CASCADE; RESET session_replication_role`); err != nil {
		t.Fatal(err)
	}

	oldKey, newKey := config.DevKey("rotate-old"), config.DevKey("rotate-new")
	old, _ := crypto.NewBox(oldKey)
	seal := func(c keyrotate.Column, id uuid.UUID, v string) []byte {
		b, err := old.Seal([]byte(v), c.AAD(id))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	col := map[string]keyrotate.Column{}
	for _, c := range keyrotate.Columns {
		col[c.Table+"."+c.Name] = c
	}
	seller, creator, admin := uuid.New(), uuid.New(), uuid.New()
	for i, a := range []struct {
		id   uuid.UUID
		role string
	}{{seller, "SELLER"}, {creator, "CREATOR"}, {admin, "ADMIN"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, role, phone_e164, name, approval) VALUES ($1, $2, $3, 'Rotate test', 'APPROVED')`,
			a.id, a.role, "+91930000700"+string(rune('0'+i))); err != nil {
			t.Fatal(err)
		}
	}
	mustExec := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`UPDATE accounts SET totp_secret_enc = $2 WHERE id = $1`, admin, seal(col["accounts.totp_secret_enc"], admin, "JBSWY3DPEHPK3PXP"))
	mustExec(`INSERT INTO seller_profiles (account_id, pan_enc, bank_enc) VALUES ($1, $2, $3)`, seller,
		seal(col["seller_profiles.pan_enc"], seller, "ABCDE1234F"), seal(col["seller_profiles.bank_enc"], seller, "001122334455"))
	// A value from before key versions (format 1).
	v1 := seal(col["creator_profiles.bank_enc"], creator, "998877|HDFC0001234")
	v1 = append([]byte{1}, v1[5:]...)
	mustExec(`INSERT INTO creator_profiles (account_id, niche, pan_enc, bank_enc) VALUES ($1, 'phones', $2, $3)`, creator,
		seal(col["creator_profiles.pan_enc"], creator, "PQRSX6789Z"), v1)

	rotating, _ := crypto.NewBox(newKey, oldKey)
	dry, err := keyrotate.Run(ctx, pool, rotating, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range dry {
		if c.Old != c.Total || c.Rotated != 0 || c.Total != 1 {
			t.Fatalf("dry run %s: %+v", c.Column, c)
		}
	}
	if _, err := keyrotate.Run(ctx, pool, rotating, false); err != nil {
		t.Fatal(err)
	}
	again, _ := keyrotate.Run(ctx, pool, rotating, false)
	for _, c := range again {
		if c.Old != 0 {
			t.Fatalf("second run still found old values in %s", c.Column)
		}
	}

	// The new key alone now opens everything, with the app's own aad.
	onlyNew, _ := crypto.NewBox(newKey)
	want := map[string]string{"accounts.totp_secret_enc": "JBSWY3DPEHPK3PXP", "seller_profiles.pan_enc": "ABCDE1234F",
		"seller_profiles.bank_enc": "001122334455", "creator_profiles.pan_enc": "PQRSX6789Z", "creator_profiles.bank_enc": "998877|HDFC0001234"}
	for _, c := range keyrotate.Columns {
		var id uuid.UUID
		var v []byte
		if err := pool.QueryRow(ctx, "SELECT "+c.Key+", "+c.Name+" FROM "+c.Table+" WHERE "+c.Name+" IS NOT NULL").Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		got, err := onlyNew.Open(v, c.AAD(id))
		if err != nil || string(got) != want[c.Table+"."+c.Name] {
			t.Fatalf("%s.%s after rotation: %q %v", c.Table, c.Name, got, err)
		}
	}
}
