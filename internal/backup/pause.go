package backup

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/util"
)

// This file keeps an app still while its files are copied, so that they come
// from one moment.
//
// All containers that can write to a project's data are paused at once and stay
// so until the last of its mounts is copied. Mount by mount would be shorter for
// each container, and would archive a web server's uploads from another moment
// than the database rows that name them. Pausing one after the other is enough
// for that moment to be one: a paused container causes nothing more, so nothing
// in a later one's data can come of what is missing from an earlier one's.

// PausedContainer is a container that stood still while its data was copied.
type PausedContainer struct {
	Container string  `json:"container"`
	Seconds   float64 `json:"seconds"`
}

// stall is how long a copy may write nothing while containers wait for it.
// Without it a docker command that hangs would hold them for commandTimeout.
var stall = 2 * time.Minute

// still is one set of containers held still. Its zero value holds none.
type still struct {
	*job
	mu    sync.Mutex
	held  []heldContainer
	over  bool // nothing may be paused any more
	spent []PausedContainer
	// broken are containers something else resumed or stopped meanwhile, and
	// stuck ones that could not be resumed, with the reason.
	broken []string
	stuck  []string
	// unsure are containers that docker may not have paused: it did not say.
	unsure []string
	saved  func() // tells the resumer that it is not needed
}

type heldContainer struct {
	dataUser
	since time.Time
	// unsure is set when docker did not say whether it paused it.
	unsure bool
}

// pause pauses the containers, and returns why for each that runs on.
func (s *still) pause(users []dataUser) (live map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over || len(users) == 0 {
		return nil
	}
	live = map[string]string{}
	var pairs []string
	users = slices.DeleteFunc(users, func(u dataUser) bool {
		note, free := deliberate.HoldPaused(u.Name, s.what, u.run)
		if !free {
			live[u.Name] = "another homebutler command is working on it"
			return true
		}
		pairs = append(pairs, u.ID, note)
		return false
	})
	var spare func(id string)
	spare, s.saved = startResumer(pairs)

	held := make([]*heldContainer, len(users))
	why := make([]string, len(users))
	var wg sync.WaitGroup
	for i, u := range users {
		wg.Go(func() { held[i], why[i] = s.pauseOne(u) })
	}
	wg.Wait()
	for i, u := range users {
		if h := held[i]; h != nil {
			deliberate.ConfirmPaused(u.Name)
			s.held = append(s.held, *h)
			if h.unsure {
				s.unsure = append(s.unsure, u.Name)
			}
			continue
		}
		spare(u.ID)
		deliberate.Release(u.Name)
		if why[i] != "" {
			live[u.Name] = why[i]
		}
	}
	return live
}

// pauseOne pauses a container. One that it did not pause and that runs on comes
// with the reason; one that has ended needs none.
func (s *still) pauseOne(u dataUser) (*heldContainer, string) {
	h := &heldContainer{dataUser: u, since: time.Now()}
	// Not under the job's context: a docker that is killed on the way leaves open
	// whether the daemon pauses it a moment later.
	_, err := cleanupDocker("pause", u.ID)
	if err == nil {
		return h, ""
	}
	if strings.Contains(err.Error(), "is already paused") {
		return nil, "something else was pausing it at that moment"
	}
	switch status, serr := cleanupDocker("inspect", "--format", "{{.State.Status}}", u.ID); {
	case serr != nil:
		h.unsure = true
		return h, ""
	case status == "paused":
		return h, ""
	case status == "running", status == "restarting":
		reason := strings.TrimPrefix(err.Error(), "exit status 1: ")
		reason = strings.TrimPrefix(reason, "Error response from daemon: ")
		return nil, strings.ReplaceAll(reason, "container "+u.ID, "it")
	}
	return nil, ""
}

// resume resumes every container that is held, and may be called again, and by
// two at once: the second waits for the first.
func (s *still) resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.over = true
	if s.saved == nil {
		return
	}
	type outcome struct {
		others bool
		err    error
		took   time.Duration
	}
	slow := time.AfterFunc(10*time.Second, func() {
		fmt.Fprintf(os.Stderr, "Docker has not resumed the paused containers yet. The backup goes on trying for %.0f minutes.\n", resumePatience.Minutes())
	})
	defer slow.Stop()
	done := make([]outcome, len(s.held))
	var wg sync.WaitGroup
	for i, h := range s.held {
		wg.Go(func() {
			others, err := resumeOne(h.ID, resumePatience)
			done[i] = outcome{others, err, time.Since(h.since)}
		})
	}
	wg.Wait()
	for i, h := range s.held {
		if done[i].err != nil {
			deliberate.GiveUp(h.Name)
			s.stuck = append(s.stuck, fmt.Sprintf("container %s is still paused and could not be resumed (%v). Resume it with: docker unpause %s", h.Name, done[i].err, h.Name))
			continue
		}
		deliberate.Release(h.Name)
		if done[i].others {
			if !h.unsure {
				s.broken = append(s.broken, h.Name)
			}
			continue
		}
		s.spent = append(s.spent, PausedContainer{Container: h.Name, Seconds: math.Round(done[i].took.Seconds()*10) / 10})
	}
	s.held = nil
	s.saved()
	s.saved = nil
}

// resumePatience is how long a backup goes on trying to resume a container. What
// keeps it from doing so is mostly a Docker that is being restarted. resumePause
// is between two tries.
var resumePatience, resumePause = 5 * time.Minute, time.Second

// resumeOne resumes a container. others is set when it was not paused any more,
// so that somebody else had resumed, stopped or removed it.
func resumeOne(id string, patience time.Duration) (others bool, err error) {
	for start := time.Now(); ; time.Sleep(resumePause) {
		if _, err = cleanupDocker("unpause", id); err == nil {
			return false, nil
		}
		said := strings.ToLower(err.Error())
		if strings.Contains(said, "is not paused") || strings.Contains(said, "is not running") || strings.Contains(said, "no such container") {
			return true, nil
		}
		if time.Since(start) >= patience {
			return false, err
		}
	}
}

// stillCopy copies the mounts of a backup, each project's under paused
// containers.
type stillCopy struct {
	*job
	volDir   string
	paused   []PausedContainer
	warnings []string
	// stuck says which containers could not be resumed. The archive is good
	// and the command must still fail.
	stuck []string

	mustRun func(dataUser) string // why a container must not be paused
}

// beforePausing does what would otherwise be done while the apps wait, or fail
// after they have.
func beforePausing(j *job, backupDir string, opts Options, containers []container, order []*mountCopy) error {
	if slices.ContainsFunc(order, func(mc *mountCopy) bool { return mc.mount.Type == "volume" }) {
		if _, err := execDocker(j.ctx, nil, "image", "inspect", "--format", "{{.Id}}", helperImage); err != nil {
			if _, err := execDocker(j.ctx, nil, "pull", helperImage); err != nil {
				return fmt.Errorf("volumes are copied through the image %s, which could not be pulled: %w", helperImage, err)
			}
		}
	}
	// The copies and the archive made of them need room at the same time, each
	// about as much as the archive. With less than one of them free it can only
	// fail, unless the data has shrunk by half.
	if len(opts.Exclude) > 0 {
		return nil // which may be the answer to a disk that was too small
	}
	last, ok := lastOf(backupDir, containers)
	if !ok {
		return nil
	}
	free, err := freeBytes(backupDir)
	if err != nil || free >= last.Size() {
		return nil
	}
	return fmt.Errorf("%s has %s free, and the last backup of the same services took %s and needs as much again while it is made; free some space there, so that no app is paused for a backup that cannot finish. --no-pause tries it all the same", backupDir, FormatSize(free), FormatSize(last.Size()))
}

// lastOf is the newest whole archive in dir of exactly the services that these
// containers are.
func lastOf(dir string, containers []container) (os.FileInfo, bool) {
	archives, err := List(dir)
	if err != nil {
		return nil, false
	}
	i := len(archives) - 1 // in the order of their names, which have the time
	for i >= 0 && archives[i].Incomplete {
		i--
	}
	if i < 0 {
		return nil, false
	}
	apps, err := ArchiveApps(archives[i].Path)
	if err != nil {
		return nil, false
	}
	set := func(names []string) []string {
		names = slices.Clone(names)
		slices.Sort(names)
		return slices.Compact(names)
	}
	var names []string
	for _, c := range containers {
		names = append(names, c.Name)
	}
	if !slices.Equal(set(names), set(apps)) {
		return nil, false
	}
	info, err := os.Stat(archives[i].Path)
	return info, err == nil
}

// freeBytes is the room a folder's disk has for this user. df is asked because
// every system this runs on but Windows has it, and says it in one form with -P.
func freeBytes(dir string) (int64, error) {
	out, err := util.RunCmdContext(context.Background(), cleanupTimeout, "df", "-Pk", dir)
	if err != nil {
		return 0, err
	}
	lines := strings.Split(out.Stdout, "\n")
	// The device's name can have spaces in it. The numbers come after it, the
	// free one before the percentage.
	col := strings.Fields(lines[len(lines)-1])
	at := slices.IndexFunc(col, func(s string) bool { return strings.HasSuffix(s, "%") })
	if at < 1 {
		return 0, errors.New("df gave no answer that can be read")
	}
	kb, err := strconv.ParseInt(col[at-1], 10, 64)
	return kb * 1024, err
}

// copyStill is copyMounts with the containers that can write to the data paused.
func (j *job) copyStill(order []*mountCopy, volDir string) (*stillCopy, error) {
	c := &stillCopy{job: j, volDir: volDir}
	groups, quiet, err := c.group(order)
	if err != nil {
		if j.interrupted() {
			return c, err
		}
		c.warn("homebutler could not ask Docker which containers write to the data (%v), so nothing was paused and it was copied while the apps ran. A database among it may be damaged in this backup", err)
		groups, quiet = nil, order
	}
	// What nothing writes to needs nobody to wait for it. A folder that is not
	// there is among these, so the backup fails on it before it pauses anything.
	for _, mc := range quiet {
		if err := copyOne(j, mc, volDir); err != nil {
			return c, err
		}
	}
	if len(groups) == 0 {
		return c, nil
	}

	// From here on a signal may not end the process: containers wait for it.
	letGo := catchSignals(suspendSignals, func() {
		fmt.Fprintln(os.Stderr, "Interrupted: the backup is resuming the containers it paused. Please wait.")
		j.cancel(ErrInterrupted)
	})
	defer letGo()
	for _, g := range groups {
		if err := c.copyGroup(g); err != nil {
			return c, err
		}
	}
	return c, nil
}

func (c *stillCopy) warn(format string, args ...any) {
	c.warnings = append(c.warnings, fmt.Sprintf(format, args...))
}

// dataPlace is where a mount's data is, and false for one that no app keeps data
// in.
func dataPlace(m Mount) (place, bool) {
	switch m.Type {
	case "volume":
		return place{volume: m.Name}, true
	case "bind":
		at := hostPath(m.Source)
		info, err := os.Stat(m.Source)
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) || systemFile(at) {
			return place{}, false
		}
		return place{paths: []string{at}}, true
	}
	return place{}, false
}

// systemFile is a path that containers get to see the host's settings and not
// to keep anything in. Many mount /etc/localtime without :ro, and that must not
// make every one of them a writer to the same data.
func systemFile(p string) bool {
	for _, own := range []string{"/usr", "/lib", "/boot", "/proc", "/sys", "/dev", "/etc/ssl", "/etc/localtime", "/etc/timezone",
		"/etc/hosts", "/etc/hostname", "/etc/resolv.conf", "/etc/machine-id", "/etc/os-release", "/etc/passwd", "/etc/group"} {
		if p == own || strings.HasPrefix(p, own+"/") {
			return true
		}
	}
	return false
}

// group is a set of mounts that has to come from one moment: a project's, or
// that of the projects that write to each other's data.
type group struct {
	mounts []*mountCopy
	places []place
}

// group sorts the mounts into such sets, and those that no running container can
// write to.
func (c *stillCopy) group(order []*mountCopy) (groups []*group, quiet []*mountCopy, err error) {
	var data []*mountCopy
	var places []place
	project := map[string]string{} // of a container
	for _, mc := range order {
		for _, u := range mc.users {
			project[u.Container] = u.project
		}
		if p, ok := dataPlace(mc.mount); ok {
			data, places = append(data, mc), append(places, p)
		} else {
			quiet = append(quiet, mc)
		}
	}
	all, targets, err := c.everyone(places)
	if err != nil {
		return nil, nil, err
	}

	joined := map[string]string{} // a project -> one it goes together with
	root := func(p string) string {
		for joined[p] != "" {
			p = joined[p]
		}
		return p
	}
	turn := map[*mountCopy]string{}
	for i, mc := range data {
		written := false
		for _, u := range all {
			if u.helper != "" || !u.writesTo(targets[i]) {
				continue
			}
			written = true
			p, ok := project[u.ID]
			if !ok {
				continue // not in a project that is backed up
			}
			if turn[mc] == "" {
				turn[mc] = p
			} else if a, b := root(p), root(turn[mc]); a != b {
				joined[a] = b
			}
		}
		if !written {
			quiet = append(quiet, mc)
		} else if turn[mc] == "" {
			turn[mc] = mc.users[0].project
		}
	}
	at := map[string]*group{}
	for i, mc := range data {
		if turn[mc] == "" {
			continue
		}
		g := at[root(turn[mc])]
		if g == nil {
			g = &group{}
			at[root(turn[mc])] = g
			groups = append(groups, g)
		}
		g.mounts, g.places = append(g.mounts, mc), append(g.places, places[i])
	}
	return groups, quiet, nil
}

// copyGroup copies mounts with everything that can write to them paused.
func (c *stillCopy) copyGroup(g *group) error {
	s := &still{job: c.job}
	// The containers go on as soon as the copy is given up, and not once
	// everything has been cleared away. A read that hangs in the kernel does
	// not even end.
	stop := context.AfterFunc(c.ctx, s.resume)
	defer func() {
		stop()
		s.resume() // on a panic too
		c.add(s)
	}()

	known, others := c.hold(s, g.places)
	for _, mc := range g.mounts {
		if err := c.copyUnlessStuck(s, mc); err != nil {
			return err
		}
	}
	if c.interrupted() {
		return c.ctx.Err()
	}
	// Paused by somebody else before the copy began, which is as good, unless
	// that ended meanwhile.
	for _, u := range others {
		if status, err := cleanupDocker("inspect", "--format", "{{.State.Status}}", u.ID); err != nil || status != "paused" {
			s.mu.Lock()
			s.broken = append(s.broken, u.Name)
			s.mu.Unlock()
		}
	}
	stop()
	s.resume()
	if known != nil {
		c.lookForNew(g.places, known)
	}
	return nil
}

// hold pauses what can write to the places, and warns of what it could not. It
// returns the containers it looked at, by ID, and the ones that somebody else had
// paused.
func (c *stillCopy) hold(s *still, places []place) (known map[string]bool, others []dataUser) {
	all, targets, err := c.everyone(places)
	if err != nil {
		if !c.interrupted() {
			c.warn("homebutler could not ask Docker which containers write to the data (%v), so nothing was paused and some of it was copied while the apps ran. A database among it may be damaged in this backup", err)
		}
		return nil, nil
	}
	if c.mustRun == nil {
		c.mustRun = c.lifelines(all)
	}
	known = map[string]bool{}
	live := map[string][]string{} // reason -> names
	var users []dataUser
	for _, u := range all {
		if u.helper != "" || !slices.ContainsFunc(targets, u.writesTo) {
			continue
		}
		known[u.ID] = true
		why := c.mustRun(u)
		switch {
		case why != "":
			live[why] = append(live[why], u.Name)
		case u.status == "paused":
			others = append(others, u)
		case u.status != "running":
			live["it is "+u.status] = append(live["it is "+u.status], u.Name)
		default:
			users = append(users, u)
		}
	}
	for name, why := range s.pause(users) {
		live[why] = append(live[why], name)
	}
	for _, why := range sortedKeys(live) {
		names := live[why]
		slices.Sort(names)
		c.notPaused(names, why)
	}
	return known, others
}

func (c *stillCopy) notPaused(names []string, why string) {
	c.warn("%s could not be paused (%s), so its data was copied while it ran. A database in it may be damaged in this backup", strings.Join(names, ", "), why)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// copyUnlessStuck copies one mount, and gives the whole backup up when the copy
// makes no progress while containers wait for it.
func (c *stillCopy) copyUnlessStuck(s *still, mc *mountCopy) error {
	s.mu.Lock()
	waiting := len(s.held) > 0
	s.mu.Unlock()
	if !waiting {
		return copyOne(c.job, mc, c.volDir)
	}
	limit, payload := stall, mountArchivePath(mc.mount, c.volDir)
	stuck := fmt.Errorf("the copy of %s made no progress for %s", mountTarget(mc.mount), limit)
	done := make(chan struct{})
	defer close(done)
	go func() {
		size, since := int64(-1), time.Now()
		tick := time.NewTicker(limit / 20)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}
			now := int64(-1)
			if info, err := os.Stat(payload); err == nil {
				now = info.Size()
			}
			if now != size {
				size, since = now, time.Now()
			} else if time.Since(since) >= limit {
				c.cancel(stuck)
				return
			}
		}
	}()
	err := copyOne(c.job, mc, c.volDir)
	if err != nil && errors.Is(context.Cause(c.ctx), stuck) {
		return fmt.Errorf("%w, so the backup was given up and the containers resumed", stuck)
	}
	return err
}

// add takes over what a finished still has to say.
func (c *stillCopy) add(s *still) {
	for _, p := range s.spent {
		if i := slices.IndexFunc(c.paused, func(have PausedContainer) bool { return have.Container == p.Container }); i >= 0 {
			c.paused[i].Seconds = math.Round((c.paused[i].Seconds+p.Seconds)*10) / 10
			continue
		}
		c.paused = append(c.paused, p)
	}
	if len(s.broken) > 0 {
		slices.Sort(s.broken)
		c.warn("something else resumed, stopped or restarted %s while its data was copied, so a database in it may be damaged in this backup. Back up again", strings.Join(s.broken, ", "))
	}
	if len(s.unsure) > 0 {
		slices.Sort(s.unsure)
		c.warn("Docker did not say whether it paused %s, so its data may have been copied while it ran. A database in it may be damaged in this backup", strings.Join(s.unsure, ", "))
	}
	c.stuck = append(c.stuck, s.stuck...)
}

// lookForNew warns of containers that were started while the data was copied, and
// so are not among the known ones.
func (c *stillCopy) lookForNew(places []place, known map[string]bool) {
	all, targets, err := c.everyone(places)
	if err != nil {
		return
	}
	var names []string
	for _, u := range all {
		if !known[u.ID] && u.helper == "" && slices.ContainsFunc(targets, u.writesTo) {
			names = append(names, u.Name)
		}
	}
	if len(names) > 0 {
		slices.Sort(names)
		c.warn("%s was started while the data it writes to was copied, so a database in it may be damaged in this backup. Back up again", strings.Join(names, ", "))
	}
}

// lifelines tells which containers this process cannot pause without stopping
// itself: its own, one whose network it is in, and one that its requests to
// Docker go through. Paused, they would keep the request that resumes them from
// arriving.
func (j *job) lifelines(all []dataUser) func(dataUser) string {
	self := selfContainer()
	var me dataUser
	for _, u := range all {
		if self != "" && strings.HasPrefix(u.ID, self) {
			me = u
		}
	}
	host, port := j.dockerAddress()
	var ips []string
	if host != "" {
		ctx, cancel := context.WithTimeout(j.ctx, 5*time.Second)
		defer cancel()
		ips, _ = net.DefaultResolver.LookupHost(ctx, host)
	}
	return func(u dataUser) string {
		switch {
		case me.ID != "" && u.ID == me.ID:
			return "homebutler runs in it"
		case me.ID != "" && me.attachedTo(u):
			return "homebutler uses its network"
		case host == "":
			return ""
		case u.Name == host, slices.Contains(u.aliases, host), port != "" && slices.Contains(u.published, port),
			slices.ContainsFunc(ips, func(ip string) bool { return slices.Contains(u.addresses, ip) }):
			return "homebutler reaches Docker through it"
		}
		return ""
	}
}

// dockerAddress is the host and port Docker is reached at, or empty for a
// socket on this machine.
func (j *job) dockerAddress() (host, port string) {
	util.EnsureDockerHost()
	at := os.Getenv("DOCKER_HOST")
	if at == "" {
		at, _ = execDocker(j.ctx, nil, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	}
	u, err := url.Parse(strings.TrimSpace(at))
	if err != nil || (u.Scheme != "tcp" && u.Scheme != "http" && u.Scheme != "https") {
		return "", ""
	}
	return u.Hostname(), u.Port()
}

// ResumeCutOff resumes the containers that a backup paused and could not resume,
// because it was killed. It returns a sentence for each, which says so, or what
// to do about one that it left alone.
func ResumeCutOff() []string {
	var said []string
	for _, p := range deliberate.Pauses() {
		if p.Going {
			continue
		}
		how, err := resumeCutOff(p)
		switch {
		case err != nil:
			said = append(said, fmt.Sprintf("container %s was paused by a %s that was cut off, and could not be resumed (%v). Resume it with: docker unpause %s", p.Container, p.By, err, p.Container))
		case how != "":
			said = append(said, fmt.Sprintf("container %s %s", p.Container, how))
		}
	}
	return said
}

func resumeCutOff(p deliberate.Pause) (how string, err error) {
	out, err := cleanupDocker("inspect", "--type", "container", "--format", "{{.Id}}|{{.State.Status}}|{{.State.StartedAt}}", p.Container)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such") {
			deliberate.Release(p.Container)
			return "", nil
		}
		return "", err
	}
	col := strings.Split(out, "|")
	if len(col) != 3 {
		return "", errors.New("docker inspect said nothing that can be read")
	}
	run, _ := time.Parse(time.RFC3339Nano, col[2])
	if col[1] != "paused" || !run.Equal(p.Run) {
		deliberate.Release(p.Container)
		return "", nil
	}
	if !p.Confirmed {
		return fmt.Sprintf("is paused, and a %s was cut off just as it was about to pause it. It may have been paused by something else, so homebutler left it alone. Resume it with: docker unpause %s", p.By, p.Container), nil
	}
	// Resumed and paused again since, it is somebody else's pause. Docker
	// remembers its last few hundred events.
	events, err := cleanupDocker("events", "--since", p.At.Add(-time.Second).Format(time.RFC3339Nano), "--until", time.Now().Format(time.RFC3339Nano),
		"--filter", "container="+col[0], "--filter", "event=pause", "--filter", "event=unpause", "--format", "{{.Action}}")
	if err != nil {
		return "", err
	}
	if at := slices.Index(strings.Fields(events), "pause"); at >= 0 && slices.Contains(strings.Fields(events)[at:], "unpause") {
		return fmt.Sprintf("was paused by a %s that was cut off, and has been paused again since by something else, so homebutler left it alone. Resume it with: docker unpause %s", p.By, p.Container), nil
	}
	if _, err := resumeOne(col[0], 5*time.Second); err != nil {
		return "", err
	}
	deliberate.Release(p.Container)
	return fmt.Sprintf("had been left paused since %s by a %s that was cut off, and was resumed", p.At.Local().Format("2006-01-02 15:04"), p.By), nil
}
