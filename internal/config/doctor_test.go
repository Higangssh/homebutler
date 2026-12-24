package config

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// `image_updates: false` is the spelling a person reaches for first. yaml's
// own message names a Go type; this one says what to write.
func TestImageUpdatesWrittenAsAValueSaysWhatToWrite(t *testing.T) {
	for _, body := range []string{"image_updates: false", "image_updates: [a, b]"} {
		_, err := Load(writeConfig(t, "doctor:\n  "+body+"\n"))
		if err == nil || !strings.Contains(err.Error(), "enabled: false") || strings.Contains(err.Error(), "config.") {
			t.Fatalf("%s: err = %v", body, err)
		}
	}
}

func TestImageUpdatesTTLIsHeldToARange(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"1s":    MinImageUpdatesTTL,
		"5m":    5 * time.Minute,
		"720h":  MaxImageUpdatesTTL,
		"-1h":   DefaultImageUpdatesTTL,
		"bogus": DefaultImageUpdatesTTL,
	} {
		if got := (ImageUpdatesConfig{CacheTTL: in}).TTL(); got != want {
			t.Errorf("TTL(%q) = %s, want %s", in, got, want)
		}
	}
	r := Validate(writeConfig(t, "doctor:\n  image_updates:\n    cache_ttl: 30s\n"))
	f := requireFinding(t, r, "doctor.image_updates.cache_ttl", SeverityWarning)
	if !strings.Contains(f.Message, "5m0s is used") {
		t.Fatalf("message = %q, want it to say what is used", f.Message)
	}
}

// Leaving the block out keeps the check on; only an explicit false turns it
// off. A plain bool could not tell those apart.
func TestImageUpdatesDefaultsOn(t *testing.T) {
	cfg, err := Load(writeConfig(t, "alerts:\n  cpu: 90\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Doctor.ImageUpdates.On() || cfg.Doctor.ImageUpdates.TTL() != DefaultImageUpdatesTTL {
		t.Fatalf("defaults = %+v", cfg.Doctor.ImageUpdates)
	}

	cfg, err = Load(writeConfig(t, "doctor:\n  image_updates:\n    enabled: false\n    cache_ttl: 30m\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Doctor.ImageUpdates.On() {
		t.Fatal("enabled: false left the check on")
	}
	if cfg.Doctor.ImageUpdates.TTL() != 30*time.Minute {
		t.Fatalf("ttl = %s, want 30m", cfg.Doctor.ImageUpdates.TTL())
	}
}

func TestValidateReportsAnUnreadableCacheTTL(t *testing.T) {
	r := Validate(writeConfig(t, "doctor:\n  image_updates:\n    cache_ttl: 6 hours\n"))
	requireFinding(t, r, "doctor.image_updates.cache_ttl", SeverityWarning)

	r = Validate(writeConfig(t, "doctor:\n  image_updates:\n    cache_ttl: 6h\n    enabeld: false\n"))
	if _, ok := findingFor(r, "doctor.image_updates.cache_ttl"); ok {
		t.Fatalf("6h was reported: %+v", r.Findings)
	}
	requireFinding(t, r, "enabeld", SeverityWarning)
}

func TestValidateNamesAnAcceptedPortItCannotRead(t *testing.T) {
	path := writeConfig(t, "doctor:\n  accepted_ports: [8080, 443/tcp, 53/udp, 8000-8010]\n")
	r := Validate(path)
	if f := requireFinding(t, r, "doctor.accepted_ports[2]", SeverityError); !strings.Contains(f.Message, "UDP") {
		t.Errorf("message = %q", f.Message)
	}
	if f := requireFinding(t, r, "doctor.accepted_ports[3]", SeverityError); !strings.Contains(f.Message, `"8000-8010"`) {
		t.Errorf("message = %q", f.Message)
	}
	for _, good := range []string{"doctor.accepted_ports[0]", "doctor.accepted_ports[1]"} {
		if f, ok := findingFor(r, good); ok {
			t.Errorf("%s was reported: %+v", good, f)
		}
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	accepted, unread := cfg.Doctor.Accepted()
	if len(accepted) != 2 || !accepted["8080/tcp"] || !accepted["443/tcp"] || len(unread) != 2 {
		t.Errorf("accepted %v, unread %v", accepted, unread)
	}
}

// Written without the list, the key stopped every command from loading the
// config, an installed watch service among them.
func TestAcceptedPortsMayBeOnePort(t *testing.T) {
	for written, want := range map[string]string{
		`"8000/tcp"`: "8000/tcp", "8000/tcp": "8000/tcp", "8000": "8000/tcp",
		"[8000, 443/tcp]": "443/tcp 8000/tcp", "\n    - 8000": "8000/tcp",
		"": "", "[]": "",
	} {
		path := writeConfig(t, "doctor:\n  accepted_ports: "+written+"\n")
		cfg, err := Load(path)
		if err != nil {
			t.Errorf("%q does not load: %v", written, err)
			continue
		}
		accepted, unread := cfg.Doctor.Accepted()
		if got := strings.Join(slices.Sorted(maps.Keys(accepted)), " "); got != want || len(unread) != 0 {
			t.Errorf("%q accepts %q, unread %v", written, got, unread)
		}
		if r := Validate(path); !r.Valid {
			t.Errorf("%q is not valid: %+v", written, r.Findings)
		}
	}

	// Two in one line, and a word: named, and nothing else stops.
	for _, written := range []string{"8000, 443", "true"} {
		path := writeConfig(t, "doctor:\n  accepted_ports: "+written+"\n")
		if _, err := Load(path); err != nil {
			t.Errorf("%q does not load: %v", written, err)
		}
		requireFinding(t, Validate(path), "doctor.accepted_ports[0]", SeverityError)
	}

	for _, written := range []string{"{8000: tcp}", "[8000: tcp]", "[[8000]]"} {
		_, err := Load(writeConfig(t, "doctor:\n  accepted_ports: "+written+"\n"))
		if err == nil || !strings.Contains(err.Error(), "accepted_ports: [8080/tcp, 443/tcp]") || strings.Contains(err.Error(), "unmarshal") {
			t.Errorf("%q: %v", written, err)
		}
	}
}
