package update

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/registry"
)

// What a plan asks of the registry, of docker about images, and of the disk. Vars
// for tests.
var (
	imageOrigins = docker.ImageOrigins
	imageStore   = docker.ImageStore
	resolve      = (&registry.Client{UserAgent: "homebutler"}).Resolve
	freeSpace    = diskFree
)

// open finds the app and takes its lock. Its error is a reason to refuse.
func (e *engine) open() error {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return advise(fmt.Errorf("an update that can be undone has not been tried on %s, so homebutler does not do one there", runtime.GOOS),
			"Update it with docker compose pull and docker compose up -d in its folder, after a backup")
	}
	if err := install.ValidateAppName(e.app); err != nil {
		return advise(err, "homebutler install list names the apps there are")
	}
	if !install.Installed(e.app) {
		return advise(fmt.Errorf("%s is not an app homebutler installed on this machine", e.app),
			"Update it the way it was installed. homebutler updates only what homebutler install put here")
	}
	e.composeFile = filepath.Join(install.GetInstalledPath(e.app), "docker-compose.yml")
	app, known := install.Registry[e.app]
	health, checked := backup.HealthChecks[e.app]
	if !known || !checked {
		return advise(fmt.Errorf("homebutler has no health check for %s, so it could not tell whether an update worked", e.app), "%s", e.byHand())
	}
	e.catalogue, e.health = app, health
	dir, err := filepath.EvalSymlinks(install.GetInstalledPath(e.app))
	if err != nil {
		return err
	}
	e.dir = dir
	if e.opts.DryRun {
		// It only looks, so it writes no lock file and keeps nobody waiting.
		e.lock = &install.AppLock{}
		err = install.AppBusy(e.app)
	} else {
		e.lock, err = install.LockApp(e.app, "an update")
	}
	if err != nil {
		return advise(err, "Run %s once that has ended", e.again())
	}
	if !e.opts.DryRun && e.lock.File() == nil {
		return advise(fmt.Errorf("homebutler could not lock %s, and without that another job could change its data during the update", e.app),
			"See that this user can write to %s, and that its disk can lock files", install.BaseDir())
	}
	return nil
}

// plan reads what there is to update and how, and changes nothing. Its error is
// a reason to refuse.
func (e *engine) plan(ctx context.Context) error {
	out, err := e.compose(ctx, quick, "config", "--format", "json")
	var p project
	if err == nil {
		err = json.Unmarshal([]byte(out), &p)
	}
	if err != nil {
		return advise(fmt.Errorf("its docker-compose.yml cannot be read: %w", err), "See what is wrong with %s, then run %s", e.composeCommand("config"), e.again())
	}
	if e.found, err = e.containers(ctx); err != nil {
		return advise(fmt.Errorf("its containers cannot be listed: %w", err), "See that docker ps works for this user, then run %s", e.again())
	}

	names := make([]string, 0, len(p.Services))
	for name := range p.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	var mounts []mount
	for _, name := range names {
		s := p.Services[name]
		of := slices.DeleteFunc(slices.Clone(e.found), func(c container) bool { return c.service() != name })
		switch {
		case s.Build != nil && string(s.Build) != "null":
			return advise(fmt.Errorf("service %s is built on this machine, so there is no image to pull", name),
				"Make a backup, build the new version, and start it with %s", e.composeCommand("up -d --build"))
		case s.Image == "":
			return advise(fmt.Errorf("service %s names no image", name), "See what is wrong with %s, then run %s", e.composeCommand("config"), e.again())
		case len(of) == 0:
			return advise(fmt.Errorf("service %s has no container", name), "Start it with %s, then run %s", e.composeCommand("up -d"), e.again())
		case len(of) > 1:
			return advise(fmt.Errorf("service %s has %d containers, and homebutler updates one", name, len(of)), "%s", e.byHand())
		case !of[0].running():
			return advise(fmt.Errorf("container %s is %s, and %s", of[0].Name, of[0].State.Status, fromWorking), "%s", e.getItWorking(of[0].Name))
		case of[0].Config.Image != s.Image:
			return e.applyFirst(fmt.Errorf("container %s was started from %s and docker-compose.yml now says %s", of[0].Name, of[0].Config.Image, s.Image))
		}
		c := of[0]
		if err := e.fromRegistry(s.Image, c.Image); err != nil {
			return err
		}
		e.rec.Services = append(e.rec.Services, service{
			Name: name, Image: s.Image, Container: c.Name, Run: c.State.StartedAt,
			OldImage: c.Image, OldDigest: e.oldDigest(c.Image, s.Image), OldVersion: e.version(ctx, c.Image),
		})
		// What the container has, and what the file gives the next one.
		mounts = append(mounts, c.Mounts...)
		for _, v := range s.Volumes {
			mounts = append(mounts, mount{Type: v.Type, Name: v.Source, Source: v.Source, Destination: v.Target, RW: !v.ReadOnly})
		}
	}
	if len(names) == 0 {
		return advise(errors.New("its docker-compose.yml has no service"), "See what is wrong with %s, then run %s", e.composeCommand("config"), e.again())
	}
	if err := e.sameConfig(ctx); err != nil {
		return err
	}
	if e.rec.Units, err = e.unitsOf(mounts); err != nil {
		return err
	}
	if err := e.unshared(ctx, time.Time{}); err != nil {
		return err
	}
	if e.size, err = e.files(ctx, opMeasure, "", e.rec.Units); err != nil {
		return advise(fmt.Errorf("its data cannot be copied: %w", err), "Change that and run %s, or do without homebutler. %s", e.again(), e.byHand())
	}
	if err := e.room(e.rec.SnapshotBytes); err != nil {
		return err
	}
	if err := e.check(ctx, nowLimit, 0, nil); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return advise(fmt.Errorf("it does not work as it is now: %w, and %s", err, fromWorking), "%s", nextOf(err, e.getItWorking(e.rec.Services[0].Container)))
	}
	return nil
}

const fromWorking = "an update starts from an app that works, or a rollback would lead nowhere"

// applyFirst is for a compose file that says something the containers do not run
// with. A rollback would start what never ran.
func (e *engine) applyFirst(err error) error {
	return advise(err, "Apply it with %s, see that the app works, then run %s", e.composeCommand("up -d"), e.again())
}

// fromRegistry refuses an image there is nothing newer to pull for.
func (e *engine) fromRegistry(image, id string) error {
	ref, err := registry.ParseReference(image)
	if err != nil || registry.LooksLikeImageID(image) {
		return advise(fmt.Errorf("%s is not the name of an image in a registry", image), "Name one in %s, then run %s", e.composeFile, e.composeCommand("up -d"))
	}
	if ref.Pinned() {
		return advise(fmt.Errorf("%s is pinned by digest, so it never names another version", image),
			"To move to one, make a backup, change the digest in %s, then run %s", e.composeFile, e.composeCommand("up -d"))
	}
	here := advise(fmt.Errorf("%s was built on this machine or loaded from a file, so what a registry has under that name may be something else", image),
		"If the registry has the same app, make a backup, then run %s and %s once. From then on homebutler can update it", e.composeCommand("pull"), e.composeCommand("up -d"))
	origins, err := imageOrigins([]string{id})
	if err != nil {
		return err
	}
	origin := origins[id]
	if origin.Known {
		// Docker leaves the registry's port out of where it pulled from.
		host, _, _ := strings.Cut(ref.Registry, ":")
		for _, from := range origin.PulledFrom {
			r, err := registry.ParseReference(from)
			if from, _, _ := strings.Cut(r.Registry, ":"); err == nil && from == host && r.Repository == ref.Repository {
				return nil
			}
		}
		return here
	}
	// Docker before 29.2 does not say. Its containerd store gives an image that
	// was built here a digest too, so only a name out of the catalogue is
	// certain to be a registry's then.
	if e.digest(id, image) == "" {
		return here
	}
	if store, _ := imageStore(); store == docker.StoreClassic {
		return nil
	}
	for _, line := range strings.Split(e.catalogue.ComposeFile, "\n") {
		if own, ok := strings.CutPrefix(strings.TrimSpace(line), "image:"); ok {
			if r, err := registry.ParseReference(own); err == nil && r.Name() == ref.Name() {
				return nil
			}
		}
	}
	return here
}

// digest is what a registry knows an image under, or "".
func (e *engine) digest(id, image string) string {
	ref, err := registry.ParseReference(image)
	if err != nil {
		return ""
	}
	origins, _ := imageOrigins([]string{id})
	for _, entry := range origins[id].RepoDigests {
		if name, digest, ok := registry.RepoDigest(entry); ok && name == ref.Name() {
			return digest
		}
	}
	return ""
}

// oldDigest is digest for the image the app runs. After a pull by hand its name is
// on another image, and the containerd store then forgets where it came from. Its
// ID there is the digest it was pulled by.
func (e *engine) oldDigest(id, image string) string {
	if digest := e.digest(id, image); digest != "" {
		return digest
	}
	if store, _ := imageStore(); store == docker.StoreContainerd {
		return id
	}
	return ""
}

// sameConfig refuses a compose file that was edited since the containers were
// made. The update would apply the edit along with the new image, and a rollback
// would start the old image with settings it never ran with.
//
// Compose leaves its hash of the settings on the container. Another version of
// Compose may hash the same settings to something else, so its hash proves
// nothing.
func (e *engine) sameConfig(ctx context.Context) error {
	version, err := e.docker(ctx, quick, "compose", "version", "--short")
	if err != nil {
		return err
	}
	out, err := e.compose(ctx, quick, "config", "--hash", "*")
	if err != nil {
		return err
	}
	hashes := map[string]string{}
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) == 2 {
			hashes[f[0]] = f[1]
		}
	}
	for _, c := range e.found {
		by, hash := c.Config.Labels["com.docker.compose.version"], c.Config.Labels["com.docker.compose.config-hash"]
		if by == strings.TrimPrefix(version, "v") && hashes[c.service()] != "" && hash != hashes[c.service()] {
			return e.applyFirst(fmt.Errorf("docker-compose.yml was changed since container %s was started from it", c.Name))
		}
	}
	return nil
}

// unitsOf are the names at the top of the app's folder that hold what the app
// writes. Anything it writes elsewhere would be in neither the snapshot nor a
// rollback.
func (e *engine) unitsOf(mounts []mount) ([]string, error) {
	units := []string{}
	for _, m := range mounts {
		if !m.RW || m.Type == "tmpfs" {
			continue
		}
		if m.Type != "bind" {
			return nil, advise(fmt.Errorf("it keeps %s in the Docker volume %s, outside the app's folder, and a rollback could not put that back", m.Destination, m.Name), "%s", e.byHand())
		}
		source := hostPath(m.Source)
		info, err := os.Stat(source)
		if err != nil && !errors.Is(err, fs.ErrPermission) {
			return nil, advise(fmt.Errorf("the source of %s cannot be read: %w", m.Destination, err), "See that %s is there, then run %s", source, e.again())
		}
		if err == nil && !info.IsDir() && !info.Mode().IsRegular() {
			continue // the Docker socket, or a device
		}
		if real, err := filepath.EvalSymlinks(source); err == nil {
			source = real
		}
		rel, err := filepath.Rel(e.dir, source)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return nil, advise(fmt.Errorf("it writes to %s, outside the app's folder %s, and a rollback could not put that back", source, e.dir),
				"If it only reads there, end that volume in %s with :ro, run %s, then %s. %s", e.composeFile, e.composeCommand("up -d"), e.again(), e.byHand())
		}
		unit, _, _ := strings.Cut(rel, "/")
		if strings.HasPrefix(unit, ".") || unit == filepath.Base(e.composeFile) {
			return nil, advise(fmt.Errorf("it writes to %s, which holds more than its data", source), "%s", e.byHand())
		}
		if info, err := os.Lstat(filepath.Join(e.dir, unit)); err != nil || info.Mode()&fs.ModeSymlink != 0 {
			return nil, advise(fmt.Errorf("%s is a link or cannot be read", filepath.Join(e.dir, unit)), "%s", e.byHand())
		}
		if !slices.Contains(units, unit) {
			units = append(units, unit)
		}
	}
	sort.Strings(units)
	return units, nil
}

// unshared refuses data that another container has too: it would write during
// the copy, and after a rollback would go on with the folder that was moved away.
// since, when it is set, counts one that ran at any time after it.
func (e *engine) unshared(ctx context.Context, since time.Time) error {
	out, err := e.docker(ctx, quick, "ps", "-a", "-q", "--no-trunc")
	if err != nil {
		return err
	}
	all, err := e.inspect(ctx, strings.Fields(out)...)
	if err != nil {
		return err
	}
	for _, c := range all {
		if slices.ContainsFunc(e.found, func(own container) bool { return own.ID == c.ID }) {
			continue
		}
		if up := c.State.Status; (up == "exited" || up == "dead" || up == "created") && (since.IsZero() || c.State.StartedAt.Before(since)) {
			continue
		}
		for _, m := range c.Mounts {
			source := hostPath(m.Source)
			if real, err := filepath.EvalSymlinks(source); err == nil {
				source = real
			}
			for _, u := range e.rec.Units {
				if data := filepath.Join(e.dir, u); source == data || strings.HasPrefix(source, data+"/") {
					return advise(fmt.Errorf("container %s uses its data too (%s)", c.Name, source), "Stop that one with docker stop %s, then run %s", c.Name, e.again())
				}
			}
		}
	}
	return nil
}

// room refuses when the copy would not leave the new version something to work
// with. freed is what removing the snapshot of the last update gives back.
func (e *engine) room(freed int64) error {
	free, err := freeSpace(e.dir)
	if err != nil {
		return err
	}
	if need := e.size + max(e.size/10, spare); free+freed < need {
		return advise(fmt.Errorf("a copy of its data takes %s, and with some room to work in the update needs %s free on the disk of %s, which has %s",
			megabytes(e.size), megabytes(need), e.dir, megabytes(free+freed)), "Free %s there, then run %s", megabytes(need-free-freed), e.again())
	}
	return nil
}

// spare is the least that has to be left of a disk for an app to work on.
const spare = 256 << 20

func megabytes(n int64) string { return fmt.Sprintf("%d MB", (n+1<<20-1)>>20) }

// dryRun says whether the registry has another image, and pulls nothing.
func (e *engine) dryRun(ctx context.Context) {
	e.res.Status = Unchanged
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for i, s := range e.rec.Services {
		ref, _ := registry.ParseReference(s.Image)
		answer := resolve(ctx, ref)
		if answer.Outcome != registry.OutcomeDigest {
			e.refuse(advise(fmt.Errorf("%s could not be asked what %s is now: %s", ref.Registry, s.Image, cmp.Or(answer.Reason, string(answer.Outcome))),
				"Try again later. A dry run asks without a login and over HTTPS, so %s can still work where it does not: docker pulls for that", e.again()))
			return
		}
		e.rec.Services[i].NewDigest = answer.Digest
		if answer.Digest != s.OldDigest {
			e.res.Status = Available
		}
	}
	if err := e.refuseRejected(); e.res.Status == Available && err != nil {
		e.refuse(err)
	}
}
