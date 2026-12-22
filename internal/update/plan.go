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

// What a plan asks of the registry and of docker about images. Vars for tests.
var (
	imageOrigins = docker.ImageOrigins
	imageStore   = docker.ImageStore
	resolve      = (&registry.Client{UserAgent: "homebutler"}).Resolve
)

// open finds the app and takes its lock. Its error is a reason to refuse.
func (e *engine) open() error {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return fmt.Errorf("an update that can be undone has not been tried on %s, so homebutler does not do one there", runtime.GOOS)
	}
	if err := install.ValidateAppName(e.app); err != nil {
		return err
	}
	if !install.Installed(e.app) {
		return fmt.Errorf("%s is not an app homebutler installed on this machine", e.app)
	}
	app, known := install.Registry[e.app]
	health, checked := backup.HealthChecks[e.app]
	if !known || !checked {
		return fmt.Errorf("homebutler has no health check for %s, so it could not tell whether an update worked", e.app)
	}
	e.catalogue, e.health = app, health
	dir, err := filepath.EvalSymlinks(install.GetInstalledPath(e.app))
	if err != nil {
		return err
	}
	e.dir, e.composeFile = dir, filepath.Join(install.GetInstalledPath(e.app), "docker-compose.yml")
	if e.lock, err = install.LockApp(e.app, "an update"); err != nil {
		return err
	}
	if e.lock.File() == nil {
		return fmt.Errorf("homebutler could not lock %s, and without that another job could change its data during the update", e.app)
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
		return fmt.Errorf("its docker-compose.yml cannot be read: %w", err)
	}
	if e.found, err = e.containers(ctx); err != nil {
		return fmt.Errorf("its containers cannot be listed: %w", err)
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
			return fmt.Errorf("service %s is built on this machine, so there is no image to pull", name)
		case s.Image == "":
			return fmt.Errorf("service %s names no image", name)
		case len(of) == 0:
			return fmt.Errorf("service %s has no container. Start %s first", name, e.app)
		case len(of) > 1:
			return fmt.Errorf("service %s has %d containers, and homebutler updates one", name, len(of))
		case !of[0].running():
			return fmt.Errorf("container %s is %s. An update starts from an app that works, or a rollback would lead nowhere", of[0].Name, of[0].State.Status)
		case of[0].Config.Image != s.Image:
			return fmt.Errorf("container %s was started from %s and docker-compose.yml now says %s. %s", of[0].Name, of[0].Config.Image, s.Image, applyFirst)
		}
		c := of[0]
		if err := e.fromRegistry(s.Image, c.Image); err != nil {
			return err
		}
		e.rec.Services = append(e.rec.Services, service{
			Name: name, Image: s.Image, Container: c.Name, Run: c.State.StartedAt, OldImage: c.Image, OldDigest: e.digest(c.Image, s.Image),
		})
		// What the container has, and what the file gives the next one.
		mounts = append(mounts, c.Mounts...)
		for _, v := range s.Volumes {
			mounts = append(mounts, mount{Type: v.Type, Name: v.Source, Source: v.Source, Destination: v.Target, RW: !v.ReadOnly})
		}
	}
	if len(names) == 0 {
		return errors.New("its docker-compose.yml has no service")
	}
	if err := e.sameConfig(ctx); err != nil {
		return err
	}
	if e.rec.Units, err = e.unitsOf(mounts); err != nil {
		return err
	}
	if err := e.unshared(ctx); err != nil {
		return err
	}
	if e.size, err = e.files(ctx, opMeasure, "", e.rec.Units); err != nil {
		return fmt.Errorf("its data cannot be copied: %w", err)
	}
	if err := e.room(e.rec.SnapshotBytes); err != nil {
		return err
	}
	if err := e.check(ctx, nowLimit, 0, nil); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("it does not work as it is now: %w. An update starts from an app that works, or a rollback would lead nowhere", err)
	}
	return nil
}

const applyFirst = "Apply that first with docker compose up -d, since a rollback would otherwise start something that never ran"

// fromRegistry refuses an image there is nothing newer to pull for.
func (e *engine) fromRegistry(image, id string) error {
	ref, err := registry.ParseReference(image)
	if err != nil || registry.LooksLikeImageID(image) {
		return fmt.Errorf("%s is not the name of an image in a registry", image)
	}
	if ref.Pinned() {
		return fmt.Errorf("%s is pinned by digest. Change the pin in docker-compose.yml to move to another version", image)
	}
	here := fmt.Errorf("%s was built on this machine or loaded from a file, so what a registry has under that name may be something else", image)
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
			return fmt.Errorf("docker-compose.yml was changed since container %s was started from it. %s", c.Name, applyFirst)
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
			return nil, fmt.Errorf("it keeps %s in the Docker volume %s, outside the app's folder, and a rollback could not put that back", m.Destination, m.Name)
		}
		source := hostPath(m.Source)
		info, err := os.Stat(source)
		if err != nil && !errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("the source of %s cannot be read: %w", m.Destination, err)
		}
		if err == nil && !info.IsDir() && !info.Mode().IsRegular() {
			continue // the Docker socket, or a device
		}
		if real, err := filepath.EvalSymlinks(source); err == nil {
			source = real
		}
		rel, err := filepath.Rel(e.dir, source)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return nil, fmt.Errorf("it writes to %s, outside the app's folder %s, and a rollback could not put that back. If it only reads there, end that volume with :ro", source, e.dir)
		}
		unit, _, _ := strings.Cut(rel, "/")
		if strings.HasPrefix(unit, ".") || unit == filepath.Base(e.composeFile) {
			return nil, fmt.Errorf("it writes to %s, which holds more than its data", source)
		}
		if info, err := os.Lstat(filepath.Join(e.dir, unit)); err != nil || info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s is a link or cannot be read", filepath.Join(e.dir, unit))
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
func (e *engine) unshared(ctx context.Context) error {
	out, err := e.docker(ctx, quick, "ps", "-q", "--no-trunc")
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
		for _, m := range c.Mounts {
			source := hostPath(m.Source)
			if real, err := filepath.EvalSymlinks(source); err == nil {
				source = real
			}
			for _, u := range e.rec.Units {
				if data := filepath.Join(e.dir, u); source == data || strings.HasPrefix(source, data+"/") {
					return fmt.Errorf("container %s uses its data too (%s). Stop that one first", c.Name, source)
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
		return fmt.Errorf("a copy of its data takes %s, and with some room to work in the update needs %s free on the disk of %s, which has %s",
			megabytes(e.size), megabytes(need), e.dir, megabytes(free+freed))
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
			e.refuse(fmt.Errorf("%s could not be asked what %s is now: %s", ref.Registry, s.Image, cmp.Or(answer.Reason, string(answer.Outcome))))
			return
		}
		e.rec.Services[i].NewDigest = answer.Digest
		if answer.Digest != s.OldDigest {
			e.res.Status = Available
		}
	}
}
