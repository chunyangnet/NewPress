package aieditor

import "testing"

func BenchmarkAISettingsReads(b *testing.B) {
	s, err := NewSettingsStore("")
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.Save(testSettings(s.Snapshot().Revision)); err != nil {
		b.Fatal(err)
	}
	for _, operation := range []string{"snapshot", "operations", "resolve", "accounting"} {
		b.Run(operation, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				switch operation {
				case "snapshot":
					_ = s.Snapshot()
				case "operations":
					_ = s.Operations()
				case "resolve":
					if _, err := s.Resolve(Connection{ProviderID: "main"}, true); err != nil {
						b.Fatal(err)
					}
				case "accounting":
					_, _ = s.Accounting("main", "model-b")
				}
			}
		})
	}
}
