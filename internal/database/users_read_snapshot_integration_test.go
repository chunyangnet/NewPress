package database

import (
	"maps"
	"testing"

	"newpress.local/newpress/internal/auth"
)

func TestPostgreSQLUserListSnapshot(t *testing.T) {
	for _, tc := range []struct{ name, after string }{
		{"after count", "SELECT count(*) FROM np_users u "},
		{"after page", "SELECT " + userColumns + " FROM np_users u "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			writer := isolatedSessionPool(t)
			users := NewUserRepository(writer)
			if err := users.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
				t.Fatal(err)
			}
			hash, err := auth.HashPassword("User list snapshot fixture")
			if err != nil {
				t.Fatal(err)
			}
			input := auth.UserInput{Username: "snapshot-reader", Email: "snapshot-reader@example.test", Status: auth.UserStatusActive, RoleSlugs: []string{"subscriber"}}
			u, err := users.CreateUser(ctx, auth.UserMutation{Actor: "fixture"}, input, hash)
			if err != nil {
				t.Fatal(err)
			}
			q := auth.UserQuery{Status: auth.UserStatusActive, Role: "subscriber", Search: u.Username, Limit: 1}
			before, err := users.ListUsers(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if before.Total != 1 || len(before.Items) != 1 || before.Items[0].ID != u.ID || !before.Items[0].HasRole("subscriber") {
				t.Fatalf("invalid initial user list: total=%d rows=%d", before.Total, len(before.Items))
			}

			reader := snapshotReaderAfter(t, writer, tc.after, func() error {
				input.Status, input.RoleSlugs = auth.UserStatusSuspended, []string{"author"}
				_, err := users.UpdateUser(ctx, u.ID, auth.UserMutation{Actor: "fixture", ExpectedVersion: u.Version}, input)
				return err
			})
			during, err := NewUserRepository(reader).ListUsers(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if during.Total != before.Total || len(during.Items) != 1 {
				t.Errorf("snapshot total=%d rows=%d, want 1 and 1", during.Total, len(during.Items))
			} else {
				item := during.Items[0]
				if item.ID != u.ID || item.Version != u.Version || item.Status != auth.UserStatusActive ||
					len(item.Roles) != 1 || !item.HasRole("subscriber") {
					t.Errorf("snapshot row id=%d version=%d status=%s subscriber=%t author=%t", item.ID, item.Version, item.Status, item.HasRole("subscriber"), item.HasRole("author"))
				}
			}
			if !maps.Equal(during.StatusCounts, before.StatusCounts) || !maps.Equal(during.RoleCounts, before.RoleCounts) {
				t.Errorf("snapshot status counts=%v, role counts=%v; want %v, %v", during.StatusCounts, during.RoleCounts, before.StatusCounts, before.RoleCounts)
			}
			fresh, err := users.ListUsers(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if fresh.Total != 0 || len(fresh.Items) != 0 {
				t.Errorf("fresh total=%d rows=%d, want an empty page", fresh.Total, len(fresh.Items))
			}
			if fresh.StatusCounts[auth.UserStatusActive] != before.StatusCounts[auth.UserStatusActive]-1 ||
				fresh.StatusCounts[auth.UserStatusSuspended] != before.StatusCounts[auth.UserStatusSuspended]+1 ||
				fresh.RoleCounts["subscriber"] != before.RoleCounts["subscriber"]-1 ||
				fresh.RoleCounts["author"] != before.RoleCounts["author"]+1 {
				t.Errorf("fresh status counts=%v role counts=%v", fresh.StatusCounts, fresh.RoleCounts)
			}
		})
	}
}
