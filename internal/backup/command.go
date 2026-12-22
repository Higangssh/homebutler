package backup

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

// runCmd runs one external command under commandTimeout and returns what it
// printed on either stream.
func runCmd(name string, args ...string) (string, error) {
	out, err := util.RunCmdContext(context.Background(), commandTimeout, name, args...)
	return out.Combined, withReason(err, out.Stderr)
}

// execDocker is runDocker, in a variable so that a test never reaches a real
// daemon.
var execDocker = runDocker

// runDocker runs one docker command whose answer is read rather than shown, and
// returns its stdout. Only that: compose prints warnings on stderr, and one read
// as a container ID or as part of the JSON makes a good answer look like a bad
// one. It is not reached by a signal to this process; see util.RunCmdApart.
func runDocker(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	util.EnsureDockerHost()
	out, err := util.RunCmdApart(ctx, commandTimeout, stdin, "docker", args...)
	return out.Stdout, withReason(err, out.Stderr)
}

// withReason adds what the command said to a bare "exit status 1".
//
// Only stderr is ever quoted. stdout can be a `docker inspect`, which carries
// every environment variable of the container, passwords included.
func withReason(err error, stderr string) error {
	if err == nil {
		return nil
	}
	if reason := reasonLine(stderr); reason != "" {
		return fmt.Errorf("%w: %s", err, reason)
	}
	return err
}

// signOffs appear in the lines a command ends on after it has already said
// what went wrong: tar's "exiting now", or its broken pipe when the gzip it
// feeds has met a full disk, docker's pointer to --help, and the container's ID
// that docker start closes with.
var signOffs = []string{
	"exiting now",
	"previous errors",
	"child returned status",
	"wrote only",
	"broken pipe",
	"run 'docker",
	"see 'docker",
	"failed to start containers:",
}

// reasonLine is the last line of stderr that says what went wrong, or the
// last line there is when none does.
func reasonLine(stderr string) string {
	lines := strings.Split(stderr, "\n")
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return ' '
			}
			return r
		}, lines[i]))
		if line == "" {
			continue
		}
		if last == "" {
			last = line
		}
		if !isSignOff(line) {
			last = line
			break
		}
	}
	last = secretOption.ReplaceAllString(last, "$1=********")
	if r := []rune(last); len(r) > 300 {
		last = string(r[:300]) + "..."
	}
	return last
}

// secretOption is a password in a mount's options. Docker quotes them when a
// network share does not mount, and hides only the one spelled "password".
var secretOption = regexp.MustCompile(`(?i)\b(pass|password|passwd|pwd|secret|token|credentials)=[^,\s'"]+`)

func isSignOff(line string) bool {
	lower := strings.ToLower(line)
	for _, s := range signOffs {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}
