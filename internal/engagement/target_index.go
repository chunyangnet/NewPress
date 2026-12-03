package engagement

import (
	"cmp"
	"slices"
)

type targetKey struct {
	target int64
	kind   string
}

// Positions refer to the same committed document as the index. Grouping by
// kind/target and sorting by user mirrors the database's np_engagement_target
// index, without retaining a second copy of every relationship.
func indexTargets(entries []Entry) map[targetKey][]int {
	index := make(map[targetKey][]int)
	for i, e := range entries {
		key := targetKey{e.TargetID, e.Kind}
		index[key] = append(index[key], i)
	}
	for _, positions := range index {
		slices.SortFunc(positions, func(a, b int) int {
			return cmp.Compare(entries[a].UserID, entries[b].UserID)
		})
	}
	return index
}
