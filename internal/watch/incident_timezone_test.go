package watch

import (
	"testing"
	"time"
)

// withLocal runs a test as if the machine's time zone were loc. Fixed zones
// rather than names so the test does not depend on the host's tzdata.
func withLocal(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
}

var (
	seoul   = time.FixedZone("KST", 9*60*60)
	newYork = time.FixedZone("EST", -5*60*60)
)

// An incident ID carries the moment it was detected, and flapping, pruning
// and the restart guard all read that moment back from the filename. It has
// to come back as the same instant on a machine that is not on UTC, which is
// most of them.
func TestIncidentIDRoundTripsOutsideUTC(t *testing.T) {
	for _, loc := range []*time.Location{seoul, newYork, time.UTC} {
		t.Run(loc.String(), func(t *testing.T) {
			withLocal(t, loc)
			detected := time.Date(2026, 12, 11, 17, 47, 50, 838e6, time.Local)

			ref, ok := parseIncidentRef(GenerateIncidentID("nginx", detected) + ".json")
			if !ok {
				t.Fatal("generated ID did not parse")
			}
			if !ref.DetectedAt.Equal(detected) {
				t.Errorf("DetectedAt = %s, want %s", ref.DetectedAt, detected)
			}

			// A caller that hands over a UTC time must get the same ID as one
			// that hands over the local time: it is the same instant.
			if a, b := GenerateIncidentID("x", detected)[:21], GenerateIncidentID("x", detected.UTC())[:21]; a != b {
				t.Errorf("same instant, different IDs: %s vs %s", a, b)
			}
		})
	}
}

// Every ID already on disk was written in the machine's local time, the older
// second-resolution form included. Those have to keep reading as the instant
// they were written at.
func TestIncidentIDsOnDiskReadAsLocalTime(t *testing.T) {
	withLocal(t, seoul)
	cases := map[string]time.Time{
		"plex-20261211-174750.838-7a2124.json": time.Date(2026, 12, 11, 17, 47, 50, 838e6, seoul),
		"gitea-20261211-174750.json":           time.Date(2026, 12, 11, 17, 47, 50, 0, seoul),
	}
	for name, want := range cases {
		ref, ok := parseIncidentRef(name)
		if !ok {
			t.Fatalf("%s did not parse", name)
		}
		if !ref.DetectedAt.Equal(want) {
			t.Errorf("%s: DetectedAt = %s, want %s", name, ref.DetectedAt, want)
		}
	}
}

func saveIncidentsAt(t *testing.T, dir, container string, times ...time.Time) {
	t.Helper()
	for _, at := range times {
		inc := Incident{ID: GenerateIncidentID(container, at), Container: container, DetectedAt: at}
		if err := SaveIncident(dir, &inc, 0); err != nil {
			t.Fatalf("SaveIncident: %v", err)
		}
	}
}

// East of UTC the filename time read back hours in the future, so three
// crashes an hour apart sat inside the ten-minute acute window for the whole
// offset and the restart guard refused to act on a service that was not
// looping.
func TestRestartGuardEastOfUTCForgetsOldCrashes(t *testing.T) {
	withLocal(t, seoul)
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 17, 0, 0, 0, time.Local)
	saveIncidentsAt(t, dir, "nginx", now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-1*time.Hour))

	h := IncidentHistory{Dir: dir, Flapping: DefaultFlappingConfig(), Now: func() time.Time { return now }}
	if h.IsFlapping("nginx") {
		t.Error("three crashes an hour apart are not a restart loop")
	}
}

// West of UTC the filename time read back hours in the past, so a container
// crashing every minute never reached the acute window and the restart guard
// kept restarting it.
func TestRestartGuardWestOfUTCSeesARestartLoop(t *testing.T) {
	withLocal(t, newYork)
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local)
	saveIncidentsAt(t, dir, "nginx", now.Add(-3*time.Minute), now.Add(-2*time.Minute), now.Add(-1*time.Minute))

	h := IncidentHistory{Dir: dir, Flapping: DefaultFlappingConfig(), Now: func() time.Time { return now }}
	if !h.IsFlapping("nginx") {
		t.Error("three crashes in three minutes is a restart loop")
	}

	refs, err := ListIncidentRefs(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultFlappingConfig()
	got := cfg.CheckRefs("nginx", refs, now)
	if got.Level != "acute" || !got.Since.Equal(now.Add(-3*time.Minute)) {
		t.Errorf("CheckRefs = %+v, want acute since %s", got, now.Add(-3*time.Minute))
	}
}
