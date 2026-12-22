package backup

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
)

// place is where data lives: a Docker volume, a host path, or both, since a
// volume is also a folder on the host that something else can mount.
type place struct {
	volume string
	paths  []string
}

// dataUser is a container that has a restore's target mounted.
type dataUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Started is when the run being ended began, for the watcher's record.
	Started time.Time `json:"started,omitzero"`

	status     string
	autoRemove bool
	swarm      bool
	helper     string // the job it is a helper of, for a homebutler container
	mounts     []userMount
}

type userMount struct {
	place
	writable bool
}

// containerState is the part of docker inspect that says who uses what.
type containerState struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Status    string `json:"Status"`
		StartedAt string `json:"StartedAt"`
	} `json:"State"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		AutoRemove bool `json:"AutoRemove"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type   string `json:"Type"`
		Name   string `json:"Name"`
		Source string `json:"Source"`
		RW     bool   `json:"RW"`
	} `json:"Mounts"`
}

// inspectContainers reads containers by ID. One that is gone by the time it is
// asked about is left out: it is not using anything.
func (j *job) inspectContainers(ids []string) ([]dataUser, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out, err := j.docker(append([]string{"inspect", "--type", "container"}, ids...)...)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such") {
		return nil, err
	}
	var states []containerState
	if err := json.Unmarshal([]byte(out), &states); err != nil {
		return nil, fmt.Errorf("read docker inspect: %w", err)
	}
	users := make([]dataUser, 0, len(states))
	for _, s := range states {
		u := dataUser{
			ID:         s.ID,
			Name:       strings.TrimPrefix(s.Name, "/"),
			status:     s.State.Status,
			autoRemove: s.HostConfig.AutoRemove,
			swarm:      s.Config.Labels["com.docker.swarm.service.name"] != "",
			helper:     s.Config.Labels[helperLabel],
		}
		// As docker.Stop records it: only a run that is going has a start
		// the watcher may excuse the end of.
		if u.status == "running" {
			u.Started, _ = time.Parse(time.RFC3339Nano, s.State.StartedAt)
		}
		for _, m := range s.Mounts {
			um := userMount{writable: m.RW}
			switch m.Type {
			case "volume":
				um.volume = m.Name
			case "bind":
				um.paths = []string{hostPath(m.Source)}
			default:
				continue
			}
			u.mounts = append(u.mounts, um)
		}
		users = append(users, u)
	}
	return users, nil
}

// hostPath undoes the prefix some Docker Desktop versions report a shared
// folder of the Mac or PC under.
func hostPath(p string) string {
	if runtime.GOOS != "linux" {
		if rest, ok := strings.CutPrefix(p, "/host_mnt/"); ok {
			return "/" + rest
		}
	}
	return p
}

// addVolumePaths fills in where the named volumes are on the host. A volume can
// be a bind mount in disguise (driver option device=/srv/data), and one can be
// reached without its name, by mounting Docker's own folder.
func (j *job) addVolumePaths(places []*place) error {
	names := map[string]bool{}
	for _, p := range places {
		if p.volume != "" {
			names[p.volume] = true
		}
	}
	if len(names) == 0 {
		return nil
	}
	args := []string{"volume", "inspect"}
	for name := range names {
		args = append(args, name)
	}
	sort.Strings(args[2:])
	out, err := j.docker(args...)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such volume") {
		return err
	}
	var volumes []struct {
		Name       string            `json:"Name"`
		Mountpoint string            `json:"Mountpoint"`
		Options    map[string]string `json:"Options"`
	}
	if err := json.Unmarshal([]byte(out), &volumes); err != nil {
		return fmt.Errorf("read docker volume inspect: %w", err)
	}
	paths := map[string][]string{}
	for _, v := range volumes {
		if v.Mountpoint != "" {
			paths[v.Name] = append(paths[v.Name], v.Mountpoint)
		}
		if device := v.Options["device"]; filepath.IsAbs(device) && strings.Contains(v.Options["o"], "bind") {
			paths[v.Name] = append(paths[v.Name], device)
		}
	}
	for _, p := range places {
		p.paths = append(p.paths, paths[p.volume]...)
	}
	return nil
}

// uses reports whether a container that has m mounted would see, or write to,
// target while it is replaced.
//
// A container that can only read a folder above the target is let be. It
// cannot write to the data, and after the swap it sees the new files under the
// same path. Monitoring containers mount / read-only, and stopping cadvisor or
// node-exporter for every restore would be downtime for nothing.
func (m userMount) uses(target place) bool {
	if target.volume != "" && m.volume == target.volume {
		return true
	}
	for _, t := range target.paths {
		for _, p := range m.paths {
			if _, inside := pathInside(t, p); inside {
				return true // the same folder, or one inside the target
			}
			if _, above := pathInside(p, t); above && m.writable {
				return true
			}
		}
	}
	return false
}

// usersOf returns the containers among ids that use any of the targets.
func (j *job) usersOf(ids []string, targets []place) ([]dataUser, error) {
	all, err := j.inspectContainers(ids)
	if err != nil {
		return nil, err
	}
	targets = append([]place(nil), targets...)
	var places []*place
	for i := range targets {
		targets[i].paths = append([]string(nil), targets[i].paths...)
		places = append(places, &targets[i])
	}
	for i := range all {
		for k := range all[i].mounts {
			places = append(places, &all[i].mounts[k].place)
		}
	}
	if err := j.addVolumePaths(places); err != nil {
		return nil, err
	}
	self := selfContainer()
	var users []dataUser
	for _, u := range all {
		if self != "" && strings.HasPrefix(u.ID, self) {
			// homebutler in a container has the data mounted because it is
			// the one restoring it.
			continue
		}
		if u.usesAny(targets) {
			users = append(users, u)
		}
	}
	return users, nil
}

func (u dataUser) usesAny(targets []place) bool {
	for _, m := range u.mounts {
		for _, t := range targets {
			if m.uses(t) {
				return true
			}
		}
	}
	return false
}

// runningUsers returns every container that is up and uses a target, whoever
// started it: a second service or a database tool can have the same data
// mounted without the archive knowing.
func (j *job) runningUsers(targets []place) ([]dataUser, error) {
	out, err := j.docker("ps", "-q", "--no-trunc")
	if err != nil {
		return nil, err
	}
	return j.usersOf(strings.Fields(out), targets)
}

// selfContainer is the ID, or its start, of the container this process runs
// in, and empty when it runs on the host.
func selfContainer() string {
	if data, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(data)))
		for sc.Scan() {
			// Docker mounts the container's own hostname file into it.
			if _, rest, ok := strings.Cut(sc.Text(), "/containers/"); ok {
				if id, _, ok := strings.Cut(rest, "/"); ok && len(id) == 64 {
					return id
				}
			}
		}
	}
	return ""
}

// canStop says why a container cannot be stopped and started again, or "".
func (u dataUser) canStop() string {
	switch {
	case u.helper != "":
		return fmt.Sprintf("another homebutler %s is using the same data (container %s); wait for it to finish", u.helper, u.Name)
	case u.status == "paused":
		return fmt.Sprintf("container %s uses the data and is paused; run docker unpause %s, or docker stop %s, first", u.Name, u.Name, u.Name)
	case u.autoRemove:
		return fmt.Sprintf("container %s uses the data and was started with --rm, so stopping it deletes it; stop it yourself first", u.Name)
	case u.swarm:
		return fmt.Sprintf("container %s uses the data and belongs to a swarm service, which would start another in its place; scale the service to 0 first", u.Name)
	}
	return ""
}

// stopUser stops one container and tells the watcher, so that the stop is not
// recorded as a crash.
func (j *job) stopUser(u dataUser) error {
	done := deliberate.Begin("stop", u.Name, u.Started)
	_, err := j.docker("stop", u.ID)
	done(err == nil)
	return err
}

// startUser starts a container this job stopped.
func (j *job) startUser(u dataUser) error {
	// Recorded as the second half of a restart: `watch check` looks at the
	// container now and then, and sees one run replaced by another, which it
	// asks about as a restart.
	done := deliberate.Begin("restart", u.Name, u.Started)
	_, err := j.docker("start", u.ID)
	done(err == nil)
	return err
}

// pathInside reports whether child is parent or lies under it, and where. The
// names are compared first, and then the files they lead to, for a filesystem
// that takes two spellings for one folder and for a path through a symlink.
func pathInside(parent, child string) (rel string, ok bool) {
	parent, child = filepath.Clean(parent), filepath.Clean(child)
	if parent == child {
		return ".", true
	}
	if rest, ok := strings.CutPrefix(child, strings.TrimSuffix(parent, string(filepath.Separator))+string(filepath.Separator)); ok {
		return rest, true
	}
	want, err := os.Stat(parent)
	if err != nil {
		return "", false
	}
	for at := child; ; {
		if info, err := os.Stat(at); err == nil && os.SameFile(want, info) {
			rel, err := filepath.Rel(at, child)
			return rel, err == nil
		}
		up := filepath.Dir(at)
		if up == at {
			return "", false
		}
		at = up
	}
}

// journalName is the note of containers a restore stopped. It lies beside the
// lock while they are down, and is what is left of a restore that was killed
// outright: the next one starts them again.
const journalName = ".homebutler-restore.json"

type journal struct {
	Archive string     `json:"archive"`
	At      string     `json:"at"`
	Stopped []dataUser `json:"stopped"`
}

func readJournal(folder string) *journal {
	data, err := os.ReadFile(filepath.Join(folder, journalName))
	if err != nil {
		return nil
	}
	var n journal
	if json.Unmarshal(data, &n) != nil {
		return nil
	}
	return &n
}

// writeJournal is best effort, like the lock: an archive can be restored from
// a folder that cannot be written to.
func writeJournal(folder string, n *journal) {
	path := filepath.Join(folder, journalName)
	if n == nil || len(n.Stopped) == 0 {
		_ = os.Remove(path)
		return
	}
	data, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}
