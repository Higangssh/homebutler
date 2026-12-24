package remote

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
)

// A remote command runs the remote binary, and when that binary predates the
// command it is asked for, the only thing said used to be "unknown command"
// with a hint to check an install that is already there.
//
// This is easy to walk into. The commands that existed back then still work,
// so the setup looks correct until the first one that did not — and then the
// failure looks like a missing install rather than an old one.
func TestAnOlderRemoteNamesBothVersions(t *testing.T) {
	old := LocalVersion
	LocalVersion = "0.35.1"
	t.Cleanup(func() { LocalVersion = old })

	server := &config.ServerConfig{Name: "pi", Host: "192.168.0.4"}
	out := []byte("error: unknown command: report (run 'homebutler help' for usage)")

	err := remoteCommandError(server, "0.8.0", []string{"report", "--json"}, out, errors.New("Process exited with status 1"))

	for _, want := range []string{"0.8.0", "0.35.1", "homebutler upgrade", "report"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the failure does not mention %q: %v", want, err)
		}
	}
	// The old hint sent someone to check an install that is already there.
	if strings.Contains(err.Error(), "homebutler deploy") {
		t.Fatalf("still points at deploy: %v", err)
	}
	if class := Classify(err); class != ClassRemote {
		t.Fatalf("classed %q, want %q", class, ClassRemote)
	}
}

// Nothing installed at all is a different problem with a different answer, and
// it keeps the answer it had.
func TestARemoteWithNoHomebutlerStillSaysDeploy(t *testing.T) {
	server := &config.ServerConfig{Name: "pi", Host: "192.168.0.4"}
	out := []byte("bash: homebutler: command not found")

	// No version came back, because there is nothing there to ask.
	err := remoteCommandError(server, "", []string{"report"}, out, exited(127))

	// The hint left --server out, and deploy takes no argument.
	if !strings.HasSuffix(err.Error(), ": homebutler deploy --server pi") {
		t.Fatalf("a missing install should point at deploy: %v", err)
	}
	if strings.Contains(err.Error(), "upgrade") {
		t.Fatalf("a missing install should not point at upgrade: %v", err)
	}
}

// A command that failed for its own reasons is not a version problem, whatever
// the far side is running.
func TestAFailureThatIsNotAboutTheVersionIsUnchanged(t *testing.T) {
	server := &config.ServerConfig{Name: "pi", Host: "192.168.0.4"}
	out := []byte("error: docker daemon is not running")

	err := remoteCommandError(server, "0.8.0", []string{"docker", "list"}, out, exited(1))

	if strings.Contains(err.Error(), "upgrade") {
		t.Fatalf("an unrelated failure was explained as a version mismatch: %v", err)
	}
	if !strings.Contains(err.Error(), "docker daemon is not running") {
		t.Fatalf("the remote's own output is gone: %v", err)
	}
}

// exited is a remote command that ended with this status.
type exited int

func (e exited) Error() string   { return fmt.Sprintf("Process exited with status %d", int(e)) }
func (e exited) ExitStatus() int { return int(e) }

// Every failure said to check the install and deploy, so an agent asked for the
// logs of a container that is not there told its user to install homebutler
// again on a server where it had just answered.
func TestOnlyAMissingBinaryPointsAtTheInstall(t *testing.T) {
	const install = "installed"
	for _, c := range []struct {
		name, version, bin, out string
		status                  exited
		want, not               string
	}{
		{"a mistyped container", "1.19.0", "", "error: failed to get logs for web: exit status 1\n", 1, "[pi] failed to get logs for web: exit status 1", install},
		{"a version that could not be read", "", "", "error: failed to get logs for web: exit status 1\n", 1, "[pi] failed to get logs for web: exit status 1", install},
		{"a warning before the error is kept", "1.19.0", "", "warning: deprecated\nerror: no\n", 1, "warning: deprecated", install},
		{"no error line", "1.19.0", "", "Killed\n", 137, "Killed", install},
		{"built for another processor", "", "", "sh: 1: homebutler: Exec format error\n", 126, "homebutler deploy --server pi", "bin"},
		{"a bin that is not there", "", "~/hb", "sh: 1: hb: not found\n", 127, "bin is \"~/hb\" for this server", "deploy"},
	} {
		server := &config.ServerConfig{Name: "pi", Host: "192.168.0.4", BinPath: c.bin}
		err := remoteCommandError(server, c.version, []string{"docker", "logs"}, []byte(c.out), c.status)
		if !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), c.not) {
			t.Errorf("%s: %v", c.name, err)
		}
		if strings.HasPrefix(c.want, "[pi] ") && err.Error() != c.want {
			t.Errorf("%s: more than the server's own sentence: %v", c.name, err)
		}
		if Classify(err) != ClassRemote {
			t.Errorf("%s: classed %q", c.name, Classify(err))
		}
	}
}

// Without a local version the explanation is shorter rather than wrong.
func TestTheExplanationSurvivesAnUnknownLocalVersion(t *testing.T) {
	old := LocalVersion
	LocalVersion = ""
	t.Cleanup(func() { LocalVersion = old })

	err := remoteCommandError(&config.ServerConfig{Name: "pi"}, "0.8.0", []string{"report"},
		[]byte("error: unknown command: report"), errors.New("exit 1"))

	if !strings.Contains(err.Error(), "0.8.0") || !strings.Contains(err.Error(), "homebutler upgrade") {
		t.Fatalf("the explanation lost its point: %v", err)
	}
}

// An argument a newer client forwards with a flag the remote's release does
// not have is the same gap one flag at a time, and says so. The flag is
// refused before the command runs, so nothing there changed.
func TestAnOlderRemoteNamesTheFlagItLacks(t *testing.T) {
	old := LocalVersion
	LocalVersion = "1.8.0"
	t.Cleanup(func() { LocalVersion = old })

	err := remoteCommandError(&config.ServerConfig{Name: "pi"}, "1.5.0",
		[]string{"watch", "add", "web", "--json", "--kind", "systemd", "--unit", "nginx.service"},
		[]byte("error: unknown flag: --unit"), errors.New("Process exited with status 1"))

	for _, want := range []string{"1.5.0", "1.8.0", "`watch`", "--unit", "homebutler upgrade"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the failure does not mention %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "homebutler deploy") {
		t.Fatalf("still points at deploy: %v", err)
	}
	if class := Classify(err); class != ClassRemote {
		t.Fatalf("classed %q, want %q", class, ClassRemote)
	}
}
