package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// How long a docker command may take before it counts as one that hangs.
const (
	quick = 2 * time.Minute
	slow  = 15 * time.Minute // stops and starts containers
	long  = 3 * time.Hour    // pulls an image, or copies the data
)

// runDocker runs one docker command and returns its stdout. A signal to this
// process does not reach it. lock is passed on to it; see util.RunCmdHolding. A
// variable, so that a test never reaches a real daemon.
var runDocker = func(ctx context.Context, timeout time.Duration, stdin io.Reader, lock *os.File, args ...string) (string, error) {
	util.EnsureDockerHost()
	out, err := util.RunCmdHolding(ctx, timeout, stdin, lock, "docker", args...)
	if err != nil {
		if why := lastLine(out.Stderr); why != "" {
			err = fmt.Errorf("%w: %s", err, why)
		}
	}
	return out.Stdout, err
}

// lastLine is what a command said last, which is where docker says what went
// wrong. Only stderr is ever quoted: stdout can hold a container's variables.
func lastLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(printable(stderr)), "\n")
	line := []rune(strings.TrimSpace(lines[len(lines)-1]))
	return string(line[:min(len(line), 300)])
}

// printable leaves out what could steer a terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// docker runs a command that changes no container.
func (e *engine) docker(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	return runDocker(ctx, timeout, nil, nil, args...)
}

// compose runs docker compose on the app. One that changes containers keeps the
// app's lock until it is over, whatever becomes of this process.
func (e *engine) compose(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	lock := e.lock.File()
	if timeout != slow {
		lock = nil
	}
	return runDocker(ctx, timeout, nil, lock, append([]string{"compose", "-f", e.composeFile}, args...)...)
}

// project is the part of `docker compose config` an update reads.
type project struct {
	Services map[string]struct {
		Image   string          `json:"image"`
		Build   json.RawMessage `json:"build"`
		Volumes []struct {
			Type     string `json:"type"`
			Source   string `json:"source"`
			Target   string `json:"target"`
			ReadOnly bool   `json:"read_only"`
		} `json:"volumes"`
	} `json:"services"`
}

// container is the part of `docker inspect` an update reads.
type container struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	Image string `json:"Image"`
	State struct {
		Status    string    `json:"Status"`
		StartedAt time.Time `json:"StartedAt"`
		ExitCode  int       `json:"ExitCode"`
	} `json:"State"`
	RestartCount int `json:"RestartCount"`
	Config       struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
	} `json:"NetworkSettings"`
	Mounts []mount `json:"Mounts"`
}

type mount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}

func (c container) service() string { return c.Config.Labels["com.docker.compose.service"] }

func (c container) running() bool { return c.State.Status == "running" }

// inspect reads containers. One that is gone by then is left out.
func (e *engine) inspect(ctx context.Context, ids ...string) ([]container, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out, err := e.docker(ctx, quick, append([]string{"inspect", "--type", "container"}, ids...)...)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such") {
		return nil, err
	}
	var all []container
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		return nil, fmt.Errorf("read docker inspect: %w", err)
	}
	for i := range all {
		all[i].Name = strings.TrimPrefix(all[i].Name, "/")
	}
	return all, nil
}

// containers are the app's, running or not, without what `compose run` made.
func (e *engine) containers(ctx context.Context) ([]container, error) {
	out, err := e.compose(ctx, quick, "ps", "-a", "-q", "--orphans=false")
	if err != nil {
		return nil, err
	}
	all, err := e.inspect(ctx, strings.Fields(out)...)
	return slices.DeleteFunc(all, func(c container) bool {
		return c.Config.Labels["com.docker.compose.oneoff"] == "True"
	}), err
}

// imageID is the image a reference names on this machine.
func (e *engine) imageID(ctx context.Context, ref string) (string, error) {
	return e.docker(ctx, quick, "image", "inspect", "--format", "{{.Id}}", ref)
}

// versionLabel is all an image may say about itself here. It ends up on a
// terminal and before an agent, and whoever made the image wrote it.
var versionLabel = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)

// version is what an image calls its version, or "" when it does not.
func (e *engine) version(ctx context.Context, id string) string {
	out, err := e.docker(ctx, quick, "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.version"}}`, id)
	if err != nil || !versionLabel.MatchString(out) {
		return ""
	}
	return out
}

// port is where on this machine the app's own port can be asked.
func (e *engine) port(containers []container) (string, error) {
	for _, c := range containers {
		if c.HostConfig.NetworkMode == "host" {
			return e.health.ContainerPort, nil
		}
		for _, b := range c.NetworkSettings.Ports[e.health.ContainerPort+"/tcp"] {
			switch b.HostIP {
			case "", "0.0.0.0", "::", "127.0.0.1", "::1":
				return b.HostPort, nil
			}
		}
	}
	return "", advise(fmt.Errorf("its port %s is not published on this machine's localhost, so homebutler cannot ask it whether it works", e.health.ContainerPort), "%s", e.byHand())
}

// hostPath undoes the prefix some Docker Desktop versions report a shared folder
// under.
func hostPath(p string) string {
	if runtime.GOOS != "linux" {
		if rest, ok := strings.CutPrefix(p, "/host_mnt/"); ok {
			return "/" + rest
		}
	}
	return p
}

// files does a step on the app's files.
//
// The daemon writes as whatever user the image has, so on Linux a user in the
// docker group can often not read the app's data, let alone give a copy its
// owner. Docker is root there, and this user may use it: the step is done by this
// same program in a container of the image that is on this machine already.
func (e *engine) files(ctx context.Context, op string, id string, units []string) (int64, error) {
	j := fileJob{Op: op, Dir: e.dir, ID: id, Units: units}
	// Made here, so that they belong to who owns the app's folder.
	if into := map[string]string{opCopy: copyingDir, opSwap: failedDir}[op]; into != "" {
		for _, dir := range []string{j.path(), j.path(into)} {
			if err := e.mkdir(dir); err != nil {
				return 0, err
			}
		}
	}
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		return j.do(ctx)
	}
	if op == opMeasure { // which needs no container when this user can read it all
		if size, err := j.do(ctx); !errors.Is(err, fs.ErrPermission) {
			return size, err
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	image, err := e.helperImage(ctx)
	if err != nil {
		return 0, err
	}
	j.Dir = asRootDir
	arg, err := json.Marshal(j)
	if err != nil {
		return 0, err
	}
	// Its other end closes when this process ends, however it ends.
	r, w, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer r.Close()
	defer w.Close()
	name, folder := e.helperMount(op)
	out, err := runDocker(ctx, long, r, e.lock.File(), "run", "--rm", "-i", "--name", name,
		"--label", "homebutler.helper=update", "--pull", "never", "--no-healthcheck", "--network", "none",
		"--user", "0:0", "--userns", "host", "--security-opt", "label=disable", "--read-only",
		"-v", exe+":/homebutler:ro", "-v", folder,
		"--entrypoint", "/homebutler", image, asRootArg, string(arg))
	if err != nil {
		if ctx.Err() != nil {
			// Only the client was ended. It is let finish: there is no error to
			// add to the interruption, and the container ends with its stdin.
			w.Close()
			_, _ = e.docker(context.WithoutCancel(ctx), quick, "rm", "-f", name)
		}
		return 0, err
	}
	var size int64
	if _, err := fmt.Sscan(out, &size); err != nil {
		return 0, errors.New("the helper container did not answer")
	}
	return size, nil
}

// helperMount is the helper container's name and how it has the app's folder. A
// dry run measures too, perhaps beside an update.
func (e *engine) helperMount(op string) (name, folder string) {
	name, folder = e.helperName(), e.dir+":"+asRootDir
	if op == opMeasure {
		return fmt.Sprintf("%s-measure-%d", name, os.Getpid()), folder + ":ro"
	}
	return name, folder
}

// helperImage is an image of the app that is on this machine. Which one does not
// matter: nothing in it is run.
func (e *engine) helperImage(ctx context.Context) (string, error) {
	var any []string
	for _, s := range e.rec.Services {
		any = append(any, e.rollbackTag(s))
	}
	for _, c := range e.found {
		any = append(any, c.Image)
	}
	for _, s := range e.rec.Services {
		any = append(any, s.NewImage, s.Image)
	}
	for _, ref := range any {
		if id, err := e.imageID(ctx, ref); ref != "" && err == nil {
			return id, nil
		}
	}
	return "", errors.New("no image of the app is on this machine any more")
}

// runLogs is the last a container printed, on both of its streams. A variable for
// the same reason as runDocker.
var runLogs = func(ctx context.Context, id string) (string, error) {
	util.EnsureDockerHost()
	out, err := util.RunCmdContext(ctx, quick, "docker", "logs", "--tail", "200", id)
	return out.Combined, err
}
