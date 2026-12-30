package backup

import "time"

// Newest is the newest archive that is not cut short, and when it was made.
// The newest file in the folder is the likeliest to be a cut one: counted, it
// would hide that the last backup that can be restored is weeks old. cut names
// the ones that were cut short.
//
// An archive dated later than notAfter is passed over, so that one from a clock
// set a year ahead does not stay the newest for a year. Zero passes over none.
func Newest(entries []ListEntry, notAfter time.Time) (newest ListEntry, at time.Time, cut []string) {
	for _, e := range entries {
		if e.Incomplete {
			cut = append(cut, e.Name)
			continue
		}
		t, err := time.Parse(time.RFC3339, e.CreatedAt)
		if err != nil || !notAfter.IsZero() && t.After(notAfter) {
			continue
		}
		if at.IsZero() || t.After(at) {
			newest, at = e, t
		}
	}
	return newest, at, cut
}
