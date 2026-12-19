package config

import (
	"errors"
	"strings"
	"testing"
)

func path(keys ...string) []step {
	out := make([]step, len(keys))
	for i, k := range keys {
		out[i] = mapKey(k)
	}
	return out
}

func mustApply(t *testing.T, current string, edits []edit, removals []removal) string {
	t.Helper()
	out, err := applyEdits([]byte(current), edits, removals)
	if err != nil {
		t.Fatalf("applyEdits: %v", err)
	}
	return string(out)
}

// Two blocks ended on the same line, and the keys inserted after it came out
// in the reverse order: the key for the inner block landed under the new
// outer one, where it still parsed.
func TestInsertionsAfterOneLineCloseTheInnerBlockFirst(t *testing.T) {
	for _, tc := range []struct {
		name, current, want string
		edits               []edit
	}{
		{
			name:    "watch",
			current: "watch:\n  notify:\n    enabled: true\n",
			edits: []edit{
				{path: path("watch", "notify", "notify_on"), value: "all"},
				{path: path("watch", "notify", "cooldown"), value: "5m"},
				{path: path("watch", "flapping", "short_window"), value: "10m"},
			},
			want: "watch:\n  notify:\n    enabled: true\n    notify_on: all\n    cooldown: 5m\n  flapping:\n    short_window: 10m\n",
		},
		{
			name:    "chat",
			current: "chat:\n  model:\n    provider: openai\n",
			edits: []edit{
				{path: path("chat", "model", "local"), value: "false"},
				{path: path("chat", "digest", "at"), value: `"08:00"`},
			},
			want: "chat:\n  model:\n    provider: openai\n    local: false\n  digest:\n    at: \"08:00\"\n",
		},
	} {
		if got := mustApply(t, tc.current, tc.edits, nil); got != tc.want {
			t.Errorf("%s: got:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

// Whatever the writer gets wrong, a value that does not read back where it
// was aimed is refused rather than saved.
func TestAMisplacedEditIsRefused(t *testing.T) {
	before := []byte("watch:\n  notify:\n    enabled: true\n")
	out := []byte("watch:\n  notify:\n    enabled: true\n  flapping:\n    cooldown: 5m\n")
	err := verifyEdits(before, out, []edit{{path: path("watch", "notify", "cooldown"), value: "5m"}}, nil)
	if !errors.Is(err, ErrMisplaced) {
		t.Fatalf("got %v", err)
	}
	err = verifyEdits(out, out, nil, []removal{{path: path("watch", "flapping")}})
	if !errors.Is(err, ErrMisplaced) {
		t.Fatalf("a removal that did not happen: got %v", err)
	}
	if err := verifyEdits(before, out, []edit{{path: path("watch", "flapping", "cooldown"), value: "5m"}}, nil); err != nil {
		t.Fatalf("a correct edit: %v", err)
	}
	// A key nobody edited that moves is caught too: the whole document is
	// compared, not only the paths the edits name.
	before = []byte("servers:\n  - name: nas\n    password: p\n")
	out = []byte("servers:\n  - name: nas\n  - name: new\n    password: p\n")
	err = verifyEdits(before, out, []edit{{path: []step{mapKey("servers"), seqItem("new"), mapKey("name")}, value: "new"}}, nil)
	if !errors.Is(err, ErrMisplaced) {
		t.Fatalf("a moved password: got %v", err)
	}
}

func TestSaveReplacesABlockScalarWhole(t *testing.T) {
	const file = "notify:\n  ntfy:\n    url: |   # long\n      https://old.example.com\n\n      more\n    topic: t\nalerts:\n  cpu: 90\n"
	path := writeSaveFixture(t, file)
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{"ntfy": {Values: map[string]string{"url": "https://ntfy.sh"}}}})
	want := "notify:\n  ntfy:\n    url: \"https://ntfy.sh\"   # long\n    topic: t\nalerts:\n  cpu: 90\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Sending back what GET returned changes nothing, byte for byte: not the
// quotes, not a one-line list, not the comments on either.
func TestAnUnchangedRoundTripIsByteIdentical(t *testing.T) {
	const file = "alerts:\n  ignore: [nightly, 'batch job']   # cron\n  cpu: 90.0\nnotify:\n  ntfy:\n    url: 'https://ntfy.sh'   # mine\n    topic: t\n"
	got := mustApply(t, file, []edit{
		listEdit(path("alerts", "ignore"), []string{"nightly", "batch job"}),
		{path: path("alerts", "cpu"), value: "90"},
		{path: path("notify", "ntfy", "url"), value: quoteIfNeeded("https://ntfy.sh")},
	}, nil)
	if got != file {
		t.Fatalf("got:\n%s\nwant:\n%s", got, file)
	}
}

func TestAChangedOneLineListStaysOnOneLine(t *testing.T) {
	got := mustApply(t, "alerts:\n  ignore: [nightly]   # cron\n  cpu: 90\n",
		[]edit{listEdit(path("alerts", "ignore"), []string{"nightly", "batch job"})}, nil)
	if want := "alerts:\n  ignore: [nightly, batch job]   # cron\n  cpu: 90\n"; got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// A value that is not one printable line is quoted, whatever else it holds.
// Bare, a line break ends the line the writer put it on.
func TestQuoteIfNeededQuotesWhatIsNotOnePrintableLine(t *testing.T) {
	for _, v := range []string{"a\nb", "a\rb", "a\u0085b", "a b", "a\x00b", "\ufeffa", "a\tb", "-x", "!x"} {
		got := quoteIfNeeded(v)
		if !strings.HasPrefix(got, `"`) {
			t.Errorf("%q was written bare as %q", v, got)
		}
		if strings.ContainsAny(got, "\n\r\u0085 ") {
			t.Errorf("%q was written with a raw line break: %q", v, got)
		}
	}
	for _, v := range []string{"nginx", "home.example.com", "Ünïcode"} {
		if got := quoteIfNeeded(v); got != v {
			t.Errorf("%q was quoted as %q", v, got)
		}
	}
}
