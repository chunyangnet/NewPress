package content

import (
	"runtime"
	"testing"
)

func BenchmarkCollectionCandidate(b *testing.B) {
	state := taxonomyBenchmarkState(b, 100, 40, 2)
	state.series = make([]Series, 100)
	state.redirects = make([]Redirect, 100)
	for i := range state.series {
		state.series[i] = Series{ID: int64(i + 1), Version: 1, SeriesInput: SeriesInput{Kind: SeriesKindSequence, Status: StatusDraft, Title: "series", Slug: "series-" + string(rune('a'+i%26)), PostIDs: []int64{1, 2, 3}}}
	}
	for i := range state.redirects {
		state.redirects[i] = Redirect{ID: int64(i + 1), Version: 1, RedirectInput: RedirectInput{Path: "/legacy/" + string(rune('a'+i%26)), PostID: 1}}
	}
	for _, strategy := range []string{"full", "series", "redirect"} {
		b.Run(strategy, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var candidate *MemoryRepository
				switch strategy {
				case "full":
					candidate = cloneContentState(state)
				case "series":
					candidate = cloneSeriesContentState(state)
				case "redirect":
					candidate = cloneRedirectContentState(state)
				}
				runtime.KeepAlive(candidate)
			}
		})
	}
}
