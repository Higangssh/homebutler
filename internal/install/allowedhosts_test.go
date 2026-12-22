package install

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/composefile"
)

// reachedBy replaces what this machine says it can be reached by.
func reachedBy(t *testing.T, names ...string) {
	t.Helper()
	real := serverNames
	t.Cleanup(func() { serverNames = real })
	serverNames = func() []string { return append([]string{"localhost"}, names...) }
}

func installedHosts(t *testing.T) string {
	t.Helper()
	hosts, err := composefile.Env(filepath.Join(AppDir("homepage"), "docker-compose.yml"), "homepage", allowedHostsVar)
	if err != nil {
		t.Fatal(err)
	}
	return hosts
}

func TestHomepageIsToldTheNamesOfThisServer(t *testing.T) {
	withScriptedDocker(t, &fakeDocker{})
	reachedBy(t, "nas", "192.0.2.7", "nas")
	app := Registry["homepage"]
	install := func(port, want string) {
		t.Helper()
		if _, err := Install(app, InstallOptions{Port: port}); err != nil {
			t.Fatal(err)
		}
		if got := installedHosts(t); got != want {
			t.Errorf("on port %s: %q, want %q", port, got, want)
		}
	}
	install("", "localhost:3010,nas:3010,192.0.2.7:3010")

	// The owner adds two names, and the address changes.
	composeFile := filepath.Join(AppDir("homepage"), "docker-compose.yml")
	edited := strings.Replace(readFile(t, composeFile), "HOSTS=", "HOSTS=home.example.com, nas.example:3010 ,", 1)
	if err := os.WriteFile(composeFile, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	reachedBy(t, "nas", "192.0.2.8")
	install("", "localhost:3010,nas:3010,192.0.2.8:3010,home.example.com,nas.example:3010,192.0.2.7:3010")
	install("3055", "localhost:3055,nas:3055,192.0.2.8:3055,home.example.com,nas.example:3055,192.0.2.7:3055")
	// A browser leaves port 80 out of what it sends.
	install("80", "localhost,nas,192.0.2.8,home.example.com,nas.example,192.0.2.7")
}

func TestAReinstallReadsTheHostsThatAreThere(t *testing.T) {
	for _, tt := range []struct {
		name, env, want string
		refused         bool
	}{
		{name: "none, as 1.15.0 wrote it", env: "- PUID=1000", want: "localhost:3010"},
		{name: "any", env: "- HOMEPAGE_ALLOWED_HOSTS=*", want: "*"},
		{name: "in a mapping", env: "HOMEPAGE_ALLOWED_HOSTS: home.example.com", want: "localhost:3010,home.example.com"},
		{name: "in the shell it was started from", env: "- HOMEPAGE_ALLOWED_HOSTS=${HOSTS}", refused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeDocker{}
			withScriptedDocker(t, f)
			reachedBy(t)
			composeFile := filepath.Join(AppDir("homepage"), "docker-compose.yml")
			old := "services:\n  homepage:\n    environment:\n      " + tt.env + "\n"
			if err := os.MkdirAll(filepath.Dir(composeFile), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(composeFile, []byte(old), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Install(Registry["homepage"], InstallOptions{})
			if tt.refused {
				if err == nil || readFile(t, composeFile) != old || f.saw("compose -f "+composeFile+" up") {
					t.Errorf("a list that cannot be read has to stop the install and leave the file: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := installedHosts(t); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOnlyAnAppThatNeedsItIsToldItsHosts(t *testing.T) {
	for name, app := range Registry {
		if app.AllowedHosts != strings.Contains(app.ComposeFile, "{{.AllowedHosts}}") {
			t.Errorf("%s: AllowedHosts is %v and its template disagrees", name, app.AllowedHosts)
		}
	}
}

func TestTheNamesOfAHost(t *testing.T) {
	for host, want := range map[string]string{
		"NAS":           "nas nas nas.local",
		"Mini.local":    "mini.local mini mini.local",
		"nas.lan.":      "nas.lan nas nas.local",
		"localhost":     "",
		"a,b":           "",
		`x" - y: "$(z)`: "",
	} {
		if got := strings.Join(namesOfHost(host), " "); got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
	for _, name := range serverNames() {
		if !hostName.MatchString(name) {
			t.Errorf("this machine is called %q", name)
		}
	}
	if names := serverNames(); !slices.Contains(names, "localhost") || !slices.Contains(names, "127.0.0.1") {
		t.Errorf("got %q", names)
	}
}

func TestTheAddressesAServerIsReachedBy(t *testing.T) {
	for _, tt := range []struct {
		iface, ip string
		want      bool
	}{
		{"eth0", "192.168.1.5", true},
		{"br0", "192.168.1.5", true},
		{"tailscale0", "100.64.0.9", true},
		{"docker0", "172.17.0.1", false},
		{"br-0123456789ab", "172.18.0.1", false},
		{"virbr0", "192.168.122.1", false},
		{"lo", "127.0.0.1", false},
		{"eth0", "169.254.3.4", false},
		{"eth0", "2001:db8::5", false},
	} {
		if got := reachableAt(tt.iface, net.ParseIP(tt.ip)); got != tt.want {
			t.Errorf("%s on %s: %v", tt.ip, tt.iface, got)
		}
	}
}
