package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
)

type referralCountOnlyUsers struct {
	*referralAuthorityUsers
	lists, counts int
	countErr      error
}

func (s *referralCountOnlyUsers) ReferralUsers(context.Context, int64) ([]auth.User, error) {
	s.lists++
	return nil, errors.New("private full invitee list must not be read for a count")
}

func (s *referralCountOnlyUsers) CountReferralUsers(ctx context.Context, id int64) (int, error) {
	s.counts++
	if s.countErr != nil {
		return 0, s.countErr
	}
	return s.referralAuthorityUsers.CountReferralUsers(ctx, id)
}

func TestReferralResponseUsesCountProjection(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "count-failure"
		}
		t.Run(name, func(t *testing.T) {
			f := newReferralAuthorityFixture(t, "claim")
			users := &referralCountOnlyUsers{referralAuthorityUsers: f.users}
			if fail {
				users.countErr = errors.New("private count database error")
			}
			m, err := auth.NewWithContext(t.Context(), auth.Config{Users: users, Sessions: f.sessions})
			if err != nil {
				t.Fatal(err)
			}
			f.s.auth = m
			response, aborted := serveWriteAuthorityRequest(t, f.h, f.request(t, "read"))
			if aborted || users.lists != 0 || users.counts != 1 {
				t.Fatalf("count response read full accounts: lists=%d counts=%d aborted=%v", users.lists, users.counts, aborted)
			}
			if fail {
				if response.Code == 200 || strings.Contains(response.Body.String(), "private count") {
					t.Fatal("failed count returned success or leaked storage details", response.Code)
				}
				return
			}
			var body struct {
				Invited int `json:"invited"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if response.Code != 200 || body.Invited != 1 {
				t.Fatal("count response changed", response.Code, body.Invited)
			}
		})
	}
}
