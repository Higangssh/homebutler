package report

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/docker"
)

// The README and the Report page tell an agent that the kind is one of eight
// words and that it is the same word in --json, so it can branch without
// reading prose. That is a promise about this package, and those two tables
// are where somebody integrating reads it.
//
// The set is checked against the tables rather than against a copy written
// here: a copy would agree with the code and say nothing about whether the
// promise still holds.
func TestKindsMatchTheDocs(t *testing.T) {
	got := Kinds()
	sort.Strings(got)
	if len(got) != 8 {
		t.Fatalf("the docs say eight kinds and there are %d: %v", len(got), got)
	}

	row := regexp.MustCompile("^\\| `([a-z]+)` \\|")
	for _, page := range []struct{ path, header string }{
		{"../../README.md", "| Kind | Means | You would see it after |"},
		{"../../docs/docs/changes/report.mdx", "| Kind | Means |"},
	} {
		text, err := os.ReadFile(page.path)
		if err != nil {
			t.Fatalf("%s is where the kinds are documented: %v", page.path, err)
		}
		start := strings.Index(string(text), page.header)
		if start < 0 {
			t.Fatalf("no kind table found in %s; if it moved, this test has to move with it", page.path)
		}

		// Rows are read until the table ends, so another table further down is
		// not mistaken for a list of change kinds.
		var documented []string
		for _, line := range strings.Split(string(text)[start:], "\n")[1:] {
			if !strings.HasPrefix(line, "|") {
				break
			}
			if match := row.FindStringSubmatch(line); match != nil {
				documented = append(documented, match[1])
			}
		}
		sort.Strings(documented)
		if strings.Join(got, ",") != strings.Join(documented, ",") {
			t.Errorf("the kinds and %s disagree:\n  code: %v\n  page: %v\n"+
				"A kind an agent can receive and cannot look up is the thing this test exists to stop.", page.path, got, documented)
		}
	}
}

// Above groupThreshold the terminal names three subjects and counts the rest.
// A page that promises a line for each change is wrong on the night an updater
// recreates everything.
func TestTheDocsSayWhenChangesBecomeOneLine(t *testing.T) {
	words := map[int]string{3: "three", 4: "four", 5: "five", 6: "six", 7: "seven", 8: "eight"}
	for _, path := range []string{"../../README.md", "../../docs/docs/changes/report.mdx"} {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(text), "More than "+words[groupThreshold]+" ") {
			t.Errorf("%s does not say that more than %d changes of one kind become one line", path, groupThreshold)
		}
	}
}

// Every kind a change can carry is one of those words. A kind invented at a
// call site would reach an agent that has no branch for it.
func TestEveryChangeCarriesADocumentedKind(t *testing.T) {
	known := map[string]bool{}
	for _, kind := range Kinds() {
		known[kind] = true
	}

	prev := snapshotWith([]docker.Container{
		{ID: "aaa", Name: "vaultwarden", Image: "vaultwarden:1.32", State: "running"},
	}, nil)
	curr := snapshotWith([]docker.Container{
		{ID: "bbb", Name: "vaultwarden", Image: "vaultwarden:1.33", State: "exited"},
		{ID: "ccc", Name: "db", Image: "postgres:16", State: "running"},
	}, nil)

	report := buildReport(curr, prev)
	if len(report.NotableChanges) == 0 {
		t.Fatal("the fixture produced no changes, so this test checks nothing")
	}
	for _, line := range report.NotableChanges {
		if !known[line.Kind] {
			t.Errorf("change %q carries kind %q, which the README does not document", line.Text, line.Kind)
		}
		if line.Text == "" {
			t.Errorf("change of kind %q has no text for a person to read", line.Kind)
		}
	}
}
