package feedback

import (
	"fmt"
	"testing"
)

// SQL-backed board and item page reads pass the row's JSON bytes to DecodeBoard.
func BenchmarkFeedbackStoredBoardDecode(b *testing.B) {
	for _, size := range []int{1, 500} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			board := feedbackSnapshotFixture(size)
			raw := checkedFeedbackSnapshot(b, board)
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			for b.Loop() {
				decoded, err := DecodeBoard(raw)
				if err != nil || len(decoded.Items) != size {
					b.Fatal(err)
				}
			}
		})
	}
}
