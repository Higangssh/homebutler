package install

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// How long an app has to stay up before its install is called complete. Vars
// so that a test does not wait them out.
var (
	// settleFor is how long every container has to run without restarting. An
	// image that refuses its settings exits within a second or two of
	// starting. A health check is not waited for: some take minutes to pass.
	settleFor = 5 * time.Second
	// settleLimit is when to stop waiting for that. An app may restart once
	// while it sets itself up and be fine afterwards.
	settleLimit = 20 * time.Second
	settlePoll  = 500 * time.Millisecond
)

// crashLoop is how many restarts since the install began are a crash loop,
// which is said at once and not after settleLimit.
const crashLoop = 3

// logLines is how much of the log NotUpError.Logs holds.
const logLines = "8"

// waitUp is settle. A test of something else replaces it.
var waitUp = settle

// NotUpError is an app that was started and is not known to have stayed up.
// It is left in place for whoever reads this to look at.
type NotUpError struct {
	App string
	// Container is the one to read the logs of.
	Container string
	// State is the app's state in the form Status answers with, and empty
	// when it could not be read. A container caught between two crashes reads
	// as restarting, not as the running Docker reports for that moment.
	State string
	// Restarts is how often its restart policy has started Container again.
	Restarts int
	// Exit is how the last run of Container ended, when it is not running.
	Exit string
	// Err is why the app could not be checked, when that is what went wrong.
	Err error
}

func (e *NotUpError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s was started, but whether it stayed up could not be checked: %v", e.App, e.Err)
	}
	msg := fmt.Sprintf("%s was started and did not stay up: %s", e.App, e.State)
	if e.Restarts == 1 {
		msg += ", 1 restart"
	} else if e.Restarts > 1 {
		msg += fmt.Sprintf(", %d restarts", e.Restarts)
	}
	if e.Exit != "" {
		msg += ", last exit code " + e.Exit
	}
	return msg
}

func (e *NotUpError) Unwrap() error { return e.Err }

// Issue is the error with where to look next, for an answer that is not the
// CLI's. It holds no log lines: some apps print a generated password there.
func (e *NotUpError) Issue() string {
	return fmt.Sprintf("%s.\n    It was left in place. See why: homebutler docker logs %s\n    To remove it: homebutler install uninstall %s",
		e.Error(), e.Container, e.App)
}

// Logs is the last lines Container printed, or nothing when it printed none
// or Docker did not say.
func (e *NotUpError) Logs() []string {
	out, err := dockerCmd("logs", "--tail", logLines, e.Container)
	if err != nil {
		return nil
	}
	// Printed to a terminal, so nothing in it may steer one.
	out = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f {
			return -1
		}
		return r
	}, out)
	if out = strings.TrimSpace(out); out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// settle returns nil once every service of the app has run for settleFor
// without a restart, and a *NotUpError when that does not happen.
func settle(app App) error {
	composeFile := filepath.Join(GetInstalledPath(app.Name), "docker-compose.yml")
	began := time.Now()
	var since time.Time // when the runs now going were first seen
	var last string     // which runs those are
	first := map[string]int{}
	var seen look
	for {
		now := time.Now()
		err := seen.inspect(composeFile)
		switch run := seen.run(); {
		case err != nil || run == "":
			last = ""
		case run != last:
			since, last = now, run
		case now.Sub(since) >= settleFor:
			return nil
		}

		over := now.Sub(began) >= settleLimit
		for _, c := range seen.containers {
			if _, ok := first[c.id]; !ok {
				first[c.id] = c.restarts
			}
			// Counted from the first look, since a container that was
			// already here may have a crash loop behind it.
			over = over || c.restarts-first[c.id] >= crashLoop || c.ended()
		}
		if over {
			return seen.failure(app, err)
		}
		time.Sleep(settlePoll)
	}
}

// look is an app's services and their containers at one moment.
type look struct {
	services   []string
	containers []inspected
}

// inspect brings the containers up to date, and asks compose which they are
// for as long as a service has none.
func (l *look) inspect(composeFile string) error {
	service := map[string]string{}
	for _, c := range l.containers {
		service[c.id] = c.service
	}
	if len(l.missing()) > 0 || len(service) == 0 {
		services, listed, err := composeContainers(composeFile)
		if err != nil {
			return err
		}
		l.services, service = services, map[string]string{}
		for _, c := range listed {
			if !c.OneOff && c.ID != "" && slices.Contains(services, c.Service) {
				service[c.ID] = c.Service
			}
		}
	}
	if len(service) == 0 {
		return errors.New("docker compose lists no container for it")
	}
	containers, err := inspectContainers(slices.Sorted(maps.Keys(service)))
	if err != nil {
		return err
	}
	for i, c := range containers {
		for id, s := range service {
			if strings.HasPrefix(c.id, id) {
				containers[i].service = s
			}
		}
	}
	l.containers = containers
	return nil
}

func (l *look) missing() []string {
	var out []string
	for _, s := range l.services {
		if !slices.ContainsFunc(l.containers, func(c inspected) bool { return c.service == s }) {
			out = append(out, s)
		}
	}
	return out
}

// run names the run every container is on, which changes with any restart,
// and is empty when a service is not up.
func (l *look) run() string {
	if len(l.missing()) > 0 {
		return ""
	}
	var b strings.Builder
	for _, c := range l.containers {
		if c.status != "running" {
			return ""
		}
		fmt.Fprintf(&b, "%s %d %s\n", c.id, c.restarts, c.started)
	}
	return b.String()
}

func (l *look) failure(app App, err error) *NotUpError {
	e := &NotUpError{App: app.Name, Container: app.ContainerName(), Err: err}
	if err != nil {
		return e
	}
	// A crash loop is running for part of the time.
	states := make([]composeContainer, len(l.containers))
	var down, looping []inspected
	for i, c := range l.containers {
		states[i] = composeContainer{Service: c.service, State: c.status}
		if c.status != "running" {
			down = append(down, c)
		} else if c.restarts > 0 {
			states[i].State = "restarting"
			looping = append(looping, c)
		}
	}
	e.State = aggregateState(l.services, states)
	if culprits := append(down, looping...); len(culprits) > 0 {
		c := culprits[0]
		e.Container, e.Restarts = c.name, c.restarts
		if c.status != "running" && c.status != "created" && c.status != "paused" {
			e.Exit = c.exit
		}
	}
	return e
}

// inspected is what docker inspect says about one container.
type inspected struct {
	id, name, service string
	status            string // docker's word: running, restarting, exited and the rest
	restarts          int    // by its restart policy, since it was created or last started by hand
	started           time.Time
	exit              string
}

// ended is a container no restart policy is going to start again: between
// two runs of its policy's, Docker says restarting and not exited.
func (c inspected) ended() bool { return c.status == "exited" || c.status == "dead" }

const inspectFormat = "{{.Id}}|{{.Name}}|{{.State.Status}}|{{.RestartCount}}|{{.State.StartedAt}}|{{.State.ExitCode}}"

// inspectContainers answers for the containers with these IDs, and with an
// error unless Docker answered for all of them.
func inspectContainers(ids []string) ([]inspected, error) {
	out, err := dockerStdout(append([]string{"inspect", "--type", "container", "--format", inspectFormat}, ids...)...)
	var all []inspected
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 6 {
			continue
		}
		c := inspected{id: f[0], name: strings.TrimPrefix(f[1], "/"), status: f[2], exit: f[5]}
		c.restarts, _ = strconv.Atoi(f[3])
		c.started, _ = time.Parse(time.RFC3339Nano, f[4])
		all = append(all, c)
	}
	if err == nil && len(all) != len(ids) {
		err = fmt.Errorf("docker inspect answered for %d of %d containers", len(all), len(ids))
	}
	return all, err
}
