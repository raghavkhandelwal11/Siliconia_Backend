package migrate_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/migrate"
)

// L6 in the assessment: the API connected as the table owner, so a bug or an
// injected statement could TRUNCATE the ledger. As siliconia_app it cannot.
func TestAppRoleCannotRewriteHistory(t *testing.T) {
	owner := os.Getenv("TEST_DATABASE_URL")
	if owner == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := migrate.Up(ctx, owner); err != nil {
		t.Fatal(err)
	}
	// Act as the role without changing its password: roles are shared by every
	// database on the server, so a developer's local app keeps working.
	app, err := pgx.Connect(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(ctx)
	if _, err := app.Exec(ctx, "SET ROLE "+migrate.AppRole); err != nil {
		t.Fatalf("set role: %v", err)
	}

	var acc uuid.UUID
	if err := app.QueryRow(ctx, `INSERT INTO accounts (id, role, phone_e164, name, approval)
		VALUES (gen_random_uuid(), 'BUYER', '+919300099999', 'Ledger test', 'APPROVED')
		ON CONFLICT DO NOTHING RETURNING id`).Scan(&acc); err != nil && err != pgx.ErrNoRows {
		t.Fatalf("app role must write ordinary tables: %v", err)
	}
	if acc == uuid.Nil {
		_ = app.QueryRow(ctx, `SELECT id FROM accounts WHERE phone_e164 = '+919300099999' AND role = 'BUYER'`).Scan(&acc)
	}
	if _, err := app.Exec(ctx, `UPDATE accounts SET name = 'Renamed' WHERE id = $1`, acc); err != nil {
		t.Fatalf("app role must update ordinary tables: %v", err)
	}
	if _, err := app.Exec(ctx, `SELECT count(*) FROM ledger_entries`); err != nil {
		t.Fatalf("app role must read the ledger: %v", err)
	}

	denied := map[string]string{
		"UPDATE ledger":   `UPDATE ledger_entries SET amount = amount WHERE false`,
		"DELETE ledger":   `DELETE FROM ledger_entries WHERE false`,
		"TRUNCATE ledger": `TRUNCATE ledger_entries`,
		"UPDATE audit":    `UPDATE audit_log SET action = action WHERE false`,
		"DELETE audit":    `DELETE FROM audit_log WHERE false`,
		"TRUNCATE audit":  `TRUNCATE audit_log`,
		"drop a table":    `DROP TABLE ledger_entries`,
		"change schema":   `CREATE TABLE app_role_probe (id int)`,
		"edit migrations": `DELETE FROM goose_db_version WHERE false`,
	}
	for name, stmt := range denied {
		_, err := app.Exec(ctx, stmt)
		if err == nil || !strings.Contains(err.Error(), "permission denied") && !strings.Contains(err.Error(), "must be owner") {
			t.Errorf("%s: want permission denied, got %v", name, err)
		}
	}

	// Even the owner cannot TRUNCATE the ledger without first switching
	// triggers off, which needs a superuser.
	own, err := pgx.Connect(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close(ctx)
	tx, _ := own.Begin(ctx)
	_, err = tx.Exec(ctx, `TRUNCATE ledger_entries CASCADE`)
	_ = tx.Rollback(ctx)
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("owner TRUNCATE: want append-only error, got %v", err)
	}
}

func TestSyncAppRoleChecksTheURL(t *testing.T) {
	ctx := context.Background()
	for url, want := range map[string]string{
		"postgres://siliconia:longenoughpassword1@db/x": "must connect as siliconia_app",
		"postgres://siliconia_app:short@db/x":           "at least 16 characters",
		"::not a url":                                   "APP_DATABASE_URL",
	} {
		err := migrate.SyncAppRole(ctx, "postgres://unused", url)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", url, err, want)
		}
	}
}
