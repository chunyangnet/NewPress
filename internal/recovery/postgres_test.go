package recovery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestToolsKeepCredentialsOutOfCommandLines(t *testing.T) {
	cmd, err := tool(t.Context(), "pg_dump", "postgres://admin:secret-value@localhost/site?sslmode=require&sslpassword=private-key", "--version")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(cmd.Args, " "), "secret-value") || strings.Contains(strings.Join(cmd.Args, " "), "private-key") {
		t.Fatal("credential in argv")
	}
	joined := strings.Join(cmd.Env, "\n")
	if !strings.Contains(joined, "PGPASSWORD=secret-value") || !strings.Contains(joined, "PGSSLPASSWORD=private-key") {
		t.Fatal("missing child credentials")
	}
}

func TestPostgresRealRestoreAndFailureCleanup(t *testing.T) {
	base := os.Getenv("NEWPRESS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("requires isolated PostgreSQL server")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	var nonce [8]byte
	rand.Read(nonce[:])
	name := "np_recovery_test_" + hex.EncodeToString(nonce[:])
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	u, _ := url.Parse(base)
	u.Path = "/" + name
	dsn := u.String()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	if _, err = db.Exec(ctx, `CREATE TABLE "测试" (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, body text NOT NULL UNIQUE);INSERT INTO "测试" (body) VALUES ('第一行'),('quoted '' and emoji 😀');CREATE TABLE parent (id int) PARTITION BY RANGE(id);CREATE TABLE child PARTITION OF parent FOR VALUES FROM (0) TO (10);INSERT INTO parent VALUES(1)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `CREATE SCHEMA pgxtoast_app;
		CREATE TABLE pgxtoast_app.items (id int);
		INSERT INTO pgxtoast_app.items VALUES (17), (23);
		CREATE TEMP TABLE session_scratch (id int)`); err != nil {
		t.Fatal(err)
	}
	t.Run("inventory_matches_persistent_namespaces", func(t *testing.T) {
		tables, err := inventory(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(tables, Table{Schema: "pgxtoast_app", Name: "items", Rows: 2}) {
			t.Error("pg_dump includes this persistent schema, but its table is missing from the inventory")
		}
		for _, table := range tables {
			if table.Name == "session_scratch" {
				t.Error("pg_dump omits temporary tables, but the inventory includes one")
			}
		}
	})
	if err = Check(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "database.dump")
	tables, err := Dump(ctx, dsn, path)
	if err != nil {
		t.Fatal(err)
	}
	var before int
	if err = admin.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname LIKE 'newpress_verify_%'").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err = Verify(ctx, dsn, path, tables, func(restored string) error {
		conn, err := pgx.Connect(ctx, restored)
		if err != nil {
			return err
		}
		defer conn.Close(context.Background())
		var body string
		err = conn.QueryRow(ctx, `SELECT body FROM "测试" WHERE id=2`).Scan(&body)
		if err != nil {
			return err
		}
		if body != "quoted ' and emoji 😀" {
			return errors.New("restored text differs")
		}
		var sum int
		if err := conn.QueryRow(ctx, "SELECT sum(id) FROM pgxtoast_app.items").Scan(&sum); err != nil {
			return err
		}
		if sum != 40 {
			return errors.New("restored persistent schema data differs")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tables[0].Rows++
	if err = Verify(ctx, dsn, path, tables, nil); err == nil {
		t.Fatal("accepted inconsistent table inventory")
	}
	if err = os.WriteFile(path, []byte("broken archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = Verify(ctx, dsn, path, tables, nil); err == nil {
		t.Fatal("accepted corrupt dump")
	}
	var after int
	if err = admin.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname LIKE 'newpress_verify_%'").Scan(&after); err != nil || after != before {
		t.Fatalf("orphan restore database: %d -> %d (%v)", before, after, err)
	}
}
