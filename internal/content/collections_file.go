package content

import "slices"

// Collection mutations only replace the series or redirect slice. All other
// content structures are immutable for the duration of this candidate, so a
// full article/history/autosave clone is unnecessary. The candidate gets a
// fresh lock and a private mutable collection slice before publication.
func cloneSeriesContentState(source *MemoryRepository) *MemoryRepository {
	clone := &MemoryRepository{
		posts: source.posts, terms: source.terms, revisions: source.revisions,
		nextID: source.nextID, nextRevisionID: source.nextRevisionID, nextTermID: source.nextTermID,
		now: source.now, activities: source.activities, series: slices.Clone(source.series),
		nextSeriesID: source.nextSeriesID, redirects: source.redirects, nextRedirectID: source.nextRedirectID,
		imports: source.imports, submissions: source.submissions,
		snippets: source.snippets, snippetReceipts: source.snippetReceipts,
		snippetReceiptBytes: source.snippetReceiptBytes, snippetReceiptCount: source.snippetReceiptCount,
		nextSnippetID: source.nextSnippetID, contentSchema: source.contentSchema,
		snippetQuarantines: source.snippetQuarantines, snippetPostCounts: source.snippetPostCounts,
		searchBodies: source.searchBodies, autosaves: source.autosaves,
	}
	for i := range clone.series {
		clone.series[i] = cloneSeries(clone.series[i])
	}
	return clone
}

func cloneRedirectContentState(source *MemoryRepository) *MemoryRepository {
	clone := &MemoryRepository{
		posts: source.posts, terms: source.terms, revisions: source.revisions,
		nextID: source.nextID, nextRevisionID: source.nextRevisionID, nextTermID: source.nextTermID,
		now: source.now, activities: source.activities, series: source.series,
		nextSeriesID: source.nextSeriesID, redirects: slices.Clone(source.redirects), nextRedirectID: source.nextRedirectID,
		imports: source.imports, submissions: source.submissions,
		snippets: source.snippets, snippetReceipts: source.snippetReceipts,
		snippetReceiptBytes: source.snippetReceiptBytes, snippetReceiptCount: source.snippetReceiptCount,
		nextSnippetID: source.nextSnippetID, contentSchema: source.contentSchema,
		snippetQuarantines: source.snippetQuarantines, snippetPostCounts: source.snippetPostCounts,
		searchBodies: source.searchBodies, autosaves: source.autosaves,
	}
	return clone
}
