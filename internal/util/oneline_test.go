package util

import "testing"

func TestOneLineShowsNothingThatSteersATerminal(t *testing.T) {
	for in, want := range map[string]string{
		"/srv/app data": "/srv/app data", "/srv/é中⚠️": "/srv/é中⚠️",
		"a\x1b[2J\r\nb\tc\x7f": "a?[2J??b?c?", "x\u202egnp\u200b": "x?gnp?", "a\xffb": "a?b", "a\u2028b": "a?b",
	} {
		if got := OneLine(in); got != want || Shown(in) != (in == want) {
			t.Errorf("OneLine(%q) = %q, want %q; shown %v", in, got, want, Shown(in))
		}
	}
	if got := Lines("one\x1b\n\ttwo\r\n"); got != "one?\n\ttwo?\n" {
		t.Errorf("Lines = %q", got)
	}
}
