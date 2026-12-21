// Package migrate applies the embedded goose migrations.
package migrate

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/pressly/goose/v3"

	"github.com/raghavkhandelwal11/Siliconia_Backend/db"
)

// Up applies all pending migrations.
func Up(ctx context.Context, databaseURL string) error {
	return run(ctx, databaseURL, func(sqlDB *sql.DB) error { return goose.UpContext(ctx, sqlDB, "migrations") })
}

// Status prints the migration status.
func Status(ctx context.Context, databaseURL string) error {
	return run(ctx, databaseURL, func(sqlDB *sql.DB) error { return goose.StatusContext(ctx, sqlDB, "migrations") })
}

// DownOne rolls back the latest migration (local use only).
func DownOne(ctx context.Context, databaseURL string) error {
	return run(ctx, databaseURL, func(sqlDB *sql.DB) error { return goose.DownContext(ctx, sqlDB, "migrations") })
}

func run(ctx context.Context, databaseURL string, fn func(*sql.DB) error) error {
	sqlDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("migrate: open: %w", err)
	}
	defer sqlDB.Close()
	if err := sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("migrate: ping: %w", err)
	}
	// Serialise concurrent runs (parallel test packages, two replicas starting
	// together) with a session advisory lock held on a dedicated connection.
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migrate: conn: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtext('siliconia_migrate'))`); err != nil {
		return fmt.Errorf("migrate: lock: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(hashtext('siliconia_migrate'))`)
	}()

	goose.SetBaseFS(db.Migrations)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	return fn(sqlDB)
}

// AppRole is the database role the API and worker use (T7.6). It is created by
// the 20261221100000_app_role migration with no password and no login.
const AppRole = "siliconia_app"

// SyncAppRole lets AppRole log in with the password in appURL, so the API and
// worker can connect as it. Run by `migrate up` with the owner's databaseURL;
// the password is sent as a bound parameter and quoted by the server.
func SyncAppRole(ctx context.Context, databaseURL, appURL string) error {
	cfg, err := pgx.ParseConfig(appURL)
	if err != nil {
		return fmt.Errorf("migrate: APP_DATABASE_URL: %w", err)
	}
	if cfg.User != AppRole {
		return fmt.Errorf("migrate: APP_DATABASE_URL must connect as %s, not %q", AppRole, cfg.User)
	}
	if len(cfg.Password) < 16 {
		return fmt.Errorf("migrate: APP_DATABASE_URL needs a password of at least 16 characters")
	}
	return run(ctx, databaseURL, func(sqlDB *sql.DB) error {
		var stmt string
		if err := sqlDB.QueryRowContext(ctx, `SELECT format('ALTER ROLE %I WITH LOGIN PASSWORD %L', $1::text, $2::text)`, AppRole, cfg.Password).Scan(&stmt); err != nil {
			return fmt.Errorf("migrate: app role: %w", err)
		}
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate: app role: %w", err)
		}
		return nil
	})
}
