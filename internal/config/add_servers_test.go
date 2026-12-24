package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Every line that was there is still there, in its order and as it was
// written, and the servers read back as they were given.
func TestAddServersLeavesTheRestOfTheFile(t *testing.T) {
	add := []ServerConfig{
		{Name: "here", Host: "127.0.0.1", Local: true},
		{Name: "010", Host: "nas.lan", User: "me", Port: 2222, KeyFile: "~/my keys/id", BinPath: "~/hb"},
		{Name: "pi: 4", Host: "10.0.0.2", User: "pi", AuthMode: "password", Password: `it's "#1"`},
	}
	for _, c := range []struct {
		name, file string
		changed    string // the one line that may read differently, and what it is then
		to         string
	}{
		{name: "empty", file: ""},
		{name: "only comments", file: "# mine\n\n  # and mine\n"},
		{name: "a comment after ---", file: "---\n# mine\n"},
		{name: "no servers", file: "# mine\nalerts:\n    cpu: 70 # hot\n\n\nlater_key: {a: 1}\n"},
		{name: "an empty list", file: "servers: [] # none yet\nnotify: {}\n", changed: "servers: [] # none yet", to: "servers: # none yet"},
		{name: "commented-out servers", file: "servers:\n  # - name: nas\n  #   host: x\n\nnotify: {}\n"},
		{name: "a list", file: "servers:\n  # the box in the hall\n  - name: old\n    host: 10.0.0.9 # static\n    # bin: x\n\n# below\nnotify: {}\n"},
		{name: "a list not indented", file: "servers:\n- name: old\n  host: 10.0.0.9\nnotify: {}"},
		{name: "CRLF", file: "servers:\r\n  - name: old\r\n    host: 10.0.0.9\r\n# end\r\n"},
		{name: "two documents", file: "servers:\n  - name: old\n    host: 10.0.0.9\n---\nold: 1\n"},
	} {
		out, err := AddServers([]byte(c.file), add)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		after := strings.Split(string(out), "\n")
		for _, line := range strings.Split(c.file, "\n") {
			if c.changed != "" && line == c.changed {
				line = c.to
			}
			for len(after) > 0 && after[0] != line {
				after = after[1:]
			}
			if len(after) == 0 {
				t.Errorf("%s: %q is gone from\n%s", c.name, line, out)
				break
			}
			after = after[1:]
		}
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, out, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil || len(cfg.Servers) < len(add) {
			t.Errorf("%s: %+v, %v", c.name, cfg, err)
			continue
		}
		got := cfg.Servers[len(cfg.Servers)-len(add):]
		for i := range got {
			got[i].configPath = ""
		}
		if !reflect.DeepEqual(got, add) {
			t.Errorf("%s: read back %+v\n%s", c.name, got, out)
		}
	}
}

// init writes these files anew, after a copy.
func TestAddServersRefusesWhatItCannotAddTo(t *testing.T) {
	for _, file := range []string{
		"servers: [{name: old, host: x}]\n",
		"{}\n",
		"all: &all []\nservers: *all\n",
		"servers:\n  - name: nas\n    host: x\n",
		"alerts: {cpu: 90}\n---\nold: 1\n", // the end of the file is another document
		"servers:\n\t- x\n",
	} {
		if out, err := AddServers([]byte(file), []ServerConfig{{Name: "nas", Host: "y"}}); err == nil {
			t.Errorf("%q became %q", file, out)
		}
	}
}
