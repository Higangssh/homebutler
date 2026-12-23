package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
)

// testdata/session.txt was recorded before a server could ask for approval:
// lines sent, each after "> ", and what came back, after "< ". One that asks
// nobody has to answer the same bytes, but for what was added since. The list of tools is not written there,
// because it changes with every tool.
func TestAServerThatAsksNobodyAnswersAsItDid(t *testing.T) {
	recorded, err := os.ReadFile("testdata/session.txt")
	if err != nil {
		t.Fatal(err)
	}
	tools, err := json.Marshal(capability.Definitions())
	if err != nil {
		t.Fatal(err)
	}
	var sent, want strings.Builder
	for line := range strings.Lines(strings.ReplaceAll(string(recorded), "{{tools}}", string(tools))) {
		if in, ok := strings.CutPrefix(line, "> "); ok {
			sent.WriteString(in)
		} else if out, ok := strings.CutPrefix(line, "< "); ok {
			want.WriteString(out)
		}
	}
	var got bytes.Buffer
	s := NewServer(&config.Config{}, "test", true)
	s.in, s.out = strings.NewReader(sent.String()), &got
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if got.String() != want.String() {
		t.Errorf("answered\n%s\nwant\n%s", got.String(), want.String())
	}
}
