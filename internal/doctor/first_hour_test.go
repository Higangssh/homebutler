package doctor

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/inventory"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/ports"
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
	if !strings.Contains(got[0].Action, `add "5432/tcp" to accepted_ports under doctor: in /etc/hb.yaml`) {
		t.Errorf("the finding does not say how to accept a port: %q", got[0].Action)
	}

	got = exposure(t, []string{"8080"}, web, web6, db)
	if len(got) != 1 || got[0].Severity != SeverityWarn || got[0].Title != "1 port(s) are listening on all interfaces, besides 1 accepted" ||
		!strings.HasPrefix(got[0].Detail, "5432/tcp ") || !strings.Contains(got[0].Detail, "Accepted in doctor.accepted_ports: 8080/tcp web.") {
		t.Fatalf("with one accepted: %+v", got)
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
