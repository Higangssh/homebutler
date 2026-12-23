package update

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/registry"
)

// After an update the container runs and the page opens, and an app that began
// anew in an empty volume looks just like that. LookBack compares a project with
// its own newest backup from before: whether each service still has the volumes
// and folders it had, whether everything runs, and what the old images are called.
//
// What an app did inside its data cannot be seen this way: a migration that drops
// rows leaves everything here as it was. So the best answer is that nothing was
// found, and it is given only when there was something to compare with.
//
// It runs no docker command that changes anything.

// Since is what a comparison came to.
type Since string

const (
	// NothingFound is that a backup from before other images was compared, and
	// nothing is worth a look. It is no proof that the app works.
	NothingFound Since = "nothing_found"
	// Look is that a finding is. It can be what the operator wanted.
	Look Since = "look"
	// TooEarly is that a container has not run for long enough to say.
	TooEarly Since = "too_early"
	// SameImages is that the containers are other ones, of the images there were.
	SameImages Since = "same_images"
	// NotReplaced is that the newest backup saw the containers that run now.
	NotReplaced Since = "not_replaced"
	NoBackup    Since = "no_backup"
	// NotReadable is that there are backups, and that they could not be read.
	NotReadable Since = "not_readable"
)

// Sinces is the whole vocabulary.
func Sinces() []Since {
	return []Since{NothingFound, Look, TooEarly, SameImages, NotReplaced, NoBackup, NotReadable}
}

// ImageChange is what became of a service's image.
type ImageChange string

const (
	ChangedImage ImageChange = "another"
	KeptImage    ImageChange = "same"
	// GoneService has no container any more.
	GoneService ImageChange = "gone"
	// NotInBackup is a service the backup does not hold, which need not be new.
	NotInBackup ImageChange = "not_in_backup"
	// ChangeNotKnown is that there is no backup, or that it does not say.
	ChangeNotKnown ImageChange = "unknown"
)

// ImageChanges is the whole vocabulary.
func ImageChanges() []ImageChange {
	return []ImageChange{ChangedImage, KeptImage, GoneService, NotInBackup, ChangeNotKnown}
}

// The kinds of finding of LookBack, besides not_working, data_left,
// database_elsewhere and not_looked, which it shares with LookAhead.
const (
	SinceUnused   = "data_unused"      // the service does not have it any more
	SinceReplaced = "data_replaced"    // something else is mounted in its place
	SinceRemade   = "data_remade"      // the volume is younger than the backup
	SinceReadOnly = "data_read_only"   // the app could write to it, and cannot now
	SinceMoved    = "data_moved"       // it is mounted somewhere else in the project
	SinceNewPlace = "data_new_place"   // the app writes to a place it did not have
	SinceEarly    = "too_early"        // a container has not run for long
	SinceRestart  = "restarted"        // docker had to start it again, and it runs
	SinceSettings = "settings_changed" // not only the image is another one
	SinceNotRead  = "backup_not_read"  // a newer backup than the one compared with
)

// SinceKinds is the whole vocabulary.
func SinceKinds() []string {
	return []string{FindNotWorking, SinceUnused, SinceReplaced, SinceRemade, SinceReadOnly, FindDataLeft, SinceMoved, SinceNewPlace,
		SinceEarly, SinceRestart, SinceSettings, FindDatabaseElse, SinceNotRead, FindNotLooked}
}

// SinceBackup is what LookBack says about one Compose project.
type SinceBackup struct {
	Project   string `json:"project"`
	Installed bool   `json:"installed"`
	Result    Since  `json:"result"`
	// Why says why nothing was compared.
	Why string `json:"why,omitempty"`
	// Archive is the backup it was compared with. Without one, nothing was.
	Archive  string `json:"archive,omitempty"`
	BackupAt string `json:"backup_at,omitempty"`
	// ArchiveShared is that it holds other apps too, which a restore of all of it
	// takes back as well.
	ArchiveShared bool `json:"archive_shared,omitempty"`
	// ArchiveLacks is what of this app is not in it, or may be damaged there.
	ArchiveLacks []string `json:"archive_lacks,omitempty"`
	// Mounted is what each service still has where it was. Whether the app still
	// reads it is not known.
	Mounted  []string       `json:"mounted"`
	Services []SinceService `json:"services"`
	Findings []SinceFinding `json:"findings"`
}

// SinceService is a container of the project, or a service that has none now.
type SinceService struct {
	Name      string      `json:"name"`
	Container string      `json:"container,omitempty"`
	Image     string      `json:"image"`
	Change    ImageChange `json:"change"`
	// OldImage names what the service ran at the backup, for the way back.
	OldImage string `json:"old_image,omitempty"`
	// RunsSince is empty for a container that does not run.
	RunsSince string `json:"runs_since,omitempty"`
	// Health is what its health check says, and empty when it has none.
	Health string `json:"health,omitempty"`
}

// SinceFinding is one thing to know after the update.
type SinceFinding struct {
	Kind string `json:"kind"`
	// Look is that somebody should see to it.
	Look    bool   `json:"look"`
	Service string `json:"service,omitempty"`
	Text    string `json:"text"`
	Next    string `json:"next,omitempty"`
}

const (
	// youngFor is how long a container without a health check that passes has to
	// run before it counts as one that does.
	youngFor = 5 * time.Minute
	// maxArchives is how many backups of everything are looked into, newest first.
	maxArchives = 200

	noPrune = "Open the app and see whether your data is there. Until you know, run no docker volume prune and no docker system prune: they can delete the old data"
)

// Whoever wrote the archive wrote these, and they are arguments of docker.
var (
	validID    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
)

// LookBack compares a project with the newest backup of it from before its
// images were changed. backups is the backup folder.
func LookBack(ctx context.Context, name, backups string) (*SinceBackup, error) {
	if err := CheckProject(name); err != nil {
		return nil, err
	}
	all, err := boxes(ctx)
	if err != nil {
		return nil, err
	}
	l := &lookback{all: all, out: SinceBackup{Project: name, Mounted: []string{}, Services: []SinceService{}, Findings: []SinceFinding{}}}
	for _, c := range all {
		if c.project() == name && !strings.EqualFold(c.label("oneoff"), "true") {
			l.mine = append(l.mine, c)
		}
	}
	found, unread := backupsOf(name, backups)
	if len(l.mine) == 0 {
		err := fmt.Errorf("%w: docker has no container of a Compose project called %q", ErrNoProject, name)
		if len(found) > 0 {
			err = fmt.Errorf("%w. There is a backup of it from %s: %s. An app that is started from another folder has another project name, and begins with new volumes. The old ones stay until somebody deletes them", err, found[0].at.Local().Format("2006-01-02 15:04"), found[0].path)
		}
		return nil, err
	}
	l.out.Installed = installedHere(name, l.mine[0].files())
	l.pick(found)
	l.services()
	l.state()
	if l.before != nil {
		l.data(ctx)
		l.settings()
		l.lacks()
	}
	l.left()
	if near := databasesInReach(l.mine, l.all, name); len(near) > 0 {
		l.find(FindDatabaseElse, false, "", "", "%s of another project shares a network with it, and was not compared. If the app keeps data there, look at that project too", strings.Join(near, ", "))
	}
	for _, u := range unread {
		if l.before == nil || !u.at.Before(l.before.at) {
			l.find(SinceNotRead, false, "", "", "the backup %s was not compared: %s", u.path, u.why)
		}
	}
	slices.SortStableFunc(l.out.Findings, func(a, b SinceFinding) int {
		return cmp.Compare(map[bool]int{true: 0, false: 1}[a.Look], map[bool]int{true: 0, false: 1}[b.Look])
	})
	l.result(backups, unread)
	return &l.out, ctx.Err()
}

type lookback struct {
	mine, all []box
	before    *oldBackup
	replaced  bool // since the backup
	another   bool // an image is
	out       SinceBackup
}

func (l *lookback) find(kind string, look bool, service, next, text string, args ...any) {
	l.out.Findings = append(l.out.Findings, SinceFinding{Kind: kind, Look: look, Service: service, Text: printable(fmt.Sprintf(text, args...)), Next: printable(next)})
}

func (l *lookback) result(backups string, unread []notRead) {
	has := func(kind string) bool {
		return slices.ContainsFunc(l.out.Findings, func(f SinceFinding) bool { return f.Kind == kind })
	}
	l.out.Result = NothingFound
	switch {
	case l.before == nil && len(unread) > 0:
		l.out.Result, l.out.Why = NotReadable, unread[0].path+": "+unread[0].why
	case l.before == nil:
		folder, _ := backup.ProjectFolder(backups, l.out.Project)
		l.out.Result, l.out.Why = NoBackup, "looked in "+backups+" and "+folder+". One that was made by another user, with sudo or with --to is not seen, and one from 1.18.0 or earlier does not say which app is whose"
	case !l.replaced:
		l.out.Result = NotReplaced
	case has(SinceEarly):
		l.out.Result = TooEarly
	case !l.another:
		l.out.Result = SameImages
	}
	if len(l.out.Findings) > 0 && l.out.Findings[0].Look {
		l.out.Result = Look
	}
}

// oldBackup is an archive, and what it says about one project.
type oldBackup struct {
	path     string
	at       time.Time
	shared   bool
	services []backup.ServiceInfo
}

type notRead struct {
	path, why string
	at        time.Time
}

// backupsOf is every backup that holds the whole project, newest first, and those
// that could not be read.
func backupsOf(project, dir string) (found []oldBackup, unread []notRead) {
	own, err := backup.ProjectFolder(dir, project)
	if err != nil {
		return nil, nil
	}
	for _, folder := range []string{own, dir} {
		list, err := backup.List(folder)
		if err != nil {
			unread = append(unread, notRead{path: folder, why: reason(err), at: time.Now()})
			continue
		}
		slices.Reverse(list) // by name, which is the time
		if folder == dir && len(list) > maxArchives {
			list = list[:maxArchives]
		}
		for _, e := range list {
			when, _ := time.Parse(time.RFC3339, e.CreatedAt)
			if e.Incomplete {
				continue // cut off while it was written, and no way back
			}
			m, err := backup.ReadManifest(e.Path)
			if err != nil {
				// One of everything need not hold this app.
				if folder == own {
					unread = append(unread, notRead{e.Path, reason(err), when})
				}
				continue
			}
			at, err := time.Parse(time.RFC3339, m.CreatedAt)
			if err != nil || m.OnlyService != "" {
				continue
			}
			b := oldBackup{path: e.Path, at: at}
			for _, s := range m.Services {
				if s.Project == project {
					b.services = append(b.services, s)
				} else {
					b.shared = true
				}
			}
			if len(b.services) > 0 {
				found = append(found, b)
			}
		}
	}
	slices.SortStableFunc(found, func(a, b oldBackup) int { return b.at.Compare(a.at) })
	return found, unread
}

func reason(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return "this user may not read it. With sudo it can be"
	}
	return err.Error()
}

// pick takes the backup to compare with: the newest with another image than one
// that runs now. The newest of all can be from after the update, as that of a
// nightly job is, and would find everything as it is. Without another image, it is
// the newest one that saw other containers.
func (l *lookback) pick(found []oldBackup) {
	for _, b := range found {
		if slices.ContainsFunc(b.services, func(s backup.ServiceInfo) bool { return l.change(b.services, s.Name) == ChangedImage }) {
			l.before, l.replaced, l.another = &b, true, true
			break
		}
	}
	for i := 0; l.before == nil && i < len(found); i++ {
		b := found[i]
		gone := slices.ContainsFunc(b.services, func(s backup.ServiceInfo) bool {
			return !slices.ContainsFunc(l.mine, func(c box) bool { return c.ID == s.Container })
		})
		if gone || slices.ContainsFunc(l.mine, func(c box) bool { return c.Created.After(b.at) }) {
			l.before, l.replaced = &b, true
		}
	}
	if l.before == nil && len(found) > 0 {
		l.before = &found[0]
	}
	if b := l.before; b != nil {
		l.out.Archive, l.out.BackupAt, l.out.ArchiveShared = b.path, b.at.Format(time.RFC3339), b.shared
	}
}

// change compares the images of a service.
func (l *lookback) change(before []backup.ServiceInfo, service string) ImageChange {
	var had []string
	in := false
	for _, s := range before {
		if s.Name == service {
			in = true
			if s.ImageID != "" {
				had = append(had, s.ImageID)
			}
		}
	}
	now := l.of(service)
	switch {
	case !in:
		return NotInBackup
	case len(now) == 0:
		return GoneService
	case len(had) == 0:
		return ChangeNotKnown
	case slices.ContainsFunc(now, func(c box) bool { return !slices.Contains(had, c.Image) }):
		return ChangedImage
	}
	return KeptImage
}

func (l *lookback) of(service string) (out []box) {
	for _, c := range l.mine {
		if c.service() == service {
			out = append(out, c)
		}
	}
	return out
}

func (l *lookback) services() {
	var before []backup.ServiceInfo
	if l.before != nil {
		before = l.before.services
	}
	ids := []string{}
	for _, s := range before {
		if validID.MatchString(s.ImageID) && !slices.Contains(ids, s.ImageID) {
			ids = append(ids, s.ImageID)
		}
	}
	origins, _ := imageOrigins(ids)
	store, _ := imageStore()
	old := map[string]string{}
	for _, s := range before {
		if old[s.Name] == "" {
			old[s.Name] = l.oldName(s, origins, store)
		}
	}
	for _, c := range l.mine {
		s := SinceService{Name: c.service(), Container: c.Name, Image: c.Config.Image, Change: ChangeNotKnown, OldImage: old[c.service()]}
		if l.before != nil {
			s.Change = l.change(before, s.Name)
		}
		if c.State.Status == "running" && !c.State.StartedAt.IsZero() {
			s.RunsSince = c.State.StartedAt.Format(time.RFC3339)
			if c.State.Health != nil && c.State.Health.Status != "none" {
				s.Health = printable(c.State.Health.Status)
			}
		}
		l.out.Services = append(l.out.Services, s)
	}
	for _, s := range before {
		if len(l.of(s.Name)) == 0 && !slices.ContainsFunc(l.out.Services, func(have SinceService) bool { return have.Name == printable(s.Name) }) {
			l.out.Services = append(l.out.Services, SinceService{Name: printable(s.Name), Image: printable(s.Image), Change: GoneService, OldImage: old[s.Name]})
		}
	}
}

// oldName is what the image of the backup is called now, by the rules images has
// for the one that runs. With the image gone from this machine, docker cannot say
// where it came from, and what the backup noted has to do.
func (l *lookback) oldName(s backup.ServiceInfo, origins map[string]docker.ImageOrigin, store string) string {
	ref, err := registry.ParseReference(s.Image)
	named := err == nil && !registry.LooksLikeImageID(s.Image)
	origin, here := origins[s.ImageID]
	kept := keepName(l.out.Project, s.Name)
	switch {
	case here && slices.Contains(origin.RepoTags, kept):
		return kept
	case named && ref.Pinned():
		return printable(s.Image)
	case named && here:
		if from, digests := cameFrom(origin, ref, s.ImageID, store); from != fromItsRegistry {
			return ""
		} else {
			return nameOf(s.Image) + "@" + digests[0]
		}
	case named:
		if name, _, ok := registry.RepoDigest(s.ImageDigest); ok && name == ref.Name() {
			return printable(s.ImageDigest)
		}
	}
	return ""
}

// state says what does not run, and what has not run for long enough.
func (l *lookback) state() {
	var young []string
	for _, c := range l.mine {
		age := time.Since(c.State.StartedAt)
		if c.State.StartedAt.IsZero() {
			age = youngFor
		}
		health := ""
		if c.State.Health != nil {
			health = c.State.Health.Status
		}
		switch s := c.State.Status; {
		case s == "created" || health == "starting" && s == "running":
			young = append(young, c.Name)
		case s == "exited" && c.State.ExitCode == 0:
			l.stopped(c)
		case s == "exited":
			l.find(FindNotWorking, true, c.service(), "", "container %s has stopped, with exit status %d", c.Name, c.State.ExitCode)
		case s != "running":
			l.find(FindNotWorking, true, c.service(), "", "container %s is %s", c.Name, s)
		case health == "unhealthy":
			l.find(FindNotWorking, true, c.service(), "", "container %s fails its health check. That can be the app, or the check itself: whether it passed before is not in a backup", c.Name)
		case c.RestartCount > 2 && age < youngFor:
			l.find(FindNotWorking, true, c.service(), "", "docker has restarted container %s %d times, the last time less than five minutes ago, so it may be crashing again and again", c.Name, c.RestartCount)
		case health != "healthy" && age < youngFor:
			young = append(young, c.Name)
		case c.RestartCount > 0:
			l.find(SinceRestart, false, c.service(), "", "docker had to start container %s again (%s), and it has run since", c.Name, times(c.RestartCount))
		}
	}
	if len(young) > 0 {
		l.find(SinceEarly, false, "", "Look again in five minutes", "%s was started only now, or has not passed its health check yet. A migration can still be running, or fail", strings.Join(young, ", "))
	}
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return strconv.Itoa(n) + " times"
}

// stopped is about a container that ended well: a job, or an app that gave up
// without a word.
func (l *lookback) stopped(c box) {
	// A backup is often made of a project that was stopped for it. Then it says
	// of no service whether it used to run.
	if l.before != nil && slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool { return !s.Stopped }) &&
		slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool { return s.Name == c.service() && s.Stopped }) {
		return
	}
	l.find(FindNotWorking, true, c.service(), "", "container %s has stopped, with exit status 0. That is right for a job that is done, and not for an app", c.Name)
}

// had is one mount of a service, in the backup or now.
type had struct {
	kind, source, at string // volume or bind; its name, or the path on the host; the path in the container
	readOnly         bool
}

func (m had) String() string {
	return map[string]string{"volume": "volume ", "bind": "folder "}[m.kind] + m.source
}

func (m had) same(o had) bool { return m.kind == o.kind && m.source == o.source }

func (m had) unnamed() bool { return m.kind == "volume" && unnamed(m.source) }

// near is whether one is in the other, as ./data/db is in ./data.
func (m had) near(o had) bool {
	return m.kind == "bind" && o.kind == "bind" && (within(m.source, o.source) || within(o.source, m.source))
}

// keeps reports whether the mount can hold an app's data at all.
func (m had) keeps() bool {
	if m.kind != "bind" {
		return m.kind == "volume"
	}
	if backup.SystemFile(m.source) || strings.HasSuffix(m.source, ".sock") {
		return false
	}
	info, err := os.Stat(m.source)
	return err != nil || info.IsDir() || info.Mode().IsRegular()
}

func hadThen(s backup.ServiceInfo) (out []had) {
	for _, m := range s.Mounts {
		h := had{m.Type, m.Name, path.Clean(m.Destination), m.ReadOnly}
		if m.Type == "file" {
			h.kind = "bind"
		}
		if h.kind == "bind" {
			h.source = filepath.Clean(hostPath(m.Source))
		}
		if h.keeps() {
			out = append(out, h)
		}
	}
	return out
}

func hasNow(c box) (out []had) {
	for _, m := range c.Mounts {
		h := had{m.Type, m.Name, path.Clean(m.Destination), !m.RW}
		if m.Type == "bind" {
			h.source = filepath.Clean(hostPath(m.Source))
		}
		if h.keeps() {
			out = append(out, h)
		}
	}
	return out
}

// caches keep nothing that is missed. Their images ask for a volume, and Compose
// files, those of Immich and Nextcloud too, leave it without a name.
var caches = []string{"redis", "valkey", "keydb", "memcached", "dragonfly"}

// data compares what each service of the backup had with what it has now, by the
// name of the volume or the folder and by where it is in the container. An app
// reads a place, and not a name, so either of them being another is worth a look.
func (l *lookback) data(ctx context.Context) {
	var kept []had
	names := []string{}
	for _, s := range l.before.services {
		if !slices.Contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	for _, name := range names {
		var then, now []had
		cache, base := false, false
		for _, s := range l.before.services {
			if s.Name != name {
				continue
			}
			cache = cache || slices.Contains(caches, baseName(s.Image))
			base = base || databases[baseName(s.Image)] != ""
			for _, m := range hadThen(s) {
				if !slices.Contains(then, m) {
					then = append(then, m)
				}
			}
		}
		for _, c := range l.of(name) {
			cache = cache || slices.Contains(caches, baseName(c.Config.Image))
			base = base || databases[baseName(c.Config.Image)] != ""
			for _, m := range hasNow(c) {
				if !slices.Contains(now, m) {
					now = append(now, m)
				}
			}
		}
		told := map[string]bool{} // places something was said about
		for _, m := range then {
			if here := among(now, func(o had) bool { return o.same(m) && o.at == m.at }); len(here) > 0 {
				told[m.at] = true
				if !m.readOnly && !slices.ContainsFunc(here, func(o had) bool { return !o.readOnly }) {
					l.find(SinceReadOnly, true, name, "", "%s could write to %s at the backup, and cannot now, so it may save nothing", name, m)
				}
				if !slices.ContainsFunc(kept, m.same) {
					kept = append(kept, m)
				}
			}
		}
		for _, m := range then {
			if !told[m.at] {
				told[m.at] = true
				l.missing(name, m, now, cache)
			}
		}
		for _, m := range now {
			if told[m.at] || m.readOnly || len(then) == 0 && !base {
				continue
			}
			over := slices.ContainsFunc(then, func(o had) bool { return within(m.at, o.at) || within(o.at, m.at) })
			switch {
			case slices.ContainsFunc(then, func(o had) bool { return o.same(m) || o.near(m) }):
				// The old data at another place, which was said.
			case m.unnamed() && cache:
			case base || over:
				l.find(SinceNewPlace, true, name, noPrune, "%s now writes to %s in %s, which it did not at the backup, so it may have started without its old data. If you moved the data there yourself, that is right", name, m.at, m.said())
			default:
				l.find(SinceNewPlace, false, name, "", "%s now also writes to %s in %s, which it did not at the backup", name, m.at, m.said())
			}
		}
	}
	l.remade(ctx, kept)
	for _, m := range kept {
		if !m.unnamed() {
			l.out.Mounted = append(l.out.Mounted, printable(m.String()))
		}
	}
}

func among(all []had, want func(had) bool) (out []had) {
	for _, m := range all {
		if want(m) {
			out = append(out, m)
		}
	}
	return out
}

func (m had) said() string {
	if m.unnamed() {
		return "a volume without a name"
	}
	return m.String()
}

// missing is about a mount that is not where it was.
func (l *lookback) missing(service string, m had, now []had, cache bool) {
	runs := len(l.of(service)) > 0
	if cache && m.unnamed() {
		return
	}
	if at := among(now, func(o had) bool { return o.at == m.at }); len(at) > 0 && !m.readOnly {
		what := fmt.Sprintf("%s has %s at %s, and had %s at the backup, so it may have started without its data", service, at[0].said(), m.at, m)
		if m.unnamed() && at[0].unnamed() {
			what = fmt.Sprintf("%s has another volume without a name at %s than at the backup, so it may have started without its data. The old one was %s", service, m.at, m.source)
		}
		l.find(SinceReplaced, true, service, noPrune+". If you changed it yourself, that is right", "%s", what)
		return
	}
	if at := among(now, func(o had) bool { return o.same(m) || o.near(m) }); len(at) > 0 {
		l.find(SinceMoved, false, service, "", "%s has %s at %s, and had %s at %s at the backup. That is right if the new version wants it there", service, at[0], at[0].at, m, m.at)
		return
	}
	var others []string
	for _, c := range l.mine {
		if c.service() != service && !slices.Contains(others, c.service()) && slices.ContainsFunc(hasNow(c), func(o had) bool { return o.same(m) || o.near(m) }) {
			others = append(others, c.service())
		}
	}
	switch {
	case len(others) > 0 && !runs:
		l.find(SinceMoved, false, service, "", "service %s is gone, and %s has its %s", service, strings.Join(others, ", "), m)
	case m.readOnly:
		l.find(SinceUnused, false, service, "", "%s does not have %s any more, which it could only read", service, m)
	case len(others) > 0:
		l.find(SinceUnused, true, service, noPrune, "%s does not have %s any more, and only %s has. If the release notes told you to change that, it is right. If not, the app runs without it", service, m, strings.Join(others, ", "))
	default:
		l.find(SinceUnused, true, service, noPrune, "nothing in %s uses %s any more, which %s had at %s. If the release notes told you to move it, that is right. If not, the app runs without it", l.out.Project, m, service, m.at)
	}
}

const createdSays = 23 // the first version of docker whose date is that of the volume and not of what is in it

// remade looks for a volume that has the name it had and is another one, as
// after docker compose down -v.
func (l *lookback) remade(ctx context.Context, kept []had) {
	args := []string{"volume", "inspect"}
	for _, m := range kept {
		if m.kind == "volume" && volumeName.MatchString(m.source) {
			args = append(args, m.source)
		}
	}
	if len(args) == 2 {
		return
	}
	version, err := runDocker(ctx, quick, nil, nil, "version", "--format", "{{.Server.Version}}")
	major, _, _ := strings.Cut(strings.TrimSpace(version), ".")
	if n, bad := strconv.Atoi(major); err != nil || bad != nil || n < createdSays {
		l.find(FindNotLooked, false, "", "", "this docker does not say when a volume was made, so whether one was deleted and made anew was not looked for")
		return
	}
	// With one of them gone docker answers for the rest, and fails.
	out, _ := runDocker(ctx, quick, nil, nil, args...)
	var volumes []struct {
		Name, Driver, CreatedAt string
		Options                 map[string]string
	}
	if json.Unmarshal([]byte(out), &volumes) != nil {
		l.find(FindNotLooked, false, "", "", "docker did not say when the volumes were made, so whether one was deleted and made anew was not looked for")
		return
	}
	for _, v := range volumes {
		at, err := time.Parse(time.RFC3339, v.CreatedAt)
		if err != nil || v.Driver != "local" || v.Options["device"] != "" || !at.After(l.before.at) {
			continue
		}
		l.find(SinceRemade, true, "", "Open the app and see whether your data is there", "volume %s was made on %s, after the backup, so it began empty. If you restored it or moved it here since, that is right", v.Name, at.Local().Format("2006-01-02 15:04"))
	}
}

// left is what the next new container starts without. A database in the container
// itself is the clearest sign of an app that does not use its old one.
func (l *lookback) left() {
	for _, c := range l.mine {
		seen, err := inspectOne(c.Name)
		if err != nil || seen.DataAtRiskError != "" {
			l.find(FindNotLooked, false, c.service(), "", "container %s was not looked into for data outside a volume", c.Name)
			if err != nil {
				continue
			}
		}
		for _, d := range seen.DataAtRisk {
			const move = "Give it a named volume or a folder: https://docs.homebutler.dev/apps/docker#data-outside-a-volume"
			image := baseName(c.Config.Image)
			switch {
			case d.Where == docker.InContainer:
				l.find(FindDataLeft, true, c.service(), move, "%s keeps %s in the container itself. A new container starts without it, so what was there before the update is gone, and this goes with the next one", c.service(), d.Path)
			case slices.Contains(caches, image) || l.before != nil && !l.hadUnnamed(c, d.Path):
				// Nothing is missed, or data said it.
			case l.before == nil && databases[image] != "":
				l.find(FindDataLeft, true, c.service(), noPrune, "%s keeps %s in a volume without a name, which a new container may not get. Without a backup from before, whether this is the old one is not known", c.service(), d.Path)
			default:
				l.find(FindDataLeft, false, c.service(), move, "%s keeps %s in a volume without a name, which the next new container may not get", c.service(), d.Path)
			}
		}
	}
}

// hadUnnamed is whether the volume without a name that c has at a place is the
// one the backup has there.
func (l *lookback) hadUnnamed(c box, at string) bool {
	for _, m := range hasNow(c) {
		if m.at == at && m.unnamed() {
			return slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool { return slices.ContainsFunc(hadThen(s), m.same) })
		}
	}
	return false
}

// settings says when a service's settings are others, and not only its image. The
// app may then look for its data in another place, such as another database.
func (l *lookback) settings() {
	var changed []string
	for _, c := range l.mine {
		for _, s := range l.before.services {
			if s.Name == c.service() && s.ConfigHash != "" && c.label("config-hash") != "" && s.ConfigHash != c.label("config-hash") &&
				s.ComposeVersion == c.label("version") && s.Image == c.Config.Image && !slices.Contains(changed, s.Name) {
				changed = append(changed, s.Name)
			}
		}
	}
	if len(changed) > 0 {
		l.find(SinceSettings, false, "", "", "the settings of %s are not those of the backup, such as a variable, a port or a volume in the Compose file", strings.Join(changed, ", "))
	}
}

// lacks says what a restore of the archive would not put back.
func (l *lookback) lacks() {
	say := func(format string, args ...any) {
		if s := printable(fmt.Sprintf(format, args...)); !slices.Contains(l.out.ArchiveLacks, s) {
			l.out.ArchiveLacks = append(l.out.ArchiveLacks, s)
		}
	}
	for _, s := range l.before.services {
		for _, m := range s.Mounts {
			switch {
			case m.ReadOnly || strings.HasSuffix(m.Source, ".sock"):
			case m.Excluded:
				say("%s is not in it: it was excluded", m.Name)
			case m.LeftOut != "":
				say("%s is not in it: %s", m.Name, m.LeftOut)
			case m.Live:
				say("%s was copied while the app ran, so a database in it may be damaged", m.Name)
			}
		}
	}
}
