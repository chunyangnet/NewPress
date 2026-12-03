package content

import "slices"

// Only the three explicit taxonomy mutations may use this candidate. They
// prepare detached post relations before publishing them. Revisions, snippet
// history and unrelated metadata stay immutable, so a term edit need not copy
// their contents. Owner maps are independent because GetAutosave can prune them.
func cloneTaxonomyContentState(source *MemoryRepository) *MemoryRepository {
	clone := &MemoryRepository{
		posts: slices.Clone(source.posts), terms: slices.Clone(source.terms), revisions: source.revisions,
		nextID: source.nextID, nextRevisionID: source.nextRevisionID, nextTermID: source.nextTermID,
		now: source.now, activities: source.activities, series: source.series,
		nextSeriesID: source.nextSeriesID, redirects: source.redirects, nextRedirectID: source.nextRedirectID,
		imports: source.imports, submissions: source.submissions,
		snippets: source.snippets, snippetReceipts: source.snippetReceipts,
		snippetReceiptBytes: source.snippetReceiptBytes, snippetReceiptCount: source.snippetReceiptCount,
		nextSnippetID: source.nextSnippetID, contentSchema: source.contentSchema,
		snippetQuarantines: source.snippetQuarantines, snippetPostCounts: source.snippetPostCounts,
		searchBodies: source.searchBodies,
		autosaves:    make(map[int64]map[string]Autosave, len(source.autosaves)),
	}
	for id, owners := range source.autosaves {
		copied := make(map[string]Autosave, len(owners))
		for owner, autosave := range owners {
			copied[owner] = autosave
		}
		clone.autosaves[id] = copied
	}
	return clone
}
