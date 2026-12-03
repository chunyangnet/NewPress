package content

import (
	"slices"
	"sort"
)

// Entries refer to posts protected by the caller's repository read lock. Only
// the selected page is cloned; neither this window nor its entries are cached.
type publishedCandidate struct {
	index int
	score int
	title string
}

type publishedWindow = orderedWindow[publishedCandidate]

// Keep at most limit leading results under the caller's total ordering.
type orderedWindow[T any] struct {
	limit  int
	items  []T
	before func(T, T) bool
}

func (window *orderedWindow[T]) add(candidate T) {
	if window.limit == 0 {
		return
	}
	if len(window.items) < window.limit {
		if len(window.items) == cap(window.items) {
			// Grow lazily for selective queries without reserving more than the
			// requested prefix, even when the offset is very large.
			items := make([]T, len(window.items), min(window.limit, max(8, 2*cap(window.items))))
			copy(items, window.items)
			window.items = items
		}
		window.items = append(window.items, candidate)
		if len(window.items) == window.limit {
			for i := len(window.items)/2 - 1; i >= 0; i-- {
				window.down(i)
			}
		}
		return
	}
	// The root is the worst retained result. Later matches can replace it,
	// including a better match encountered at the end of the collection.
	if window.before(candidate, window.items[0]) {
		window.items[0] = candidate
		window.down(0)
	}
}

func (window *orderedWindow[T]) down(parent int) {
	for {
		child := 2*parent + 1
		if child >= len(window.items) {
			return
		}
		if child+1 < len(window.items) && window.before(window.items[child], window.items[child+1]) {
			child++
		}
		if !window.before(window.items[parent], window.items[child]) {
			return
		}
		window.items[parent], window.items[child] = window.items[child], window.items[parent]
		parent = child
	}
}

func (window *orderedWindow[T]) order() {
	sort.Slice(window.items, func(i, j int) bool { return window.before(window.items[i], window.items[j]) })
}

// indexPage counts filtered rows and keeps only the smaller end of the ordered
// collection needed for the requested page. Indices remain under the read lock.
type indexPage struct {
	window        orderedWindow[int]
	limit, offset int
	total         int
	fromEnd       bool
}

func newIndexPage(size, limit, offset int, before func(int, int) bool) indexPage {
	page := indexPage{limit: limit, offset: offset, window: orderedWindow[int]{before: before}}
	if remaining := size - offset; remaining > 0 {
		page.window.limit = offset + min(limit, remaining)
		if remaining < page.window.limit {
			// Even if every row matches, at most remaining matches follow offset.
			page.window.limit = remaining
			page.window.before = func(a, b int) bool { return before(b, a) }
			page.fromEnd = true
		}
	}
	return page
}

func (page *indexPage) add(index int) {
	page.total++
	page.window.add(index)
}

func (page *indexPage) indices() []int {
	if page.offset >= page.total {
		return nil
	}
	page.window.order()
	rows := page.window.items
	start := page.offset
	if page.fromEnd {
		slices.Reverse(rows)
		start -= page.total - len(rows)
	}
	return rows[start : start+min(page.limit, page.total-page.offset)]
}
