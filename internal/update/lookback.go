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
	"unicode"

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
	SinceBack     = "went_back"        // what runs is what an older backup has
)

// SinceKinds is the whole vocabulary.
func SinceKinds() []string {
	return []string{FindNotWorking, SinceUnused, SinceReplaced, SinceRemade, SinceReadOnly, FindDataLeft, SinceMoved, SinceNewPlace,
		SinceEarly, SinceRestart, SinceSettings, FindDatabaseElse, SinceBack, SinceNotRead, FindNotLooked}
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

	openIt  = "Open the app and see whether your data is there"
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
	found, unread, others := backupsOf(name, backups)
	if len(l.mine) == 0 {
		err := fmt.Errorf("%w: docker has no container of a Compose project called %q", ErrNoProject, name)
		if len(found) > 0 {
			err = fmt.Errorf("%w. There is a backup of it from %s: %s. An app that is started from another folder has another project name, and begins with new volumes. The old ones stay until somebody deletes them", err, found[0].at.Local().Format("2006-01-02 15:04"), oneLine(found[0].path))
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
	l.unread(unread)
	slices.SortStableFunc(l.out.Findings, func(a, b SinceFinding) int {
		return cmp.Compare(map[bool]int{true: 0, false: 1}[a.Look], map[bool]int{true: 0, false: 1}[b.Look])
	})
	l.result(backups, unread, others)
	return &l.out, ctx.Err()
}

type lookback struct {
	mine, all []box
	before    *oldBackup
	replaced  bool // since the backup
	another   bool // an image is
	out       SinceBackup
}

// oneLine is for what an archive says. Whoever can write to the backup folder can
// have written it, and it goes into a report that says what not to delete.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func (l *lookback) find(kind string, look bool, service, next, text string, args ...any) {
	l.out.Findings = append(l.out.Findings, SinceFinding{Kind: kind, Look: look, Service: oneLine(service), Text: oneLine(fmt.Sprintf(text, args...)), Next: oneLine(next)})
}

// result is one word for all of it. others is whether a backup of everything could
// be read, so that one that could not says little about this project.
func (l *lookback) result(backups string, unread []notRead, others bool) {
	has := func(kind string) bool {
		return slices.ContainsFunc(l.out.Findings, func(f SinceFinding) bool { return f.Kind == kind })
	}
	l.out.Result = NothingFound
	switch {
	case l.before == nil && len(unread) > 0 && (!others || slices.ContainsFunc(unread, func(u notRead) bool { return !u.shared })):
		l.out.Result, l.out.Why = NotReadable, oneLine(unread[0].path+": "+unread[0].why)
	case l.before == nil:
		folder, _ := backup.ProjectFolder(backups, l.out.Project)
		l.out.Result = NoBackup
		l.out.Why = oneLine("looked in " + backups + " and " + folder + ". One that was made by another user, with sudo or with --to is not seen, and one from 1.18.0 or earlier does not say which app is whose")
	case !l.replaced:
		l.out.Result = NotReplaced
	case has(SinceEarly):
		l.out.Result = TooEarly
	case !l.another:
		l.out.Result = SameImages
	}
	if len(l.out.Findings) > 0 && l.out.Findings[0].Look {
		if l.out.Result == NotReplaced {
			l.out.Why = "nothing was replaced since that backup, so it does not show the app before an update, and is no way back from one"
		}
		l.out.Result = Look
	}
}

// unread names the newest backup that was passed over because it could not be
// read, when it is newer than the one compared with.
func (l *lookback) unread(all []notRead) {
	var newer []notRead
	for _, u := range all {
		if l.before == nil || !u.at.Before(l.before.at) {
			newer = append(newer, u)
		}
	}
	if len(newer) == 0 {
		return
	}
	u := slices.MaxFunc(newer, func(a, b notRead) int { return a.at.Compare(b.at) })
	what := "a backup could not be read, and may be the better one to compare with or to go back to"
	if len(newer) > 1 {
		what = fmt.Sprintf("%d backups could not be read, and one of them may be the better one to compare with or to go back to. The newest", len(newer))
	}
	l.find(SinceNotRead, false, "", "", "%s: %s: %s", what, u.path, u.why)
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
	shared    bool // one of everything, which need not hold this project
}

// maxServices is more than any backup has. A forged one could keep this busy.
const maxServices = 2000

// backupsOf is every backup that holds the whole project, newest first, and those
// that could not be read. others is whether a backup of everything could be.
func backupsOf(project, dir string) (found []oldBackup, unread []notRead, others bool) {
	own, err := backup.ProjectFolder(dir, project)
	if err != nil {
		return nil, nil, false
	}
	for _, folder := range []string{own, dir} {
		shared := folder == dir
		list, err := backup.List(folder)
		if err != nil {
			unread = append(unread, notRead{folder, reason(err), time.Now(), shared})
			continue
		}
		slices.Reverse(list) // by name, which is the time
		if shared && len(list) > maxArchives {
			list = list[:maxArchives]
		}
		for _, e := range list {
			when, _ := time.Parse(time.RFC3339, e.CreatedAt)
			if e.Incomplete {
				unread = append(unread, notRead{e.Path, "it was cut off while it was written", when, shared})
				continue
			}
			m, err := backup.ReadManifest(e.Path)
			if err == nil && len(m.Services) > maxServices {
				err = fmt.Errorf("it names %d services", len(m.Services))
			}
			if err != nil {
				// One whose manifest comes after its data is from an earlier
				// version, and says of no service whose it is.
				if !errors.Is(err, backup.ErrManifestTooDeep) {
					unread = append(unread, notRead{e.Path, reason(err), when, shared})
				}
				continue
			}
			others = others || shared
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
	return found, unread, others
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
	for i, b := range found {
		if slices.ContainsFunc(b.services, func(s backup.ServiceInfo) bool {
			change := l.change(b.services, s.Name)
			return change == ChangedImage || change == GoneService && l.renamed(b.services, s)
		}) {
			l.before, l.replaced, l.another = &b, true, true
			for k, older := range found[i+1:] {
				if slices.ContainsFunc(l.mine, func(c box) bool { return l.change(older.services, c.service()) != KeptImage }) {
					continue
				}
				// With the images of b before that one as well, this is another try.
				if !slices.ContainsFunc(found[i+k+2:], func(first oldBackup) bool { return sameImages(first.services, b.services) }) {
					l.find(SinceBack, false, "", "", "the images that run now are also those of the backup of %s. Either the app went back, and the backup it is compared with holds the version it went back from, or this is another try of that version", older.at.Local().Format("2006-01-02 15:04"))
				}
				break
			}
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

func sameImages(a, b []backup.ServiceInfo) bool {
	return !slices.ContainsFunc(b, func(s backup.ServiceInfo) bool {
		return !slices.ContainsFunc(a, func(o backup.ServiceInfo) bool { return o.Name == s.Name && o.ImageID == s.ImageID })
	})
}

// renamed is whether a service that is gone lives on under another name and with
// another image. One that was only removed says nothing about an update.
func (l *lookback) renamed(before []backup.ServiceInfo, gone backup.ServiceInfo) bool {
	return slices.ContainsFunc(l.mine, func(c box) bool {
		if l.change(before, c.service()) != NotInBackup || slices.ContainsFunc(before, func(s backup.ServiceInfo) bool { return s.ImageID == "" || s.ImageID == c.Image }) {
			return false
		}
		return nameOf(c.Config.Image) == nameOf(gone.Image) || slices.ContainsFunc(hasNow(c), func(o had) bool {
			return slices.ContainsFunc(hadThen(gone), func(m had) bool { return !m.readOnly && m.same(o) })
		})
	})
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
	for _, c := range l.mine {
		if !slices.Contains(ids, c.Image) {
			ids = append(ids, c.Image)
		}
	}
	origins, _ := imageOrigins(ids)
	store, _ := imageStore()
	old := map[string]string{}
	var unsure []string
	for _, s := range before {
		if old[s.Name] == "" {
			var sure bool
			if old[s.Name], sure = l.oldName(s, origins, store); !sure && !slices.Contains(unsure, s.Name) {
				unsure = append(unsure, s.Name)
			}
		}
	}
	if len(unsure) > 0 {
		l.find(FindNotLooked, false, "", "", "this docker does not say whether the old image of %s was pulled or built here. If it was built, no registry has it under the name in old_image", strings.Join(unsure, ", "))
	}
	for _, c := range l.mine {
		s := SinceService{Name: c.service(), Container: c.Name, Image: c.Config.Image, Change: ChangeNotKnown, OldImage: old[c.service()]}
		if l.before != nil {
			s.Change = l.change(before, s.Name)
		}
		if c.State.Status == "running" && !c.State.StartedAt.IsZero() {
			s.RunsSince = c.State.StartedAt.Format(time.RFC3339)
			s.Health = oneLine(c.health())
		}
		l.out.Services = append(l.out.Services, s)
	}
	for _, s := range before {
		if len(l.of(s.Name)) == 0 && !slices.ContainsFunc(l.out.Services, func(have SinceService) bool { return have.Name == oneLine(s.Name) }) {
			l.out.Services = append(l.out.Services, SinceService{Name: oneLine(s.Name), Image: oneLine(s.Image), Change: GoneService, OldImage: old[s.Name]})
		}
	}
}

// oldName is what the image of the backup is called now, by the rules images has
// for the one that runs. Where docker cannot say where it came from, what the
// backup noted has to do. sure is false when that may be an image that was built
// here: the containerd store gives such a one a digest under its own name too.
func (l *lookback) oldName(s backup.ServiceInfo, origins map[string]docker.ImageOrigin, store string) (name string, sure bool) {
	ref, err := registry.ParseReference(s.Image)
	origin, here := origins[s.ImageID]
	kept := keepName(l.out.Project, s.Name)
	noted := ""
	if err == nil {
		if of, _, ok := registry.RepoDigest(s.ImageDigest); ok && of == ref.Name() {
			noted = oneLine(s.ImageDigest)
		}
	}
	switch {
	case here && slices.Contains(origin.RepoTags, kept):
		return kept, true
	case err != nil || registry.LooksLikeImageID(s.Image):
	case ref.Pinned():
		return oneLine(s.Image), true
	case !here:
		built := baseName(s.Image) == l.out.Project+"-"+s.Name || slices.ContainsFunc(l.of(s.Name), func(c box) bool { return origins[c.Image].Built })
		return noted, noted == "" || store == docker.StoreClassic || !built
	default:
		if from, digests := cameFrom(origin, ref, s.ImageID, store); from == fromItsRegistry {
			return oneLine(nameOf(s.Image)) + "@" + digests[0], true
		}
		if !origin.Known && noted != "" {
			return noted, store == docker.StoreClassic
		}
	}
	if here {
		return s.ImageID, true // it is on this machine and nowhere else
	}
	return "", true
}

// state says what does not run, and what has not run for long enough.
func (l *lookback) state() {
	var young []string
	// Compose starts a container only once what it depends on is healthy.
	waits := slices.ContainsFunc(l.mine, func(c box) bool {
		return c.State.Status == "running" && c.health() == "starting"
	})
	for _, c := range l.mine {
		age := time.Since(c.State.StartedAt)
		if c.State.StartedAt.IsZero() {
			age = youngFor
		}
		health := c.health()
		switch s := c.State.Status; {
		case (s == "created" || s == "exited" && c.State.ExitCode != 0) && l.sawStopped(c):
			// It was like this before the update.
		case s == "created" && c.State.ExitCode == 0 && (time.Since(c.Created) < youngFor || waits):
			young = append(young, c.Name)
		case s == "created":
			l.find(FindNotWorking, true, c.service(), "", "container %s was made and has never started. It waits for another container, or docker could not start it", c.Name)
		case s == "running" && c.RestartCount > 2 && age < youngFor:
			// Before the health check, which is "starting" again after each crash.
			l.find(FindNotWorking, true, c.service(), "", "docker has restarted container %s %d times, the last time less than five minutes ago, so it may be crashing again and again", c.Name, c.RestartCount)
		case s == "running" && health == "starting":
			young = append(young, c.Name)
		case s == "exited" && c.State.ExitCode == 0:
			l.stopped(c)
		case s == "exited":
			l.find(FindNotWorking, true, c.service(), "", "container %s has stopped, with exit status %d", c.Name, c.State.ExitCode)
		case s != "running":
			l.find(FindNotWorking, true, c.service(), "", "container %s is %s", c.Name, s)
		case health == "unhealthy":
			l.find(FindNotWorking, true, c.service(), "", "container %s fails its health check. That can be the app, or the check itself: whether it passed before is not in a backup", c.Name)
		case health != "healthy" && age < youngFor:
			young = append(young, c.Name)
		case c.RestartCount > 0:
			l.find(SinceRestart, false, c.service(), "", "docker had to start container %s again (%s), and it has run since", c.Name, times(c.RestartCount))
		}
	}
	if len(young) > 0 {
		l.find(SinceEarly, false, "", "Look again in five minutes", "started only now, or not through the health check yet: %s. A migration can still be running, or fail", strings.Join(young, ", "))
	}
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return strconv.Itoa(n) + " times"
}

// sawStopped is whether the backup saw this very container stopped while others of
// the project ran, and it was not started since.
func (l *lookback) sawStopped(c box) bool {
	return l.before != nil && c.State.StartedAt.Before(l.before.at) &&
		slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool { return !s.Stopped }) &&
		slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool { return s.Container == c.ID && s.Stopped })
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
	file             bool // a bind of one
}

func (m had) String() string {
	if m.file {
		return "file " + m.source
	}
	return map[string]string{"volume": "volume ", "bind": "folder "}[m.kind] + m.source
}

func (m had) same(o had) bool { return m.kind == o.kind && m.source == o.source }

func (m had) unnamed() bool { return m.kind == "volume" && unnamed(m.source) }

// shows is whether m is at its place because of o: o is that mount, or one of a
// folder around it that comes out at the same path.
func (o had) shows(m had) bool {
	if o.same(m) && o.at == m.at {
		return true
	}
	if o.kind != "bind" || m.kind != "bind" || !within(m.source, o.source) {
		return false
	}
	rel, err := filepath.Rel(o.source, m.source)
	return err == nil && path.Join(o.at, filepath.ToSlash(rel)) == m.at
}

// single is whether it is one file, such as a configuration, and no database.
func (m had) single() bool { return m.file && !docker.IsDatabaseFile(m.at) }

// part is whether it is a folder in o, which holds only some of what o has.
func (m had) part(o had) bool {
	return m.kind == "bind" && o.kind == "bind" && m.source != o.source && within(m.source, o.source)
}

// next is what to do when it may be lost. A prune does not touch a folder.
func (m had) next() string {
	if m.kind == "volume" {
		return noPrune
	}
	return openIt
}

func regular(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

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
		h := had{kind: m.Type, source: m.Name, at: path.Clean(m.Destination), readOnly: m.ReadOnly}
		if m.Type == "bind" || m.Type == "file" {
			h.kind, h.source = "bind", filepath.Clean(hostPath(m.Source))
			h.file = m.Type == "file" || regular(h.source)
		}
		if h.keeps() {
			out = append(out, h)
		}
	}
	return out
}

func hasNow(c box) (out []had) {
	for _, m := range c.Mounts {
		h := had{kind: m.Type, source: m.Name, at: path.Clean(m.Destination), readOnly: !m.RW}
		if m.Type == "bind" {
			h.source = filepath.Clean(hostPath(m.Source))
			h.file = regular(h.source)
		}
		if h.keeps() {
			out = append(out, h)
		}
	}
	return out
}

var (
	// caches keep nothing that is missed. Their images ask for a volume, and
	// Compose files, those of Immich and Nextcloud too, leave it without a name.
	caches = []string{"redis", "valkey", "keydb", "memcached", "dragonfly"}
	// databaseKeeps is where the images of databases have their data. They get
	// other folders too, for scripts and dumps.
	databaseKeeps = []string{"/var/lib/postgresql", "/var/lib/mysql", "/data/db", "/var/lib/clickhouse", "/usr/share/elasticsearch/data"}
)

// then is what a service had at the backup.
func (l *lookback) then(service string) (out []had) {
	for _, s := range l.before.services {
		if s.Name == service || service == "" {
			for _, m := range hadThen(s) {
				if !slices.Contains(out, m) {
					out = append(out, m)
				}
			}
		}
	}
	return out
}

// now is what it has.
func (l *lookback) now(service string) (out []had) {
	for _, c := range l.of(service) {
		for _, m := range hasNow(c) {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// isOne reports whether a service is one of these images, at the backup or now.
func (l *lookback) isOne(service string, is func(base string) bool) bool {
	return slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool { return s.Name == service && is(baseName(s.Image)) }) ||
		slices.ContainsFunc(l.of(service), func(c box) bool { return is(baseName(c.Config.Image)) })
}

func isCache(base string) bool { return slices.Contains(caches, base) }

func isDatabase(base string) bool { return databases[base] != "" }

// data compares what each service of the backup had with what it has now, by the
// name of the volume or the folder and by where it is in the container. An app
// reads a place, and not a name, so either of them being another is worth a look.
func (l *lookback) data(ctx context.Context) {
	var names []string
	for _, s := range l.before.services {
		if !slices.Contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	var homes []had // where something moved to
	for _, name := range names {
		then, now := l.then(name), l.now(name)
		told := map[string]bool{} // places something was said about
		for _, m := range then {
			here := among(now, func(o had) bool { return o.shows(m) })
			if len(here) == 0 {
				continue
			}
			if !m.readOnly && !slices.ContainsFunc(here, func(o had) bool { return !o.readOnly }) {
				told[m.at] = true
				l.find(SinceReadOnly, !m.single(), name, "", "%s could write to %s at the backup, and cannot now", name, m)
			}
			if said := oneLine(m.String()); !m.unnamed() && !slices.Contains(l.out.Mounted, said) {
				l.out.Mounted = append(l.out.Mounted, said)
			}
		}
		for _, m := range then {
			if told[m.at] || slices.ContainsFunc(now, func(o had) bool { return o.shows(m) }) {
				continue
			}
			// Another replica can have its own old volume at the same place. Then
			// this one is missed only if something else is there as well.
			at := among(now, func(o had) bool { return o.at == m.at && !slices.ContainsFunc(then, o.same) })
			if len(at) == 0 && slices.ContainsFunc(now, func(o had) bool { return o.at == m.at && slices.ContainsFunc(then, o.shows) }) {
				continue
			}
			told[m.at] = true
			homes = append(homes, l.missing(name, m, then, now, at)...)
		}
		if len(l.of(name)) > 0 {
			l.newPlaces(name, then, now, homes, told)
		}
	}
	all := l.then("")
	for _, c := range l.mine {
		name := c.service()
		if slices.Contains(names, name) {
			continue
		}
		names = append(names, name)
		for _, m := range l.now(name) {
			base := l.isOne(name, isDatabase)
			if m.readOnly || l.holdsNothing(name, m) || slices.ContainsFunc(all, func(o had) bool { return o.same(m) || o.near(m) && !base }) {
				continue
			}
			l.find(SinceNewPlace, (base || l.inPlaceOfOld(m)) && !m.single(), name, "", "%s is not in the backup, and has %s at %s. If it took the place of another service, it may have started without that one's data", name, m.said(), m.at)
		}
	}
	l.remade(ctx)
}

// inPlaceOfOld is whether a service that is gone had its data where one that is not
// in the backup now has m, and none of those has that data.
func (l *lookback) inPlaceOfOld(m had) bool {
	return slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool {
		return len(l.of(s.Name)) == 0 && !isCache(baseName(s.Image)) && slices.ContainsFunc(hadThen(s), func(old had) bool {
			return !old.readOnly && old.at == m.at && !slices.ContainsFunc(l.mine, func(c box) bool {
				return l.change(l.before.services, c.service()) == NotInBackup && slices.ContainsFunc(hasNow(c), old.same)
			})
		})
	})
}

// spare is the volume the image of PostgreSQL 18 asks for around the place where
// its data used to be. With the data still there, it is empty.
func (m had) spare(now []had) bool {
	return m.unnamed() && m.at == "/var/lib/postgresql" &&
		slices.ContainsFunc(now, func(o had) bool { return o.at == "/var/lib/postgresql/data" && !o.unnamed() })
}

// holdsNothing is whether nobody misses what is in a volume without a name.
func (l *lookback) holdsNothing(service string, m had) bool {
	return m.unnamed() && (docker.HoldsNothing(m.at) || l.isOne(service, isCache))
}

// newPlaces is about what a service can write to and did not have.
func (l *lookback) newPlaces(name string, then, now, homes []had, told map[string]bool) {
	for _, m := range now {
		if m.readOnly || told[m.at] || l.holdsNothing(name, m) || m.spare(now) || slices.Contains(homes, m) ||
			slices.ContainsFunc(then, func(o had) bool { return o.same(m) || o.shows(m) }) {
			continue
		}
		if !slices.ContainsFunc(then, func(o had) bool { return !o.readOnly && !o.single() }) {
			l.find(SinceNewPlace, !m.single() && !l.isOne(name, isCache), name, "", "%s had no volume or folder that it could write to at the backup, and has %s at %s now. What it kept before was in the old container, and is gone unless it was copied. If it was, or if there was nothing to keep, that is right", name, m.said(), m.at)
			continue
		}
		over := slices.ContainsFunc(then, func(o had) bool { return within(m.at, o.at) || within(o.at, m.at) })
		keeps := l.isOne(name, isDatabase) && slices.ContainsFunc(databaseKeeps, func(at string) bool { return within(m.at, at) })
		// The image asks for a volume itself, and nobody gave it one: with another
		// image than before, that is how one looks that has moved its data folder.
		asks := m.unnamed() && l.change(l.before.services, name) == ChangedImage
		if (over || keeps || asks) && !m.single() {
			l.find(SinceNewPlace, true, name, m.next(), "%s has %s at %s, which it did not at the backup, so it may have started without its old data. If you moved the data there yourself, that is right", name, m.said(), m.at)
			continue
		}
		l.find(SinceNewPlace, false, name, "", "%s can now also write to %s at %s, which it did not have at the backup", name, m.said(), m.at)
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

// missing is about a mount that is not where it was. at is what is there now, and
// the answer is where the old one is instead.
func (l *lookback) missing(service string, m had, then, now, at []had) (homes []had) {
	runs := len(l.of(service)) > 0
	if l.holdsNothing(service, m) || m.spare(now) {
		return nil
	}
	if len(at) > 0 && m.single() && at[0].single() {
		l.find(SinceReplaced, false, service, "", "%s has %s at %s, and had %s at the backup", service, at[0], m.at, m)
		return nil
	}
	if len(at) > 0 && !m.readOnly {
		what := fmt.Sprintf("%s has %s at %s, and had %s at the backup, so it may have started without its data", service, at[0].said(), m.at, m)
		if m.unnamed() && at[0].unnamed() {
			what = fmt.Sprintf("%s has another volume without a name at %s than at the backup, so it may have started without its data. The old one was %s", service, m.at, m.source)
		}
		l.find(SinceReplaced, true, service, m.next()+". If you changed it yourself, that is right", "%s", what)
		return nil
	}
	// A mount that was there all along does not explain where this one went.
	// Neither does a folder inside it, to a database: ./postgres/18 is empty, and
	// what was in ./postgres is not to be seen from there.
	moved := func(to string, before, after []had) []had {
		return among(after, func(o had) bool {
			if o.part(m) && (o.at == m.at || l.isOne(to, isDatabase) || docker.HoldsNothing(o.at)) {
				return false
			}
			return (o.same(m) || o.near(m)) && !slices.ContainsFunc(before, func(b had) bool { return b.same(o) && b.at == o.at })
		})
	}
	if homes = moved(service, then, now); len(homes) > 0 {
		l.find(SinceMoved, false, service, "", "%s has %s at %s, and had %s at %s at the backup. That is right if the new version wants it there", service, homes[0], homes[0].at, m, m.at)
		return homes
	}
	var others, readers []string
	var theirs had
	for _, c := range l.mine {
		other := c.service()
		if other == service || slices.Contains(others, other) || slices.Contains(readers, other) {
			continue
		}
		has := among(hasNow(c), m.same)
		if len(has) == 0 && !runs {
			has = moved(other, l.then(other), hasNow(c))
		}
		switch {
		case len(has) == 0:
		case !runs && !m.readOnly && !slices.ContainsFunc(has, func(o had) bool { return !o.readOnly }):
			readers = append(readers, other) // a backup of it, and not the app
		default:
			others, theirs = append(others, other), has[0]
		}
	}
	const right = "If the release notes told you to change that, it is right. If not, the app runs without it"
	still := among(now, func(o had) bool {
		return o.same(m) || o.kind == "bind" && m.kind == "bind" && within(m.source, o.source)
	})
	switch {
	case len(others) > 0 && !runs:
		l.find(SinceMoved, false, service, "", "service %s is gone. It had %s, and %s has %s", service, m, strings.Join(others, ", "), theirs)
	case !runs && l.isOne(service, isCache):
		l.find(SinceUnused, false, service, "", "service %s is gone, and nothing uses its %s any more", service, m)
	case m.single():
		l.find(SinceUnused, false, service, "", "%s does not have %s at %s any more", service, m, m.at)
	case len(readers) > 0:
		l.find(SinceUnused, true, service, m.next(), "service %s is gone, and only %s has its %s, which it can only read. %s", service, strings.Join(readers, ", "), m, right)
	case m.readOnly:
		l.find(SinceUnused, false, service, "", "%s does not have %s at %s any more, which it could only read", service, m, m.at)
	case len(still) > 0:
		l.find(SinceUnused, true, service, m.next(), "%s does not have %s at %s any more. It still sees it at %s, as before. %s", service, m, m.at, still[0].at, right)
	case len(others) > 0:
		l.find(SinceUnused, true, service, m.next(), "%s does not have %s any more, and only %s has. %s", service, m, strings.Join(others, ", "), right)
	default:
		l.find(SinceUnused, true, service, m.next(), "nothing in %s has %s any more, which %s had at %s. %s", l.out.Project, m, service, m.at, right)
	}
	return nil
}

const createdSays = 23 // the first version of docker whose date is that of the volume and not of what is in it

// remade looks for a volume that has the name it had and is another one, as
// after docker compose down -v.
func (l *lookback) remade(ctx context.Context) {
	args := []string{"volume", "inspect"}
	for _, m := range l.then("") {
		if m.kind == "volume" && volumeName.MatchString(m.source) && !slices.Contains(args[2:], m.source) &&
			slices.ContainsFunc(l.mine, func(c box) bool { return slices.ContainsFunc(hasNow(c), m.same) }) {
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
	// All of them are mounted, so docker knows them. If one goes meanwhile, it
	// answers for the rest, and fails.
	out, _ := runDocker(ctx, quick, nil, nil, args...)
	var volumes []struct {
		Name, Driver, CreatedAt string
		Options                 map[string]string
	}
	if json.Unmarshal([]byte(out), &volumes) != nil || len(volumes) < len(args)-2 {
		l.find(FindNotLooked, false, "", "", "docker did not say of every volume when it was made, so one that was deleted and made anew may be missed")
	}
	for _, v := range volumes {
		at, err := time.Parse(time.RFC3339, v.CreatedAt)
		if err != nil || v.Driver != "local" || !at.After(l.before.at) {
			continue
		}
		if device := v.Options["device"]; device != "" {
			l.find(SinceRemade, true, "", openIt, "volume %s was made after the backup, and is %s. If it was not that before, it began without the old data", v.Name, device)
			continue
		}
		l.find(SinceRemade, true, "", openIt, "volume %s was made on %s, after the backup, so it began empty. If you restored it or moved it here since, that is right", v.Name, at.Local().Format("2006-01-02 15:04"))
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
			const move = "Copy it out first, while this container is there, and only then give it a named volume or a folder: https://docs.homebutler.dev/apps/docker#data-outside-a-volume"
			image := baseName(c.Config.Image)
			switch {
			case d.Where == docker.InContainer && l.before != nil && l.change(l.before.services, c.service()) != NotInBackup &&
				!slices.ContainsFunc(l.before.services, func(s backup.ServiceInfo) bool { return s.Container == c.ID }):
				l.find(FindDataLeft, true, c.service(), move, "%s keeps %s in the container itself. If the old container had data there too, it went with that one. This goes with the next update", c.service(), d.Path)
			case d.Where == docker.InContainer:
				l.find(FindDataLeft, true, c.service(), move, "%s keeps %s in the container itself. It is there now, and is deleted with the container, as the next update does", c.service(), d.Path)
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
		if s := oneLine(fmt.Sprintf(format, args...)); !slices.Contains(l.out.ArchiveLacks, s) {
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
