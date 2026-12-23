package update

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/registry"
	"github.com/Higangssh/homebutler/internal/util"
)

// Pulling a new image over an app that was not installed by homebutler is one
// command, and whether there is a way back from it is only noticed afterwards.
// LookAhead says it before: which images would change, what the old ones are
// called when their tag has moved on, where the data is that has to be copied
// first, and what a copy of that data would miss.
//
// It runs no docker command that changes anything, and pulls nothing.

// WayBack is whether an update of the app could be taken back.
type WayBack string

const (
	// WithBackup is that nothing was found that a backup taken before the update
	// would miss. It is not a promise: see docker.DataAtRisk for what is not found.
	WithBackup WayBack = "with_backup"
	// Gaps is that something would be missing, or that the app is not in a state
	// to go back to. The findings that say so are marked.
	Gaps WayBack = "gaps"
	// NotKnown is that docker did not say enough to tell.
	NotKnown WayBack = "unknown"
)

// WaysBack is the whole vocabulary.
func WaysBack() []WayBack { return []WayBack{WithBackup, Gaps, NotKnown} }

// NewImage is what the registry has for a service.
type NewImage string

const (
	// AnotherImage is that the tag names an image the container does not run.
	AnotherImage NewImage = "another"
	SameImage    NewImage = "same"
	// PinnedImage is a reference by digest, which never names another one.
	PinnedImage NewImage = "pinned"
	// LocalImage was built here or loaded from a file.
	LocalImage NewImage = "local"
	// ImageNotKnown is that nobody was asked, or that there was no answer.
	ImageNotKnown NewImage = "unknown"
)

// NewImages is the whole vocabulary.
func NewImages() []NewImage {
	return []NewImage{AnotherImage, SameImage, PinnedImage, LocalImage, ImageNotKnown}
}

// The kinds of finding.
const (
	FindDataLeft     = "data_left"          // a new container starts without it
	FindDataShared   = "data_shared"        // a container of something else has it too
	FindNoOldImage   = "no_old_image"       // nothing names the old image once the tag moves
	FindNotWorking   = "not_working"        // it does not run as it should now
	FindFileChanged  = "file_changed"       // the update would bring in edits too
	FindFileNotRead  = "file_not_read"      // so edits, if any, were not seen
	FindMajorVersion = "major_version"      // the tag can bring a database's next major version
	FindNoHealth     = "no_health"          // nothing tells whether the new version works
	FindDatabaseElse = "database_elsewhere" // it may use a database this project does not have
	FindNotLooked    = "not_looked"         // docker did not answer about something
	FindOtherMount   = "data_not_saved"     // homebutler backup does not copy it
)

// FindKinds is the whole vocabulary.
func FindKinds() []string {
	return []string{FindDataLeft, FindDataShared, FindNoOldImage, FindNotWorking, FindFileChanged, FindFileNotRead,
		FindMajorVersion, FindNoHealth, FindDatabaseElse, FindNotLooked, FindOtherMount}
}

// Outlook is what LookAhead says about one Compose project.
type Outlook struct {
	Project string `json:"project"`
	// Folder and Files are what docker says the project was started from. With a
	// tool such as Portainer they are paths inside that tool's own container.
	Folder string   `json:"folder,omitempty"`
	Files  []string `json:"files"`
	// Compose is how docker compose has to be called for this project. It is left
	// out when plain docker compose in Folder does.
	Compose string `json:"compose,omitempty"`
	// Installed is that homebutler install put it here, so that homebutler update
	// does all of it, the way back included.
	Installed bool             `json:"installed"`
	WayBack   WayBack          `json:"way_back"`
	Services  []OutlookService `json:"services"`
	Data      []OutlookData    `json:"data"`
	Findings  []OutlookFinding `json:"findings"`
}

// OutlookService is one container of the project.
type OutlookService struct {
	Name      string   `json:"name"`
	Container string   `json:"container"`
	Image     string   `json:"image"`
	NewImage  NewImage `json:"new_image"`
	// Why says why NewImage is unknown.
	Why string `json:"why,omitempty"`
	// OldImage names the image it runs now, by digest, for the way back. It is
	// left out when docker has no such name for it.
	OldImage string `json:"old_image,omitempty"`
}

// OutlookData is a volume or a folder that the app writes to.
type OutlookData struct {
	Type     string   `json:"type"`   // "volume" or "bind"
	Source   string   `json:"source"` // the volume's name, or the path on the host
	Services []string `json:"services"`
}

// OutlookFinding is one thing to know before the update.
type OutlookFinding struct {
	Kind string `json:"kind"`
	// Gap is that it stands in the way of going back.
	Gap     bool   `json:"gap"`
	Service string `json:"service,omitempty"`
	Text    string `json:"text"`
	Next    string `json:"next,omitempty"`
}

// Outlooks is what update --check and the update_check tool answer, for one
// project and for all of them.
type Outlooks struct {
	Projects []Outlook `json:"projects"`
	// SinceBackup is there when that was asked for, and Projects is empty then:
	// what is in the way of the next update says nothing about the last one.
	SinceBackup *SinceBackup `json:"since_backup,omitempty"`
}

// ErrNoProject is that docker has no container of a project of that name.
var ErrNoProject = errors.New("no such Compose project")

// projectName is what Compose takes for the name of a project.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// CheckProject refuses what cannot be a project's name. On another server it is
// an argument of a command, where one that begins with - would be a flag.
func CheckProject(name string) error {
	if !projectName.MatchString(name) {
		return fmt.Errorf("%w: %q cannot be one. A name has lowercase letters, digits, - and _", ErrNoProject, printable(name))
	}
	return nil
}

// inspectOne is docker.Inspect, for tests.
var inspectOne = docker.Inspect

// box is a container as LookAhead reads it.
type box struct {
	container
	Created time.Time `json:"Created"`
	State   struct {
		Status    string    `json:"Status"`
		StartedAt time.Time `json:"StartedAt"`
		ExitCode  int       `json:"ExitCode"`
		Health    *struct {
			Status        string `json:"Status"`
			FailingStreak int    `json:"FailingStreak"`
		} `json:"Health"`
	} `json:"State"`
	NetworkSettings struct {
		Networks map[string]struct{} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// health is what docker says of the health check, and empty without one. Pausing a
// container makes docker call it unhealthy until the next check, with none that
// failed, and a backup pauses it. That is "starting" here: not known yet.
func (c box) health() string {
	switch h := c.State.Health; {
	case h == nil || h.Status == "none":
		return ""
	case h.Status == "unhealthy" && h.FailingStreak == 0:
		return "starting"
	default:
		return h.Status
	}
}

func (c box) project() string { return c.Config.Labels["com.docker.compose.project"] }

func (c box) label(name string) string { return c.Config.Labels["com.docker.compose."+name] }

// up is whether it can write to its data.
func (c box) up() bool {
	return c.State.Status == "running" || c.State.Status == "restarting" || c.State.Status == "paused"
}

// LookAhead looks at one project, or at every one when name is empty. The
// registries are asked only for one that is named: a machine can have fifty
// apps, and Docker Hub counts what an address without a login asks for.
func LookAhead(ctx context.Context, name string) ([]Outlook, error) {
	if name != "" {
		if err := CheckProject(name); err != nil {
			return nil, err
		}
	}
	all, err := boxes(ctx)
	if err != nil {
		return nil, err
	}
	of := map[string][]box{}
	for _, c := range all {
		if p := c.project(); p != "" && (name == "" || p == name) && !strings.EqualFold(c.label("oneoff"), "true") {
			of[p] = append(of[p], c)
		}
	}
	if name != "" && len(of) == 0 {
		return nil, fmt.Errorf("%w: docker has no container of a Compose project called %q", ErrNoProject, printable(name))
	}
	names := make([]string, 0, len(of))
	for p := range of {
		names = append(names, p)
	}
	slices.Sort(names)

	composeVersion := ""
	if out, err := runDocker(ctx, quick, nil, nil, "compose", "version", "--short"); err == nil {
		composeVersion = strings.TrimPrefix(strings.TrimSpace(out), "v")
	}
	out := make([]Outlook, len(names))
	turn := make(chan struct{}, 4)
	var wait sync.WaitGroup
	for i, p := range names {
		wait.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			l := &lookahead{mine: of[p], all: all, composeVersion: composeVersion}
			out[i] = l.look(ctx, p, name != "")
		})
	}
	wait.Wait()
	return out, ctx.Err()
}

// boxes is every container there is.
func boxes(ctx context.Context) ([]box, error) {
	ids, err := runDocker(ctx, quick, nil, nil, "ps", "-a", "-q", "--no-trunc")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ids) == "" {
		return nil, nil
	}
	out, err := runDocker(ctx, quick, nil, nil, append([]string{"inspect", "--type", "container"}, strings.Fields(ids)...)...)
	// One that went since the list was made is an error, and the rest is printed.
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such") {
		return nil, err
	}
	var all []box
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		return nil, fmt.Errorf("read docker inspect: %w", err)
	}
	for i := range all {
		all[i].Name = strings.TrimPrefix(all[i].Name, "/")
	}
	slices.SortFunc(all, func(a, b box) int {
		return cmp.Or(strings.Compare(a.service(), b.service()), strings.Compare(a.Name, b.Name))
	})
	return all, nil
}

type lookahead struct {
	mine, all      []box
	composeVersion string
	out            Outlook
}

func (l *lookahead) find(kind string, gap bool, service, next, text string, args ...any) {
	l.out.Findings = append(l.out.Findings, OutlookFinding{Kind: kind, Gap: gap, Service: service, Text: fmt.Sprintf(text, args...), Next: next})
}

// once is find, for what is the same for every container of a service.
func (l *lookahead) once(kind string, gap bool, service, next, text string, args ...any) {
	if !slices.ContainsFunc(l.out.Findings, func(f OutlookFinding) bool { return f.Kind == kind && f.Service == service }) {
		l.find(kind, gap, service, next, text, args...)
	}
}

func (l *lookahead) look(ctx context.Context, project string, ask bool) Outlook {
	first := l.mine[0]
	l.out = Outlook{Project: project, Folder: first.label("project.working_dir"), Files: first.files(),
		Services: []OutlookService{}, Data: []OutlookData{}, Findings: []OutlookFinding{}}
	l.out.Installed = installedHere(project, l.out.Files)

	l.images(ctx, ask)
	l.state()
	l.data()
	l.left()
	l.elsewhere()
	l.file(ctx)

	l.out.WayBack = WithBackup
	for _, f := range l.out.Findings {
		if f.Gap {
			l.out.WayBack = Gaps
			break
		}
		if f.Kind == FindNotLooked {
			l.out.WayBack = NotKnown
		}
	}
	return l.out
}

func installedHere(project string, files []string) bool {
	return install.ValidateAppName(project) == nil && install.Installed(project) &&
		slices.Contains(files, filepath.Join(install.GetInstalledPath(project), "docker-compose.yml"))
}

// files are the Compose files the project was started from, as docker says it.
func (c box) files() []string {
	out := []string{}
	for f := range strings.SplitSeq(c.label("project.config_files"), ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// images says what each container runs, what that is called for the way back,
// and what the registry has now.
func (l *lookahead) images(ctx context.Context, ask bool) {
	ids := []string{}
	for _, c := range l.mine {
		if !slices.Contains(ids, c.Image) {
			ids = append(ids, c.Image)
		}
	}
	origins, originErr := imageOrigins(ids)
	store, _ := imageStore()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	answers := map[string]registry.Result{}
	for _, c := range l.mine {
		s := OutlookService{Name: c.service(), Container: c.Name, Image: c.Config.Image, NewImage: ImageNotKnown}
		kept := keepName(l.out.Project, s.Name)
		keep := "docker tag " + util.ShellQuote(c.Image) + " " + util.ShellQuote(kept)
		ref, err := registry.ParseReference(c.Config.Image)
		origin, known := origins[c.Image]
		named := err == nil && !registry.LooksLikeImageID(c.Config.Image)
		from, digests := cameFrom(origin, ref, c.Image, store)
		if slices.Contains(origin.RepoTags, kept) {
			s.OldImage = kept // as an earlier look said to call it
		} else if named && ref.Pinned() {
			s.OldImage = c.Config.Image // it says which image, wherever that came from
		} else if named && from == fromItsRegistry {
			s.OldImage = nameOf(c.Config.Image) + "@" + digests[0]
		}
		switch {
		case originErr != nil || !known:
			s.Why = "docker did not say where its image came from"
			l.once(FindNotLooked, false, s.Name, "", "docker did not say where the image of %s came from, so there may be no name to go back to it by", s.Name)
		case named && ref.Pinned():
			s.NewImage = PinnedImage
		case !named || from == fromHere:
			s.NewImage = LocalImage
			if s.OldImage == "" {
				l.once(FindNoOldImage, true, s.Name, keep, "%s runs an image that %s did not get from a registry under that name. Once another image takes the name, nothing says which one it was", s.Name, c.Config.Image)
			}
		case from == fromSomewhere:
			s.Why = "docker does not say whether its image was pulled or built here"
			if s.OldImage == "" {
				l.once(FindNotLooked, false, s.Name, keep, "this docker does not say whether the image of %s was pulled or built here. If it was built, a registry does not have it. The command gives it a name to go back to either way", s.Name)
			}
		case !ask:
			s.Why = "the registry was not asked"
		default:
			answer, asked := answers[ref.String()]
			if !asked {
				answer = resolve(ctx, ref)
				answers[ref.String()] = answer
			}
			switch {
			case answer.Outcome != registry.OutcomeDigest:
				s.Why = fmt.Sprintf("%s could not be asked: %s", ref.Registry, cmp.Or(answer.Reason, string(answer.Outcome)))
			case slices.Contains(digests, answer.Digest):
				s.NewImage = SameImage
			default:
				s.NewImage = AnotherImage
			}
		}
		if what := databaseWithoutMajor(c.Config.Image); what != "" {
			l.once(FindMajorVersion, false, s.Name, "Name the major version it runs now in the tag",
				"%s can bring the next major version of %s, which may not open the data of this one", c.Config.Image, what)
		}
		l.out.Services = append(l.out.Services, s)
	}
}

// origin of an image, as far as docker says it.
const (
	fromHere = iota // built, loaded, or pulled under another name
	fromItsRegistry
	fromSomewhere // docker does not tell a pull from a build
)

// cameFrom says whether the registry in ref is where an image came from, and
// what it is called there. The rules are those of fromRegistry: the containerd
// store gives an image that was built here a digest under its own name as well,
// so only docker's own word for a pull counts there.
func cameFrom(origin docker.ImageOrigin, ref registry.Ref, id, store string) (int, []string) {
	var digests []string
	for _, entry := range origin.RepoDigests {
		if name, digest, ok := registry.RepoDigest(entry); ok && name == ref.Name() {
			digests = append(digests, digest)
		}
	}
	if !origin.Known {
		switch {
		case len(digests) == 0:
			return fromHere, nil
		case store == docker.StoreClassic:
			return fromItsRegistry, digests
		}
		return fromSomewhere, nil
	}
	host, _, _ := strings.Cut(ref.Registry, ":")
	for _, from := range origin.PulledFrom {
		r, err := registry.ParseReference(from)
		if at, _, _ := strings.Cut(r.Registry, ":"); err != nil || at != host || r.Repository != ref.Repository {
			continue
		}
		if len(digests) == 0 {
			// The tag was pulled again by hand, and this store then forgets what
			// the old image was called. Its ID there is the digest it came by.
			digests = []string{id}
		}
		return fromItsRegistry, digests
	}
	return fromHere, nil
}

// nameOf is an image reference without its tag and digest.
func nameOf(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndexByte(image, ':'); i > strings.LastIndexByte(image, '/') {
		image = image[:i]
	}
	return image
}

var notImageName = regexp.MustCompile(`[^a-z0-9]+`)

// keepName is what an image that no registry has is to be called, so that it is
// found again. A project's name is in it: two can each have a service called web.
func keepName(project, service string) string {
	part := func(s string) string {
		return cmp.Or(strings.Trim(notImageName.ReplaceAllString(strings.ToLower(s), "-"), "-"), "app")
	}
	return "before-update/" + part(project) + "/" + part(service) + ":kept"
}

var (
	databases = map[string]string{"postgres": "PostgreSQL", "postgis": "PostgreSQL", "pgvector": "PostgreSQL", "timescaledb": "PostgreSQL",
		"mysql": "MySQL", "mariadb": "MariaDB", "mongo": "MongoDB", "elasticsearch": "Elasticsearch", "clickhouse-server": "ClickHouse"}
	anyDigit = regexp.MustCompile(`[0-9]`)
	// baseSystem is a version in a tag that is not the database's.
	baseSystem = regexp.MustCompile(`(alpine|ubi|oraclelinux|debian|ubuntu)[0-9.]*`)
)

// databaseWithoutMajor names the database when the tag says no version of it, as
// latest, alpine and lts do not.
func databaseWithoutMajor(image string) string {
	if strings.Contains(image, "@") {
		return ""
	}
	name := nameOf(image)
	tag := strings.TrimPrefix(image[len(name):], ":")
	if anyDigit.MatchString(baseSystem.ReplaceAllString(tag, "")) {
		return ""
	}
	return databases[baseName(image)]
}

// state says what does not run as it should, which is no state to go back to,
// and what would not show whether the new version works.
func (l *lookahead) state() {
	checked := false
	for _, c := range l.mine {
		checked = checked || c.State.Health != nil
		switch s := c.State.Status; {
		case s == "exited" && c.State.ExitCode == 0:
			// A job that is done, such as one that sets up the database, or an app
			// that was stopped on purpose.
		case !c.up() || s == "restarting":
			why := s
			if s == "exited" {
				why = fmt.Sprintf("exited with status %d", c.State.ExitCode)
			}
			l.find(FindNotWorking, true, c.service(), "", "container %s is %s. After an update nobody could tell what the update broke", c.Name, why)
		case s == "paused":
			l.find(FindNotWorking, true, c.service(), "", "container %s is paused", c.Name)
		case c.health() == "starting":
			l.find(FindNotLooked, false, c.service(), "Look again in a minute", "container %s was started or paused a moment ago, as a backup does, and has not passed its health check since", c.Name)
		case c.RestartCount > 0 && !c.State.StartedAt.IsZero() && time.Since(c.State.StartedAt) < 2*time.Minute:
			l.find(FindNotWorking, true, c.service(), "", "docker has restarted container %s, the last time less than two minutes ago, so it may be crashing again and again", c.Name)
		case c.health() == "unhealthy":
			l.find(FindNotWorking, true, c.service(), "", "container %s fails its health check now. After an update nobody could tell what the update broke", c.Name)
		}
	}
	if !slices.ContainsFunc(l.mine, box.up) {
		l.find(FindNotWorking, true, "", "", "nothing of it runs, so it was not seen to work")
	}
	if !checked {
		l.find(FindNoHealth, false, "", "Open the app after the update and see for yourself",
			"none of its containers has a health check, so docker will call the new version running whether it works or not")
	}
}

// data lists what the app writes to, and what else does.
func (l *lookahead) data() {
	type key struct{ kind, source string }
	at := map[key]int{}
	for _, c := range l.mine {
		for _, m := range c.Mounts {
			if !m.RW || m.Type == "tmpfs" {
				continue
			}
			k := key{m.Type, cmp.Or(m.Name, m.Source)}
			switch m.Type {
			case "volume":
				if unnamed(m.Name) {
					continue // left says it
				}
			case "bind":
				k.source = hostPath(m.Source)
				info, err := os.Stat(k.source)
				if err == nil && !info.IsDir() && !info.Mode().IsRegular() || err != nil && strings.HasSuffix(k.source, ".sock") {
					continue // a device, or the Docker socket, which can be in a VM
				}
				if backup.SystemFile(k.source) {
					continue // the host's own, such as /etc/localtime
				}
				if within("/var/lib/docker", k.source) || k.source == "/var/lib/docker/volumes" {
					l.once(FindOtherMount, true, c.service(), "Leave it out of the backup with --exclude "+util.ShellQuote(k.source)+", and see what the app writes there",
						"%s can write to %s, which holds far more than its data. A backup of that is no way back", c.service(), k.source)
					continue
				}
			default:
				l.find(FindOtherMount, true, c.service(), "", "%s keeps %s in a mount of type %q, which homebutler backup does not copy", c.service(), m.Destination, m.Type)
				continue
			}
			i, have := at[k]
			if !have {
				i = len(l.out.Data)
				at[k] = i
				l.out.Data = append(l.out.Data, OutlookData{Type: k.kind, Source: k.source})
			}
			if d := &l.out.Data[i]; !slices.Contains(d.Services, c.service()) {
				d.Services = append(d.Services, c.service())
			}
		}
	}
	for _, d := range l.out.Data {
		var others []string
		for _, c := range l.all {
			if c.up() && !slices.ContainsFunc(l.mine, func(own box) bool { return own.ID == c.ID }) && slices.ContainsFunc(c.Mounts, func(m mount) bool {
				if !m.RW || m.Type != d.Type {
					return false
				}
				if d.Type == "volume" {
					return m.Name == d.Source
				}
				return within(hostPath(m.Source), d.Source) || within(d.Source, hostPath(m.Source))
			}) {
				others = append(others, c.Name)
			}
		}
		if len(others) > 0 {
			l.find(FindDataShared, false, "", "", "%s writes to %s too. Putting a copy of that back takes back what it wrote as well", strings.Join(others, ", "), d.Source)
		}
	}
}

// elsewhere names databases of other projects that this one can reach. A new
// version can change what it keeps in one of them, and a backup of this project
// does not hold that. Whether it uses them, docker does not know.
func (l *lookahead) elsewhere() {
	if found := databasesInReach(l.mine, l.all, l.out.Project); len(found) > 0 {
		l.find(FindDatabaseElse, false, "", "If it uses one, back that one's project up as well", "it shares a network with %s, which may hold data of this app. A backup of this project does not have that", strings.Join(found, ", "))
	}
}

// databasesInReach is every database of something else that shares a network with
// one of mine.
func databasesInReach(mine, all []box, project string) []string {
	var found []string
	for _, c := range all {
		if !c.up() || c.project() == project || databases[baseName(c.Config.Image)] == "" {
			continue
		}
		for network := range c.NetworkSettings.Networks {
			if network != "bridge" && network != "host" && network != "none" && !slices.Contains(found, c.Name) &&
				slices.ContainsFunc(mine, func(own box) bool { _, on := own.NetworkSettings.Networks[network]; return on }) {
				found = append(found, c.Name)
			}
		}
	}
	return found
}

// baseName is postgres for docker.io/library/postgres:17.
func baseName(image string) string {
	name := nameOf(image)
	return name[strings.LastIndexByte(name, '/')+1:]
}

func unnamed(volume string) bool {
	return len(volume) == 64 && strings.Trim(volume, "0123456789abcdef") == ""
}

// within reports whether path is folder or in it.
func within(path, folder string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// left says what a new container would start without.
func (l *lookahead) left() {
	for _, c := range l.mine {
		seen, err := inspectOne(c.Name)
		if err != nil {
			l.find(FindNotLooked, false, c.service(), "", "docker did not answer about container %s, so data it keeps outside a volume was not looked for", c.Name)
			continue
		}
		if seen.DataAtRiskError != "" {
			l.find(FindNotLooked, false, c.service(), "", "container %s was not looked into for data outside a volume: %s", c.Name, printable(seen.DataAtRiskError))
		}
		for _, d := range seen.DataAtRisk {
			where := "in the container itself, which the update deletes"
			if d.Where == docker.InUnnamedVolume {
				where = "in a volume without a name, which a new container may not get"
			}
			l.find(FindDataLeft, true, c.service(), "Move it into a named volume or a folder first: https://docs.homebutler.dev/apps/docker#data-outside-a-volume",
				"%s keeps %s %s", c.service(), printable(d.Path), where)
		}
	}
}

// file compares what the project's files say with what the containers were
// started with. An edit nobody applied yet would come in with the new image.
func (l *lookahead) file(ctx context.Context) {
	first := l.mine[0]
	args := []string{"compose", "-p", first.project()}
	if l.out.Folder != "" {
		args = append(args, "--project-directory", l.out.Folder)
	}
	const unseen = "so edits that were not applied yet were not looked for"
	notRead := func(why string) {
		l.find(FindFileNotRead, false, "", "", "%s, %s. Update it with the tool it was started with", why, unseen)
	}
	if len(l.out.Files) == 0 {
		notRead("docker does not say which file it was started from")
		return
	}
	for _, f := range l.out.Files {
		if info, err := os.Stat(f); err != nil || !info.Mode().IsRegular() {
			notRead(f + " cannot be read here")
			return
		}
		args = append(args, "-f", f)
	}
	envFiles := first.label("project.environment_file")
	for f := range strings.SplitSeq(envFiles, ",") {
		if f = strings.TrimSpace(f); f != "" {
			args = append(args, "--env-file", f)
		}
	}
	if envFiles != "" || !plain(l.out.Project, l.out.Folder, l.out.Files) {
		quoted := []string{"docker"}
		for _, a := range args {
			quoted = append(quoted, util.ShellQuote(a))
		}
		l.out.Compose = strings.Join(quoted, " ")
	}
	if slices.ContainsFunc(l.mine, func(c box) bool {
		return c.label("project.config_files") != first.label("project.config_files") || c.label("project.working_dir") != first.label("project.working_dir")
	}) {
		l.find(FindFileNotRead, false, "", "", "its containers were started from different files or folders, %s", unseen)
		return
	}
	out, err := runDocker(ctx, quick, nil, nil, append(args, "config", "--hash", "*")...)
	if err != nil {
		notRead("docker compose could not read " + strings.Join(l.out.Files, ", "))
		return
	}
	hashes := map[string]string{}
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) == 2 {
			hashes[f[0]] = f[1]
		}
	}
	// Another version of Compose may hash the same settings differently. The
	// images it names can still be compared.
	images, imagesErr := runDocker(ctx, quick, nil, nil, append(args, "config", "--images")...)
	var changed, unknown []string
	for _, c := range l.mine {
		name, now := c.service(), hashes[c.service()]
		same := c.label("version") == l.composeVersion
		switch {
		case slices.Contains(changed, name) || slices.Contains(unknown, name):
		case now == "":
			unknown = append(unknown, name)
		case same && c.label("config-hash") != now,
			!same && imagesErr == nil && !slices.Contains(strings.Fields(images), c.Config.Image):
			changed = append(changed, name)
		case !same:
			unknown = append(unknown, name)
		}
	}
	if len(changed) > 0 {
		l.find(FindFileChanged, true, "", "Apply it first, without pulling, and see that the app works",
			"its files now say something else for %s than the running containers were started with, or use a variable that is not set here. An update would bring that in as well", strings.Join(changed, ", "))
	}
	if len(unknown) > 0 {
		l.find(FindFileNotRead, false, "", "", "%s was started by another version of Docker Compose, or is not in the files any more, so an edit since then may not show", strings.Join(unknown, ", "))
	}
}

// plain is whether docker compose, run in the folder without a flag, is the
// command for the project.
func plain(project, folder string, files []string) bool {
	if project != strings.ToLower(filepath.Base(folder)) {
		return false
	}
	for i, f := range files {
		base := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(f), ".yml"), ".yaml")
		if filepath.Dir(f) != filepath.Clean(folder) || i > 1 ||
			i == 0 && base != "compose" && base != "docker-compose" || i == 1 && base != "compose.override" && base != "docker-compose.override" {
			return false
		}
	}
	if len(files) == 1 {
		// It would read this one too, which the project was started without.
		for _, name := range []string{"compose.override.yaml", "compose.override.yml", "docker-compose.override.yaml", "docker-compose.override.yml"} {
			if _, err := os.Lstat(filepath.Join(folder, name)); err == nil {
				return false
			}
		}
	}
	return true
}
