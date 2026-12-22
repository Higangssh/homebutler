package chat

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
)

func TestACallThatCannotBeShownNamesTheArgument(t *testing.T) {
	const hidden, ok = "a\u202eb", "web"
	for _, c := range []struct {
		what, tool, command string
		args                map[string]any
		arg, logged         string
	}{
		{"an argument", "docker_stop", "", map[string]any{"name": hidden, "server": ok}, "name", "control or formatting characters"},
		{"inside a list", "backup_create", "", map[string]any{"exclude": []any{ok, hidden}}, "exclude", "control or formatting characters"},
		{"two spaces", "docker_stop", "", map[string]any{"name": "a  b"}, "name", "control or formatting characters"},
		{"an argument's name", "docker_stop", "", map[string]any{hidden: ok}, "", "control or formatting characters"},
		{"the tool", hidden, "", nil, "", "control or formatting characters"},
		{"the command", "docker_stop", hidden, nil, "", "control or formatting characters"},
		{"a long command", "docker_stop", strings.Repeat("a", maxCommandRunes+1), nil, "", "too long to show"},
		{"a long tool", strings.Repeat("a", maxCommandRunes+1), "", nil, "", "too long to show"},
	} {
		_, why := shownWhole(c.tool, c.command, c.args)
		if why == nil || why.arg != c.arg || why.logged != c.logged || why.said == "" {
			t.Errorf("%s: %+v", c.what, why)
		}
	}
}

// Nothing is cut to fit: the arguments pass at the limit and are refused one
// byte past it, and the audit log has what was refused for its length.
func TestArgumentsAreShownWholeOrNotAtAll(t *testing.T) {
	of := func(bytes int) map[string]any {
		return map[string]any{"name": strings.Repeat("a", bytes-len(`{"name":""}`))}
	}
	if shown, why := shownWhole("docker_stop", "", of(maxArgsBytes)); why != nil || len(shown) != maxArgsBytes {
		t.Errorf("%d bytes at the limit: %+v", len(shown), why)
	}
	if _, why := shownWhole("docker_stop", "", of(maxArgsBytes+1)); why == nil {
		t.Error("one byte past the limit is shown")
	}

	h := newHarness(t, capability.RiskDestructive)
	v := h.bot.vet("docker_stop", of(maxArgsBytes+1), "")
	if v.refused != "the request is longer than a proposal can show in full." || v.logged != "too long to show" || len(v.args) != maxArgsBytes+1 {
		t.Errorf("too long: %+v", v)
	}
	v = h.bot.vet("docker_stop", map[string]any{"name": "a\u202eb"}, "")
	if v.refused != "the request contains control or formatting characters, which would make the proposal read differently from what runs." ||
		v.logged != "control or formatting characters" || v.args != nil {
		t.Errorf("formatting characters: %+v", v)
	}
}
