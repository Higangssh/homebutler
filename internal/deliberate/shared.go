package deliberate

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// The records and holds are in the home of whoever ran the command, where a
// watcher that runs as another user does not look. What the two share is Docker.
// So for as long as a job has containers paused or down, it also runs a small
// container of its own whose labels name them.
//
// That container ends with the job, however the job ends: it lives until its
// stdin is closed, which a kill -9 does too. And only who may use Docker can start
// one, and such a user can stop any container anyway. A file that every user can
// find would be one that every user can plant.
const (
	sharedByLabel         = "homebutler.holds"
	sharedContainersLabel = "homebutler.containers"
	sharedImage           = "alpine"
)

// sharedName is what Tell calls the container. Labels alone could be an image's.
var sharedName = regexp.MustCompile(`^homebutler-hold-\d+-[0-9a-f]{8}$`)

// ownContainer is the name of a container that a job of homebutler runs for a
// moment. It is seen on the way up and on the way out, and is nobody's app.
var ownContainer = regexp.MustCompile(`^homebutler-(hold|backup|restore|drill)-\d+-[0-9a-f]{8}(-\d+)?$`)

// OwnContainer reports whether a container of this name is a helper of a job.
func OwnContainer(name string) bool { return ownContainer.MatchString(name) }

// tellTimeout bounds the start of that container, which can have to be pulled.
var tellTimeout = time.Minute

// Tell lets every homebutler that uses this Docker know that the job named by is
// about to pause the containers, when it is a backup, or else to stop them. It
// returns once they can see it. over ends that, and is called when the containers
// run again. A job goes on without it: a watcher of its own user knows from Hold.
func Tell(ctx context.Context, by string, containers []string) (over func(), err error) {
	util.EnsureDockerHost()
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	token := make([]byte, 4)
	_, _ = rand.Read(token)
	name := fmt.Sprintf("homebutler-hold-%d-%s", os.Getpid(), hex.EncodeToString(token))
	cmd := exec.Command("docker", "run", "--rm", "-i", "--name", name, "--network", "none",
		"--label", sharedByLabel+"="+by, "--label", sharedContainersLabel+"="+strings.Join(containers, ","),
		sharedImage, "cat")
	// The docker client passes a Ctrl-C on to the container, which would end it
	// before the job has started the others again.
	util.OwnProcessGroup(cmd)
	cmd.Stdin = r
	cmd.WaitDelay = 5 * time.Second
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	r.Close()
	if err != nil {
		w.Close()
		return nil, err
	}

	up, ended := make(chan bool, 1), make(chan struct{})
	go func() {
		defer close(ended)
		line, _ := bufio.NewReader(out).ReadString('\n')
		up <- line == "up\n"
		_, _ = io.Copy(io.Discard, out)
		_ = cmd.Wait()
	}()
	end := func(patience time.Duration) {
		w.Close()
		select {
		case <-ended:
			return
		case <-time.After(patience):
		}
		_ = cmd.Process.Kill()
		<-ended
		// A client that is killed between the two leaves a container that was
		// made and never started.
		_, _ = util.RunCmdContext(context.Background(), 10*time.Second, "docker", "rm", "-f", name)
	}

	_, _ = w.WriteString("up\n") // cat says it back once it runs
	timeout := time.NewTimer(tellTimeout)
	defer timeout.Stop()
	select {
	case ok := <-up:
		if ok {
			return sync.OnceFunc(func() { end(10 * time.Second) }), nil
		}
		w.Close()
		<-ended
		return nil, errors.New(strings.TrimSpace("the container did not start: " + said.String()))
	case <-timeout.C:
		err = fmt.Errorf("the container did not start within %s", tellTimeout)
	case <-ctx.Done():
		err = ctx.Err()
	}
	end(0)
	return nil, err
}

// A SharedHold is what one job said with Tell.
type SharedHold struct {
	By         string
	Containers []string
	// Since is by Docker's clock and in whole seconds, or zero when docker's
	// answer could not be read.
	Since time.Time
}

// SharedHolds asks Docker for them. A test replaces it.
var SharedHolds = func() ([]SharedHold, error) {
	util.EnsureDockerHost()
	out, err := util.RunCmdContext(context.Background(), 30*time.Second, "docker", "ps", "--no-trunc", "--filter", "label="+sharedByLabel,
		"--format", `{{.Names}}|{{.CreatedAt}}|{{.Label "`+sharedByLabel+`"}}|{{.Label "`+sharedContainersLabel+`"}}`)
	if err != nil {
		return nil, err
	}
	return parseSharedHolds(out.Stdout), nil
}

func parseSharedHolds(out string) []SharedHold {
	var holds []SharedHold
	for line := range strings.Lines(out) {
		col := strings.Split(strings.TrimSpace(line), "|")
		if len(col) != 4 || !sharedName.MatchString(col[0]) || col[2] == "" {
			continue
		}
		h := SharedHold{By: col[2], Containers: strings.Split(col[3], ",")}
		// "2026-12-01 10:00:00 +0900 KST"
		if at := strings.Fields(col[1]); len(at) >= 3 {
			h.Since, _ = time.Parse("2006-01-02 15:04:05 -0700", strings.Join(at[:3], " "))
		}
		if !h.Since.IsZero() && now().Sub(h.Since) > longestHold {
			continue // it hangs, and what it holds is news by now
		}
		holds = append(holds, h)
	}
	return holds
}

// A Look is one look at the holds of every user, for a check that may need it
// for several containers, or for none: Docker is asked at the first question.
type Look struct {
	once  sync.Once
	holds []SharedHold
	err   error
}

// Err is why Docker could not be asked, once Held was.
func (l *Look) Err() error { return l.err }

// Held reports which job, of whatever user, has a container in that state, as
// docker names it: a backup has it paused, and the other jobs have it down. An
// empty state asks for any job that is at work on it or is about to be.
func (l *Look) Held(container, state string) (by string, held bool) {
	l.once.Do(func() { l.holds, l.err = SharedHolds() })
	for _, h := range l.holds {
		if slices.Contains(h.Containers, container) && (state == "" || (h.By == "backup") == (state == "paused")) {
			return h.By, true
		}
	}
	return "", false
}

// claimShared is ClaimDeath for a job of another user. An update ends more runs
// than the one it found, and says itself when the new version does not stay up.
// Any other job stops a container, which takes a kill.
func claimShared(container string, died, killed time.Time) (by string, ok bool) {
	holds, _ := SharedHolds()
	for _, h := range holds {
		if h.By == "backup" || h.Since.IsZero() || died.Before(h.Since) || !slices.Contains(h.Containers, container) {
			continue
		}
		if h.By == "update" || !killed.Before(h.Since) && !killed.After(died) {
			return h.By, true
		}
	}
	return "", false
}
