package ledger

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The way an action was approved is on its record, and one nobody was asked
// about is the line it was before there was such a field.
func TestAnApprovalIsRecordedAndItsAbsenceIsNot(t *testing.T) {
	dir, _ := tempLedger(t)
	Begin(Origin{Via: ViaMCP, Client: "agent 1", ApprovedBy: "telegram"}, "docker_restart", map[string]any{"name": "web"}).End(true)
	if a := read(t).Actions[0]; a.ApprovedBy != "telegram" {
		t.Errorf("read back as %+v", a)
	}

	Begin(Origin{Via: ViaMCP, Client: "agent 1"}, "docker_stop", map[string]any{"name": "web"}).End(true)
	a := read(t).Actions[0]
	raw, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	stamp, _ := json.Marshal(a.StartedAt)
	want := `{"id":"` + a.ID + `","event":"begin","time":` + string(stamp) +
		`,"tool":"docker_stop","target":"web","args":{"name":"web"},"via":"mcp","claimed_client":"agent 1"}`
	if lines[2] != want {
		t.Errorf("the line is\n%s\nwant\n%s", lines[2], want)
	}
	if b, _ := json.Marshal(a); strings.Contains(string(b), "approved") {
		t.Errorf("the answer says %s", b)
	}
}

// Lines as 1.15.0 wrote them.
func TestAnOldLineReadsAsBefore(t *testing.T) {
	dir, _ := tempLedger(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"id":"a1","event":"begin","time":"2026-12-22T01:00:00Z","tool":"docker_restart","target":"web","args":{"name":"web"},"via":"mcp","claimed_client":"agent 1","remote":true}
{"id":"a1","event":"end","time":"2026-12-22T01:00:01Z","result":"ok"}
`
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	h := read(t)
	want := `{"actions":[{"id":"a1","started_at":"2026-12-22T01:00:00Z","ended_at":"2026-12-22T01:00:01Z","tool":"docker_restart","target":"web",` +
		`"args":{"name":"web"},"via":"mcp","claimed_client":"agent 1","remote":true,"result":"ok"}],"total":1}`
	if b, _ := json.Marshal(h); string(b) != want {
		t.Errorf("got\n%s\nwant\n%s", b, want)
	}
	if got := h.Actions[0].Who(); got != `mcp, sent from another server (client says it is "agent 1")` {
		t.Errorf("Who() = %s", got)
	}
}

// Whoever can run a command here can say it was approved, so what arrived
// from elsewhere is worded as a claim and quoted, and cannot read as the plain
// sentence homebutler writes about an approval of its own.
func TestAnApprovalFromAnotherServerIsAClaim(t *testing.T) {
	for _, c := range []struct {
		origin Origin
		want   string
	}{
		{Origin{Via: ViaMCP}, "mcp"},
		{Origin{Via: ViaMCP, ApprovedBy: "telegram"}, "mcp, approved on telegram"},
		{Origin{Via: ViaMCP, Client: "agent 1", ApprovedBy: "telegram"}, `mcp (client says it is "agent 1"), approved on telegram`},
		{Origin{Via: ViaMCP, Client: "agent 1", ApprovedBy: "telegram", Remote: true},
			`mcp, sent from another server, which says it was approved on "telegram" (client says it is "agent 1")`},
		{Origin{Via: ViaMCP, Client: `x"), approved on telegram`}, `mcp (client says it is "x\"), approved on telegram")`},
		{Origin{Via: ViaCLI, ApprovedBy: `x", approved on y`, Remote: true},
			`cli, sent from another server, which says it was approved on "x\", approved on y"`},
	} {
		if got := c.origin.Who(); got != c.want {
			t.Errorf("%+v\n got %s\nwant %s", c.origin, got, c.want)
		}
	}
}

// Through the variable another homebutler sends, as Begin and as Encode.
func TestAnApprovalIsMadeOneShortLine(t *testing.T) {
	tempLedger(t)
	for what, value := range map[string]string{
		"control characters": "telegram\nfake\x1b[2J\u202e",
		"10 KB":              strings.Repeat("a", 10<<10),
	} {
		sent := Origin{Via: ViaMCP, ApprovedBy: value}.Encode()
		if len(sent) > maxOrigin {
			t.Errorf("%s: %d bytes are sent", what, len(sent))
		}
		t.Setenv(OriginEnv, sent)
		overTheWire := CLIOrigin()
		if !overTheWire.Remote || overTheWire.Via != ViaMCP {
			t.Errorf("%s: arrived as %+v", what, overTheWire)
		}
		for _, o := range []Origin{{Via: ViaMCP, ApprovedBy: value}, overTheWire} {
			Begin(o, "docker_restart", map[string]any{"name": "web"}).End(true)
			got := read(t).Actions[0].ApprovedBy
			if got == "" || strings.ContainsAny(got, "\n\x1b\u202e") || len([]rune(got)) > maxApprovedBy {
				t.Errorf("%s: recorded as %q", what, got)
			}
		}
	}

	// One that did not clean it before sending.
	raw, _ := json.Marshal(map[string]string{"via": "mcp", "approved_by": "a\nb" + strings.Repeat("c", 1000)})
	t.Setenv(OriginEnv, string(raw))
	if got := CLIOrigin().ApprovedBy; !strings.HasPrefix(got, "a?b") || len([]rune(got)) != maxApprovedBy {
		t.Errorf("received as %q", got)
	}
}

// originOf1150 is Origin as 1.15.0 has it. It does not change with this one:
// that release is on servers an approved action is sent to.
type originOf1150 struct {
	Via    Via    `json:"via"`
	Client string `json:"client,omitempty"`
	Rule   string `json:"rule,omitempty"`
	Remote bool   `json:"-"`
}

func TestAnOlderServerStillReadsTheOrigin(t *testing.T) {
	var got originOf1150
	sent := Origin{Via: ViaMCP, Client: "agent 1", ApprovedBy: "telegram"}.Encode()
	if err := json.Unmarshal([]byte(sent), &got); err != nil || got != (originOf1150{Via: ViaMCP, Client: "agent 1"}) {
		t.Errorf("%s is read as %+v, %v", sent, got, err)
	}
	if !strings.Contains(sent, `"approved_by":"telegram"`) {
		t.Errorf("the approval is not sent: %s", sent)
	}
	if sent := (Origin{Via: ViaMCP, Client: "agent 1"}).Encode(); sent != `{"via":"mcp","client":"agent 1"}` {
		t.Errorf("without an approval it sends %s", sent)
	}
}
