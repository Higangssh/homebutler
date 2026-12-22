package backup

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/util"
)

// A port the template publishes, as "{{.Port}}:80" or "53:53/udp".
var publishedPort = regexp.MustCompile(`(?m)^\s+- "(\{\{\.Port\}\}|\d+):(\d+)(/udp)?"$`)

func TestEveryInstallableAppHasAHealthCheck(t *testing.T) {
	for name, app := range install.Registry {
		hc, ok := HealthChecks[name]
		if !ok {
			t.Errorf("%s has no health check", name)
			continue
		}
		var ports []string
		for _, m := range publishedPort.FindAllStringSubmatch(app.ComposeFile, -1) {
			if m[3] == "" {
				ports = append(ports, m[2])
			}
		}
		if !slices.Contains(ports, hc.ContainerPort) {
			t.Errorf("%s is checked on port %s, and its template publishes %v", name, hc.ContainerPort, ports)
		}
		if !strings.HasPrefix(hc.Path, "/") || len(hc.ExpectCodes) == 0 || hc.BootTimeout == 0 || hc.HealthTimeout == 0 {
			t.Errorf("%s has an incomplete health check: %+v", name, hc)
		}
		// What the template gives the container and the check says it needs.
		for _, v := range slices.Concat(hc.Env, hc.OwnerEnv, hc.CapAdd) {
			if !strings.Contains(app.ComposeFile, v) {
				t.Errorf("%s: a drill gives it %s, and its template does not", name, v)
			}
		}
	}
}

// What the apps really answer, copied from their containers.
func TestAHealthCheckTellsAWorkingAppFromABrokenOne(t *testing.T) {
	type answer struct {
		status int
		body   string
	}
	for _, tt := range []struct {
		app, what string
		answers   map[string]answer // by path; the others are 404
		works     bool
	}{
		{"nginx-proxy-manager", "working", map[string]answer{"/api/": {200, `{"status":"OK","setup":false,"version":{"major":2,"minor":17,"revision":1}}`}}, true},
		{"nginx-proxy-manager", "with nginx up and the app behind it down", map[string]answer{"/": {200, "<title>Nginx Proxy Manager</title>"}, "/api/": {502, "<h1>502 Bad Gateway</h1>"}}, false},
		{"jellyfin", "working", map[string]answer{"/health": {200, "Healthy"}}, true},
		{"jellyfin", "still starting", map[string]answer{"/health": {200, "Degraded"}}, false},
		{"jellyfin", "without its database", map[string]answer{"/health": {503, "Unhealthy"}}, false},
		{"pi-hole", "working", map[string]answer{"/api/info/login": {200, `{"dns":true,"https_port":443,"took":0.00001}`}}, true},
		{"pi-hole", "working, with prettyJSON on", map[string]answer{"/api/info/login": {200, "{\n\t\"dns\":\ttrue,\n\t\"https_port\":\t443\n}"}}, true},
		{"pi-hole", "with its DNS server down", map[string]answer{"/admin": {200, "<html>"}, "/api/info/login": {200, `{"dns":false,"https_port":443}`}}, false},
		{"pihole", "version 5", map[string]answer{"/admin": {200, "<html>"}}, true},
		{"gitea", "not set up", map[string]answer{"/api/healthz": {200, "{\n  \"status\": \"pass\",\n  \"description\": \"Gitea: Git with a cup of tea\"\n}"}}, true},
		{"gitea", "from before 1.17", map[string]answer{"/": {200, "<html>"}}, true},
		{"mealie", "without its tables", map[string]answer{"/": {200, "<title>Mealie</title>"}, "/api/app/about": {500, "Internal Server Error"}}, false},
		{"stirling-pdf", "working", map[string]answer{"/api/v1/info/status": {200, `{"version":"3.6.2","status":"UP"}`}}, true},
		{"speedtest-tracker", "working", map[string]answer{"/api/healthcheck": {200, `{"message":"Speedtest Tracker is running!"}`}}, true},
		{"speedtest-tracker", "without its database", map[string]answer{"/api/healthcheck": {500, "<!DOCTYPE html>"}}, false},
		{"homepage", "with settings it cannot read", map[string]answer{"/": {500, "<title>500: Internal Server Error</title>"}, "/api/healthcheck": {200, "up"}}, false},
	} {
		t.Run(tt.app+" "+tt.what, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a, ok := tt.answers[r.URL.Path]
				if !ok {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(a.status)
				_, _ = w.Write([]byte(a.body))
			}))
			defer srv.Close()
			status, err := HealthChecks[tt.app].Ask(portOf(t, srv.URL))
			if (err == nil) != tt.works {
				t.Errorf("Ask() = %d, %v, want it to work: %v", status, err, tt.works)
			}
			if status == 0 {
				t.Error("the app answered, and the status says it did not")
			}
		})
	}
}

// Portainer publishes https with a certificate it signed, and locks itself
// after five minutes without an administrator: a 303 that leads nowhere.
func TestPortainerIsAskedOverHTTPS(t *testing.T) {
	locked := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if locked {
			w.WriteHeader(http.StatusSeeOther)
			_, _ = w.Write([]byte(`{"message":"Administrator initialization timeout"}`))
			return
		}
		_, _ = w.Write([]byte(`{"Version":"2.45.6","InstanceID":"x"}`))
	}))
	defer srv.Close()
	port := portOf(t, srv.URL)
	if status, err := HealthChecks["portainer"].Ask(port); err != nil {
		t.Errorf("working: %d, %v", status, err)
	}
	locked = true
	if status, err := HealthChecks["portainer"].Ask(port); err == nil || status != 303 {
		t.Errorf("locked: %d, %v", status, err)
	}
}

// Homepage answers 400 to any other name than its own port on localhost,
// which is not the port it is published on.
func TestHomepageIsAskedByTheNameItAllows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "localhost:3000" {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	if status, err := HealthChecks["homepage"].Ask(portOf(t, srv.URL)); err != nil {
		t.Errorf("Ask() = %d, %v", status, err)
	}
}

func portOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

const drillKey = "base64:q83vEjRWeJCrze8SNFZ4kKvN7xI0VniQq83vEjRWeJA="

// composeArchive is an archive of one service with these files under compose/.
func composeArchive(t *testing.T, service string, compose map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "backup_2026-12-22_1200")
	files := map[string]string{"manifest.json": `{"version":"1","services":[{"name":"` + service + `","image":"example/app:1"}]}`}
	for name, content := range compose {
		files[filepath.Join("compose", name)] = content
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(dir, "backup_2026-12-22_1200.tar.gz")
	if _, err := util.RunCmd("tar", "czf", archive, "-C", dir, filepath.Base(root)); err != nil {
		t.Skipf("tar not available: %v", err)
	}
	return archive
}

// dockerRunSeen puts a docker in PATH that keeps docker run's arguments and the
// variables it was given, and fails. What it returns reads them back.
func dockerRunSeen(t *testing.T) func() (args, env string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the docker here is a shell script")
	}
	bin, seen := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = run ] || exit 0\necho \"$@\" > " + seen + "/args\nwhile [ $# -gt 0 ]; do [ \"$1\" = --env-file ] && cat \"$2\" > " + seen + "/env; shift; done\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() (string, string) {
		args, _ := os.ReadFile(filepath.Join(seen, "args"))
		env, _ := os.ReadFile(filepath.Join(seen, "env"))
		return string(args), string(env)
	}
}

// filebrowser's image runs as uid 1000, and its database belongs to whoever
// installed it: as 1000 it could not open it.
func TestADrillRunsFilebrowserAsItsOwnUser(t *testing.T) {
	for compose, want := range map[string]bool{`user: "1001:1001"`: true, "restart: always": false} {
		seen := dockerRunSeen(t)
		archive := composeArchive(t, "filebrowser", map[string]string{"filebrowser/docker-compose.yml": "services:\n  filebrowser:\n    " + compose + "\n"})
		if _, err := RunDrill("filebrowser", DrillOptions{Archive: archive}); err != nil {
			t.Fatal(err)
		}
		if args, _ := seen(); args == "" || strings.Contains(args, "--user 1001:1001") != want || strings.Contains(args, "--user") != want {
			t.Errorf("%s: docker %s", compose, args)
		}
	}
}

// Pi-hole's DNS server does not start without NET_ADMIN when it serves DHCP.
func TestADrillGivesPiHoleTheCapabilityItsTemplateDoes(t *testing.T) {
	seen := dockerRunSeen(t)
	if _, err := RunDrill("pi-hole", DrillOptions{Archive: composeArchive(t, "pihole", nil)}); err != nil {
		t.Fatal(err)
	}
	if args, _ := seen(); !strings.Contains(args, "--cap-add NET_ADMIN") {
		t.Errorf("docker %s", args)
	}
}

// Without its key speedtest-tracker does not start, so a drill gives it the
// archive's, and an archive without one is one the app does not come back from.
func TestADrillTakesTheAppKeyFromTheArchive(t *testing.T) {
	const service = "services:\n  speedtest-tracker:\n    environment:\n      - "
	for _, tt := range []struct {
		name    string
		compose map[string]string
		has     bool
	}{
		{"a folder per project", map[string]string{"other/docker-compose.yml": "services:\n  db: {}\n", "speedtest-tracker/docker-compose.yml": service + "APP_KEY=" + drillKey + "\n"}, true},
		{"one folder, as 1.14.1 wrote it", map[string]string{"docker-compose.yml": service + "APP_KEY=" + drillKey + "\n"}, true},
		{"in .env", map[string]string{"st/docker-compose.yml": service + "APP_KEY=${APP_KEY}\n", "st/.env": "APP_KEY=" + drillKey + "\n"}, true},
		{"in an env_file", map[string]string{"st/docker-compose.yml": "services:\n  speedtest-tracker:\n    env_file: .env\n", "st/.env": "APP_KEY=" + drillKey + "\n"}, true},
		{"merged in", map[string]string{"st/docker-compose.yml": "x-env: &e\n  APP_KEY: " + drillKey + "\nservices:\n  speedtest-tracker:\n    environment:\n      <<: *e\n"}, true},
		{"in an env_file that a backup does not take", map[string]string{"st/docker-compose.yml": "services:\n  speedtest-tracker:\n    env_file: key.env\n"}, false},
		{"none", map[string]string{"st/docker-compose.yml": service + "PUID=1000\n"}, false},
		{"from somewhere else", map[string]string{"st/docker-compose.yml": service + "APP_KEY=${APP_KEY}\n"}, false},
		{"no compose files", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			seen := dockerRunSeen(t)
			result, err := RunDrill("speedtest-tracker", DrillOptions{Archive: composeArchive(t, "speedtest-tracker", tt.compose)})
			if err != nil {
				t.Fatal(err)
			}
			args, env := seen()
			if tt.has && env != "APP_KEY="+drillKey+"\n" {
				t.Errorf("docker run got the variables %q: %s", env, result.Error)
			}
			if !tt.has && (len(args) > 0 || !strings.Contains(result.Error, "APP_KEY")) {
				t.Errorf("started %q, and the drill said %q", args, result.Error)
			}
			if strings.Contains(args+result.Error+result.String()+result.Logs, "q83vEjRW") {
				t.Errorf("the key is on the command line or in the result: %s %+v", args, result)
			}
		})
	}
}

func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = saved }()
	f()
	w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

// These images give their data to PUID, or to a user of their own without one.
func TestADrillRunsAnAppAsTheUserItsDataBelongsTo(t *testing.T) {
	for _, app := range []string{"mealie", "stirling-pdf", "speedtest-tracker"} {
		service := "services:\n  " + app + ":\n    environment:\n      - APP_KEY=" + drillKey + "\n"
		for compose, want := range map[string]string{
			service + "      - PUID=1001\n      - PGID=1002\n": "PUID=1001\nPGID=1002\n",
			service: "",
			service + "      - PUID=${NOBODY_KNOWS}\n": "",
		} {
			seen := dockerRunSeen(t)
			result, err := RunDrill(app, DrillOptions{Archive: composeArchive(t, app, map[string]string{app + "/docker-compose.yml": compose})})
			if err != nil {
				t.Fatal(err)
			}
			args, env := seen()
			if args == "" {
				t.Errorf("%s was not started: %s", app, result.Error)
			}
			if got := strings.TrimSuffix(env, "APP_KEY="+drillKey+"\n"); got != want {
				t.Errorf("%s got the variables %q, want %q", app, got, want)
			}
		}
	}
}

// A container that gives the data to another user leaves a copy that only root
// can remove. Here that is a folder nobody can write to, and a helper container
// that can.
func TestADrillLeavesNoCopyOfTheData(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot remove")
	}
	saved := execDocker
	execDocker = runDocker // the one in PATH, a script
	t.Cleanup(func() { execDocker = saved })
	for _, helperWorks := range []bool{true, false} {
		tmp, bin := t.TempDir(), t.TempDir()
		t.Setenv("TMPDIR", tmp)
		locked := tmp + "/homebutler-drill-mounts-*/locked"
		t.Cleanup(func() { _, _ = util.RunCmd("sh", "-c", "chmod 700 "+locked) })
		script := "#!/bin/sh\ncase \"$1 $2\" in\n" +
			"'run -d') for d in " + tmp + "/homebutler-drill-mounts-*; do mkdir $d/locked; touch $d/locked/db; chmod 500 $d/locked; done; exit 1;;\n" +
			"'run --rm') "
		if helperWorks {
			script += "chmod 700 " + locked + "; rm -r " + locked
		} else {
			script += "echo 'no such image' >&2; exit 1"
		}
		script += ";;\nesac\n"
		if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		archive := composeArchive(t, "mealie", nil)
		said := stderrOf(t, func() {
			if _, err := RunDrill("mealie", DrillOptions{Archive: archive}); err != nil {
				t.Error(err)
			}
		})
		left, _ := filepath.Glob(tmp + "/homebutler-drill-*")
		if helperWorks && (len(left) > 0 || said != "") {
			t.Errorf("the drill left %v and said %q", left, said)
		}
		if !helperWorks && (len(left) != 1 || !strings.Contains(said, left[0]) || !strings.Contains(said, "no such image")) {
			t.Errorf("the drill left %v and said %q", left, said)
		}
	}
}
