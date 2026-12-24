package cmd

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/remote"
)

func answeringServer(t *testing.T, stdout, stderr string, err error) {
	t.Helper()
	saved := remoteRunSplit
	t.Cleanup(func() { remoteRunSplit = saved })
	remoteRunSplit = func(_ *config.ServerConfig, _ ...string) ([]byte, []byte, error) {
		if err != nil {
			return nil, nil, err
		}
		return []byte(stdout), []byte(stderr), nil
	}
}

// `backup drill web --server pi --json` printed nothing and failed with the
// DrillResult inside the error message, where running it on the server
// prints the result and then fails. doctor --strict --server did the same
// with a warning.
func TestServerPrintsTheAnswerBeforeAFailingVerdict(t *testing.T) {
	const doc = `{"schema_version":1,"status":"warn"}` + "\n"
	answeringServer(t, "", "", &remote.ExitError{
		Status: 1,
		Stdout: []byte(doc),
		Stderr: []byte("error: doctor found 1 warning(s) and 0 failure(s)\n"),
		Err:    errors.New("[pi] remote command failed: Process exited with status 1\n  → Output: error: doctor found 1 warning(s) and 0 failure(s)\n  → Check if homebutler is installed on the remote server: homebutler deploy --server pi"),
	})

	var out, errOut bytes.Buffer
	err := passThroughTo(&out, &errOut, &config.ServerConfig{Name: "pi"}, "doctor", []string{"doctor", "--strict", "--json"})
	if out.String() != doc {
		t.Fatalf("stdout = %q, want the remote's answer", out.String())
	}
	if err == nil {
		t.Fatal("the failing verdict exited 0")
	}
	if got := err.Error(); got != "[pi] doctor found 1 warning(s) and 0 failure(s)" {
		t.Fatalf("error = %q, want the remote's own sentence", got)
	}
}

// Stderr from a remote that succeeded goes to stderr. It used to be printed
// into stdout, ahead of the JSON.
func TestServerKeepsTheStreamsApart(t *testing.T) {
	answeringServer(t, `[]`+"\n", "warning: deprecated\n", nil)
	var out, errOut bytes.Buffer
	if err := passThroughTo(&out, &errOut, &config.ServerConfig{Name: "pi"}, "notify test", []string{"notify", "test", "--json"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "[]\n" || errOut.String() != "warning: deprecated\n" {
		t.Fatalf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

// A remote that printed nothing keeps the explanation Run gives, deploy hint
// and all, and a failure that is not a remote exit is passed on unchanged.
func TestServerFailuresWithoutAnAnswerAreUnchanged(t *testing.T) {
	missing := &remote.ExitError{
		Status: 127,
		Stderr: []byte("bash: homebutler: command not found\n"),
		Err:    errors.New("[pi] remote command failed: Process exited with status 127\n  → Output: bash: homebutler: command not found\n  → Check if homebutler is installed on the remote server: homebutler deploy --server pi"),
	}
	refused := errors.New("[pi] connection refused")
	for _, want := range []error{missing, refused} {
		answeringServer(t, "", "", want)
		var out, errOut bytes.Buffer
		err := passThroughTo(&out, &errOut, &config.ServerConfig{Name: "pi"}, "status", []string{"status"})
		if !errors.Is(err, want) || out.Len() != 0 {
			t.Fatalf("err %v, stdout %q; want %v and nothing printed", err, out.String(), want)
		}
		if want == missing && !strings.Contains(err.Error(), "homebutler deploy --server pi") {
			t.Fatalf("lost the deploy hint: %v", err)
		}
	}
}

// A warning before the error went into the error: the user read
// `error: [pi] warning: …deprecated…` with the real sentence on the line
// after. Here the warning prints on its own line and the error is the
// sentence, so --server reads as the command does on the server.
func TestServerKeepsAWarningOutOfTheError(t *testing.T) {
	const doc = `[{"channel":"webhook","sent":false}]` + "\n"
	const warning = "warning: ~/.homebutler/alerts.yaml is deprecated, move rules/notify into config.yaml\n"
	stderrText := warning + "error: 1 provider(s) failed\n"
	answeringServer(t, "", "", &remote.ExitError{
		Status: 1,
		Stdout: []byte(doc),
		Stderr: []byte(stderrText),
		Err:    errors.New("[pi] remote command failed: Process exited with status 1\n  → Output: " + stderrText),
	})

	var out, errOut bytes.Buffer
	err := passThroughTo(&out, &errOut, &config.ServerConfig{Name: "pi"}, "notify test", []string{"notify", "test", "--json"})
	if out.String() != doc {
		t.Fatalf("stdout = %q", out.String())
	}
	if errOut.String() != warning {
		t.Fatalf("stderr = %q, want the warning alone", errOut.String())
	}
	if err == nil || err.Error() != "[pi] 1 provider(s) failed" {
		t.Fatalf("error = %v, want [pi] 1 provider(s) failed", err)
	}
}

// A server that printed its answer and exited non-zero with nothing on
// stderr used to have that answer printed twice, the second time as the
// error's Output beside a deploy hint for an install that had just run.
func TestServerWithNoReasonSaysOnlyTheStatus(t *testing.T) {
	const doc = `{"app":"web","passed":false}` + "\n"
	answeringServer(t, "", "", &remote.ExitError{
		Status: 3,
		Stdout: []byte(doc),
		Err:    errors.New("[pi] remote command failed: Process exited with status 3\n  → Output: " + doc + "  → Check if homebutler is installed on the remote server: homebutler deploy --server pi"),
	})

	var out, errOut bytes.Buffer
	err := passThroughTo(&out, &errOut, &config.ServerConfig{Name: "pi"}, "backup drill", []string{"backup", "drill", "web", "--json"})
	if out.String() != doc || errOut.Len() != 0 {
		t.Fatalf("stdout %q, stderr %q", out.String(), errOut.String())
	}
	if err == nil || err.Error() != "[pi] exited with status 3" {
		t.Fatalf("error = %v, want [pi] exited with status 3", err)
	}
}

// doctor and report print commands to run, written by the server for itself.
// Pasted on this machine without --server they act on this machine.
func TestCommandsPrintedByAServerSayWhoseTheyAre(t *testing.T) {
	savedJSON := jsonOutput
	t.Cleanup(func() { jsonOutput = savedJSON })
	savedCfg, savedServer, savedArgs := cfg, serverName, os.Args
	t.Cleanup(func() { cfg, serverName, os.Args = savedCfg, savedServer, savedArgs })
	cfg, serverName = &config.Config{Servers: []config.ServerConfig{{Name: "nas", Host: "10.0.0.2"}}}, "nas"
	for _, tt := range []struct {
		printed, command string
		json, want       bool
	}{
		{"[backup] No backups found\n   $ homebutler backup\n", "doctor", false, true},
		{"[backup] No backups found\n   $ homebutler backup\n", "doctor --strict", false, true},
		{"→ Check why web is not running: homebutler docker logs web\n", "report", false, true},
		{"No significant changes\n", "report", false, false},
		{`{"command":"homebutler backup"}`, "doctor", true, false},
		// Containers with those names, and a log that names homebutler.
		{"homebutler started\n", "docker logs report", false, false},
		{"homebutler started\n", "docker logs doctor", false, false},
	} {
		jsonOutput = tt.json
		answeringServer(t, tt.printed, "", nil)
		args := strings.Fields(tt.command)
		cmd, _, err := rootCmd.Find(args)
		if err != nil {
			t.Fatal(err)
		}
		os.Args = append([]string{"homebutler"}, append(args, "--server", "nas")...)
		said := stderrOf(t, func() {
			if handled, err := maybeRouteRemote(cmd); !handled || err != nil {
				t.Errorf("%s: handled %v, %v", tt.command, handled, err)
			}
		})
		if got := strings.Contains(said, "are for nas"); got != tt.want {
			t.Errorf("%s, json %v: stderr = %q", tt.command, tt.json, said)
		}
	}
}
