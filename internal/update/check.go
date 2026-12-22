package update

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
)

// How an app is judged. Vars so that a test does not wait them out.
var (
	// askEvery is between two requests. An app may answer 429 to more.
	askEvery = 2 * time.Second
	// steadyNew is how long the new version has to stay up and answer every
	// request. One that fails on its first job after the start, or that
	// restarts every few seconds, answers in between.
	steadyNew = 30 * time.Second
	// steadyOld is the same for the version that worked before.
	steadyOld = 6 * time.Second
	// nowLimit is how long an app that is not being changed has to answer.
	nowLimit = 10 * time.Second
)

// crashLoop is how many restarts are one, as in an install.
const crashLoop = 3

// ask is a variable so that a test answers for the app.
var ask = func(hc backup.HealthCheck, port string) error {
	_, err := hc.Ask(port)
	return err
}

// check returns nil once every container of the app has run for steady without a
// restart, and the app has answered its health check each time it was asked in
// that time. It gives up at the limit, or as soon as a container has ended or
// keeps restarting. image, when it is set, says which image a service has to run.
func (e *engine) check(ctx context.Context, limit, steady time.Duration, image func(service) string) error {
	e.res.Answers = new(bool)
	began := time.Now()
	var since time.Time // when it was first seen to work, on the run it is on
	var last string     // which run that is
	first := map[string]int{}
	for {
		run, err := e.look(ctx, first, image)
		if run != last || err != nil {
			since, last = time.Time{}, run
		}
		now := time.Now()
		var over *endedError
		switch {
		case ctx.Err() != nil:
			return errInterrupted
		case errors.As(err, &over):
			return err
		case err == nil && since.IsZero():
			since = now
		}
		if err == nil && now.Sub(since) >= steady {
			*e.res.Answers = true
			e.worksSince = since
			return nil
		}
		// One that has begun to answer gets to finish.
		if now.Sub(began) >= limit && since.IsZero() {
			return &lateError{fmt.Errorf("it did not answer as it should within %s: %w", limit.Round(time.Second), err)}
		}
		select {
		case <-ctx.Done():
		case <-time.After(askEvery):
		}
	}
}

// lateError is an app that ran out of time and may only have needed more.
type lateError struct{ error }

func (e *lateError) Unwrap() error { return e.error }

// endedError is a container that will not come up by waiting.
type endedError struct{ msg string }

func (e *endedError) Error() string { return e.msg }

// look asks once. run names the run every container is on.
func (e *engine) look(ctx context.Context, first map[string]int, image func(service) string) (run string, err error) {
	all, err := e.containers(ctx)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range e.rec.Services {
		var c *container
		for i := range all {
			if all[i].service() == s.Name {
				c = &all[i]
			}
		}
		if c == nil {
			return "", fmt.Errorf("service %s has no container", s.Name)
		}
		if _, ok := first[c.ID]; !ok {
			first[c.ID] = c.RestartCount
		}
		// Between two runs of its restart policy docker says restarting.
		if s := c.State.Status; s == "exited" || s == "dead" {
			return "", &endedError{fmt.Sprintf("container %s exited with code %d", c.Name, c.State.ExitCode)}
		}
		if c.RestartCount-first[c.ID] >= crashLoop {
			msg := fmt.Sprintf("container %s keeps restarting", c.Name)
			if !c.running() { // docker says 0 for a run that has not ended
				msg += fmt.Sprintf(", last with exit code %d", c.State.ExitCode)
			}
			return "", &endedError{msg}
		}
		if !c.running() {
			return "", fmt.Errorf("container %s is %s", c.Name, c.State.Status)
		}
		if image != nil && c.Image != image(s) {
			return "", &endedError{fmt.Sprintf("container %s runs another image than the one it was to be started with", c.Name)}
		}
		fmt.Fprintf(&b, "%s %d %s\n", c.ID, c.RestartCount, c.State.StartedAt)
	}
	port, err := e.port(all)
	if err != nil {
		return "", &endedError{err.Error()}
	}
	return b.String(), ask(e.health, port)
}

// limit is how long the app may take before it answers. The new version may have
// a database to migrate, and its limit can be given.
func (e *engine) limit(isNew bool) time.Duration {
	if isNew && e.opts.Wait > 0 {
		return e.opts.Wait
	}
	return e.health.BootTimeout + e.health.HealthTimeout
}

func oldImage(s service) string { return s.OldImage }
func newImage(s service) string { return s.NewImage }
