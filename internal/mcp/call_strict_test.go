package mcp

import (
	"encoding/json"
	"maps"
	"reflect"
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
	"wake":                   `{"target":"desktop","broadcast":"192.0.2.255"}`,
	"report":                 `{"keep":30,"no_save":true,"server":"pi"}`,
	"watch_check":            `{"server":"pi"}`,
	"watch_add":              `{"container":"web","kind":"systemd","unit":"nginx","server":"pi"}`,
	"watch_remove":           `{"container":"web","server":"pi"}`,
	"notify_test":            `{"server":"pi"}`,
	"backup_create":          `{"service":"web","to":"/backups","exclude":["/srv/media","/srv/a, b"],"no_pause":false,"server":"pi"}`,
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
	`"-"`, `"--all"`, `"-1"`, `"docker"`, `"pm2"`, `"qemu"`, `"lxc"`, `"QEMU"`,
	`0`, `-0`, `1`, `1.0`, `8080`, `1e3`, `3.7`, `-1`, `-3.7`, `9007199254740991`, `9007199254740993`, `9223372036854775807`, `9223372036854775808`, `1e21`, `1e300`,
	`true`, `false`, `null`, `{}`, `{"a":"b"}`,
	`[]`, `["a"]`, `["a","b"]`, `["a",5]`, `["a",""]`, `["a",null]`, `["-a"]`, `["a","--all"]`, `[["a"]]`, `[true]`,
}

// Every argument of every tool above read gets every value above. Where the
// call passes, what the tool reads is what a person was shown, whichever way
// the tool reads it.
func TestWhatIsShownIsWhatRuns(t *testing.T) {
	s, _ := newTestServer()
	for _, raw := range sent { // so that no value is refused for being no server
		if name, ok := decodeArgs(t, `{"v":`+raw+`}`)["v"].(string); ok && name != "" {
			s.cfg.Servers = append(s.cfg.Servers, config.ServerConfig{Name: name, Host: "192.0.2.4"})
		}
	}
	for _, c := range capability.Registry {
		if c.Risk == capability.RiskRead {
			continue
		}
		tool := c.Tool.Name
		if err := s.CheckStrict(Call{Tool: tool, Args: decodeArgs(t, askable[tool])}); err != nil {
			t.Errorf("an ordinary call is refused: %v", err)
		}
		for arg, p := range c.Tool.InputSchema.Properties {
			passed := 0
			for _, raw := range sent {
				args := decodeArgs(t, askable[tool])
				args[arg] = decodeArgs(t, `{"v":`+raw+`}`)["v"]
				if s.CheckStrict(Call{Tool: tool, Args: args}) != nil {
					continue
				}
				passed++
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
	s, _ := newTestServer()
	s.cfg.Servers = []config.ServerConfig{{Name: "pi", Host: "192.0.2.4"}, {Name: "here", Local: true}}
	const guest = `{"endpoint":"pve","node":"pve1","type":"qemu","vmid":100`
	for _, c := range []struct{ tool, args, want string }{
		{"docker_restart", `{"name":["a"]}`, `tool "docker_restart": argument "name" must be a string`},
		{"docker_restart", `{"name":5}`, `argument "name" must be a string`},
		{"docker_restart", `{"name":"web","server":null}`, `argument "server" must be a string`},
		{"docker_restart", `{"name":"--all"}`, `argument "name" must not start with "-"`},
		{"docker_restart", `{}`, `argument "name" is required`},
		{"docker_restart", `{"name":""}`, `argument "name" is required`},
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
		// What Check refuses.
		{"docker_restart", `{"name":"web;ls"}`, "invalid container name"},
		{"docker_restart", `{"name":"web","server":"nosuch"}`, `server "nosuch" not found in config`},
		{"docker_restart", `{"name":"web","server":"here"}`, ""},
		{"notify_test", `{}`, ""},
	} {
		err := s.CheckStrict(Call{Tool: c.tool, Args: decodeArgs(t, c.args)})
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s %s: %v", c.tool, c.args, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %s: got %v, want %q", c.tool, c.args, err, c.want)
		}
	}
	if err := s.CheckStrict(Call{Tool: "watch_check"}); err != nil {
		t.Errorf("a call with no arguments at all: %v", err)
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
