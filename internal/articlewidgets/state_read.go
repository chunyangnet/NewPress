package articlewidgets

import "context"

// snapshotContext only reads a locked record and returns independently owned
// counts. Polling at bounded intervals keeps large read-only aggregates from
// continuing after cancellation without adding a check to every map entry.
func snapshotContext(ctx context.Context, d *Record, c Config, actor string) (State, error) {
	n := len(c.Items)
	if c.Kind == "rating" {
		n = int(c.Max) + 1
	}
	st := State{Counts: make([]int, n), Active: d.Active, Choice: -1}
	var sum, visited int
	for who, v := range d.Votes {
		if visited&255 == 0 {
			if err := ctx.Err(); err != nil {
				return State{}, err
			}
		}
		visited++
		if v >= 0 && v < n {
			st.Counts[v]++
			st.Total++
			sum += v
		}
		if who == actor {
			st.Participated = true
			st.Choice = v
		}
	}
	if st.Total > 0 {
		st.Average = float64(sum) / float64(st.Total)
	}
	for who, cl := range d.Claims {
		if visited&255 == 0 {
			if err := ctx.Err(); err != nil {
				return State{}, err
			}
		}
		visited++
		if cl.Done {
			st.Claimed++
		} else {
			st.Pending++
		}
		if who == actor && cl.Done {
			st.Participated = true
		}
		if who == actor && !cl.Done {
			st.PendingSelf = true
		}
	}
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	return st, nil
}
