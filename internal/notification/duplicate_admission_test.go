package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/activity"
)

func duplicateAdmissionStore(t testing.TB, receipts int) (*FileStore, string, time.Time) {
	t.Helper()
	now := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	end := WeekEnd(now, "UTC")
	d := emptyDocument()
	p, err := UpdatedPreferences(Defaults(2), Preferences{UserID: 2, Weekly: true}, end.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	d.Preferences[2] = p
	for i := range receipts {
		d.Receipts[fmt.Sprintf("event-%08d:%s", i, strings.Repeat("x", 140))] = now
	}
	d.Receipts["existing-projection"] = now
	key := WeeklyKey(2, end)
	d.Jobs[key] = NewJob(key, Delivery{UserID: 2, Kind: Weekly, Event: activity.Event{At: end.AddDate(0, 0, -7), Due: end}}, now)
	if err := validateDocument(d); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "notifications.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := NewFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	return s, path, end
}

func TestDuplicateNotificationAdmissionsAllocationBudget(t *testing.T) {
	s, path, end := duplicateAdmissionStore(t, 10000)
	beforeFile, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range 3 {
		if err := s.Project(t.Context(), "existing-projection", nil, end); err != nil {
			t.Fatal(err)
		}
		if err := s.QueueWeekly(t.Context(), 2, end, end); err != nil {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("file_bytes=%d calls=6 allocated_bytes=%d", len(beforeFile), allocated)
	if allocated > 2<<20 {
		t.Errorf("duplicate admissions allocated %d bytes; 2 MiB no-change budget exceeded", allocated)
	}
	afterFile, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(beforeFile, afterFile) {
		t.Fatal("duplicate admission changed durable data", err)
	}
}

func TestDuplicateNotificationAdmissionsPreserveIntegrityAndCancellation(t *testing.T) {
	for _, operation := range []string{"projection", "weekly"} {
		for _, boundary := range []string{"changed-file", "cancelled"} {
			t.Run(operation+"/"+boundary, func(t *testing.T) {
				s, path, end := duplicateAdmissionStore(t, 0)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if boundary == "changed-file" {
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					cancel()
				}
				var err error
				if operation == "projection" {
					err = s.Project(ctx, "existing-projection", nil, end)
				} else {
					err = s.QueueWeekly(ctx, 2, end, end)
				}
				if err == nil {
					t.Fatal("duplicate admission bypassed integrity or cancellation")
				}
			})
		}
	}
}

func BenchmarkDuplicateNotificationAdmissions(b *testing.B) {
	for _, receipts := range []int{1000, 10000} {
		for _, operation := range []string{"projection", "weekly"} {
			b.Run(fmt.Sprintf("%d/%s", receipts, operation), func(b *testing.B) {
				s, path, end := duplicateAdmissionStore(b, receipts)
				info, err := os.Stat(path)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				b.SetBytes(info.Size())
				b.ResetTimer()
				for b.Loop() {
					var err error
					if operation == "projection" {
						err = s.Project(b.Context(), "existing-projection", nil, end)
					} else {
						err = s.QueueWeekly(b.Context(), 2, end, end)
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
