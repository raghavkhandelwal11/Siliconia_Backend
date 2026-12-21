package migrate_test

import (
	"context"
	"os"
	"testing"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/migrate"
)

// D5 in the assessment: a rollback left the newer schema behind. Every
// migration's Down section must work, because deploy.sh's rollback runs them.
// This undoes all migrations and applies them again.
func TestEveryMigrationRollsBackAndForward(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := migrate.Up(ctx, url); err != nil {
		t.Fatal(err)
	}
	latest, err := migrate.Version(ctx, url)
	if err != nil || latest == 0 {
		t.Fatalf("version: %d %v", latest, err)
	}
	t.Cleanup(func() {
		if err := migrate.Up(ctx, url); err != nil {
			t.Errorf("re-apply: %v", err)
		}
	})
	if err := migrate.DownTo(ctx, url, 0); err != nil {
		t.Fatalf("down to 0: %v", err)
	}
	if v, _ := migrate.Version(ctx, url); v != 0 {
		t.Fatalf("after down-to 0 the version is %d", v)
	}
	if err := migrate.Up(ctx, url); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if v, _ := migrate.Version(ctx, url); v != latest {
		t.Fatalf("after up the version is %d, want %d", v, latest)
	}
}
