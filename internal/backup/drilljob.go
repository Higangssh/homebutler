package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// startDrills begins one drill or several, and removes what one on the same
// folder left in Docker when it was killed, and any left in the temporary folder. The caller holds the folder's lock
// and calls end.
func startDrills(folder string) *job {
	j := startJob("drill", folder)
	if err := j.removeLeftoverDrills(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not remove what an interrupted drill left: %v\n", err)
	}
	if err := removeLeftoverTemps(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not remove what an earlier drill left: %v\n", err)
	}
	// Fetched once for all apps, and only when one of them has a database.
	var remove func() error
	j.sqlite = sync.OnceValues(func() (dir string, err error) {
		dir, remove, err = j.fetchSQLite()
		return dir, err
	})
	end := j.end
	j.end = func() {
		if remove != nil {
			_ = remove()
		}
		end()
	}
	return j
}

// removeLeftoverDrills removes the containers and networks of a drill that was
// killed, going by their labels; see removeLeftoverHelpers.
func (j *job) removeLeftoverDrills() error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	list := func(name string, args ...string) (names []string, err error) {
		out, err := dockerCmdContext(ctx, append(args, "--filter", "label="+helperLabel+"="+j.what,
			"--format", `{{.Label "`+helperPidLabel+`"}}|`+name+`|{{.Label "`+helperFolderLabel+`"}}`)...)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(out, "\n") {
			parts := strings.SplitN(strings.TrimSpace(line), "|", 3)
			if len(parts) == 3 && parts[2] == j.folder && !ownerRuns(parts[0]) {
				names = append(names, parts[1])
			}
		}
		return names, nil
	}
	containers, err := list("{{.Names}}", "ps", "-a", "--no-trunc")
	if err != nil {
		return err
	}
	for _, name := range containers {
		if err := removeContainer(name); err != nil {
			return err
		}
	}
	networks, err := list("{{.Name}}", "network", "ls", "--no-trunc")
	if err != nil {
		return err
	}
	for _, name := range networks {
		if _, err := dockerCmdContext(ctx, "network", "rm", name); err != nil {
			return err
		}
	}
	return nil
}

// removeContainer removes a container and the volumes its image made for it, and
// waits until it is gone: docker says no to a second one asking, before it is.
func removeContainer(name string) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	for ctx.Err() == nil {
		if _, err = dockerCmdContext(ctx, "rm", "-f", "-v", name); err == nil || strings.Contains(strings.ToLower(err.Error()), "no such container") {
			return nil
		}
		if !strings.Contains(err.Error(), "already in progress") {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

// unlessInterrupted is f, and does not wait for it when the job is interrupted.
// It is for one that only asks how something is.
func unlessInterrupted[T any](j *job, f func() (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	got := make(chan answer, 1)
	go func() {
		v, err := f()
		got <- answer{v, err}
	}()
	select {
	case a := <-got:
		return a.v, a.err
	case <-j.ctx.Done():
		var none T
		return none, errors.New("interrupted")
	}
}
