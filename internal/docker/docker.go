package docker

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/util"
)

type Container struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	Status string `json:"status"`
	State  string `json:"state"`
	Ports  string `json:"ports"`
}

func List() ([]Container, error) {
	// Check if docker binary exists
	if _, lookErr := util.RunCmd("which", "docker"); lookErr != nil {
		return nil, fmt.Errorf("docker is not installed (binary not found in PATH)")
	}

	out, err := util.DockerCmd("ps", "-a",
		"--format", "{{.ID}}\t{{.Names}}\t{{.Image}}\t{{.Status}}\t{{.State}}\t{{.Ports}}")
	if err != nil {
		return nil, Unavailable(out, err)
	}

	return parseDockerPS(out), nil
}

// ImageIDs answers which image each container runs, keyed by the short
// container ID List reports. docker ps prints the reference the container was
// created from, so a container recreated after a pull under the same tag looks
// unchanged there; the image ID is what says the code underneath moved.
//
// One docker inspect for the whole list, not one per container.
func ImageIDs(containerIDs []string) (map[string]string, error) {
	images, err := ContainerImages(containerIDs)
	return imageIDsOf(images), err
}

// ContainerImage is what a container was created from.
type ContainerImage struct {
	// ImageID is the image it runs.
	ImageID string
	// Reference is the image reference it was created with, as written:
	// nginx:1.27, or alpine@sha256:… for one pinned by digest. docker ps
	// prints an image ID instead when that reference no longer names this
	// image, and also, under the containerd image store, for a reference
	// pinned by digest, so ps alone cannot say which of the two it is.
	Reference string
}

// ContainerImages is ImageIDs with the reference each container was created
// from, from the same single docker inspect.
func ContainerImages(containerIDs []string) (map[string]ContainerImage, error) {
	if len(containerIDs) == 0 {
		return map[string]ContainerImage{}, nil
	}
	args := append([]string{"inspect", "--type", "container", "--format", "{{.Id}} {{.Image}} {{.Config.Image}}"}, containerIDs...)
	raw, err := util.DockerCmd(args...)
	return containerImagesFrom(containerIDs, raw, err)
}

func imageIDsOf(images map[string]ContainerImage) map[string]string {
	out := make(map[string]string, len(images))
	for id, img := range images {
		out[id] = img.ImageID
	}
	return out
}

// imageIDsFrom is containerImagesFrom reduced to the image IDs.
func imageIDsFrom(asked []string, raw string, runErr error) (map[string]string, error) {
	images, err := containerImagesFrom(asked, raw, runErr)
	return imageIDsOf(images), err
}

// containerImagesFrom reads docker inspect's answer for the containers asked
// about.
//
// A container removed between List and the inspect makes docker exit
// non-zero while still answering for the rest, so whatever it did answer is
// returned. The error is for every container it did not answer for, whatever
// the exit status: an answer missing a container, or one that parses to
// nothing, is not a clean read just because docker exited 0.
func containerImagesFrom(asked []string, raw string, runErr error) (map[string]ContainerImage, error) {
	got := parseContainerImages(raw)
	var missing []string
	for _, id := range asked {
		if _, ok := got[shortContainerID(id)]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return got, nil
	}
	msg := fmt.Sprintf("docker inspect answered for %d of %d containers, not %s", len(asked)-len(missing), len(asked), strings.Join(missing, ", "))
	if runErr != nil {
		msg += ": " + runErr.Error()
	}
	if out := strings.TrimSpace(raw); out != "" && len(got) == 0 {
		msg += ": " + out
	}
	return got, errors.New(msg)
}

func shortContainerID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// parseContainerImages reads "<container id> <image id> [<reference>]" lines
// and skips anything else, which is where docker puts its error for a
// container that is gone.
func parseContainerImages(raw string) map[string]ContainerImage {
	out := map[string]ContainerImage{}
	for _, line := range splitLines(raw) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		id, image := fields[0], fields[1]
		// Docker prefixes the image ID with its algorithm; Podman's
		// docker-compatible CLI prints the bare hex.
		if !isHex(id) || !isHex(strings.TrimPrefix(image, "sha256:")) {
			continue
		}
		img := ContainerImage{ImageID: image}
		if len(fields) > 2 {
			img.Reference = fields[2]
		}
		out[shortContainerID(id)] = img
	}
	return out
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// ImageOrigin is where docker says an image came from.
type ImageOrigin struct {
	// RepoDigests are the repo@sha256:… entries docker recorded on pull. The
	// image ID is the digest of the image's config under the classic store
	// and never equals a registry manifest digest there, so these are what a
	// registry's answer is compared against.
	RepoDigests []string
	// RepoTags are the names the image has on this machine now.
	RepoTags []string
	// Known is true when docker reports how the image arrived, which it does
	// from its containerd image store. Without it, an image with no
	// RepoDigests is the only sign of one built here.
	Known bool
	// PulledFrom names the repositories it was pulled from, such as
	// docker.io/library/alpine. Only meaningful when Known.
	PulledFrom []string
	// Built is true when docker recorded building it here.
	Built bool
	// MediaType is what the image's top descriptor is, which the containerd
	// store reports: an index for an image pulled by a multi-platform tag,
	// a single manifest for one pulled by a platform's digest. Empty from
	// the classic store.
	MediaType string
}

// Image stores ImageStore can name.
const (
	StoreClassic    = "classic"
	StoreContainerd = "containerd"
)

// ImageStore says which image store the daemon keeps images in, or "" when
// it cannot tell. The two disagree about RepoDigests: the classic store
// records one only for an image pulled from a registry, and the containerd
// store records one for an image built here too, under its own name.
func ImageStore() (string, error) {
	raw, err := util.DockerCmd("info", "--format", "{{json .DriverStatus}}")
	if err != nil {
		return "", fmt.Errorf("docker info: %w", err)
	}
	return imageStoreFrom(raw), nil
}

// imageStoreFrom reads docker info's DriverStatus. The containerd store says
// so in a driver-type pair; the classic store's graph drivers report their
// own status pairs, with no driver-type. Anything else, including no pairs
// at all, is a daemon this cannot place.
func imageStoreFrom(raw string) string {
	var pairs [][]string
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &pairs) != nil || len(pairs) == 0 {
		return ""
	}
	for _, p := range pairs {
		if len(p) == 2 && p[0] == "driver-type" {
			if strings.HasPrefix(p[1], "io.containerd.snapshotter") {
				return StoreContainerd
			}
			return ""
		}
	}
	return StoreClassic
}

// ImageOrigins answers where each image came from, from one docker image
// inspect for the whole list.
//
// The containerd image store records RepoDigests for an image built here,
// under its own name, so RepoDigests alone would send a locally built
// image's name to Docker Hub to ask about. The Identity docker reports
// alongside is what tells a pull from a build.
func ImageOrigins(imageIDs []string) (map[string]ImageOrigin, error) {
	if len(imageIDs) == 0 {
		return map[string]ImageOrigin{}, nil
	}
	args := append([]string{"image", "inspect", "--format", "{{json .}}"}, imageIDs...)
	raw, err := util.DockerCmd(args...)
	got := parseImageOrigins(raw)
	if err != nil && len(got) == 0 {
		return nil, fmt.Errorf("docker image inspect: %w", err)
	}
	return got, nil
}

// parseImageOrigins reads one JSON object per line and skips anything else,
// which is where docker puts its error for an image that is gone.
func parseImageOrigins(raw string) map[string]ImageOrigin {
	out := map[string]ImageOrigin{}
	for _, line := range splitLines(raw) {
		var img struct {
			ID          string   `json:"Id"`
			RepoDigests []string `json:"RepoDigests"`
			RepoTags    []string `json:"RepoTags"`
			Identity    *struct {
				Pull []struct {
					Repository string `json:"Repository"`
				} `json:"Pull"`
				Build []json.RawMessage `json:"Build"`
			} `json:"Identity"`
			Descriptor *struct {
				MediaType string `json:"mediaType"`
			} `json:"Descriptor"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &img) != nil || !isHex(strings.TrimPrefix(img.ID, "sha256:")) {
			continue
		}
		origin := ImageOrigin{RepoDigests: img.RepoDigests, RepoTags: img.RepoTags}
		if img.Descriptor != nil {
			origin.MediaType = img.Descriptor.MediaType
		}
		if origin.RepoDigests == nil {
			origin.RepoDigests = []string{}
		}
		if img.Identity != nil {
			origin.Known = true
			origin.Built = len(img.Identity.Build) > 0
			for _, p := range img.Identity.Pull {
				if p.Repository != "" {
					origin.PulledFrom = append(origin.PulledFrom, p.Repository)
				}
			}
		}
		out[img.ID] = origin
	}
	return out
}

// ActionResult holds the result of a docker action.
type ActionResult struct {
	Action    string       `json:"action"`
	Container string       `json:"container"`
	Status    ActionStatus `json:"status"`
}

// ActionStatus is how a docker action went. A failed action is an error, not
// a status, so today there is one word; it is a type so a second one has to
// be added here, where the contract lists it, rather than typed at a call site.
type ActionStatus string

const ActionOK ActionStatus = "ok"

// ActionStatuses is the whole vocabulary.
func ActionStatuses() []ActionStatus {
	return []ActionStatus{ActionOK}
}

// announce tells the watcher that homebutler is about to act on a container, so
// that it does not report what the action does as a crash. done records how it
// ended.
func announce(action, name string) (done func(ok bool)) {
	out, _ := util.DockerCmd("inspect", "-f", "{{.State.Status}}|{{.State.StartedAt}}", name)
	running, last := runsFrom(out)
	if running.IsZero() {
		return deliberate.BeginDown(action, name, last)
	}
	return deliberate.Begin(action, name, running)
}

// runsFrom reads "status|startedAt". running is when a container's running run
// started, the run an action on it is meant to end. Zero when its status is
// anything but running — stopped, paused, or restarting in a policy's backoff,
// which .State.Running still calls running — or when it cannot be read, so no
// death is excused by guess. last is when its last run started, whatever it is
// doing now.
func runsFrom(out string) (running, last time.Time) {
	status, started, _ := strings.Cut(strings.TrimSpace(out), "|")
	last, err := time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return time.Time{}, time.Time{}
	}
	if status == "running" {
		running = last
	}
	return running, last
}

func Restart(name string) (*ActionResult, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	done := announce("restart", name)
	out, err := util.DockerCmd("restart", name)
	done(err == nil)
	if err != nil {
		return nil, fmt.Errorf("failed to restart %s: %s", name, out)
	}
	return &ActionResult{Action: "restart", Container: name, Status: ActionOK}, nil
}

func Stop(name string) (*ActionResult, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	done := announce("stop", name)
	out, err := util.DockerCmd("stop", name)
	done(err == nil)
	if err != nil {
		return nil, fmt.Errorf("failed to stop %s: %s", name, out)
	}
	return &ActionResult{Action: "stop", Container: name, Status: ActionOK}, nil
}

// LogsResult holds docker logs output.
type LogsResult struct {
	Container string `json:"container"`
	Lines     string `json:"lines"`
	// Truncated is that older lines were left out, and Note says how many and
	// what to do. Only the MCP server sets them: a terminal gets all it asked
	// for. They come before Logs, where a client that cuts the answer short
	// still shows them.
	Truncated bool   `json:"truncated,omitempty"`
	Note      string `json:"note,omitempty"`
	Logs      string `json:"logs"`
}

func Logs(name string, lines string) (*LogsResult, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	if !ValidLines(lines) {
		return nil, fmt.Errorf("invalid line count: %s (must be a positive integer)", lines)
	}
	out, err := util.DockerCmd("logs", "--tail", lines, name)
	if err != nil {
		// Docker's reason and not all of out, which can hold log lines too.
		return nil, fmt.Errorf("failed to get logs for %s: %s", name, lastLine(out, err))
	}
	return &LogsResult{Container: name, Lines: lines, Logs: out}, nil
}

// TopResult holds the processes running inside a container, read from the
// host via docker top. No exec, no TTY.
type TopResult struct {
	Container string       `json:"container"`
	Processes []TopProcess `json:"processes"`
	// Skipped counts output rows that could not be parsed. A container whose
	// ps layout was not recognised must not render identically to one with no
	// processes, so the drop is carried to the reader rather than made quiet.
	Skipped int `json:"skipped,omitempty"`
}

// TopProcess is one row of docker top output.
type TopProcess struct {
	PID  string `json:"pid"`
	User string `json:"user"`
	// Command is the kernel's name for the process, ps's comm column: the
	// executable's file name, at most 15 characters, which is also what
	// system.ProcessInfo.Name holds. It is the only part of the process that
	// goes over the wire, for the reason system.ProcessInfo keeps its Command
	// out of JSON: command lines carry secrets in flags and in positional
	// arguments alike, and docker_top is a read tool that an agent only
	// allowed to look can still call. comm rather than a name taken from the
	// command line, because argv[0] is the process's to set: exec -a, a
	// rewritten title or an empty argv[0] would put an argument in its place.
	Command string `json:"command"`
	// Invocation is the full command line, kept for the table printed on the
	// operator's own terminal. It is never marshalled.
	Invocation string `json:"-"`
}

// topColumns asks ps for the kernel name next to the command line. docker
// top hands these options to ps on the host and needs the PID column back
// to pick out the container's processes. The daemon splits each row on
// whitespace and joins only the last column, so a comm holding a space
// comes back as its first word, with the rest pushed into args.
const topColumns = "pid,user,comm,args"

// CommandName reduces a ps command line to its first word's base name. It is
// the fallback for output that has no comm column — a ps that rejected
// topColumns, or a remote homebutler from before comm was read — and is a
// best effort: anything a process put in its own argv[0] comes through. It
// never returns more than that first word, so it is still less than the
// whole line those answers held before.
func CommandName(cmdline string) string {
	cmdline = strings.TrimSpace(cmdline)
	if strings.HasPrefix(cmdline, "[") {
		// A kernel thread or a zombie: ps shows the name in brackets, and a
		// zombie adds " <defunct>" after it. The bracketed part is the name,
		// and it holds no arguments.
		if end := strings.Index(cmdline, "]"); end > 0 {
			return cmdline[:end+1]
		}
	}
	fields := strings.Fields(cmdline)
	if len(fields) == 0 {
		return ""
	}
	name := fields[0]
	if i := strings.LastIndex(name, "/"); i >= 0 && i < len(name)-1 {
		name = name[i+1:]
	}
	// A process that rewrote its title (nginx, postgres) shows as
	// "nginx: worker process", whose first word keeps the colon.
	if trimmed := strings.TrimSuffix(name, ":"); trimmed != "" {
		name = trimmed
	}
	return name
}

func Top(name string) (*TopResult, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	if out, err := util.DockerCmd("top", name, "-o", topColumns); err == nil {
		if processes, skipped, ok := parseDockerTopComm(out); ok {
			return &TopResult{Container: name, Processes: processes, Skipped: skipped}, nil
		}
	}
	// Whether ps accepts the columns, and the header it prints for them, is
	// a property of the host's ps; a process in the container changes
	// neither. Here the name comes from the command line, as CommandName
	// describes. Any other failure, such as a container that is not
	// running, fails this call too and is reported from it.
	out, err := util.DockerCmd("top", name)
	if err != nil {
		return nil, fmt.Errorf("failed to list processes for %s: %s", name, out)
	}
	processes, skipped := parseDockerTop(out)
	return &TopResult{Container: name, Processes: processes, Skipped: skipped}, nil
}

// parseDockerTopComm parses docker top output for topColumns: PID, USER,
// comm, then the command line. It reports false when the header is not that
// four-column layout, so the caller can fall back to plain docker top
// rather than reading the wrong column as the name. A row needs the first
// three; args can be empty.
func parseDockerTopComm(out string) ([]TopProcess, int, bool) {
	var rows [][]string
	for _, line := range splitLines(out) {
		if fields := strings.Fields(line); len(fields) > 0 {
			rows = append(rows, fields)
		}
	}
	if len(rows) == 0 || len(rows[0]) != 4 || rows[0][0] != "PID" {
		return nil, 0, false
	}
	processes := make([]TopProcess, 0, len(rows)-1)
	skipped := 0
	for _, fields := range rows[1:] {
		if len(fields) < 3 {
			skipped++
			continue
		}
		processes = append(processes, TopProcess{
			PID:        fields[0],
			User:       fields[1],
			Command:    fields[2],
			Invocation: strings.Join(fields[3:], " "),
		})
	}
	return processes, skipped, true
}

// parseDockerTop parses raw docker top output: a ps header line followed by
// one row per process. docker top passes its arguments to ps on the host, so
// the column layout differs between platforms — Linux lands on ps -ef with a
// UID first column, macOS on ps aux with USER and a COMMAND column instead of
// CMD. Both put the user first and the command last, which is what this reads.
// Rows that do not fit the recognised layout are counted in the returned skip
// total rather than silently dropped, so a partial table can be told apart
// from an empty one.
func parseDockerTop(out string) ([]TopProcess, int) {
	var rows [][]string
	for _, line := range splitLines(out) {
		if fields := strings.Fields(line); len(fields) > 0 {
			rows = append(rows, fields)
		}
	}
	processes := make([]TopProcess, 0)
	if len(rows) == 0 {
		return processes, 0
	}

	header := rows[0]
	pidCol := -1
	for i, f := range header {
		if f == "PID" {
			pidCol = i
			break
		}
	}
	cmdCol := len(header) - 1
	if pidCol < 0 || cmdCol <= pidCol {
		// Not ps output this reads: every row is uninterpretable, so all of
		// them count as skipped instead of rendering as no processes at all.
		return processes, len(rows) - 1
	}

	skipped := 0
	for _, fields := range rows[1:] {
		// A row shorter than the header has no reliable command tail.
		if len(fields) < len(header) {
			skipped++
			continue
		}
		invocation := strings.Join(fields[cmdCol:], " ")
		processes = append(processes, TopProcess{
			PID:        fields[pidCol],
			User:       fields[0],
			Command:    CommandName(invocation),
			Invocation: invocation,
		})
	}
	return processes, skipped
}

// InspectResult holds a readable summary of docker inspect for one container.
//
// Deliberately minimal: docker inspect exposes Config.Env, and container env
// routinely holds database passwords and API tokens. The decode target simply
// has no field for it, so values cannot leak into either output form.
type InspectResult struct {
	Name          string        `json:"name"`
	Image         string        `json:"image"`
	Status        string        `json:"status"`
	Uptime        string        `json:"uptime,omitempty"`
	RestartPolicy string        `json:"restart_policy"`
	RestartCount  int           `json:"restart_count"`
	Ports         []PortBinding `json:"ports"`
	Mounts        []Mount       `json:"mounts"`
	Networks      []Network     `json:"networks"`
	Health        string        `json:"health,omitempty"`
	// DataAtRisk is what a new container in this one's place would not have.
	// It can miss data: an empty list is not a promise.
	DataAtRisk []DataAtRisk `json:"data_at_risk"`
	// DataAtRiskError says why the container's own files were not looked at.
	DataAtRiskError string `json:"data_at_risk_error,omitempty"`
}

// PortBinding is one published or exposed port. Host is empty when the port
// is exposed but not published.
type PortBinding struct {
	Host      string `json:"host,omitempty"`
	Container string `json:"container"`
}

// Mount is one volume or bind mount.
type Mount struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Mode        string `json:"mode,omitempty"`
}

// Network is one attached network with the container's address in it.
type Network struct {
	Name string `json:"name"`
	IP   string `json:"ip,omitempty"`
}

func Inspect(name string) (*InspectResult, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	out, err := util.DockerCmd("inspect", name)
	if err != nil {
		// CombinedOutput carries the reason ("No such object", "cannot connect
		// to the Docker daemon"), so surface it rather than the bare exit code.
		return nil, fmt.Errorf("failed to inspect %s: %s", name, out)
	}
	diff, diffErr := changes(name)
	res, err := parseDockerInspect(out, diff, func(p string) bool { return isLink(name, p) }, time.Now())
	if err == nil && diffErr != nil {
		res.DataAtRiskError = "docker diff: " + diffErr.Error()
	}
	return res, err
}

// inspectDoc mirrors only the fields of the docker inspect document this
// reads. It is an array at the top level because docker accepts several names,
// though it errors before returning anything unless exactly one object matched.
type inspectMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Mode        string `json:"Mode"`
	RW          bool   `json:"RW"`
}

type inspectDoc struct {
	Name         string `json:"Name"`
	Image        string `json:"Image"`
	RestartCount int    `json:"RestartCount"`
	Config       struct {
		Image string `json:"Image"`
	} `json:"Config"`
	State struct {
		Status    string `json:"Status"`
		Running   bool   `json:"Running"`
		StartedAt string `json:"StartedAt"`
		Health    *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	HostConfig struct {
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	Mounts          []inspectMount `json:"Mounts"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// parseDockerInspect decodes docker inspect JSON into a summary, with what
// docker diff said and link about a file it names. now is injected so uptime stays testable.
func parseDockerInspect(out, diff string, link func(string) bool, now time.Time) (*InspectResult, error) {
	var docs []inspectDoc
	if err := json.Unmarshal([]byte(out), &docs); err != nil {
		return nil, fmt.Errorf("could not parse docker inspect output: %w", err)
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("docker inspect returned no data")
	}
	d := docs[0]

	res := &InspectResult{
		Name:          strings.TrimPrefix(d.Name, "/"),
		Status:        d.State.Status,
		RestartPolicy: d.HostConfig.RestartPolicy.Name,
		RestartCount:  d.RestartCount,
		Ports:         make([]PortBinding, 0),
		Mounts:        make([]Mount, 0),
		Networks:      make([]Network, 0),
		DataAtRisk:    atRiskIn(d.Mounts, diff, link),
	}
	if res.RestartPolicy == "" {
		res.RestartPolicy = "no"
	}
	res.Image = d.Config.Image
	if res.Image == "" {
		res.Image = d.Image
	}
	if d.State.Running && d.State.StartedAt != "" {
		if started, err := time.Parse(time.RFC3339Nano, d.State.StartedAt); err == nil && now.After(started) {
			res.Uptime = "up " + shortUptime(now.Sub(started))
		}
	}
	if d.State.Health != nil {
		res.Health = d.State.Health.Status
	}

	portKeys := make([]string, 0, len(d.NetworkSettings.Ports))
	for k := range d.NetworkSettings.Ports {
		portKeys = append(portKeys, k)
	}
	sort.Strings(portKeys)
	for _, k := range portKeys {
		bindings := d.NetworkSettings.Ports[k]
		if len(bindings) == 0 {
			res.Ports = append(res.Ports, PortBinding{Container: k})
			continue
		}
		for _, b := range bindings {
			host := b.HostPort
			if b.HostIP != "" && b.HostPort != "" {
				ip := b.HostIP
				// ps-style displays bracket bare IPv6 hosts: [::]:443, not :::443.
				if strings.Contains(ip, ":") {
					ip = "[" + ip + "]"
				}
				host = ip + ":" + b.HostPort
			}
			res.Ports = append(res.Ports, PortBinding{Host: host, Container: k})
		}
	}

	for _, m := range d.Mounts {
		mode := m.Mode
		if mode == "" {
			if m.RW {
				mode = "rw"
			} else {
				mode = "ro"
			}
		}
		res.Mounts = append(res.Mounts, Mount{
			Source:      m.Source,
			Destination: m.Destination,
			Mode:        mode,
		})
	}

	netNames := make([]string, 0, len(d.NetworkSettings.Networks))
	for n := range d.NetworkSettings.Networks {
		netNames = append(netNames, n)
	}
	sort.Strings(netNames)
	for _, n := range netNames {
		res.Networks = append(res.Networks, Network{
			Name: n,
			IP:   d.NetworkSettings.Networks[n].IPAddress,
		})
	}

	return res, nil
}

// shortUptime renders a duration compactly: 4d, 6h, 12m.
func shortUptime(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return strconv.Itoa(int(d.Hours()/24)) + "d"
	case d >= time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h"
	default:
		return strconv.Itoa(int(d.Minutes())) + "m"
	}
}

// parseDockerPS parses the output of docker ps -a --format with tab separators.
func parseDockerPS(out string) []Container {
	containers := make([]Container, 0)
	for _, line := range splitLines(out) {
		if line == "" {
			continue
		}
		fields := splitTabs(line)
		if len(fields) < 5 {
			continue
		}
		id := fields[0]
		if len(id) > 12 {
			id = id[:12]
		}
		c := Container{
			ID:     id,
			Name:   fields[1],
			Image:  fields[2],
			Status: friendlyStatus(fields[3], fields[4]),
			State:  fields[4],
		}
		if len(fields) > 5 {
			c.Ports = fields[5]
		}
		containers = append(containers, c)
	}
	return containers
}

var exitedRe = regexp.MustCompile(`(?i)exited\s*\(\d+\)\s*(.+)\s*ago`)

// friendlyStatus converts raw docker status to user-friendly format.
// "Exited (0) 6 hours ago" → "Stopped · 6h ago"
// "Up 4 days" → "Running · 4d"
// "Up 5 minutes (healthy)" → "Running · 5m (healthy)"
func friendlyStatus(raw, state string) string {
	if state == "running" {
		s := strings.TrimPrefix(raw, "Up ")
		// A healthcheck result follows the duration; keep it as docker wrote it.
		suffix := ""
		if i := strings.Index(s, " ("); i >= 0 && strings.HasSuffix(s, ")") {
			s, suffix = s[:i], s[i:]
		}
		return "Running · " + shortenDuration(s) + suffix
	}
	if m := exitedRe.FindStringSubmatch(raw); len(m) > 1 {
		return "Stopped · " + shortenDuration(strings.TrimSpace(m[1])) + " ago"
	}
	return raw
}

// durationRe matches the "N unit(s)" form of go-units HumanDuration, which is
// what docker writes after "Up " and before " ago".
var durationRe = regexp.MustCompile(`^(\d+) (second|minute|hour|day|week|month|year)s?$`)

var durationUnits = map[string]string{
	"second": "s",
	"minute": "m",
	"hour":   "h",
	"day":    "d",
	"week":   "w",
	"month":  "mo",
	"year":   "y",
}

// shortenDuration shortens "4 days" → "4d", "6 hours" → "6h", "30 minutes" → "30m",
// and HumanDuration's three phrases, "Less than a second", "About a minute" and
// "About an hour", to "0s", "1m" and "1h". Anything else comes back unchanged:
// shown as docker wrote it is better than with its spaces squeezed out.
func shortenDuration(s string) string {
	switch s {
	case "Less than a second":
		return "0s"
	case "About a minute":
		return "1m"
	case "About an hour":
		return "1h"
	}
	if m := durationRe.FindStringSubmatch(s); m != nil {
		return m[1] + durationUnits[m[2]]
	}
	return s
}

// ValidName reports whether name is safe to hand to a docker command: only
// characters a container name can carry, and no leading dash, which a command
// parser would read as a flag rather than an argument (CWE-88).
//
// It is exported because the rule has to hold before the local-or-remote
// decision in the MCP layer, not only where these functions run: remotely the
// name becomes one shell-quoted element of a homebutler command line whose
// own parser sees the dash first, so checking on the far side of the wire is
// too late to answer with these words. The functions below still validate at
// the point the name meets a real argv, because callers outside the MCP layer
// (the CLI, alert remediation) arrive here directly.
//
// Docker's own name grammar is stricter — it also refuses a leading '_' or
// '.', which still pass here — but the dash is the only leading character
// that creates flag ambiguity for the commands this validates.
func ValidName(name string) bool {
	for _, c := range name {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || //nolint:staticcheck // readability
			(c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return len(name) > 0 && name[0] != '-' && len(name) <= 128
}

// CheckName is ValidName as the error Restart, Stop and the rest answer with,
// for a caller that has to know before it calls them.
func CheckName(name string) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid container name: %s", name)
	}
	return nil
}

// ValidLines reports whether lines is a tail count docker logs accepts: digits
// only. A signed or flag-shaped value must be refused here and by the MCP
// gate, because remotely it travels as an argument of the homebutler command
// line and would otherwise come back parsed as a flag rather than a number.
func ValidLines(lines string) bool {
	if lines == "" {
		return false
	}
	for _, c := range lines {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func splitLines(s string) []string {
	return split(s, '\n')
}

func splitTabs(s string) []string {
	return split(s, '\t')
}

// ContainerStats holds resource usage statistics for a running container.
type ContainerStats struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	CPUPerc  string `json:"cpu_percent"`
	MemUsage string `json:"mem_usage"`
	MemPerc  string `json:"mem_percent"`
	NetIO    string `json:"net_io"`
	BlockIO  string `json:"block_io"`
	PIDs     string `json:"pids"`
}

// Stats returns resource usage statistics for all running containers.
func Stats() ([]ContainerStats, error) {
	// Check if docker binary exists
	if _, lookErr := util.RunCmd("which", "docker"); lookErr != nil {
		return nil, fmt.Errorf("docker is not installed (binary not found in PATH)")
	}

	out, err := util.DockerCmd("stats", "--no-stream",
		"--format", "{{.ID}}\t{{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}\t{{.MemPerc}}\t{{.NetIO}}\t{{.BlockIO}}\t{{.PIDs}}")
	if err != nil {
		return nil, Unavailable(out, err)
	}

	return parseDockerStats(out), nil
}

// parseDockerStats parses the output of docker stats --no-stream --format with tab separators.
func parseDockerStats(out string) []ContainerStats {
	stats := make([]ContainerStats, 0)
	for _, line := range splitLines(out) {
		if line == "" {
			continue
		}
		fields := splitTabs(line)
		if len(fields) < 8 {
			continue
		}
		id := fields[0]
		if len(id) > 12 {
			id = id[:12]
		}
		stats = append(stats, ContainerStats{
			ID:       id,
			Name:     fields[1],
			CPUPerc:  fields[2],
			MemUsage: fields[3],
			MemPerc:  fields[4],
			NetIO:    fields[5],
			BlockIO:  fields[6],
			PIDs:     fields[7],
		})
	}
	return stats
}

func split(s string, sep byte) []string {
	var result []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			result = append(result, s[start:i])
			start = i + 1
		}
	}
	result = append(result, s[start:])
	return result
}
