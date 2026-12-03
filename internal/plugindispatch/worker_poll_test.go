package plugindispatch

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

type pollingStore struct {
	Store
	claim  func(context.Context) (Intent, bool, error)
	finish func(context.Context, Intent, Outcome) error
}

func (s pollingStore) Claim(ctx context.Context) (Intent, bool, error) {
	return s.claim(ctx)
}

func (s pollingStore) Finish(ctx context.Context, i Intent, o Outcome) error {
	return s.finish(ctx, i, o)
}

type pollingSender func(context.Context, Intent) Outcome

func (s pollingSender) Send(ctx context.Context, i Intent) Outcome { return s(ctx, i) }

func TestWebhookCancelledBeforeClaim(t *testing.T) {
	for _, expired := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		want := context.Canceled
		if expired {
			cancel()
			ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			want = context.DeadlineExceeded
		}
		cancel()
		calls := 0
		w := Worker{Store: pollingStore{claim: func(context.Context) (Intent, bool, error) {
			calls++
			return Intent{}, false, nil
		}}, Sender: PublicSender{}}
		if worked, err := w.Once(ctx); worked || !errors.Is(err, want) || calls != 0 {
			t.Fatalf("cancelled admission worked=%v err=%v store calls=%d", worked, err, calls)
		}
	}
}

func TestWebhookWorkerPollsIdleAndKeepsDispatchPace(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		name := "empty"
		if unavailable {
			name = "storage_unavailable"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var attempts [2]Intent
				for index := range attempts {
					attempts[index] = sendingIntent(t)
					attempts[index].AttemptAt = start.Add(time.Duration(80+index) * time.Second)
					attempts[index].AttemptUntil = attempts[index].AttemptAt.Add(AttemptDuration)
					attempts[index].UpdatedAt = attempts[index].AttemptAt
				}
				attempts[1].Slot = "notify-next"
				var err error
				attempts[1].ID, err = OperationID(attempts[1].JobID, attempts[1].Slot)
				if err != nil || Validate(attempts[0]) != nil || Validate(attempts[1]) != nil {
					t.Fatal("invalid fixture", err)
				}
				var polls []time.Duration
				sends, finishes := 0, 0
				w := Worker{Store: pollingStore{
					claim: func(context.Context) (Intent, bool, error) {
						elapsed := time.Since(start)
						polls = append(polls, elapsed)
						if elapsed >= 80*time.Second && sends < 2 {
							return attempts[sends], true, nil
						}
						if unavailable {
							return Intent{}, false, ErrUnavailable
						}
						return Intent{}, false, nil
					},
					finish: func(_ context.Context, _ Intent, _ Outcome) error {
						finishes++
						if finishes == 2 {
							cancel()
						}
						return nil
					},
				}, Sender: pollingSender(func(context.Context, Intent) Outcome {
					sends++
					return Outcome{Code: "transport_unconfirmed"}
				})}
				if err := w.Run(ctx); !errors.Is(err, context.Canceled) || sends != 2 || finishes != 2 {
					t.Fatalf("shutdown err=%v sends=%d finishes=%d", err, sends, finishes)
				}
				if len(polls) < 3 {
					t.Fatalf("expected initial poll and two deliveries, got %d", len(polls))
				}
				if len(polls) > 16 || polls[0] != 0 {
					t.Fatalf("%d claims through %s including two deliveries", len(polls), polls[len(polls)-1])
				}
				for j := 1; j < len(polls); j++ {
					if gap := polls[j] - polls[j-1]; gap <= 0 || gap > 8*time.Second {
						t.Fatalf("unexpected poll interval %v", gap)
					}
				}
				if last := len(polls) - 1; polls[last]-polls[last-1] != time.Second {
					t.Fatalf("last two sends at %s and %s", polls[last-1], polls[last])
				}
				t.Logf("%d claim calls through %s including two deliveries", len(polls), polls[len(polls)-1])
			})
		})
	}
}
