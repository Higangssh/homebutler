package mcp

import (
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
)

// askable is a call of every tool above read as an agent would send it, with
// each argument the tool takes. A person who is asked to approve a call reads
// every argument in Telegram, and each is written to an audit file, so putting
// one here says that it never holds a secret. One that does cannot be asked
// about as it is, and needs a rule in CheckStrict instead of a line here.
var askable = map[string]string{
	"docker_restart":         `{"name":"web","server":"pi"}`,
	"docker_stop":            `{"name":"web","server":"pi"}`,
	"wake":                   `{"target":"nas","broadcast":"192.0.2.255"}`,
	"report":                 `{"keep":30,"no_save":true,"server":"pi"}`,
	"watch_check":            `{"server":"pi"}`,
	"watch_add":              `{"container":"web","kind":"systemd","unit":"nginx","server":"pi"}`,
	"watch_remove":           `{"container":"web","server":"pi"}`,
	"notify_test":            `{"server":"pi"}`,
	"backup_create":          `{"service":"web","project":"paper","to":"/backups","exclude":["/srv/media","/srv/a, b"],"no_pause":false,"server":"pi"}`,
	"backup_drill":           `{"app":"plex","all":false,"archive":"/backups/a.tar.gz","server":"pi"}`,
	"backup_restore":         `{"archive":"/backups/a.tar.gz","service":"web","server":"pi"}`,
	"install_app":            `{"app":"plex","port":8080}`,
	"install_uninstall":      `{"app":"plex"}`,
	"install_update":         `{"app":"plex","dry_run":false}`,
	"install_purge":          `{"app":"plex"}`,
	"proxmox_guest_start":    `{"endpoint":"pve","node":"pve1","type":"qemu","vmid":100,"confirm":true}`,
	"proxmox_guest_reboot":   `{"endpoint":"pve","node":"pve1","type":"qemu","vmid":100,"confirm":true}`,
	"proxmox_guest_shutdown": `{"endpoint":"pve","node":"pve1","type":"lxc","vmid":100,"confirm":true}`,
}

func decodeArgs(t *testing.T, raw string) map[string]any {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return args
}

func TestEveryArgumentThatIsAskedAboutIsDecided(t *testing.T) {
	left := maps.Clone(askable)
	for _, c := range capability.Registry {
		if c.Risk == capability.RiskRead {
			continue
		}
		raw, ok := askable[c.Tool.Name]
		if !ok {
			t.Errorf("%s is %s and not in askable", c.Tool.Name, c.Risk)
			continue
		}
		delete(left, c.Tool.Name)
		decided := slices.Sorted(maps.Keys(decodeArgs(t, raw)))
		if declared := slices.Sorted(maps.Keys(c.Tool.InputSchema.Properties)); !slices.Equal(decided, declared) {
			t.Errorf("%s takes %v, and askable has %v: does the new one ever hold a secret?", c.Tool.Name, declared, decided)
		}
	}
	for name := range left {
		t.Errorf("%s is in askable and is no tool above read", name)
	}
}

// sent is what an agent can put in an argument, as JSON.
var sent = []string{
	`"web"`, `"pi"`, `"/a, b"`, `"a b"`, `""`, `" "`, `"true"`, `"false"`, `"1"`, `"3.7"`, `"0x10"`, `"null"`, `"<nil>"`, `"[a]"`,
	`"plex"`, `"AA:BB:CC:DD:EE:FF"`, `"/backups/\u0430.tar.gz"`, `"\u0430"`, `"/a\u0301b"`, `"/tmp/x\u0338y"`, `"\uff0d\uff0dall"`, `"\uac70\uc2e4"`, `"a\u007f"`,
	`"-"`, `"--all"`, `"-1"`, `"docker"`, `"pm2"`, `"qemu"`, `"lxc"`, `"QEMU"`,
	`0`, `-0`, `1`, `1.0`, `8080`, `1e3`, `3.7`, `-1`, `-3.7`, `9007199254740991`, `9007199254740993`, `9223372036854775807`, `9223372036854775808`, `1e21`, `1e300`,
	`true`, `false`, `null`, `{}`, `{"a":"b"}`,
	`[]`, `["a"]`, `["a","b"]`, `["a",5]`, `["a",""]`, `["a",null]`, `["-a"]`, `["a","--all"]`, `[["a"]]`, `[true]`,
}

// strictServer has in its config what askable names.
func strictServer() *Server {
	s, _ := newTestServer()
	s.cfg.Servers = []config.ServerConfig{{Name: "pi", Host: "192.0.2.4"}, {Name: "here", Local: true}}
	s.cfg.Proxmox = []config.ProxmoxConfig{{Name: "pve", ActionTokenID: "a@pve!b", ActionToken: "fixture"}, {Name: "readonly"}}
	return s
}

// Every argument of every tool above read gets every value above. Where the
// call passes, what the tool reads is what a person was shown, whichever way
// the tool reads it, and what was left out of it reads as never sent.
func TestWhatIsShownIsWhatRuns(t *testing.T) {
	s := strictServer()
	for _, raw := range sent { // so that no value is refused for not being in the config
		if name, ok := decodeArgs(t, `{"v":`+raw+`}`)["v"].(string); ok && name != "" {
			s.cfg.Servers = append(s.cfg.Servers, config.ServerConfig{Name: name, Host: "192.0.2.4"})
			s.cfg.Proxmox = append(s.cfg.Proxmox, config.ProxmoxConfig{Name: name, ActionTokenID: "a@pve!b", ActionToken: "fixture"})
			s.cfg.Wake = append(s.cfg.Wake, config.WakeTarget{Name: name, MAC: "AA:BB:CC:DD:EE:FF"})
		}
	}
	for _, c := range capability.Registry {
		if c.Risk == capability.RiskRead {
			continue
		}
		tool := c.Tool.Name
		if _, err := s.CheckStrict(Call{Tool: tool, Args: decodeArgs(t, askable[tool])}); err != nil {
			t.Errorf("an ordinary call is refused: %v", err)
		}
		for arg, p := range c.Tool.InputSchema.Properties {
			passed := 0
			for _, raw := range sent {
				args := decodeArgs(t, askable[tool])
				args[arg] = decodeArgs(t, `{"v":`+raw+`}`)["v"]
				call, err := s.CheckStrict(Call{Tool: tool, Args: args})
				if err != nil {
					continue
				}
				args = call.Args
				if _, kept := args[arg]; !kept {
					if raw != `null` && raw != `""` && (arg != "no_pause" || raw != `false`) {
						t.Errorf("%s %s=%s is left out", tool, arg, raw)
					}
					continue
				}
				passed++
				if text, _ := args[arg].(string); !slices.Contains(configNames, arg) && !regexp.MustCompile(`^[ -~]*$`).MatchString(text) {
					t.Errorf("%s %s=%s passes", tool, arg, raw)
				}
				shown, err := json.Marshal(args[arg])
				if err != nil {
					t.Fatal(err)
				}
				for how, read := range readings(tool, arg, p.Type, args) {
					if got, _ := json.Marshal(read); string(got) != string(shown) {
						t.Errorf("%s %s=%s is shown as %s, and %s reads %s", tool, arg, raw, shown, how, got)
					}
				}
			}
			if passed == 0 {
				t.Errorf("%s %s takes none of the values, so this proves nothing about it", tool, arg)
			}
		}
	}
}

// readings is every way a tool reads an argument of this type.
func readings(tool, arg, kind string, args map[string]any) map[string]any {
	out := map[string]any{}
	switch kind {
	case "string":
		out["stringArg"] = stringArg(args, arg)
	case "integer":
		out["stringArg"] = json.Number(stringArg(args, arg)) // install_app's port
		out["intArg"] = intArg(args, arg, -12345)
	case "boolean":
		out["boolArg"] = boolArg(args, arg)
	case "array":
		out["stringSliceArg"] = append([]string{}, stringSliceArg(args, arg)...)
	}
	if strings.HasPrefix(tool, "proxmox_") {
		switch kind {
		case "string":
			out["strictProxmoxStringArg"], _ = strictProxmoxStringArg(args, arg)
		case "integer":
			out["strictProxmoxVMID"], _ = strictProxmoxVMID(args)
		}
	}
	return out
}

// Each is refused with the argument and the rule in the answer, because the
// agent that reads it has to know what to send instead.
func TestCheckStrictNamesTheArgumentAndTheRule(t *testing.T) {
	s := strictServer()
	const guest = `{"endpoint":"pve","node":"pve1","type":"qemu","vmid":100`
	for _, c := range []struct{ tool, args, want string }{
		{"docker_restart", `{"name":["a"]}`, `tool "docker_restart": argument "name" must be a string`},
		{"docker_restart", `{"name":5}`, `argument "name" must be a string`},
		{"docker_restart", `{"name":null}`, `argument "name" is required`},
		{"docker_restart", `{"name":"web","Risk":null}`, `tool "docker_restart" has no argument "Risk"`},
		{"docker_restart", `{"name":"--all"}`, `argument "name" must not start with "-"`},
		{"docker_restart", `{}`, `argument "name" is required`},
		{"docker_restart", `{"name":""}`, `argument "name" is required`},
		{"backup_restore", `{"archive":" "}`, `argument "archive" is required`},
		{"docker_restart", `{"name":"web","Risk":"read"}`, `tool "docker_restart" has no argument "Risk"`},
		{"wake", `{"target":"desktop","server":"here"}`, `tool "wake" has no argument "server"`},
		{"install_update", `{"app":"plex","dry_run":"true"}`, `argument "dry_run" must be true or false`},
		{"install_app", `{"app":"plex","port":3.7}`, `argument "port" must be a whole number`},
		{"install_app", `{"app":"plex","port":"8080"}`, `argument "port" must be a whole number`},
		{"install_app", `{"app":"plex","port":-1}`, `argument "port" must not be negative`},
		{"install_app", `{"app":"plex","port":1e300}`, `argument "port" is too large`},
		{"backup_create", `{"exclude":["/a",5]}`, `item 2 of argument "exclude" must be a string`},
		{"backup_create", `{"exclude":["/a",""]}`, `item 2 of argument "exclude" must not be empty`},
		{"backup_create", `{"exclude":["--all"]}`, `item 1 of argument "exclude" must not start with "-"`},
		{"backup_create", `{"exclude":"/a"}`, `argument "exclude" must be a list`},
		{"watch_add", `{"container":"web","kind":"cron"}`, `argument "kind" must be one of docker, systemd, pm2`},
		{"proxmox_guest_start", guest + `}`, `argument "confirm" is required`},
		{"proxmox_guest_reboot", guest + `,"confirm":false}`, `argument "confirm" must be true`},
		{"proxmox_guest_shutdown", guest + `,"confirm":"true"}`, `argument "confirm" must be true or false`},
		{"no_such_tool", `{}`, "unknown tool: no_such_tool"},
		// Characters that look like others.
		{"backup_restore", `{"archive":"/backups/\u0430.tar.gz"}`, `argument "archive" must be printable ASCII`},
		{"backup_create", `{"to":"/a\u0301b"}`, `argument "to" must be printable ASCII`},
		{"backup_create", `{"exclude":["/a","/\u0430"]}`, `argument "exclude" must be printable ASCII`},
		{"backup_create", `{"service":"w\u0435b"}`, `argument "service" must be printable ASCII`},
		// A name in the config is exact, in whatever script the owner wrote it.
		{"docker_restart", `{"name":"web","server":"p\u0456"}`, "not found in config"},
		{"wake", `{"target":"n\u0430s"}`, "invalid MAC address"},
		{"proxmox_guest_start", `{"endpoint":"pv\u0435","node":"pve1","type":"qemu","vmid":100,"confirm":true}`, "not found in config"},
		// What would run as something else than it says.
		{"report", `{"keep":0}`, `tool "report": argument "keep" must be at least 1`},
		{"report", `{"keep":1}`, ""},
		{"report", `{}`, ""},
		{"backup_drill", `{"all":true,"app":"plex","server":"pi"}`, `argument "app" cannot be sent with all: true`},
		{"backup_drill", `{"all":true,"archive":"/backups/a.tar.gz"}`, ""},
		// What could only fail.
		{"backup_drill", `{"server":"pi"}`, `argument "app" is required, or all: true`},
		{"backup_drill", `{"app":"nosuch"}`, "no health check defined"},
		{"backup_drill", `{"app":"nosuch","server":"here"}`, "no health check defined"},
		{"backup_drill", `{"app":"newer-there","server":"pi"}`, ""},
		{"wake", `{"target":"not-a-mac"}`, "invalid MAC address"},
		{"wake", `{"target":"AA:BB:CC:DD:EE:FF"}`, ""},
		{"watch_add", `{"container":"a b;c"}`, `argument "container" is not a valid name`},
		{"watch_add", `{"container":"web","unit":"a b"}`, `argument "unit" is not a valid name`},
		{"install_app", `{"app":"nosuch"}`, "unknown app"},
		{"install_app", `{"app":"plex","port":0}`, "invalid port 0"},
		{"install_app", `{"app":"plex","port":65536}`, "invalid port 65536"},
		{"install_uninstall", `{"app":"../../x"}`, "invalid app name"},
		{"install_update", `{"app":"../../x"}`, "invalid app name"},
		{"install_purge", `{"app":"../../x"}`, "invalid app name"},
		{"proxmox_guest_start", `{"endpoint":"pve","node":"pve1","type":"qemu","vmid":0,"confirm":true}`, "VMID must be between"},
		{"proxmox_guest_shutdown", `{"endpoint":"pve","node":"pve1","type":"qemu","vmid":9007199254740991,"confirm":true}`, "VMID must be between"},
		{"proxmox_guest_reboot", `{"endpoint":"readonly","node":"pve1","type":"qemu","vmid":100,"confirm":true}`, "no action credential configured"},
		// What Check refuses.
		{"docker_restart", `{"name":"web;ls"}`, "invalid container name"},
		{"docker_restart", `{"name":"web","server":"nosuch"}`, `server "nosuch" not found in config`},
		{"docker_restart", `{"name":"web","server":"here"}`, ""},
		{"notify_test", `{}`, ""},
	} {
		_, err := s.CheckStrict(Call{Tool: c.tool, Args: decodeArgs(t, c.args)})
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s %s: %v", c.tool, c.args, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %s: got %v, want %q", c.tool, c.args, err, c.want)
		}
	}
	if _, err := s.CheckStrict(Call{Tool: "watch_check"}); err != nil {
		t.Errorf("a call with no arguments at all: %v", err)
	}
	// A server without a config has no name to hold these to.
	s = NewServer(nil, "test")
	for tool, args := range map[string]string{"wake": `{"target":"n\u0430s"}`, "proxmox_guest_start": askable["proxmox_guest_start"]} {
		if _, err := s.CheckStrict(Call{Tool: tool, Args: decodeArgs(t, args)}); err == nil {
			t.Errorf("%s passes without a config", tool)
		}
	}
}

// What a client sends for an argument it has no value for is neither shown nor
// run, and the call given stays as it came.
func TestAnArgumentThatSaysNothingIsLeftOut(t *testing.T) {
	saved := runRemote
	t.Cleanup(func() { runRemote = saved })
	var ran []string
	runRemote = func(_ *config.ServerConfig, args ...string) ([]byte, error) {
		ran = args
		return []byte(`{}`), nil
	}
	s := strictServer()
	for _, c := range []struct {
		tool, args, want string
		ran              []string
	}{
		{"watch_add", `{"container":"web","kind":"","unit":"","server":"pi"}`, `{"container":"web","server":"pi"}`,
			[]string{"watch", "add", "web", "--json", "--kind", "docker"}},
		{"watch_add", `{"container":"web","kind":null,"unit":null,"server":"pi"}`, `{"container":"web","server":"pi"}`,
			[]string{"watch", "add", "web", "--json", "--kind", "docker"}},
		{"backup_create", `{"service":null,"to":"","exclude":null,"no_pause":false,"server":"pi"}`, `{"server":"pi"}`, []string{"backup", "--json"}},
		{"backup_create", `{"no_pause":true,"server":"pi"}`, `{"no_pause":true,"server":"pi"}`, []string{"backup", "--json", "--no-pause"}},
		{"backup_drill", `{"app":"","all":true,"server":"pi"}`, `{"all":true,"server":"pi"}`, []string{"backup", "drill", "--json", "--all"}},
		{"report", `{"keep":null,"no_save":false,"server":"pi"}`, `{"no_save":false,"server":"pi"}`, []string{"report", "--json", "--keep", "30"}},
		{"install_app", `{"app":"plex","port":null}`, `{"app":"plex"}`, nil},
		{"install_app", `{"app":"plex","port":""}`, `{"app":"plex"}`, nil},
		{"install_update", `{"app":"plex","dry_run":null}`, `{"app":"plex"}`, nil},
		{"docker_restart", `{"name":"web","server":null}`, `{"name":"web"}`, nil},
		{"docker_restart", `{"name":"web","server":""}`, `{"name":"web"}`, nil},
	} {
		given := decodeArgs(t, c.args)
		call, err := s.CheckStrict(Call{Tool: c.tool, Args: given, Risk: capability.RiskWrite})
		if err != nil {
			t.Errorf("%s %s: %v", c.tool, c.args, err)
			continue
		}
		if !reflect.DeepEqual(call, Call{Tool: c.tool, Args: decodeArgs(t, c.want), Risk: capability.RiskWrite}) {
			t.Errorf("%s %s: shown as %+v, want %s", c.tool, c.args, call, c.want)
		}
		if !reflect.DeepEqual(given, decodeArgs(t, c.args)) {
			t.Errorf("%s: the arguments given became %v", c.tool, given)
		}
		if c.ran == nil {
			continue // answered here, by docker
		}
		if _, err := s.Execute(call); err != nil || !reflect.DeepEqual(ran, c.ran) {
			t.Errorf("%s %s: ran %v, want %v: %v", c.tool, c.args, ran, c.ran, err)
		}
	}
}

// The demo answers for names its empty config does not have.
func TestTheDemoCanBeAskedAbout(t *testing.T) {
	s := NewServer(&config.Config{}, "test", true)
	for _, tool := range []string{"wake", "proxmox_guest_start"} {
		if _, err := s.CheckStrict(Call{Tool: tool, Args: decodeArgs(t, askable[tool])}); err != nil {
			t.Errorf("%s: %v", tool, err)
		}
	}
}

// The chat goes through Check and not CheckStrict, and Check takes what it
// took: what the chat proposes and refuses does not change.
func TestCheckTakesWhatItTook(t *testing.T) {
	s := strictServer()
	for tool, args := range map[string]string{
		"report":              `{"keep":0}`,
		"backup_drill":        `{"all":true,"app":"plex"}`,
		"backup_restore":      `{"archive":"/backups/\u0430.tar.gz"}`,
		"wake":                `{"target":"not-a-mac"}`,
		"watch_add":           `{"container":"a b;c"}`,
		"install_purge":       `{"app":"../../x"}`,
		"proxmox_guest_start": `{"vmid":0}`,
	} {
		if err := s.Check(Call{Tool: tool, Args: decodeArgs(t, args)}); err != nil {
			t.Errorf("%s: %v", tool, err)
		}
	}
}

// A tool with an argument of a kind nothing here reads is refused until
// somebody says how it is checked.
func TestAnArgumentOfAnUnknownKindIsRefused(t *testing.T) {
	for _, p := range []capability.Property{{Type: "object"}, {Type: "number"}, {}, {Type: "array"}} {
		for _, v := range []any{map[string]any{}, 1.5, "a", []any{"a"}, nil} {
			if matches("it", p, v) == nil {
				t.Errorf("%#v passes as %q", v, p.Type)
			}
		}
	}
}

// Nothing in tools/call asks a person yet, so it goes on taking what it always
// took: a number sent as a string, and one path where a list belongs.
func TestAToolCallIsNotCheckedStrictly(t *testing.T) {
	saved := runRemote
	t.Cleanup(func() { runRemote = saved })
	var ran []string
	runRemote = func(_ *config.ServerConfig, args ...string) ([]byte, error) {
		ran = args
		return []byte(`{}`), nil
	}
	s, out := newTestServer()
	s.cfg.Servers = []config.ServerConfig{{Name: "pi", Host: "192.0.2.4"}}
	sendAndReceive(t, s, out, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"backup_create","arguments":{"exclude":"/a","no_pause":"true","server":"pi"}}}`)
	if want := []string{"backup", "--json", "--exclude=/a", "--no-pause"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("ran %v, want %v", ran, want)
	}
}
