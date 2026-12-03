package content

import (
	"context"
	"testing"
)

func BenchmarkSaveSeriesLargePostCatalog(b *testing.B) {
	const postCount = 50000
	repository := NewMemoryRepository(false)
	repository.posts = make([]Post, postCount)
	for index := range repository.posts {
		repository.posts[index] = Post{ID: int64(index + 1), Type: TypePost}
	}
	postIDs := make([]int64, MaxSeriesChapters)
	for index := range postIDs {
		postIDs[index] = int64(postCount - len(postIDs) + index + 1)
	}
	input := SeriesInput{
		Kind: SeriesKindSequence, Status: StatusDraft, Title: "Large catalog",
		Slug: "large-catalog", PostIDs: postIDs,
	}
	item, err := repository.SaveSeries(context.Background(), 0, Mutation{}, input)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := repository.SaveSeries(context.Background(), item.ID, Mutation{ExpectedVersion: item.Version}, input); err != nil {
			b.Fatal(err)
		}
	}
}
