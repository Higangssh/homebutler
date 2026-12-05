package mcp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
)

// Prepare is the gate the chat shares with tools/call. What it says a call's
// risk is decides whether the chat runs it or asks first, so report with
// no_save has to come out as the read it is at every ceiling, and report
// without it as the write it is.
func TestPrepareSaysWhatACallDoes(t *testing.T) {
	cases := []struct {
		ceiling capability.Risk
		tool    string
		args    map[string]any
		want    capability.Risk
		noSave  bool
	}{
		{capability.RiskRead, "report", nil, capability.RiskRead, true},
		{capability.RiskWrite, "report", nil, capability.RiskWrite, false},
		{capability.RiskWrite, "report", map[string]any{"no_save": true}, capability.RiskRead, true},
		{capability.RiskDestructive, "report", map[string]any{"no_save": false}, capability.RiskWrite, false},
		{capability.RiskWrite, "docker_restart", map[string]any{"name": "nginx"}, capability.RiskWrite, false},
		{capability.RiskDestructive, "docker_stop", map[string]any{"name": "nginx"}, capability.RiskDestructive, false},
		{capability.RiskDestructive, "no_such_tool", nil, capability.RiskDestructive, false},
	}
	for _, tc := range cases {
		s, _ := newTestServer()
		if err := s.SetMaxRisk(tc.ceiling); err != nil {
			t.Fatal(err)
		}
		call, err := s.Prepare(tc.tool, tc.args)
		if err != nil {
			t.Fatalf("%s under %s: %v", tc.tool, tc.ceiling, err)
		}
		if call.Risk != tc.want {
			t.Errorf("%s %v under %s is %s, want %s", tc.tool, tc.args, tc.ceiling, call.Risk, tc.want)
		}
		if got := call.Args["no_save"] == true; got != tc.noSave {
			t.Errorf("%s %v under %s: no_save=%v", tc.tool, tc.args, tc.ceiling, call.Args["no_save"])
		}
	}
}

// Check is what a caller that asks a person first uses so nobody approves a
// call that would only fail. tools/call does not use it: an unknown name still
// reaches executeTool and gets that answer, as it always has.
func TestCheckRefusesWhatCouldNotRun(t *testing.T) {
	s, out := newTestServer()
	s.cfg.Servers = []config.ServerConfig{{Name: "rpi5", Host: "192.168.1.5"}, {Name: "here", Local: true}}
	cases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"no_such_tool", nil, "unknown tool: no_such_tool"},
		{"docker_restart", map[string]any{"name": "-rf"}, "invalid container name"},
		{"docker_restart", map[string]any{"name": "nginx", "server": "nosuch"}, `server "nosuch" not found in config`},
		{"proxmox_guests", map[string]any{"server": "rpi5"}, "use endpoint"},
		{"docker_restart", map[string]any{"name": "nginx", "server": "rpi5"}, ""},
		{"docker_restart", map[string]any{"name": "nginx", "server": "here"}, ""},
		{"system_status", nil, ""},
		{"docker_restart", map[string]any{"name": "nginx", "Risk": "read"}, `tool "docker_restart" has no argument "Risk"`},
	}
	for _, tc := range cases {
		err := s.Check(Call{Tool: tc.tool, Args: tc.args})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s %v: %v", tc.tool, tc.args, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s %v: got %v, want %q", tc.tool, tc.args, err, tc.want)
		}
	}

	resp := sendAndReceive(t, s, out, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`)
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"text":"unknown tool: no_such_tool"`) || !strings.Contains(string(raw), `"isError":true`) {
		t.Errorf("tools/call answer for an unknown name changed: %s", raw)
	}
}

func TestPrepareRefusesAboveTheCeiling(t *testing.T) {
	s, _ := newTestServer()
	if err := s.SetMaxRisk(capability.RiskRead); err != nil {
		t.Fatal(err)
	}
	_, err := s.Prepare("docker_restart", map[string]any{"name": "nginx"})
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("want a *Refusal, got %v", err)
	}
	if r.Tool != "docker_restart" || r.Risk != capability.RiskWrite || r.MaxRisk != capability.RiskRead {
		t.Errorf("refusal %+v", r)
	}
}
