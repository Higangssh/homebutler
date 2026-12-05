package chat

import "time"

// window remembers keys for a fixed time. It answers two questions the same
// way: has this event been handled already, and has this stranger been noted
// in the last minute.
//
// Keys are kept in the order they were stamped, so forgetting is a walk from
// the front that stops at the first one still fresh: each key is forgotten
// once, and nothing rescans the whole set.
type window struct {
	ttl   time.Duration
	at    map[string]time.Time
	order []stamp
}

type stamp struct {
	key string
	at  time.Time
}

func newWindow(ttl time.Duration) *window {
	return &window{ttl: ttl, at: map[string]time.Time{}}
}

// recent reports whether key was stamped less than ttl ago. When it was not,
// it is stamped now.
func (w *window) recent(key string, now time.Time) bool {
	w.forget(now)
	if at, ok := w.at[key]; ok && now.Sub(at) < w.ttl {
		return true
	}
	w.at[key] = now
	w.order = append(w.order, stamp{key, now})
	return false
}

func (w *window) forget(now time.Time) {
	n := 0
	for n < len(w.order) && now.Sub(w.order[n].at) >= w.ttl {
		s := w.order[n]
		// A key stamped again later has a newer entry further on; only the
		// newest one removes it.
		if w.at[s.key].Equal(s.at) {
			delete(w.at, s.key)
		}
		n++
	}
	// Reslicing rather than copying: the dropped front is reclaimed when
	// append next outgrows the array and copies only what is live.
	w.order = w.order[n:]
}
