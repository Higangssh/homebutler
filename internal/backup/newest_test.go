package backup

import (
	"slices"
	"testing"
	"time"
)

func TestNewestPassesOverWhatIsNoBackup(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	entry := func(name string, age time.Duration, cut bool) ListEntry {
		return ListEntry{Name: name, CreatedAt: now.Add(-age).Format(time.RFC3339), Incomplete: cut}
	}
	entries := []ListEntry{
		entry("old", 50*time.Hour, false), entry("good", 2*time.Hour, false), entry("cut", time.Hour, true),
		entry("ahead", -365*24*time.Hour, false), {Name: "undated", CreatedAt: "soon"},
	}
	for want, notAfter := range map[string]time.Time{"good": now, "ahead": {}, "old": now.Add(-3 * time.Hour)} {
		got, at, cut := Newest(entries, notAfter)
		if got.Name != want || at.Format(time.RFC3339) != got.CreatedAt || !slices.Equal(cut, []string{"cut"}) {
			t.Errorf("not after %v: %q at %v, cut %v; want %q", notAfter, got.Name, at, cut, want)
		}
	}
	if got, at, cut := Newest(entries[2:3], now); got.Name != "" || !at.IsZero() || len(cut) != 1 {
		t.Errorf("of cut ones only: %q at %v, cut %v", got.Name, at, cut)
	}
}
