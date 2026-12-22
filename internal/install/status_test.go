package install

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ctr is one container of a compose project. oneOff is one `compose run`
// made; orphan is one of a service the compose file no longer declares.
type ctr struct {
	service, state string
	id             string // what ps -q prints
	oneOff, orphan bool
}

// fakeCompose answers `docker compose config --services` and `docker compose
// ps` the way compose 5.1 does: ps without -a lists only the service
// containers that are up (running, paused, restarting), with -a every
// container including one-offs and orphans, rendered from the --format
// template or as one JSON object per line. warning is what compose writes to
// stderr, which a runner that combines the streams sees first.
type fakeCompose struct {
	containers []ctr
	extra      []string // declared services that have no container
	warning    string
}

func (f fakeCompose) declared() []string {
	out := slices.Clone(f.extra)
	for _, c := range f.containers {
		if !c.oneOff && !c.orphan && !slices.Contains(out, c.service) {
			out = append(out, c.service)
		}
	}
	return out
}

func (f fakeCompose) runner(combined bool) func(args ...string) (string, error) {
	return func(args ...string) (string, error) {
		out := f.answer(args)
		if combined && f.warning != "" {
			out = f.warning + "\n" + out
		}
		return strings.TrimSpace(out), nil
	}
}

func (f fakeCompose) answer(args []string) string {
	if len(args) < 4 || args[0] != "compose" {
		return ""
	}
	switch args[3] {
	case "config":
		return strings.Join(f.declared(), "\n")
	case "ps":
	default:
		return ""
	}
	all, orphans, format := false, true, "{{.Name}}"
	for i, a := range args {
		switch a {
		case "-a", "--all":
			all = true
		case "--orphans=false":
			orphans = false
		case "--format":
			format = args[i+1]
		}
	}
	var lines []string
	for _, c := range f.containers {
		up := c.state == "running" || c.state == "paused" || c.state == "restarting"
		if !all && (!up || c.oneOff) {
			continue
		}
		if c.orphan && !orphans {
			continue
		}
		if slices.Contains(args, "-q") {
			lines = append(lines, c.id)
			continue
		}
		if format == "json" {
			oneOff := "False"
			if c.oneOff {
				oneOff = "True"
			}
			b, _ := json.Marshal(map[string]string{
				"Service": c.service, "State": c.state,
				"Labels": "com.docker.compose.depends_on=,com.docker.compose.oneoff=" + oneOff + ",com.docker.compose.service=" + c.service,
			})
			lines = append(lines, string(b))
			continue
		}
		line := strings.ReplaceAll(format, "{{.Service}}", c.service)
		lines = append(lines, strings.ReplaceAll(line, "{{.State}}", c.state))
	}
	return strings.Join(lines, "\n")
}

// withInstalledCompose points HOME at a temp dir, writes a compose file for
// app, and answers docker from f on both runners.
func withInstalledCompose(t *testing.T, app string, f fakeCompose) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := AppDir(app)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origCmd, origStdout := dockerCmd, dockerStdout
	dockerCmd, dockerStdout = f.runner(true), f.runner(false)
	t.Cleanup(func() { dockerCmd, dockerStdout = origCmd, origStdout })
}

const unsetVarWarning = `time="2026-11-30T17:02:26+09:00" level=warning msg="The \"WEBHOOK_URL\" variable is not set. Defaulting to a blank string."`

func TestStatusAcrossServices(t *testing.T) {
	tests := []struct {
		name string
		f    fakeCompose
		want string
	}{
		// One service: byte-identical to what Status has always said.
		{"single running", fakeCompose{containers: []ctr{{service: "app", state: "running"}}}, "running"},
		{"single exited", fakeCompose{containers: []ctr{{service: "app", state: "exited"}}}, "stopped"},
		{"single created", fakeCompose{containers: []ctr{{service: "app", state: "created"}}}, "stopped"},
		{"single paused", fakeCompose{containers: []ctr{{service: "app", state: "paused"}}}, "paused"},
		{"single restarting", fakeCompose{containers: []ctr{{service: "app", state: "restarting"}}}, "restarting"},
		{"single no container", fakeCompose{extra: []string{"app"}}, "stopped"},

		// More than one service.
		{"both running", fakeCompose{containers: []ctr{{service: "web", state: "running"}, {service: "worker", state: "running"}}}, "running"},
		{"worker exited", fakeCompose{containers: []ctr{{service: "web", state: "running"}, {service: "worker", state: "exited"}}}, "worker exited"},
		{"worker never started", fakeCompose{containers: []ctr{{service: "web", state: "running"}, {service: "worker", state: "created"}}}, "worker created"},
		{"web paused", fakeCompose{containers: []ctr{{service: "worker", state: "running"}, {service: "web", state: "paused"}}}, "web paused"},
		{"two of three down", fakeCompose{containers: []ctr{{service: "web", state: "running"}, {service: "worker", state: "exited"}, {service: "cache", state: "restarting"}}}, "cache restarting, worker exited"},
		{"both exited", fakeCompose{containers: []ctr{{service: "web", state: "exited"}, {service: "worker", state: "exited"}}}, "stopped"},
		{"worker has no container", fakeCompose{containers: []ctr{{service: "web", state: "running"}}, extra: []string{"worker"}}, "worker missing"},

		// Containers that are not the services' own.
		{"leftover one-off", fakeCompose{containers: []ctr{
			{service: "web", state: "running"}, {service: "worker", state: "running"},
			{service: "worker", state: "exited", oneOff: true},
		}}, "running"},
		{"one-off running beside a stopped app", fakeCompose{containers: []ctr{
			{service: "app", state: "exited"}, {service: "app", state: "running", oneOff: true},
		}}, "stopped"},
		{"exited orphan", fakeCompose{containers: []ctr{
			{service: "web", state: "running"}, {service: "worker", state: "running"},
			{service: "old", state: "exited", orphan: true},
		}}, "running"},
		{"scaled service, every replica exited", fakeCompose{containers: []ctr{
			{service: "web", state: "exited"}, {service: "web", state: "exited"}, {service: "worker", state: "running"},
		}}, "web exited"},

		// What compose writes to stderr is not part of the answer.
		{"warning, single running", fakeCompose{containers: []ctr{{service: "app", state: "running"}}, warning: unsetVarWarning}, "running"},
		{"warning, both running", fakeCompose{containers: []ctr{{service: "web", state: "running"}, {service: "worker", state: "running"}}, warning: unsetVarWarning}, "running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withInstalledCompose(t, "filebrowser", tt.f)
			got, err := Status("filebrowser")
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("Status = %q, want %q", got, tt.want)
			}
		})
	}
}

// Compose before 2.21 wrote ps --format json as one array, with Labels as an
// object.
func TestParseComposePSArrayAndLabelObject(t *testing.T) {
	out := `[{"Service":"web","State":"running","Labels":{"com.docker.compose.oneoff":"False"}},` +
		`{"Service":"web","State":"exited","Labels":{"com.docker.compose.oneoff":"True"}}]`
	got, err := parseComposePS(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []composeContainer{{Service: "web", State: "running"}, {Service: "web", State: "exited", OneOff: true}}
	if !slices.Equal(got, want) {
		t.Errorf("parseComposePS = %+v, want %+v", got, want)
	}
}

func TestPreCheckRunningAcrossServices(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("PreCheck asks the real docker binary for its version first")
	}
	tests := []struct {
		name        string
		f           fakeCompose
		wantRefused bool
	}{
		// It read compose's state lines as one string, so an app with two
		// services running was never "running".
		{"two services running", fakeCompose{containers: []ctr{{service: "web", state: "running"}, {service: "worker", state: "running"}}}, true},
		// A `compose run` beside a stopped app is not the app.
		{"one-off running beside a stopped app", fakeCompose{containers: []ctr{
			{service: "app", state: "exited"}, {service: "app", state: "running", oneOff: true},
		}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withMockPortCheck(t, func(string) string { return "" })
			withMockInstalled(t, map[string]installedApp{})
			withInstalledCompose(t, "filebrowser", tt.f)

			app := Registry["filebrowser"]
			refused := false
			for _, issue := range PreCheck(app, app.DefaultPort) {
				refused = refused || strings.Contains(issue, "is already running")
			}
			if refused != tt.wantRefused {
				t.Errorf("PreCheck refused as already running = %v, want %v", refused, tt.wantRefused)
			}
		})
	}
}

// `down` leaves an orphan running, so an uninstall did not remove it, however
// soon after somebody else does.
func TestContainerIDsAreTheOnesDownRemoves(t *testing.T) {
	withInstalledCompose(t, "uptime-kuma", fakeCompose{containers: []ctr{
		{service: "uptime-kuma", state: "exited", id: "aaaaaaaaaaaa"},
		{service: "side", state: "running", id: "bbbbbbbbbbbb", orphan: true},
	}})
	if got := ContainerIDs("uptime-kuma"); !slices.Equal(got, []string{"aaaaaaaaaaaa"}) {
		t.Errorf("got %v", got)
	}
}
