package cmd

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/service"
	"github.com/Higangssh/homebutler/internal/watch"
)

// withConfig makes yaml the config file the next command reads.
func withConfig(t *testing.T, yaml string) string {
	t.Helper()
	savedPath, savedCfg := cfgPath, cfg
	t.Cleanup(func() { cfgPath, cfg = savedPath, savedCfg })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfgPath = filepath.Join(home, "hb.yaml")
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

// A channel without all its keys sends nothing, and the test of it ended like
// one that had worked.
func TestNotifyTestWithNothingToSendThroughSaysWhereToGo(t *testing.T) {
	for name, tt := range map[string]struct{ yaml, want string }{
		"no channel":        {"alerts:\n  cpu: 90\n", "https://docs.homebutler.dev/monitoring/notifications"},
		"half a channel":    {"notify:\n  telegram:\n    chat_id: \"1\"\n", "homebutler config validate names it"},
		"rules, no channel": {"alerts:\n  rules:\n    - name: cpu\n      metric: cpu\n      threshold: 90\n      action: notify\n", "add one under notify:"},
	} {
		t.Run(name, func(t *testing.T) {
			path := withConfig(t, tt.yaml)
			cmd := newNotifyTestCmd()
			cmd.SetArgs(nil)
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v", err)
			}
		})
	}
}

// --config names a file that is still to be written. The message named the
// default one, and what was added there was never read.
func TestNotifyTestNamesTheConfigFileThatWasAskedFor(t *testing.T) {
	path := withConfig(t, "")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	cmd := newNotifyTestCmd()
	cmd.SetArgs(nil)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "under notify: in "+path+".") {
		t.Errorf("got %v", err)
	}
}

// The name goes from the config file to every place that sends.
func TestNotificationsUseTheNameOfTheLocalServer(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Get("Title") }))
	defer srv.Close()
	const servers = "servers:\n  - name: nas\n    host: 10.0.0.2\n  - name: homelab\n    local: true\n"
	channel := "notify:\n  ntfy:\n    url: " + srv.URL + "\n    topic: x\n"
	send := func(args ...string) string {
		got = ""
		cmd := newNotifyTestCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return got
	}

	withConfig(t, servers+channel)
	if send(); got != "homebutler on homelab: test-notification triggered" {
		t.Errorf("title = %q", got)
	}

	// The channel in a legacy alerts file, which lists no servers.
	path := withConfig(t, servers)
	legacy := filepath.Join(filepath.Dir(path), "alerts.yaml")
	if err := os.WriteFile(legacy, []byte("rules: []\n"+channel), 0o600); err != nil {
		t.Fatal(err)
	}
	if send("--alerts-config", legacy); got != "homebutler on homelab: test-notification triggered" {
		t.Errorf("legacy title = %q", got)
	}
}

// fakeDocker puts a docker on PATH whose ps prints out.
func fakeDocker(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// stderrOf is what f prints on stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	f()
	os.Stderr = saved
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestWatchAddSaysThatNoContainerHasTheName(t *testing.T) {
	const ps = `[ "$1" = ps ] && printf 'c1\trob-web\tnginx\tUp 1 hour\trunning\t\nc2\tdb\tpostgres\tExited (0) 1 hour ago\texited\t\n'`
	for _, tt := range []struct{ name, docker, kind, want string }{
		{"rob-web2", ps, "docker", "warning: no container named rob-web2 here now; nothing is watched under that name until there is one. Containers here: db, rob-web.\n"},
		{"rob-web", ps, "docker", ""},
		{"db", ps, "docker", ""},
		{"rob-web2", "exit 1", "docker", ""}, // docker cannot say
		{"cron.service", ps, "systemd", ""},
	} {
		t.Run(tt.name+"/"+tt.kind, func(t *testing.T) {
			withConfig(t, "")
			fakeDocker(t, tt.docker)
			var out []byte
			said := stderrOf(t, func() { out = runWatchJSON(t, newWatchAddCmd(), "--kind", tt.kind, tt.name) })
			if said != tt.want {
				t.Errorf("stderr = %q, want %q", said, tt.want)
			}
			var res watch.WatchAddResult
			strictInto(t, out, &res)
			if !res.Added {
				t.Error("it was not added")
			}
		})
	}
}

// What watch remove takes is the name on the list, not the container's.
func TestWatchAddSaysWhichTargetNamesNoContainer(t *testing.T) {
	const ps = `[ "$1" = ps ] && printf '7dd5950d5811\trob-web\tnginx\tUp 1 hour\trunning\t\n'`
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"a unit of another name": {[]string{"blog", "--unit", "rob-web1"},
			"warning: no container named rob-web1 (blog on the watch list) here now; nothing is watched under that name until there is one. Containers here: rob-web.\n"},
		"an ID": {[]string{"7dd5950d5811"},
			"warning: 7dd5950d5811 is the ID of container rob-web; watch check reads it, but watch start follows names. Add rob-web instead, and take this one off with: homebutler watch remove 7dd5950d5811\n"},
	} {
		t.Run(name, func(t *testing.T) {
			withConfig(t, "")
			fakeDocker(t, ps)
			if said := stderrOf(t, func() { runWatchJSON(t, newWatchAddCmd(), append(tt.args, "--kind", "docker")...) }); said != tt.want {
				t.Errorf("stderr = %q, want %q", said, tt.want)
			}
		})
	}
}

// Both commands read a unit file, and a file does not run.
func TestInstalledSaysWhetherTheServiceRuns(t *testing.T) {
	kind, err := service.Detect()
	if err != nil {
		t.Skip(err)
	}
	withConfig(t, "")
	home := os.Getenv("HOME")
	savedAsk, savedJSON := serviceRunning, jsonOutput
	t.Cleanup(func() { serviceRunning, jsonOutput = savedAsk, savedJSON })

	for name, unit := range map[string]service.Unit{"watch": service.Watch, "serve": service.Serve("127.0.0.1", 8081)} {
		path := service.UnitPath(kind, home, unit)
		if err := service.Write(path, service.Render(kind, "/bin/homebutler", home, unit)); err != nil {
			t.Fatal(err)
		}
		newCmd := newWatchStatusCmd
		if name == "serve" {
			newCmd = newServeInstalledCmd
		}
		for _, tt := range []struct {
			running, known bool
			text, json     string
		}{
			{true, true, "Running:   yes", "true"},
			{false, true, "Running:   no", "false"},
			{false, false, "Running:   unknown", "null"},
		} {
			serviceRunning = func(service.Unit) (bool, bool) { return tt.running, tt.known }
			jsonOutput = false
			var out strings.Builder
			cmd := newCmd()
			cmd.SetOut(&out)
			cmd.SetArgs(nil)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tt.text) || strings.Contains(out.String(), "Serving") {
				t.Errorf("%s installed: %s", name, out.String())
			}
			if name == "serve" && !strings.Contains(out.String(), "Address:   http://127.0.0.1:8081") {
				t.Errorf("no address: %s", out.String())
			}
			if got := string(runWatchJSON(t, newCmd())); !strings.Contains(got, `"running": `+tt.json) {
				t.Errorf("%s installed --json: %s", name, got)
			}
		}
	}
}

func TestAServiceThatDidNotStartSaysHowToGoOn(t *testing.T) {
	err := startFailed("/u/x.service", errors.New("systemctl --user enable --now x: exit status 1\nFailed to connect to bus: No medium found"))
	for _, want := range []string{"No medium found", "Sign in as this user directly", "not running", "--force"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is not in %q", want, err)
		}
	}
	if err := startFailed("/u/x.service", errors.New("Unit file does not exist")); strings.Contains(err.Error(), "Sign in") {
		t.Errorf("a wrong cause: %q", err)
	}
}
