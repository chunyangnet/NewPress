package content

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"
)

type termListCandidate struct {
	term Term
	path string
}

// All indexes and counts belong to this read under the repository's lock.
// Sorting only needs hierarchy metadata; count posts for the returned page in
// one pass instead of rescanning the collection for every matching term.
func listTermsLocked(ctx context.Context, terms []Term, posts []Post, clock func() time.Time, query TermQuery) (TermList, error) {
	needle := strings.ToLower(query.Search)
	indexes := make(map[int64]int, len(terms))
	counts := map[string]int{TaxonomyCategory: 0, TaxonomyTag: 0}
	candidates := make([]termListCandidate, 0, len(terms))
	for i, term := range terms {
		if err := ctx.Err(); err != nil {
			return TermList{}, err
		}
		if _, exists := indexes[term.ID]; !exists {
			indexes[term.ID] = i
		}
		counts[term.Taxonomy]++
		if query.Taxonomy != "" && term.Taxonomy != query.Taxonomy {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(term.Name+"\n"+term.Slug+"\n"+term.Description), needle) {
			continue
		}
		candidates = append(candidates, termListCandidate{term: term})
	}
	for i := range candidates {
		if err := ctx.Err(); err != nil {
			return TermList{}, err
		}
		candidates[i].term, candidates[i].path = termListHierarchy(candidates[i].term, terms, indexes)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.term.Taxonomy != right.term.Taxonomy {
			return left.term.Taxonomy == TaxonomyCategory
		}
		if left.path == right.path {
			return left.term.ID < right.term.ID
		}
		return left.path < right.path
	})
	if err := ctx.Err(); err != nil {
		return TermList{}, err
	}
	total := len(candidates)
	start := min(query.Offset, total)
	end := min(start+query.Limit, total)
	var items []Term
	if end > start {
		items = make([]Term, end-start)
		type postCount struct{ count, seenAt int }
		selected := make(map[int64]postCount, len(items))
		for i := range items {
			items[i] = candidates[start+i].term
			selected[items[i].ID] = postCount{}
		}
		now := clock()
		countTerms := func(terms []Term, postIndex int) {
			for _, term := range terms {
				value, ok := selected[term.ID]
				if !ok || value.seenAt == postIndex+1 {
					continue
				}
				value.count++
				value.seenAt = postIndex + 1
				selected[term.ID] = value
			}
		}
		for i, post := range posts {
			if err := ctx.Err(); err != nil {
				return TermList{}, err
			}
			if post.Type != TypePost || !PublicAt(post, now) {
				continue
			}
			countTerms(post.Categories, i)
			countTerms(post.Tags, i)
		}
		for i := range items {
			items[i].Count = selected[items[i].ID].count
		}
	}
	if err := ctx.Err(); err != nil {
		return TermList{}, err
	}
	return TermList{Items: items, Total: total, Counts: counts}, nil
}

// Match the existing separate depth/path limits: depth allows 20 ancestors,
// while the ordering path holds the term itself plus at most 19 ancestors.
func termListHierarchy(term Term, terms []Term, indexes map[int64]int) (Term, string) {
	if index, ok := indexes[term.ParentID]; term.ParentID > 0 && ok {
		term.ParentName = terms[index].Name
	}
	term.Depth = 0
	current := term
	var seen [21]int64
	seen[0] = term.ID
	parts := make([]string, 1, 20)
	parts[0] = strings.ToLower(term.Name)
	for current.ParentID > 0 && term.Depth < 20 {
		index, ok := indexes[current.ParentID]
		if !ok {
			break
		}
		parent := terms[index]
		if slices.Contains(seen[:term.Depth+1], parent.ID) {
			break
		}
		term.Depth++
		seen[term.Depth] = parent.ID
		if len(parts) < 20 {
			parts = append(parts, strings.ToLower(parent.Name))
		}
		current = parent
	}
	slices.Reverse(parts)
	return term, strings.Join(parts, "\x00")
}
