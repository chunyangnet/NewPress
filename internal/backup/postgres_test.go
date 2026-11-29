package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"newpress.local/newpress/internal/app"
	"newpress.local/newpress/internal/database"
)

func TestPostgresBackupCreatesVerifiedRecoverableBundle(t *testing.T) {
	base := os.Getenv("NEWPRESS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	var nonce [8]byte
	rand.Read(nonce[:])
	name := "np_bundle_test_" + hex.EncodeToString(nonce[:])
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	u, _ := url.Parse(base)
	u.Path = "/" + name
	fixture := fixtureSite(t, false)
	cfg := fixture.cfg
	cfg.DatabaseURL = u.String()
	cfg.DBMinConns, cfg.DBMaxConns = 1, 2
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	err = database.Migrate(ctx, pool)
	pool.Close()
	if err != nil {
		t.Fatal(err)
	}
	application, err := app.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	application.Close()
	path := filepath.Join(fixture.parent, "postgres.zip")
	report, err := Create(ctx, cfg, path)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Verified || !report.ApplicationValidated || report.Kind != "newpress.postgresql_backup_verification" {
		t.Fatal("unverified bundle", report)
	}
	inspection, err := Inspect(ctx, path)
	if err != nil || inspection.ArchiveSHA256 != report.ArchiveSHA256 {
		t.Fatalf("inspect: %+v %v", inspection, err)
	}
	target := filepath.Join(fixture.parent, "extracted")
	extracted, err := Extract(ctx, path, target)
	if err != nil {
		t.Fatal(err)
	}
	if extracted.ApplicationValidated || extracted.Environment != nil {
		t.Fatal("extraction claims to restore database", extracted)
	}
	for _, name := range []string{"database/database.dump", "themes/backup-test/theme.json", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Restore(ctx, path, filepath.Join(fixture.parent, "unsafe-restore")); err == nil {
		t.Fatal("file restore accepted PostgreSQL bundle")
	}
	if _, err := os.Stat(filepath.Join(fixture.parent, "unsafe-restore")); !os.IsNotExist(err) {
		t.Fatal("failed restore published output")
	}
}
