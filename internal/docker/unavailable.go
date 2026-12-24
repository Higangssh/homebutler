package docker

import (
	"errors"
	"fmt"
	"os/user"
	"runtime"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

// Why docker did not answer. They are kept apart because the cure for one is
// a wrong turn for the other: a user outside the docker group who is told that
// the daemon is not running goes and restarts one that is fine.
var (
	ErrNoAccess   = errors.New("this user may not use Docker")
	ErrNotRunning = errors.New("docker daemon is not running")
)

// Unavailable says why docker did not answer, from the output of the command
// that failed. A reason it does not know goes out in docker's own words and
// under no name of ours.
func Unavailable(out string, err error) error {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "ERROR: ")
		lower := strings.ToLower(line)
		switch {
		// Not any "permission denied": docker also warns that it may not read
		// its own config file, beside whatever really went wrong.
		case strings.Contains(lower, "permission denied while trying to connect"),
			strings.Contains(lower, "connect: permission denied"),
			strings.Contains(lower, "docker_engine: access is denied"):
			return fmt.Errorf("%w: %s%s", ErrNoAccess, clipLine(line), groupHint())
		case strings.Contains(lower, "cannot connect to the docker daemon"),
			strings.Contains(lower, "failed to connect to the docker api"),
			strings.Contains(lower, "daemon is not running"):
			return fmt.Errorf("%w: %s", ErrNotRunning, clipLine(line))
		}
	}
	return fmt.Errorf("docker did not answer: %s", lastLine(out, err))
}

// groupHint is how the owner lets this user in. It goes into the error, which
// is the one thing the CLI, doctor, report, an agent and a hub reading over
// SSH all show. Only Linux has the group.
func groupHint() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	name := "<user>"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = util.ShellQuote(u.Username)
	}
	return ". The owner of this machine can allow it with: sudo usermod -aG docker " + name +
		" (then sign in again). Being in that group amounts to root here"
}

// lastLine is where docker puts its reason, or err when it printed nothing.
// The output holds both streams, so what comes before it can be anything.
func lastLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return clipLine(last)
	}
	if err == nil {
		return "no reason given"
	}
	return err.Error()
}

func clipLine(s string) string {
	const most = 300
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}
