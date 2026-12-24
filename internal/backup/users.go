package backup

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	run        time.Time // when its last run began, whatever state it is in
	joins      []string  // containers whose network, pid or ipc namespace it is in
	via        string    // set when it is stopped for the one of those named here
	autoRemove bool
	swarm      bool
	checked    bool   // docker checks its health
	helper     string // the job it is a helper of, for a homebutler container
	mounts     []userMount

	// How it can be reached: its addresses and names on its networks, and the
	// ports of the host it is published on.
	addresses, aliases, published []string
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
		Health    *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		AutoRemove  bool   `json:"AutoRemove"`
		NetworkMode string `json:"NetworkMode"`
		PidMode     string `json:"PidMode"`
		IpcMode     string `json:"IpcMode"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type   string `json:"Type"`
		Name   string `json:"Name"`
		Source string `json:"Source"`
		RW     bool   `json:"RW"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
		Networks map[string]struct {
			IPAddress         string   `json:"IPAddress"`
			GlobalIPv6Address string   `json:"GlobalIPv6Address"`
			Aliases           []string `json:"Aliases"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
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
			checked:    s.State.Health != nil,
		}
		// The label alone could be an image's.
		if m := helperName.FindStringSubmatch(u.Name); m != nil && s.Config.Labels[helperLabel] == m[1] {
			u.helper = m[1]
		}
		u.run, _ = time.Parse(time.RFC3339Nano, s.State.StartedAt)
		// As docker.Stop records it: only a run that is going has a start
		// the watcher may excuse the end of.
		if u.status == "running" {
			u.Started = u.run
		}
		for _, mode := range []string{s.HostConfig.NetworkMode, s.HostConfig.PidMode, s.HostConfig.IpcMode} {
			if other, ok := strings.CutPrefix(mode, "container:"); ok {
				u.joins = append(u.joins, other)
			}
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
		for _, bindings := range s.NetworkSettings.Ports {
			for _, b := range bindings {
				u.published = append(u.published, b.HostPort)
			}
		}
		for _, n := range s.NetworkSettings.Networks {
			u.addresses = append(u.addresses, n.IPAddress, n.GlobalIPv6Address)
			u.aliases = append(u.aliases, n.Aliases...)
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

// usersOf returns the containers among ids that use any of the targets, and
// all of them.
func (j *job) usersOf(ids []string, targets []place) (users, all []dataUser, err error) {
	all, err = j.inspectContainers(ids)
	if err != nil {
		return nil, nil, err
	}
	if self := selfContainer(); self != "" {
		// homebutler in a container has the data mounted because it is the
		// one restoring it.
		all = slices.DeleteFunc(all, func(u dataUser) bool { return strings.HasPrefix(u.ID, self) })
	}
	if targets, err = j.findPaths(all, targets); err != nil {
		return nil, nil, err
	}
	for _, u := range all {
		if u.usesAny(targets) {
			users = append(users, u)
		}
	}
	return users, all, nil
}

// findPaths fills in where the volumes among the containers' mounts and the
// targets are on the host, and returns the targets with that.
func (j *job) findPaths(all []dataUser, targets []place) ([]place, error) {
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
	return targets, j.addVolumePaths(places)
}

// everyone returns every container that is up, this process's own included, and
// the targets as writesTo takes them.
func (j *job) everyone(targets []place) (all []dataUser, places []place, err error) {
	out, err := j.docker("ps", "-q", "--no-trunc")
	if err != nil {
		return nil, nil, err
	}
	if all, err = j.inspectContainers(strings.Fields(out)); err != nil {
		return nil, nil, err
	}
	places, err = j.findPaths(all, targets)
	return all, places, err
}

// writesTo reports whether a container can change what is in a target.
func (u dataUser) writesTo(target place) bool {
	return slices.ContainsFunc(u.mounts, func(m userMount) bool { return m.writable && m.uses(target) })
}

// up is a container docker keeps running, including one it is about to start
// again.
func (u dataUser) up() bool {
	return u.status == "running" || u.status == "paused" || u.status == "restarting"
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
// mounted without the archive knowing. The containers attached to those come
// with them.
func (j *job) runningUsers(targets []place) ([]dataUser, error) {
	out, err := j.docker("ps", "-q", "--no-trunc")
	if err != nil {
		return nil, err
	}
	users, all, err := j.usersOf(strings.Fields(out), targets)
	return withAttached(users, all), err
}

// withAttached adds the containers among all that run in the network, pid or
// ipc namespace of one of users. Such a namespace goes with the run that made
// it: a client behind a VPN container stays up without a network when the VPN
// container alone is stopped and started, and nothing says so.
func withAttached(users, all []dataUser) []dataUser {
	have := map[string]bool{}
	for _, u := range users {
		have[u.ID] = true
	}
	for i := 0; i < len(users); i++ { // users grows: one can be attached to an attached one
		for _, u := range all {
			if !have[u.ID] && u.attachedTo(users[i]) {
				have[u.ID] = true
				u.via = users[i].Name
				users = append(users, u)
			}
		}
	}
	return users
}

func (u dataUser) attachedTo(other dataUser) bool {
	for _, to := range u.joins {
		if to == other.ID || to == other.Name || (len(to) >= 12 && strings.HasPrefix(other.ID, to)) {
			return true
		}
	}
	return false
}

// startOrder sorts containers by when they were first started, which is the
// order Compose brought them up in, and puts one that is attached to another
// after it: docker refuses to start it before.
func startOrder(users []dataUser) []dataUser {
	users = append([]dataUser(nil), users...)
	sort.SliceStable(users, func(a, b int) bool { return users[a].Started.Before(users[b].Started) })
	var out []dataUser
	placed := map[string]bool{}
	var add func(u dataUser)
	add = func(u dataUser) {
		if placed[u.ID] {
			return
		}
		placed[u.ID] = true
		for _, other := range users {
			if u.attachedTo(other) {
				add(other)
			}
		}
		out = append(out, u)
	}
	for _, u := range users {
		add(u)
	}
	return out
}

// selfContainer is the ID, or its start, of the container this process runs
// in, and empty when it runs on the host.
var selfContainer = func() string {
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

// why is what makes this container one to stop.
func (u dataUser) why() string {
	if u.via != "" {
		return "is attached to container " + u.via + ", which uses the data,"
	}
	return "uses the data"
}

// canStop says why a container cannot be stopped and started again, or "".
func (u dataUser) canStop() string {
	by, going, _ := deliberate.Held(u.Name, u.run)
	copied := by == "backup" && going
	if u.status == "paused" && !copied {
		_, copied = new(deliberate.Look).Held(u.Name, u.status) // by another user's
	}
	switch {
	case u.status == "paused" && copied:
		return fmt.Sprintf("a homebutler backup is copying the same data and has paused container %s; wait for it to finish, then restore again", u.Name)
	case u.helper != "":
		return fmt.Sprintf("another homebutler %s is using the same data (container %s); wait for it to finish, then restore again", u.helper, u.Name)
	case u.status == "paused":
		return fmt.Sprintf("container %s %s and is paused; run docker unpause %s, or docker stop %s, first", u.Name, u.why(), u.Name, u.Name)
	case u.autoRemove:
		return fmt.Sprintf("container %s %s and was started with --rm, so stopping it deletes it; stop it yourself first", u.Name, u.why())
	case u.swarm:
		return fmt.Sprintf("container %s %s and belongs to a swarm service, which would start another in its place; scale the service to 0 first", u.Name, u.why())
	}
	return ""
}

// stopUser stops one container and tells the watcher, so that the stop is not
// recorded as a crash and no self-heal rule starts the container before this
// job does.
func (j *job) stopUser(u dataUser) error {
	deliberate.Hold(u.Name, j.what, u.run)
	done := deliberate.Begin("stop", u.Name, u.Started)
	_, err := j.docker("stop", u.ID)
	done(err == nil)
	return err
}

// startUser starts a container this job stopped.
func (j *job) startUser(u dataUser) error {
	defer deliberate.Release(u.Name)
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
