package content

import "slices"

// Borrow post indexes under the repository read lock. The largest retained ID
// is the heap root; only the requested page needs full impact/version slices.
type snippetImpactWindow struct {
	posts   []Post
	indexes []int
	limit   int
}

func (window *snippetImpactWindow) add(index int) {
	if window.limit == 0 {
		return
	}
	if len(window.indexes) < window.limit {
		if len(window.indexes) == cap(window.indexes) {
			indexes := make([]int, len(window.indexes), min(window.limit, max(8, 2*cap(window.indexes))))
			copy(indexes, window.indexes)
			window.indexes = indexes
		}
		window.indexes = append(window.indexes, index)
		if len(window.indexes) == window.limit {
			for i := len(window.indexes)/2 - 1; i >= 0; i-- {
				window.down(i)
			}
		}
		return
	}
	if window.posts[index].ID < window.posts[window.indexes[0]].ID {
		window.indexes[0] = index
		window.down(0)
	}
}

func (window *snippetImpactWindow) down(parent int) {
	for {
		child := 2*parent + 1
		if child >= len(window.indexes) {
			return
		}
		if child+1 < len(window.indexes) && window.posts[window.indexes[child]].ID < window.posts[window.indexes[child+1]].ID {
			child++
		}
		if window.posts[window.indexes[parent]].ID >= window.posts[window.indexes[child]].ID {
			return
		}
		window.indexes[parent], window.indexes[child] = window.indexes[child], window.indexes[parent]
		parent = child
	}
}

func (window *snippetImpactWindow) order() {
	slices.SortFunc(window.indexes, func(a, b int) int {
		if window.posts[a].ID < window.posts[b].ID {
			return -1
		}
		if window.posts[a].ID > window.posts[b].ID {
			return 1
		}
		return 0
	})
}
