package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

const (
	archiveSuffix = ".tar.gz"

	// partialSuffix is what an archive is called until it is whole. Everything
	// that looks for archives, in this version and in every earlier one, goes
	// by the .tar.gz ending, so a name that does not end in it is never listed,
	// drilled, restored or counted by retention.
	partialSuffix = archiveSuffix + ".homebutler-partial"

	// workSuffix marks the folder the mounts are copied into. It used to be
	// named backup_<stamp>, which is also what somebody gets by unpacking an
	// archive by hand, so a leftover could not be told from their copy.
	workSuffix = ".homebutler-work"
)

var (
	stampPattern = `\d{4}-\d{2}-\d{2}_\d{6}\.\d{3}`

	workFolderName  = regexp.MustCompile(`^backup_` + stampPattern + regexp.QuoteMeta(workSuffix) + `$`)
	partialFileName = regexp.MustCompile(`^backup_` + stampPattern + regexp.QuoteMeta(partialSuffix) + `$`)

	// oldWorkFolderName is what a work folder was called before workSuffix. The
	// stamp used to stop at the minute.
	oldWorkFolderName = regexp.MustCompile(`^backup_\d{4}-\d{2}-\d{2}_\d{4}(\d{2}\.\d{3})?$`)
)

// sizeField is a gzip header field (RFC 1952's FEXTRA, subfield "HB") holding
// the length of the finished archive. It is written last, over zeros, so an
// archive cut short at any point, by a killed backup or by a copy to another
// disk that did not finish, does not match its own length. Asking costs one
// small read however large the archive is. Every gzip reader skips the field.
//
// It stays zero where the length could not be written; see recordLength.
var sizeField = []byte{'H', 'B', 8, 0}

// sizeOffset is where the length sits: after gzip's fixed ten bytes, the two
// of the field's own length, and sizeField.
const sizeOffset = 10 + 2 + 4

// writeArchive packs workDir into final, with every member under prefix.
//
// The archive exists under its final name only once it is whole and on the
// disk: it is written beside it under partialSuffix, synced, then renamed. It
// is written here rather than by tar because a tar outlives the homebutler
// that started it, and because the members are only files homebutler has just
// made: no links, no ownership or attributes that need a real tar.
func writeArchive(ctx context.Context, workDir, prefix, final string) error {
	partial := strings.TrimSuffix(final, archiveSuffix) + partialSuffix
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			f.Close()
			if err := os.Remove(partial); err != nil && !os.IsNotExist(err) {
				fmt.Fprintf(os.Stderr, "warning: could not remove the unfinished archive %s: %v\n", partial, err)
			}
		}
	}()

	if err := packFolder(ctx, f, workDir, prefix); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := recordLength(f, info.Size()); err != nil {
		return err
	}
	if err := f.Sync(); err != nil && !cannotSync(err) {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// A rename replaces what is there without a word, and an existing backup
	// is the one thing that must not go that way.
	if _, err := os.Lstat(final); err == nil {
		return fmt.Errorf("a backup already exists at %s; refusing to overwrite it", final)
	}
	if err := os.Rename(partial, final); err != nil {
		return err
	}
	done = true
	// The archive is whole and named by now. What a failure here leaves open is
	// whether the name survives a power cut in the next few seconds.
	if err := syncDir(filepath.Dir(final)); err != nil && !cannotSync(err) {
		fmt.Fprintf(os.Stderr, "warning: could not sync %s: %v\n", filepath.Dir(final), err)
	}
	return nil
}

// recordLength fills in sizeField.
//
// Some mounts take a file only from front to back: rclone's, unless it is
// given a write cache. The archive on one is as whole as any other, and
// 1.14.1 could write one there, so it goes without its length and is judged by
// how it ends, as an older one is.
func recordLength(w io.WriterAt, size int64) error {
	_, err := w.WriteAt(binary.LittleEndian.AppendUint64(nil, uint64(size)), sizeOffset)
	if errors.Is(err, syscall.ESPIPE) || cannotSync(err) {
		return nil
	}
	return err
}

// cannotSync reports a filesystem that has no sync to offer, as some network
// shares do not. There is nothing to wait for on one, and nothing went wrong.
func cannotSync(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL)
}

func packFolder(ctx context.Context, w io.Writer, dir, prefix string) error {
	buf := bufio.NewWriterSize(w, 1<<20)
	// The mounts inside are compressed already. Trying hard to compress them
	// again was most of the time this step took and saved nothing.
	gz, err := gzip.NewWriterLevel(buf, gzip.BestSpeed)
	if err != nil {
		return err
	}
	gz.Extra = append(append([]byte{}, sizeField...), make([]byte, 8)...)
	tw := tar.NewWriter(gz)

	// The manifest goes first so reading it does not mean decompressing the
	// volumes to get to it.
	manifest := filepath.Join(dir, "manifest.json")
	if err := packEntry(ctx, tw, dir, path.Clean(prefix)); err != nil {
		return err
	}
	if err := packEntry(ctx, tw, manifest, path.Join(prefix, "manifest.json")); err != nil {
		return err
	}
	err = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir || p == manifest {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		return packEntry(ctx, tw, p, path.Join(prefix, filepath.ToSlash(rel)))
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return buf.Flush()
}

// packEntry writes one file or folder into tw as name.
func packEntry(ctx context.Context, tw *tar.Writer, src, name string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return fmt.Errorf("%s is neither a file nor a folder", src)
	}
	if info.IsDir() {
		name += "/"
	}
	hdr, err := memberHeader(info, name)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if info.IsDir() {
		return nil
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(tw, ctxReader{ctx, f})
	if err == nil && n != info.Size() {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return fmt.Errorf("pack %s: %w", src, err)
	}
	return nil
}

// memberHeader describes a file or folder in the form every tar reads.
//
// That is GNU's, because busybox's tar reads a member over 8 GB in it and not
// in the one Go would pick, and without the access and change times, because
// GNU keeps those where other formats keep the front of the path: busybox
// unpacked an archive that had them into a folder named after the time.
func memberHeader(info os.FileInfo, name string) (*tar.Header, error) {
	hdr, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return nil, err
	}
	hdr.Name = name
	hdr.Format = tar.FormatGNU
	hdr.ModTime = hdr.ModTime.Truncate(time.Second)
	hdr.AccessTime, hdr.ChangeTime = time.Time{}, time.Time{}
	return hdr, nil
}

// ctxReader stops a copy when ctx is done. A large volume is copied for
// minutes, and Ctrl-C should not wait for it.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// archiveState is what a few bytes of an archive say about it.
type archiveState int

const (
	// archiveUnknown: it could not be opened, so nothing is claimed.
	archiveUnknown archiveState = iota
	// archiveCut: it is not all there.
	archiveCut
	// archiveLooksWhole: it does not say how long it is, and ends the way a
	// finished one does.
	archiveLooksWhole
	// archiveWhole: it is exactly as long as it says it is.
	archiveWhole
)

// archiveStateOf tells a whole archive from one that was cut short, from its
// first and last bytes.
//
// Versions up to 1.14.1 wrote an archive straight to its final name, so a
// backup that was interrupted or ran out of disk left a cut one that looks
// like the newest. Those record no length. What they have is gzip's trailer:
// the last four bytes are the length of the tar inside, and a tar is a whole
// number of 512-byte blocks. The last four bytes of a cut archive are
// compressed data and pass for that once in 512. That is good enough to say
// which archive is the latest; Prune asks more before it deletes on it.
func archiveStateOf(archivePath string) archiveState {
	f, err := os.Open(archivePath)
	if err != nil {
		return archiveUnknown
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return archiveUnknown
	}
	size := info.Size()

	head := make([]byte, sizeOffset+8)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return archiveUnknown
	}
	head = head[:n]
	if !bytes.HasPrefix(head, []byte{0x1f, 0x8b, 8}) || size < 18 {
		return archiveCut
	}
	const hasExtra = 1 << 2
	if n == sizeOffset+8 && head[3]&hasExtra != 0 && bytes.Equal(head[12:sizeOffset], sizeField) {
		switch binary.LittleEndian.Uint64(head[sizeOffset:]) {
		case uint64(size):
			return archiveWhole
		case 0: // recordLength could not say
		default:
			return archiveCut
		}
	}

	tail := make([]byte, 8)
	if _, err := f.ReadAt(tail, size-8); err != nil {
		return archiveUnknown
	}
	// All zeros is a file whose length reached the disk and whose contents did
	// not, which is what a power cut leaves.
	if binary.LittleEndian.Uint64(tail) == 0 || binary.LittleEndian.Uint32(tail[4:])%512 != 0 {
		return archiveCut
	}
	return archiveLooksWhole
}

// readsThrough decompresses an archive to its end, which checks gzip's
// checksum. It reads all of it, so it is only for the one that is in doubt.
func readsThrough(archivePath string) bool {
	f, err := os.Open(archivePath)
	if err != nil {
		return false
	}
	defer f.Close()
	gz, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		return false
	}
	_, err = io.Copy(io.Discard, gz)
	return err == nil
}

// sweepLeftovers removes what a killed backup left in dir, and returns the
// old-style work folders it found and did not touch.
//
// Only call it holding the folder's lock: that is what says the job these
// names belong to is gone. Only names this version makes are removed. An
// old-style folder has the name an archive unpacks to, so it may be somebody's
// own copy, and all homebutler can do is say it is there.
func sweepLeftovers(ctx context.Context, dir string) (oldFolders []string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		name, full := e.Name(), filepath.Join(dir, e.Name())
		switch {
		case e.IsDir() && workFolderName.MatchString(name):
			// First, or a helper still writing into the folder keeps the disk
			// it was being removed to give back.
			stopHelpers(ctx, full)
		case e.Type().IsRegular() && partialFileName.MatchString(name):
		case e.IsDir() && oldWorkFolderName.MatchString(name):
			if info, err := os.Stat(filepath.Join(full, "volumes")); err == nil && info.IsDir() {
				oldFolders = append(oldFolders, full)
			}
			continue
		default:
			continue
		}
		if err := os.RemoveAll(full); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not remove what an interrupted backup left at %s: %v\n", full, err)
			continue
		}
		fmt.Fprintf(os.Stderr, "removed what an interrupted backup left: %s\n", full)
	}
	return oldFolders
}

// helperLabel is put on the container that copies a volume, with the work
// folder it copies into as the value. Killing homebutler, or its docker
// client, does not stop that container.
const helperLabel = "homebutler.backup-work"

// stopHelpers removes the containers still copying into workDir. Failing to is
// a warning: they read a volume and write a file that is about to be deleted.
//
// It looks again after removing them. A closing terminal can send a second
// signal to everything in it, which homebutler listens for and the docker
// client doing the removing does not.
func stopHelpers(ctx context.Context, workDir string) {
	var err error
	for range 4 {
		var ids util.CmdOutput
		ids, err = util.RunCmdContext(ctx, helperTimeout, "docker", "ps", "-aq", "--filter", "label="+helperLabel+"="+workDir)
		if err != nil {
			continue
		}
		found := strings.Fields(ids.Stdout)
		if len(found) == 0 {
			return
		}
		for _, id := range found {
			var out util.CmdOutput
			out, err = util.RunCmdContext(ctx, helperTimeout, "docker", "rm", "-f", id)
			err = withReason(err, out.Stderr)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: a container copying a volume may still be running (find it with docker ps --filter label=%s): %v\n", helperLabel, err)
	}
}
