package config

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func strPtr(v string) *string { return &v }

// Shapes a person writes that the writer got wrong: a blank line or a
// column-0 comment inside the last item, a dash on its own line, a list at
// column 0 with a section right after it, a key with no value. Each was found
// by fuzzing, and several moved a credential to another item while the save
// reported success.
func TestSaveHandlesTheShapesPeopleWrite(t *testing.T) {
	for _, tc := range []struct {
		name  string
		file  string
		patch Patch
		check func(t *testing.T, cfg *Config, got string)
	}{
		{
			name:  "blank line inside the last server",
			file:  "servers:\n  - name: nas\n    host: 192.168.0.4\n\n    password: hunter2\n",
			patch: Patch{Servers: []ServerPatch{{Name: "new", Host: strPtr("203.0.113.9")}}},
			check: func(t *testing.T, cfg *Config, _ string) {
				if cfg.FindServer("nas").Password != "hunter2" || cfg.FindServer("new").Password != "" {
					t.Fatalf("the password moved: %+v", cfg.Servers)
				}
			},
		},
		{
			name:  "column-0 comment inside the last server",
			file:  "servers:\n  - name: nas\n    host: 192.168.0.4\n# the old box\n    password: hunter2\n",
			patch: Patch{Servers: []ServerPatch{{Name: "new", Host: strPtr("203.0.113.9")}}},
			check: func(t *testing.T, cfg *Config, _ string) {
				if cfg.FindServer("nas").Password != "hunter2" || cfg.FindServer("new").Password != "" {
					t.Fatalf("the password moved: %+v", cfg.Servers)
				}
			},
		},
		{
			name:  "blank line inside the last wake target",
			file:  "wake:\n  - name: nas\n    mac: AA:BB:CC:DD:EE:FF\n\n    ip: 192.168.0.255\n",
			patch: Patch{Wake: []WakePatch{{Name: "pc", MAC: "11:22:33:44:55:66"}}},
			check: func(t *testing.T, cfg *Config, _ string) {
				if cfg.FindWakeTarget("nas").Broadcast != "192.168.0.255" || cfg.FindWakeTarget("pc").Broadcast != "" {
					t.Fatalf("ip moved: %+v", cfg.Wake)
				}
			},
		},
		{
			name:  "blank line inside the last notify channel",
			file:  "notify:\n  gotify:\n    url: https://g.example.com\n\n    token: secret\n",
			patch: Patch{Notify: map[string]*NotifyPatch{"webhook": {Secrets: map[string]*Secret{"url": SetSecret("https://hook.example.com")}}}},
			check: func(t *testing.T, cfg *Config, _ string) {
				if cfg.Notify.Gotify == nil || cfg.Notify.Gotify.Token != "secret" || cfg.Notify.Webhook == nil {
					t.Fatalf("the token moved: %+v %+v", cfg.Notify.Gotify, cfg.Notify.Webhook)
				}
			},
		},
		{
			name:  "dash on its own line",
			file:  "servers:\n  -\n    name: nas\n    host: 192.168.0.4\n  - name: pi\n    host: 192.168.0.5\n",
			patch: Patch{Servers: []ServerPatch{{Name: "nas", Remove: true}}},
			check: func(t *testing.T, cfg *Config, got string) {
				if len(cfg.Servers) != 1 || cfg.Servers[0].Name != "pi" || strings.Contains(got, "-\n") {
					t.Fatalf("left behind:\n%s", got)
				}
			},
		},
		{
			name:  "list at column 0 with a section after it",
			file:  "wake:\n- name: nas\n  mac: AA:BB:CC:DD:EE:FF\nalerts:\n  cpu: 90\n",
			patch: Patch{Wake: []WakePatch{{Name: "pc", MAC: "11:22:33:44:55:66"}}},
			check: func(t *testing.T, cfg *Config, _ string) {
				if len(cfg.Wake) != 2 || cfg.Alerts.CPU != 90 {
					t.Fatalf("read back %+v %+v", cfg.Wake, cfg.Alerts)
				}
			},
		},
		{
			name:  "a key with no value",
			file:  "alerts:\n  cpu:\n  memory: 85\n",
			patch: Patch{Alerts: &AlertsPatch{CPU: f64(50)}},
			check: func(t *testing.T, _ *Config, got string) {
				if got != "alerts:\n  cpu: 50\n  memory: 85\n" {
					t.Fatalf("got:\n%s", got)
				}
			},
		},
		{
			name:  "a key with only a comment",
			file:  "alerts:\n  cpu: # todo\n  memory: 85\n",
			patch: Patch{Alerts: &AlertsPatch{CPU: f64(50)}},
			check: func(t *testing.T, _ *Config, got string) {
				if got != "alerts:\n  cpu: 50 # todo\n  memory: 85\n" {
					t.Fatalf("got:\n%s", got)
				}
			},
		},
		{
			name:  "no final newline",
			file:  "alerts:\n  cpu: 90",
			patch: Patch{Alerts: &AlertsPatch{CPU: f64(80)}},
			check: func(t *testing.T, _ *Config, got string) {
				if got != "alerts:\n  cpu: 80" {
					t.Fatalf("got %q", got)
				}
			},
		},
		{
			name:  "one CRLF line in an LF file",
			file:  "alerts:\r\n  cpu: 90\n  memory: 85\n",
			patch: Patch{Alerts: &AlertsPatch{Memory: f64(80)}},
			check: func(t *testing.T, _ *Config, got string) {
				if got != "alerts:\r\n  cpu: 90\n  memory: 80\n" {
					t.Fatalf("got %q", got)
				}
			},
		},
		{
			name:  "a new key in a CRLF file",
			file:  "alerts:\r\n  cpu: 90\r\n",
			patch: Patch{Alerts: &AlertsPatch{Disk: f64(80)}},
			check: func(t *testing.T, _ *Config, got string) {
				if got != "alerts:\r\n  cpu: 90\r\n  disk: 80\r\n" {
					t.Fatalf("got %q", got)
				}
			},
		},
		{
			name:  "a name that YAML reads as a number",
			file:  "wake:\n  - name: nas\n    mac: AA:BB:CC:DD:EE:FF\n",
			patch: Patch{Wake: []WakePatch{{Name: "0x1F", MAC: "11:22:33:44:55:66"}}},
			check: func(t *testing.T, cfg *Config, got string) {
				if cfg.FindWakeTarget("0x1F") == nil || !strings.Contains(got, `- name: "0x1F"`) {
					t.Fatalf("got:\n%s", got)
				}
			},
		},
		{
			name:  "values YAML reads as something else",
			file:  "servers:\n  - name: nas\n    host: 192.168.0.4\n",
			patch: Patch{Servers: []ServerPatch{{Name: "nas", User: strPtr("010"), Password: SetSecret("2024-01-01")}}},
			check: func(t *testing.T, cfg *Config, _ string) {
				if s := cfg.FindServer("nas"); s.User != "010" || s.Password != "2024-01-01" {
					t.Fatalf("read back %+v", s)
				}
			},
		},
		{
			name:  "a CRLF file with no final newline",
			file:  "alerts:\r\n  cpu: 90",
			patch: Patch{Alerts: &AlertsPatch{Disk: f64(80)}},
			check: func(t *testing.T, _ *Config, got string) {
				if got != "alerts:\r\n  cpu: 90\r\n  disk: 80" {
					t.Fatalf("got %q", got)
				}
			},
		},
		{
			name:  "an empty one-line list",
			file:  "servers: []   # none yet\nalerts:\n  cpu: 90\n",
			patch: Patch{Servers: []ServerPatch{{Name: "nas", Host: strPtr("192.168.0.4")}}},
			check: func(t *testing.T, cfg *Config, _ string) {
				if len(cfg.Servers) != 1 || cfg.Servers[0].Host != "192.168.0.4" || cfg.Alerts.CPU != 90 {
					t.Fatalf("read back %+v", cfg.Servers)
				}
			},
		},
		{
			name:  "a comment at the end of the last item",
			file:  "servers:\n  - name: nas\n    host: 192.168.0.4\n    # password: old\n",
			patch: Patch{Servers: []ServerPatch{{Name: "new", Host: strPtr("203.0.113.9")}}},
			check: func(t *testing.T, _ *Config, got string) {
				want := "servers:\n  - name: nas\n    host: 192.168.0.4\n    # password: old\n  - name: new\n    host: 203.0.113.9\n"
				if got != want {
					t.Fatalf("got:\n%s", got)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeSaveFixture(t, tc.file)
			saveOne(t, path, tc.patch)
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, cfg, readFile(t, path))
		})
	}
}

// A value with an anchor may be the value of other keys too. It is refused
// with the reason rather than edited.
func TestSaveRefusesAValueWithAnAnchorAndSaysWhy(t *testing.T) {
	const file = "alerts:\n  cpu: &t 90\n  disk: *t\n"
	path := writeSaveFixture(t, file)
	rev, _ := ReadRevision(path)
	err := Save(path, rev, Patch{Alerts: &AlertsPatch{CPU: f64(80)}})
	// Refused by name, not caught afterwards by the read-back.
	if err == nil || !strings.Contains(err.Error(), "carries a YAML anchor") || errors.Is(err, ErrMisplaced) {
		t.Fatalf("got %v", err)
	}
	if readFile(t, path) != file {
		t.Fatal("the file changed")
	}
}

// Sending back what is there writes nothing at all: not the bytes, not the
// modification time.
func TestANoOpSaveWritesNothing(t *testing.T) {
	const file = "notify:\n  telegram:\n    bot_token: \"1:a\"\n    chat_id: -100123\n"
	path := writeSaveFixture(t, file)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{"telegram": {Values: map[string]string{"chat_id": "-100123"}}}})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, path) != file || !info.ModTime().Equal(old) {
		t.Fatalf("a save that changed nothing wrote the file:\n%s", readFile(t, path))
	}
}

// TestSaveRandomShapes builds configs from the shapes above in random
// combinations, applies random changes, and checks the result against the
// same change made to the decoded config. A save may refuse; it may never
// report success with the file saying something else.
func TestSaveRandomShapes(t *testing.T) {
	r := rand.New(rand.NewSource(461))
	for i := 0; i < 400; i++ {
		file, names := randomServers(r)
		var patch Patch
		var op string
		switch r.Intn(3) {
		case 0:
			op = "add"
			patch.Servers = []ServerPatch{{Name: "new", Host: strPtr("203.0.113.9")}}
		case 1:
			op = "remove"
			patch.Servers = []ServerPatch{{Name: names[r.Intn(len(names))], Remove: true}}
		default:
			op = "rename"
			patch.Servers = []ServerPatch{{Name: names[r.Intn(len(names))], Rename: "renamed", User: strPtr("admin"), Password: SetSecret("pw2")}}
		}

		path := writeSaveFixture(t, file)
		before, err := Load(path)
		if err != nil {
			t.Fatalf("case %d: fixture does not load: %v\n%s", i, err, file)
		}
		rev, _ := ReadRevision(path)
		if err := Save(path, rev, patch); err != nil {
			if errors.Is(err, ErrMisplaced) {
				t.Fatalf("case %d (%s): the writer could not place it: %v\n%s", i, op, err, file)
			}
			t.Fatalf("case %d (%s): %v\n%s", i, op, err, file)
		}
		after, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}

		want := append([]ServerConfig{}, before.Servers...)
		p := patch.Servers[0]
		switch op {
		case "add":
			want = append(want, ServerConfig{Name: "new", Host: "203.0.113.9"})
		case "remove":
			for j := range want {
				if want[j].Name == p.Name {
					want = append(want[:j], want[j+1:]...)
					break
				}
			}
		case "rename":
			for j := range want {
				if want[j].Name == p.Name {
					want[j].Name, want[j].User, want[j].Password = "renamed", "admin", "pw2"
				}
			}
		}
		for j := range want {
			want[j].configPath = path
		}
		if (len(want) > 0 || len(after.Servers) > 0) && !reflect.DeepEqual(want, after.Servers) {
			t.Fatalf("case %d (%s %s): got %+v, want %+v\nfrom:\n%s\nto:\n%s", i, op, p.Name, after.Servers, want, file, readFile(t, path))
		}
	}
}

// randomServers writes a servers list with blank lines and comments in and
// between items, either indentation style, and sometimes a dash on its own
// line, followed by another section.
func randomServers(r *rand.Rand) (string, []string) {
	var b strings.Builder
	b.WriteString("# homelab\nservers:\n")
	dash, key := "  ", "    "
	if r.Intn(2) == 0 {
		dash, key = "", "  "
	}
	n := 1 + r.Intn(3)
	var names []string
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("s%d", i)
		names = append(names, name)
		fields := []string{fmt.Sprintf("host: 192.168.0.%d", 10+i)}
		if r.Intn(2) == 0 {
			fields = append(fields, "user: pi")
		}
		if r.Intn(2) == 0 {
			fields = append(fields, "password: pw"+name)
		}
		if r.Intn(3) == 0 {
			fields = append(fields, "port: 22")
		}
		if r.Intn(4) == 0 {
			b.WriteString(dash + "-\n" + key + "name: " + name + "\n")
		} else {
			b.WriteString(dash + "- name: " + name + "\n")
		}
		for _, f := range fields {
			switch r.Intn(5) {
			case 0:
				b.WriteString("\n")
			case 1:
				b.WriteString("# about " + name + "\n")
			case 2:
				b.WriteString(key + "# indented note\n")
			}
			b.WriteString(key + f + "\n")
		}
		if r.Intn(3) == 0 {
			b.WriteString("\n")
		}
	}
	if r.Intn(2) == 0 {
		b.WriteString("alerts:\n  cpu: 90\n")
	}
	return b.String(), names
}

// An item whose name YAML reads as a number cannot be found by its text. The
// save says what to change in the file rather than failing as misplaced.
func TestSaveAsksForANumericNameToBeQuoted(t *testing.T) {
	const file = "servers:\n  - name: 010\n    host: 192.168.0.4\n"
	path := writeSaveFixture(t, file)
	rev, _ := ReadRevision(path)
	err := Save(path, rev, Patch{Servers: []ServerPatch{{Name: "010", Remove: true}}})
	if err == nil || !strings.Contains(err.Error(), "quotes") || errors.Is(err, ErrMisplaced) {
		t.Fatalf("got %v", err)
	}
}

// None of these changes anything, and none of them writes the file.
func TestSavesThatChangeNothingWriteNothing(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		patch      Patch
	}{
		{"removing a channel from an empty file", "", Patch{Notify: map[string]*NotifyPatch{"gotify": {Remove: true}}}},
		{"a value through an alias", "alerts:\n  cpu: &thr 90\n  disk: *thr\n", Patch{Alerts: &AlertsPatch{Disk: f64(90)}}},
		{"a value through a merge key", "base: &base\n  host: 192.168.0.4\nservers:\n  - <<: *base\n    name: nas\n", Patch{Servers: []ServerPatch{{Name: "nas", Host: strPtr("192.168.0.4")}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeSaveFixture(t, tc.file)
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
			saveOne(t, path, tc.patch)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, path); got != tc.file || !info.ModTime().Equal(old) {
				t.Fatalf("the file was written:\n%q", got)
			}
		})
	}
}
