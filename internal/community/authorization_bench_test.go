package community

import (
	"context"
	"testing"
	"time"
)

// Full in-memory Apply cost, including candidate cloning and encoding. The
// callback is deliberately trivial; this does not measure HTTP session I/O.
func BenchmarkCommunityWriteActor(b *testing.B) {
	for _, guarded := range []bool{false, true} {
		name := "trusted"
		if guarded {
			name = "guarded"
		}
		b.Run(name, func(b *testing.B) {
			s, err := NewFileStore("")
			if err != nil {
				b.Fatal(err)
			}
			now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			actor := Actor{ID: 1, Admin: true}
			_, err = s.Apply(context.Background(), "bench", actor, Command{Action: "create", Key: "bench-authority-create", Name: "Benchmark", OwnerID: 1, JoinPolicy: "open", Visibility: "members"}, now)
			if err != nil {
				b.Fatal(err)
			}
			before := s.circles["bench"]
			cmd := Command{Action: "topic", Key: "bench-authority-topic", Version: before.Version, Title: "Topic", Body: "Body", Kind: "discussion"}
			ctx := context.Background()
			if guarded {
				ctx = WithWriteActor(ctx, func(context.Context) (Actor, error) { return actor, nil })
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				s.circles["bench"] = before
				if _, err := s.Apply(ctx, "bench", actor, cmd, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
