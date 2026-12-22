package docker

import (
	"testing"
	"time"
)

func TestParseRunTimes(t *testing.T) {
	got := parseRunTimes(`0123456789abcdef|"2026-12-22T01:00:00.5Z"|"2026-12-22T02:00:00Z"|"0001-01-01T00:00:00Z"
Error: No such container: gone
fedcba9876543210|not a time|"2026-12-22T03:00:00+09:00"|`)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	a := got["0123456789ab"]
	if !a.Created.Equal(time.Date(2026, 12, 22, 1, 0, 0, 5e8, time.UTC)) || a.Started.IsZero() || !a.Finished.IsZero() {
		t.Errorf("first: %+v", a)
	}
	b := got["fedcba987654"]
	if !b.Created.IsZero() || !b.Started.Equal(time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)) {
		t.Errorf("second: %+v", b)
	}
}
