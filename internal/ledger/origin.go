package ledger

import (
	"encoding/json"
	"os"
	"strings"
)

// Via is the way a request reached homebutler.
type Via string

const (
	ViaMCP       Via = "mcp"
	ViaChat      Via = "chat"
	ViaDashboard Via = "dashboard"
	ViaCLI       Via = "cli"
	ViaRule      Via = "rule"
)

// Vias is every way in.
func Vias() []Via { return []Via{ViaMCP, ViaChat, ViaDashboard, ViaCLI, ViaRule} }

// Origin is where a request came from.
type Origin struct {
	Via Via `json:"via"`
	// Client is what the MCP client called itself. Nothing verifies it, and
	// every place it is shown says so.
	Client string `json:"client,omitempty"`
	// Rule is the alert rule that fired.
	Rule string `json:"rule,omitempty"`
	// ApprovedBy is the way a person approved the action before it ran, one
	// of Approvals, and empty when nobody was asked. It is never who: the
	// ledger is read by hosted models, and an account's ID is not for them.
	ApprovedBy string `json:"approved_by,omitempty"`
	// Remote is set on a machine that was sent the action with --server, by
	// another homebutler. The rest is then what that one said.
	Remote bool `json:"-"`
}

const (
	ApprovedOnTelegram = "telegram"
	// ApprovedUnknown stands for anything else that was sent or read.
	ApprovedUnknown = "unknown"
)

// Approvals is every way an action was approved.
func Approvals() []string { return []string{ApprovedOnTelegram, ApprovedUnknown} }

// approval is s as one of Approvals, or empty. The words are fixed because s
// can come from another server or a file somebody edited, and is read back as
// a statement about a person: free text there could name an account, or say
// more than that there was an approval.
func approval(s string) string {
	switch strings.TrimSpace(s) {
	case "":
		return ""
	case ApprovedOnTelegram:
		return ApprovedOnTelegram
	}
	return ApprovedUnknown
}

func (o Origin) clean() Origin {
	o.Client, o.Rule = clean(o.Client, maxClient), clean(o.Rule, maxValue)
	o.ApprovedBy = approval(o.ApprovedBy)
	return o
}

// ClientName is an MCP client's own name and version as one bounded string.
func ClientName(name, version string) string {
	name, version = clean(name, maxClient), clean(version, maxClient)
	if name == "" {
		return ""
	}
	return clean(strings.TrimSpace(name+" "+version), maxClient)
}

// OriginEnv carries an origin to the homebutler on another server. It is an
// environment variable and not a flag because a release that does not know a
// flag refuses the command, and one that does not know a variable runs it.
const OriginEnv = "HOMEBUTLER_ORIGIN"

// maxOrigin is far more than Encode produces.
const maxOrigin = 4096

// Encode is the origin as OriginEnv carries it.
func (o Origin) Encode() string {
	b, err := json.Marshal(o.clean())
	if err != nil {
		return ""
	}
	return string(b)
}

// CLIOrigin is the origin of a command run from the command line: this command
// line, or the one another homebutler sent here over SSH. Whoever can run the
// command can set the variable, so it says what the caller said, as a client's
// name does. A value that is not an origin is ignored. An approval that is not
// a string is left out alone: without the rest, an agent's action would read as
// one typed here.
func CLIOrigin() Origin {
	raw := os.Getenv(OriginEnv)
	if raw == "" || len(raw) > maxOrigin {
		return Origin{Via: ViaCLI}
	}
	var sent struct {
		Origin
		ApprovedBy json.RawMessage `json:"approved_by"`
	}
	if err := json.Unmarshal([]byte(raw), &sent); err != nil || !knownVia(sent.Via) {
		return Origin{Via: ViaCLI}
	}
	o := sent.Origin
	if json.Unmarshal(sent.ApprovedBy, &o.ApprovedBy) != nil {
		o.ApprovedBy = ""
	}
	o.Remote = true
	return o.clean()
}

func knownVia(v Via) bool {
	for _, known := range Vias() {
		if v == known {
			return true
		}
	}
	return false
}
