package backup

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// This file keeps the pause of a backup short, and decides what is copied in it.
//
// Compressing takes about ten times as long as copying, so the paused containers
// wait for an uncompressed copy only. An app whose data would take longer than
// the limit even so is not held up for it: what fits is copied while it is
// paused, databases first, and the rest after it has been resumed. That order is
// also the right one for the files that a database's rows name, since a file that
// came later does no harm and one that is missing does.

// DefaultMaxPause is how long the containers of an app are paused at most when
// nobody said otherwise.
const DefaultMaxPause = time.Minute

// What a copy is taken to manage each second, in bytes. plainRate is that of a
// slow memory card: with less data than it copies within the limit nothing has to
// be tried out. gzipRate is what tar and gzip did on a two-core arm64 machine.
var plainRate, gzipRate int64 = 20 << 20, 50 << 20

// A trial copy ends after sampleTime or sampleSize, whichever is first.
// sampleWait is how long it may take to begin.
var sampleTime, sampleWait = 5 * time.Second, 30 * time.Second

const sampleSize = 512 << 20

// part is a mount in a group.
type part struct {
	*mountCopy
	place place
	// size is that of an uncompressed copy, or -1 when it could not be measured.
	size int64
	// database is whether a file in it is named like a database.
	database bool
	// tight is set when there was no room for an uncompressed copy.
	tight bool
	took  time.Duration // what copying it is expected to take
}

// databaseFiles are the names, in lower case, that databases give their files.
// They decide what is copied first, and what a warning says. Both Go and awk read
// it.
const databaseFiles = `^(pg_version|ibdata1|wiredtiger|.*\.(db|db3|sqlite|sqlite3|mdb|rdb))$`

var databaseFile = regexp.MustCompile(databaseFiles)

func namesDatabase(file string) bool {
	file = strings.ToLower(file)
	return databaseFile.MatchString(file) && file != "thumbs.db"
}

// measureScript prints what a tar of /data is long, and whether there is a
// database in it. A file with several names is in a tar once.
var measureScript = helperWatchdog + measureData

var measureData = `cd /data || exit 1
(find . \( -path './` + strings.Join(append([]string{stagingGlob}, insideGlobs...), "' -o -path './") + `' \) -prune -o \( -type f -o -type d \) -exec stat -c '%s %F|%h %d:%i|%n' {} + |
awk '!/^[0-9]+ (regular|directory)/ {next}
{s+=512}
/^[0-9]+ regular/ {split($0,f,"|"); if (f[2] ~ /^1 / || !had[f[2]]++) s+=int(($1+511)/512)*512; n=tolower($0); sub(/.*[|\/]/,"",n); if (n!="thumbs.db" && n ~ /` + databaseFiles + `/) d=1}
END {printf "%.0f %d\n", s, d}') & wait $!
`

// measure fills in the size of a mount and whether it has a database.
func (j *job) measure(p *part) {
	p.size = -1
	if p.through != nil {
		p.size, p.database = p.through.size, p.through.database
		return
	}
	if p.mount.Type == "volume" {
		out, err := j.helper(helperRun{mounts: []string{p.mount.Name + ":/data:ro"}, script: measureScript})
		size, database, ok := strings.Cut(out, " ")
		if n, nerr := strconv.ParseInt(size, 10, 64); err == nil && ok && nerr == nil {
			p.size, p.database = n, database == "1"
		}
		return
	}
	total, had := int64(0), map[string]bool{}
	root := p.mount.Source
	if at, err := filepath.EvalSymlinks(root); err == nil {
		root = at
	}
	err := filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		if j.interrupted() {
			return j.ctx.Err()
		}
		if err != nil {
			return nil // the copy will say so
		}
		if d.IsDir() && filepath.Dir(at) == root && ourFolder(d.Name()) {
			return fs.SkipDir
		}
		total += 512
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				link := linkedFile(info)
				if link == "" || !had[link] {
					total += (info.Size() + 511) / 512 * 512
				}
				had[link] = true
			}
			p.database = p.database || namesDatabase(d.Name())
		}
		return nil
	})
	if err == nil {
		p.size = total
	}
}

// plan decides how each mount of a group is copied: still are those to copy with
// the containers paused, in that order, and later those to copy once they go on.
func (c *stillCopy) plan(g *group) (still, later []*part) {
	parts := g.parts
	needed := time.Duration(0)
	for _, p := range parts {
		c.measure(p)
		needed += at(p.size, plainRate)
	}
	// By its size a database is not always the first.
	slices.SortStableFunc(parts, func(a, b *part) int {
		switch {
		case a.database != b.database && a.database:
			return -1
		case a.database != b.database:
			return 1
		case a.size < b.size:
			return -1
		case a.size > b.size:
			return 1
		}
		return 0
	})

	c.look()
	uncompressed, spent := int64(0), time.Duration(0)
	afterwards := false // a database has to wait, and what its rows name with it
	for _, p := range parts {
		// The copy, and what it is compressed to, which can be as large. Any backup
		// needs that much in the end if the data cannot be compressed, so one that
		// fits without this fits with it.
		p.tight = p.size < 0 || (uncompressed+p.size)*2+(uncompressed+p.size)/10 > c.room
		p.plain = !p.tight
		switch {
		case p.tight:
			p.took = at(p.size, gzipRate)
		case c.maxPause > 0 && needed > c.maxPause && at(p.size, plainRate) > c.maxPause/20:
			p.took = c.try(p)
		default:
			p.took = at(p.size, plainRate)
		}
		if c.maxPause > 0 && (spent+p.took > c.maxPause || (afterwards && !p.database)) {
			p.plain = false // nobody waits for it
			afterwards = afterwards || p.database
			later = append(later, p)
			continue
		}
		spent += p.took
		if p.plain {
			uncompressed += p.size
		}
		still = append(still, p)
	}
	return still, later
}

// look asks how much room there is for copies.
func (c *stillCopy) look() {
	var err error
	if c.room, err = freeBytes(c.volDir); err != nil {
		c.room = -1
	}
}

func (c *stillCopy) noRoom() string {
	if c.room < 0 {
		return "how much space is free in the backup folder could not be found out"
	}
	return fmt.Sprintf("with %s free in the backup folder there is no room for an uncompressed copy", FormatSize(c.room))
}

// squeezed is whether compressing it while the containers wait is for want of
// room.
func (p *part) squeezed() bool { return p.tight && p.size >= 0 }

func at(size, rate int64) time.Duration {
	return time.Duration(float64(max(size, 0)) / float64(rate) * float64(time.Second))
}

// try copies the beginning of a mount, while the apps run, to see how long all of
// it takes.
func (c *stillCopy) try(p *part) time.Duration {
	dir, err := os.MkdirTemp(filepath.Dir(c.volDir), "try-")
	if err != nil {
		return at(p.size, plainRate)
	}
	defer os.RemoveAll(dir)
	j := newJob(c.ctx, c.what, c.folder)
	mc := &mountCopy{mount: p.mount, through: p.through, plain: true}
	ended := make(chan error, 1)
	over := false
	go func() { ended <- copyMount(j, mc, dir) }()
	defer func() {
		j.cancel(nil)
		if !over {
			<-ended
		}
	}()

	file := payloadPath(mc, dir)
	begun := time.Now()
	var since time.Time
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-ended:
			over = true
			if err != nil {
				return 0 // the copy itself will say what is wrong
			}
		case <-tick.C:
		}
		size := int64(0)
		if info, err := os.Stat(file); err == nil {
			size = info.Size()
		}
		if since.IsZero() {
			if size > 0 {
				since = time.Now()
			} else if over {
				return time.Since(begun)
			} else if time.Since(begun) > sampleWait {
				return at(p.size, 1) // something hangs, and no app has to wait for that
			}
		}
		if !over && (since.IsZero() || (time.Since(since) < sampleTime && size < sampleSize)) {
			continue
		}
		// What is only in memory yet says how fast the memory is. That is all the
		// copy itself will need for a mount that was copied to its end just now,
		// and syncing that would wait for whatever else is being written.
		if !over {
			if f, err := os.Open(file); err == nil {
				_ = f.Sync()
				f.Close()
			}
		}
		took := max(time.Since(since), time.Microsecond)
		return since.Sub(begun) + time.Duration(float64(p.size)/float64(size)*float64(took))
	}
}

// compress turns the uncompressed copy of a mount into its payload.
func (c *stillCopy) compress(mc *mountCopy) error {
	if !mc.plain || mc.leftOut != "" {
		return nil
	}
	from := payloadPath(mc, c.volDir)
	to := mountArchivePath(mc.mount, c.volDir)
	mc.devices = devicesIn(c.ctx, from)
	if err := compressFile(c.ctx, from, to, mc.through); err != nil {
		return fmt.Errorf("compress the copy of mount %s: %w", mc.mount.Name, err)
	}
	return nil
}

func compressFile(ctx context.Context, from, to string, by *through) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	err = packTo(to, func(w io.Writer) error {
		if by.mapped() {
			return by.hostOwners(ctx, in, w)
		}
		_, err := io.CopyBuffer(w, ctxReader{ctx, in}, make([]byte, 1<<20))
		return err
	})
	if err != nil {
		return err
	}
	in.Close()
	return os.Remove(from) // the next one needs its room
}

// packTo makes a file of what write gives it, compressed.
func packTo(to string, write func(io.Writer) error) error {
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	defer out.Close()
	gz := gzip.NewWriter(out)
	if err := write(gz); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return out.Close()
}

// copyPart copies a mount while containers wait for it.
func (c *stillCopy) copyPart(s *still, p *part) error {
	err := c.copyUnlessStuck(s, p.mountCopy)
	if err == nil || !p.plain || c.interrupted() || errors.Is(err, errRestoring) {
		return err
	}
	// Whatever else is wrong will be wrong again. A disk that filled up since it
	// was asked may still have room for the smaller copy.
	c.look()
	p.plain, p.tight = false, true
	return c.copyUnlessStuck(s, p.mountCopy)
}

// sayLive warns of mounts that were copied while the app ran, for the reason in
// why, and marks them for the manifest.
func (c *stillCopy) sayLive(parts []*part, why string) {
	if len(parts) == 0 {
		return
	}
	var names, databases []string
	damaged, tight := "A file in there that was written to meanwhile may be damaged in this backup", ""
	for _, p := range parts {
		p.mount.Live = true
		name := mountTarget(p.mount)
		if p.size >= 0 {
			name += " (" + FormatSize(p.size) + ")"
		}
		names = append(names, name)
		if p.database {
			databases = append(databases, mountTarget(p.mount))
		}
		if p.squeezed() {
			tight = ". Much of that is for compressing it: " + c.noRoom()
		}
	}
	if len(databases) > 0 {
		damaged = "There is a database in " + strings.Join(databases, ", ") + ", which may be damaged in this backup"
	}
	c.warn("%s: not copied from one moment, because %s%s. %s. For a copy from one moment allow a longer pause with --max-pause, or backup.max_pause in the config",
		strings.Join(names, ", "), why, tight, damaged)
}

// roundUp is for a time that is longer than a limit, and must not read as if it
// were not.
func roundUp(d time.Duration) time.Duration {
	unit := time.Second
	if d < 10*time.Second {
		unit = 10 * time.Millisecond
	}
	return (d + unit - 1).Truncate(unit)
}

// shortly writes 1m and not 1m0s.
func shortly(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
