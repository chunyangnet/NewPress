package recovery

import (
	"slices"
	"strings"
	"testing"
)

func TestBackupToolsUseConfiguredPasswordSource(t *testing.T) {
	t.Setenv("PGPASSWORD", "env-fixture-password")
	t.Setenv("PGPASSFILE", "fixture.pgpass")
	t.Setenv("PGHOST", "unrelated-host")
	for _, tc := range []struct{ name, dsn, want string }{
		{"environment", "postgres://reader@localhost/site", "env-fixture-password"},
		{"url", "postgres://reader:url-fixture-password@localhost/site", "url-fixture-password"},
		{"query", "postgres://reader:url-fixture-password@localhost/site?password=query-fixture-password", "query-fixture-password"},
		{"explicit empty", "postgres://reader@localhost/site?password=", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := tool(t.Context(), "pg_dump", tc.dsn, "--schema-only")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(cmd.Env, "PGPASSWORD="+tc.want) || !slices.Contains(cmd.Env, "PGPASSFILE=fixture.pgpass") {
				t.Error("child lost the configured password source")
			}
			if slices.Contains(cmd.Env, "PGHOST=unrelated-host") || strings.Contains(strings.Join(cmd.Args, " "), "fixture-password") {
				t.Error("unexpected endpoint override or credential in command arguments")
			}
		})
	}
}
