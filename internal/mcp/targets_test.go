package mcp

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"

	"github.com/Higangssh/homebutler/internal/config"
)

// Every registry entry declares at least one target. Proxmox is an API target,
// not the local machine or an SSH server, so its tools deliberately declare
// only capability.TargetProxmox.
func TestEveryCapabilityDeclaresATarget(t *testing.T) {
	for _, c := range capability.Registry {
		if len(c.Targets) == 0 {
			t.Errorf("tool %q declares no targets", c.Tool.Name)
			continue
		}
		if !c.Supports(capability.TargetLocal) && !c.Supports(capability.TargetProxmox) {
			t.Errorf("tool %q declares neither capability.TargetLocal nor capability.TargetProxmox", c.Tool.Name)
		}
		for _, k := range c.Targets {
			switch k {
			case capability.TargetLocal, capability.TargetServer, capability.TargetProxmox:
			default:
				t.Errorf("tool %q declares unknown target %q", c.Tool.Name, k)
			}
		}
	}
}

// The registry now gates remote routing, so what it claims and what
// executeRemote can actually build have to be the same set. They agreed by
// coincidence before this change; this is what makes that structural.
//
// Reading the source rather than calling executeRemote keeps the check free of
// an SSH connection: the argv mapping is a compile-time switch, so its cases
// are the complete list of tools that have a remote command.
func TestRegistryTargetsMatchRemoteArgvMapping(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatalf("reading server.go: %v", err)
	}

	fn := regexp.MustCompile(`(?s)func \(s \*Server\) executeRemote\(.*?\n\tout, err := runRemote`)
	body := fn.Find(src)
	if body == nil {
		t.Fatal("could not locate the executeRemote argv switch; update this test if it moved")
	}

	mapped := map[string]bool{}
	for _, m := range regexp.MustCompile(`case "([a-z_]+)":`).FindAllSubmatch(body, -1) {
		mapped[string(m[1])] = true
	}
	if len(mapped) == 0 {
		t.Fatal("found no case arms in executeRemote; the regex above needs updating")
	}

	for _, c := range capability.Registry {
		claims := c.Supports(capability.TargetServer)
		switch {
		case claims && !mapped[c.Tool.Name]:
			t.Errorf("%q declares capability.TargetServer but executeRemote has no argv mapping for it, so pointing it at a server fails after the gate lets it through", c.Tool.Name)
		case !claims && mapped[c.Tool.Name]:
			t.Errorf("%q has an argv mapping in executeRemote but does not declare capability.TargetServer, so the gate now rejects it and the mapping is dead", c.Tool.Name)
		}
	}

	for name := range mapped {
		if _, ok := capability.For(name); !ok {
			t.Errorf("executeRemote maps %q, which is not in the capability registry", name)
		}
	}
}

func TestCapabilityForUnknownTool(t *testing.T) {
	if _, ok := capability.For("no_such_tool"); ok {
		t.Error("capabilityFor returned a capability for an unregistered tool")
	}
}

// The gate has to reject before routing, not after. network_scan reads the
// local network and has no remote path; pointing it at a server must fail on
// the registry rather than travelling to executeRemote and falling through the
// argv switch, which is where the decision used to live.
func TestPointingALocalOnlyToolAtAServerIsRejected(t *testing.T) {
	cfg := &config.Config{
		Servers: []config.ServerConfig{
			{Name: "pve1", Host: "192.0.2.1", Local: false},
		},
	}
	s := NewServer(cfg, "test")

	_, err := s.executeTool("network_scan", map[string]any{"server": "pve1"})
	if err == nil {
		t.Fatal("expected network_scan pointed at a remote server to be rejected")
	}
	if !strings.Contains(err.Error(), "cannot be pointed at a server") {
		t.Errorf("rejection should name the reason, got: %v", err)
	}

	// The rejection must come from the registry, not from a failed SSH attempt.
	if strings.Contains(err.Error(), "no remote command mapping") {
		t.Error("rejected inside executeRemote; the gate did not run first")
	}
}

func TestUnknownServerStillReportedBeforeTheGate(t *testing.T) {
	s := NewServer(&config.Config{}, "test")
	_, err := s.executeTool("docker_list", map[string]any{"server": "nope"})
	if err == nil || !strings.Contains(err.Error(), "not found in config") {
		t.Errorf("an unknown server should be reported as such, got: %v", err)
	}
}

// config_validate answers "is the config this server is running on valid".
// Pointing it at a remote would answer about a different file, so the registry
// declares it local-only and the gate has to enforce that.
func TestConfigValidateCannotBePointedAtAServer(t *testing.T) {
	c, ok := capability.For("config_validate")
	if !ok {
		t.Fatal("config_validate is not registered")
	}
	if c.Supports(capability.TargetServer) {
		t.Error("config_validate must not declare capability.TargetServer; it would validate a different file than the one asked about")
	}

	s := NewServer(&config.Config{
		Servers: []config.ServerConfig{{Name: "pve1", Host: "192.0.2.1"}},
	}, "test")
	if _, err := s.executeTool("config_validate", map[string]any{"server": "pve1"}); err == nil {
		t.Error("expected config_validate pointed at a server to be rejected")
	}
}

func named(t *testing.T, name string) {
	t.Helper()
	was := hostname
	hostname = func() (string, error) { return name, nil }
	t.Cleanup(func() { hostname = was })
}

// The machine homebutler runs on answers to its own name.
func TestTheNameOfThisMachineIsThisMachine(t *testing.T) {
	named(t, "homelab.lan")
	s := NewServer(&config.Config{Servers: []config.ServerConfig{{Name: "me", Local: true}}}, "test", false)
	for _, name := range []string{"homelab", "Homelab.LAN", "me"} {
		if srv := s.findServer(name); srv == nil || !srv.Local {
			t.Errorf("%s: %+v", name, srv)
		}
	}
	for _, name := range []string{"", "home", "homelab.other", "lan", "homelab\u212a", "homel\u0430b"} {
		if srv := s.findServer(name); srv != nil {
			t.Errorf("%q: %+v", name, srv)
		}
	}
	call, err := s.CheckStrict(Call{Tool: "docker_restart", Args: map[string]any{"name": "web", "server": "homelab"}})
	if err != nil || s.runsOn(call) != "" {
		t.Errorf("%+v, %v, runs on %q", call, err, s.runsOn(call))
	}

	if err := NewServer(nil, "test", false).Check(call); err != nil {
		t.Errorf("without a config: %v", err)
	}
}

// A name close to that of another server, or that another server may have
// too, is not taken for this machine: a stop would land on the wrong one.
func TestAHostnameIsNotGuessedAtWhenThereAreOtherServers(t *testing.T) {
	named(t, "nas")
	s := NewServer(&config.Config{Servers: []config.ServerConfig{{Name: "NAS", Host: "192.0.2.1"}, {Name: "nas2", Host: "192.0.2.2"}}}, "test", false)
	for _, name := range []string{"nas", "Nas"} {
		_, err := s.CheckStrict(Call{Tool: "docker_stop", Args: map[string]any{"name": "vault", "server": name}})
		if err == nil || !strings.Contains(err.Error(), "It names: NAS, nas2.") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if srv := s.findServer("NAS"); srv == nil || srv.Local {
		t.Errorf("%+v", srv)
	}
}

// Another name is refused, with the names there are.
func TestAnUnknownServerSaysWhichThereAre(t *testing.T) {
	named(t, "pi")
	for _, tc := range []struct {
		servers []config.ServerConfig
		want    string
	}{
		{nil, "It names none."},
		{[]config.ServerConfig{{Name: "nas", Host: "192.0.2.1"}, {Name: "vps", Host: "192.0.2.2"}}, "It names: nas, vps."},
	} {
		s := NewServer(&config.Config{Servers: tc.servers}, "test", false)
		_, err := s.Execute(Call{Tool: "docker_inspect", Args: map[string]any{"name": "web", "server": "homelab"}})
		if err == nil || !strings.Contains(err.Error(), `server "homelab" not found in config. `+tc.want) || !strings.Contains(err.Error(), `runs on, "pi":`) {
			t.Errorf("%v", err)
		}
	}
}
