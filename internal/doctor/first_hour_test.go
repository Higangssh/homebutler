package doctor

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/inventory"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/ports"
	"github.com/Higangssh/homebutler/internal/watch"
)

// Doctor's next step for Docker not answering was to run doctor.
func TestWhatStoppedDoctorIsNotAnsweredWithDoctor(t *testing.T) {
	r := &Result{}
	checkCollectionWarnings(r, &inventory.Inventory{Warnings: []string{"docker: this user may not use Docker: permission denied"}})
	got := findingsFor(r, "incomplete")
	if len(got) != 1 || got[0].Command != "" || got[0].Tool != "" || got[0].Runner != "" {
		t.Fatalf("the finding still sends people round in a circle: %+v", got)
	}
	if !strings.Contains(got[0].Detail, "may not use Docker") {
		t.Errorf("the cause is lost: %+v", got[0])
	}
}

func exposure(t *testing.T, accepted []string, listening ...ports.PortInfo) []Finding {
	t.Helper()
	r := &Result{}
	checkPublicPorts(r, &config.Config{Path: "/etc/hb.yaml", Doctor: config.DoctorConfig{AcceptedPorts: accepted}}, listening)
	return findingsFor(r, "exposure")
}

func TestAnAcceptedPortIsNotWarnedAbout(t *testing.T) {
	web := ports.PortInfo{Protocol: "tcp", Address: "0.0.0.0", Port: "8080", Process: "web"}
	web6 := ports.PortInfo{Protocol: "tcp", Address: "[::]", Port: "8080", Process: "web"}
	db := ports.PortInfo{Protocol: "tcp", Address: "0.0.0.0", Port: "5432", Process: "docker-proxy", Container: "db (postgres:17)"}

	got := exposure(t, nil, web, web6, db)
	if len(got) != 1 || got[0].Severity != SeverityWarn || got[0].Title != "2 port(s) are listening on all interfaces" ||
		got[0].Detail != "5432/tcp db (postgres:17) through docker-proxy, 8080/tcp web." {
		t.Fatalf("with nothing accepted: %+v", got)
	}
	if want := "write accepted_ports: [5432/tcp] under doctor: in /etc/hb.yaml,"; !strings.Contains(got[0].Action, want) {
		t.Errorf("the finding does not say how to accept a port: %q", got[0].Action)
	}

	got = exposure(t, []string{"8080"}, web, web6, db)
	if len(got) != 1 || got[0].Severity != SeverityWarn || got[0].Title != "1 port(s) are listening on all interfaces, besides 1 accepted" ||
		!strings.HasPrefix(got[0].Detail, "5432/tcp ") || !strings.Contains(got[0].Detail, "Accepted in doctor.accepted_ports: 8080/tcp web.") {
		t.Fatalf("with one accepted: %+v", got)
	}
	// A second accepted_ports: beside the first would not load.
	if want := "change accepted_ports under doctor: in /etc/hb.yaml to [8080/tcp, 5432/tcp],"; !strings.Contains(got[0].Action, want) {
		t.Errorf("the finding does not say how to accept one more: %q", got[0].Action)
	}

	got = exposure(t, []string{"8080/tcp", "5432/TCP"}, web, web6, db)
	if len(got) != 1 || got[0].Severity != SeverityPass || !strings.Contains(got[0].Title, "2 port(s)") {
		t.Fatalf("with all accepted: %+v", got)
	}
}

// The entry is a number. Doctor cannot know who was meant, so it says who is.
func TestAnAcceptedPortStillNamesWhoAnswers(t *testing.T) {
	got := exposure(t, []string{"8080"},
		ports.PortInfo{Protocol: "tcp", Address: "0.0.0.0", Port: "8080", Process: "web"},
		ports.PortInfo{Protocol: "tcp", Address: "[::]", Port: "8080", Process: "other"})
	if len(got) != 1 || !strings.Contains(got[0].Detail, "8080/tcp other and web") {
		t.Fatalf("got %+v", got)
	}
}

func TestAnUnreadableAcceptedPortHidesNothing(t *testing.T) {
	for _, entry := range []string{"8080/udp", "8080-8090", "0.0.0.0:8080", "web", "", "08080", "8080/", "80800"} {
		got := exposure(t, []string{entry}, ports.PortInfo{Protocol: "tcp", Address: "*", Port: "8080", Process: "web"})
		if len(got) != 1 || got[0].Severity != SeverityWarn || got[0].Title != "1 port(s) are listening on all interfaces" {
			t.Errorf("%q hid the port: %+v", entry, got)
			continue
		}
		if !strings.Contains(got[0].Detail, "Not read in doctor.accepted_ports") {
			t.Errorf("%q: doctor does not say it was not read: %q", entry, got[0].Detail)
		}
	}
}

// notify test can only fail until there is a channel, so it is not the next step.
func TestAMissingChannelSaysWhereToAddOne(t *testing.T) {
	r := &Result{}
	checkNotifications(r, &config.Config{Path: "/etc/hb.yaml"})
	got := findingsFor(r, "notifications")
	if len(got) != 1 || got[0].Command != "" || got[0].Tool != "" {
		t.Fatalf("got %+v", got)
	}
	for _, want := range []string{"/etc/hb.yaml", "ntfy", "https://docs.homebutler.dev/monitoring/notifications"} {
		if !strings.Contains(got[0].Action, want) {
			t.Errorf("the action does not name %s: %q", want, got[0].Action)
		}
	}

	// No file yet: the place homebutler reads first.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOMEBUTLER_CONFIG", "")
	r = &Result{}
	checkNotifications(r, &config.Config{})
	if want := filepath.Join(home, ".config", "homebutler", "config.yaml"); !strings.Contains(r.Findings[0].Action, want) {
		t.Errorf("the action does not name %s: %q", want, r.Findings[0].Action)
	}

	// A channel that is there and half written.
	r = &Result{}
	checkNotifications(r, &config.Config{Path: "/etc/hb.yaml", Notify: notify.ProviderConfig{Telegram: &notify.TelegramConfig{BotToken: "1:a"}}})
	if got := findingsFor(r, "notifications"); len(got) != 1 || got[0].Command != "homebutler config validate" {
		t.Errorf("got %+v", got)
	}
}

// A unit file is not a service that runs. Doctor passed one that never started.
func TestAnInstalledServiceIsAskedWhetherItRuns(t *testing.T) {
	dir := watchDirWith(t, watch.Target{Container: "nginx", AddedAt: time.Now()})
	installed := func() (bool, string) { return true, "/u/watch.service" }
	for name, tt := range map[string]struct {
		running, known bool
		severity       string
		title, command string
	}{
		"running": {true, true, SeverityPass, "1 target(s) watched by an installed service", ""},
		"stopped": {false, true, SeverityWarn, "1 target(s) on the watch list and the installed service is not running", "homebutler watch install --force"},
		"unknown": {false, false, SeverityInfo, "1 target(s) on the watch list, and it is not known whether the installed service runs", ""},
	} {
		r := &Result{}
		checkWatching(r, nil, dir, installed, func() (bool, bool) { return tt.running, tt.known })
		got := findingsFor(r, "watch")
		if len(got) != 1 || got[0].Severity != tt.severity || got[0].Title != tt.title || got[0].Command != tt.command {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestADashboardThatIsNotRunningIsNotCalledReachable(t *testing.T) {
	yes, no := true, false
	for _, tt := range []struct {
		running        *bool
		severity, says string
	}{
		{&yes, SeverityPass, "Reachable only from this machine."},
		{&no, SeverityInfo, "not running"},
		{nil, SeverityPass, "could not be asked"},
	} {
		r := &Result{}
		checkDashboard(r, &config.Config{}, func() InstalledDashboard {
			return InstalledDashboard{Installed: true, Unit: "/u", Host: "127.0.0.1", Port: 8080, Addressed: true, Running: tt.running}
		})
		f := findingFor(t, r, "exposure")
		if f.Severity != tt.severity || !strings.Contains(f.Title+" "+f.Detail, tt.says) {
			t.Errorf("want %s and %q, got %+v", tt.severity, tt.says, f)
		}
	}
}

func TestATargetWithoutAContainerIsNamed(t *testing.T) {
	dir := watchDirWith(t,
		watch.Target{Container: "rob-web", AddedAt: time.Now()},
		watch.Target{Container: "rob-web2", AddedAt: time.Now()},
		watch.Target{Container: "db", Unit: "app-db-1", AddedAt: time.Now()},
		watch.Target{Container: "blog", Unit: "rob-web1", AddedAt: time.Now()},
		watch.Target{Container: "cron.service", Kind: watch.KindSystemd, AddedAt: time.Now()})
	inv := &inventory.Inventory{Containers: []docker.Container{{ID: "7dd5950d5811", Name: "rob-web", State: "running"}, {ID: "7da000000000", Name: "app-db-1", State: "exited"}}}
	check := func() []Finding {
		r := &Result{}
		checkWatching(r, inv, dir, func() (bool, string) { return true, "/u" }, func() (bool, bool) { return true, true })
		return findingsFor(r, "watch")
	}
	got := check()
	if len(got) != 2 || got[0].Severity != SeverityInfo || !strings.HasPrefix(got[0].Detail, "rob-web2, blog (container rob-web1).") {
		t.Errorf("got %+v", got)
	}
	// Nobody knows which containers there are.
	inv.Failed = []string{inventory.CollectorDocker}
	if got := check(); len(got) != 1 {
		t.Errorf("with docker down: %+v", got)
	}
}

// watch check inspects an ID, so saying that no container is there was wrong.
// watch start does not see it, so saying nothing would be too.
func TestATargetThatIsAContainerIDIsToldFromATypo(t *testing.T) {
	inv := &inventory.Inventory{Containers: []docker.Container{{ID: "7dd5950d5811", Name: "web"}, {ID: "7da000000000", Name: "db"}}}
	full := "7dd5950d5811" + strings.Repeat("0a", 26)
	for id, byID := range map[string]bool{
		"7dd5950d5811": true, "7dd": true, full: true,
		"7d": false, "7dd5950d5812": false, "7dd-web": false, "7DD": false, // docker finds none, or two
	} {
		dir := watchDirWith(t, watch.Target{Container: id, AddedAt: time.Now()})
		r := &Result{}
		checkWatching(r, inv, dir, func() (bool, string) { return true, "/u" }, func() (bool, bool) { return true, true })
		got := findingsFor(r, "watch")
		if len(got) != 2 || got[0].Severity != SeverityInfo {
			t.Errorf("%s: %+v", id, got)
			continue
		}
		title, action := "1 target(s) on the watch list have no container here", "homebutler watch remove "+id+"."
		if byID {
			title = "1 target(s) on the watch list are container IDs, which watch start does not follow"
			action = "homebutler watch add --kind docker web, then " + action
			if !strings.HasPrefix(got[0].Detail, id+" is web. ") {
				t.Errorf("%s: detail = %q", id, got[0].Detail)
			}
		}
		if got[0].Title != title || !strings.HasSuffix(got[0].Action, action) {
			t.Errorf("%s: %+v", id, got[0])
		}
	}
}
