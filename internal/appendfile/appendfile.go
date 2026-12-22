// Package appendfile appends lines to a file only this user can read: the
// chat's audit log and the action ledger.
//
// The path is opened without following a symlink and must be a regular file
// with one name. These files are written by long-running processes, often as
// root under a supervisor; a symlink planted at the path would otherwise make
// them append to, or chmod, whatever the link names.
package appendfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// ErrRotate is that the file was full and could not be renamed. Nothing was
// written.
var ErrRotate = errors.New("rotate")

// File is one such file. Each line is opened, written and closed: an O_APPEND
// write of one short line is atomic, so two processes sharing the file
// interleave whole lines, and a file rotated by one of them is picked up by
// the other on its next line.
//
// Two processes that decide to rotate at the same moment can rename over each
// other's old file. A caller whose file several processes write holds a lock
// around Append.
type File struct {
	Path string
	// Name is what errors call the file, such as "audit log".
	Name string
	// MaxBytes is where the file is rotated to Path.1. One old file is kept.
	MaxBytes int64
	// Write and Sync are f.Write and f.Sync when nil, held so a test can cut
	// a write short or count syncs.
	Write func(f *os.File, b []byte) (int, error)
	Sync  func(f *os.File) error
}

// Open opens path for appending, creating it 0600 if it is not there.
// created says whether this call made it, which is the only case its mode is
// set.
func Open(path, name string) (f *os.File, created bool, err error) {
	// Read as well as write, for the last byte: see Append.
	f, err = OpenNoFollow(path, os.O_RDWR|os.O_APPEND|os.O_CREATE|os.O_EXCL, 0o600)
	created = err == nil
	if errors.Is(err, fs.ErrExist) {
		f, err = OpenNoFollow(path, os.O_RDWR|os.O_APPEND, 0)
		if errors.Is(err, fs.ErrPermission) {
			// Somebody may have made a log write-only on purpose. It can
			// still be appended to, without the look at its last byte.
			f, err = OpenNoFollow(path, os.O_WRONLY|os.O_APPEND, 0)
		}
	}
	if err != nil {
		return nil, false, fmt.Errorf("%s %s: %w", name, path, OpenError(err, name))
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, false, fmt.Errorf("%s %s: %w", name, path, err)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, false, fmt.Errorf("%s %s is not a regular file", name, path)
	}
	// A hard link is a second name for the same file, which may sit
	// somewhere other accounts can read, or be a file that is not ours.
	if extraLinks(info) {
		_ = f.Close()
		return nil, false, fmt.Errorf("%s %s has another hard link; it must be a file of its own", name, path)
	}
	if created {
		// The umask can only narrow 0600; this says exactly what it is.
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return nil, false, fmt.Errorf("%s %s: %w", name, path, err)
		}
	}
	return f, created, nil
}

// OpenError is an OpenNoFollow error in words, for the file called name: the
// system's own for a symlink is about too many levels of them.
func OpenError(err error, name string) error {
	if isSymlinkError(err) {
		return fmt.Errorf("is a symbolic link, which the %s does not follow", name)
	}
	return err
}

// Append writes line, which ends in a newline, rotating first when it would
// take the file past MaxBytes. With sync it is on disk before Append returns.
//
// A power cut can leave the last line half written. The new one then starts
// with a line break, in the same write, so that only the torn line is lost and
// not this one with it.
func (a *File) Append(line []byte, sync bool) error {
	if info, err := os.Lstat(a.Path); err == nil && info.Mode().IsRegular() &&
		info.Size() > 0 && info.Size()+int64(len(line)) > a.MaxBytes {
		if err := os.Rename(a.Path, a.Path+".1"); err != nil {
			return fmt.Errorf("%s: %w: %w", a.Name, ErrRotate, err)
		}
	}
	f, _, err := Open(a.Path, a.Name)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("%s: %w", a.Name, err)
	}
	if size := info.Size(); size > 0 {
		// A file that cannot be read is written to as if its last line were
		// whole, which it nearly always is.
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, size-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	write := a.Write
	if write == nil {
		write = func(f *os.File, b []byte) (int, error) { return f.Write(b) }
	}
	n, err := write(f, line)
	if err == nil && n < len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		// Take the partial line back off, so the next entry starts on a
		// line of its own instead of finishing this one's broken JSON.
		terr := f.Truncate(info.Size())
		_ = f.Close()
		if terr != nil {
			return fmt.Errorf("%s: %w, and the partial line could not be removed: %v", a.Name, err, terr)
		}
		return fmt.Errorf("%s: %w", a.Name, err)
	}
	if sync {
		flush := a.Sync
		if flush == nil {
			flush = func(f *os.File) error { return f.Sync() }
		}
		if err := flush(f); err != nil {
			_ = f.Close()
			return fmt.Errorf("%s: sync: %w", a.Name, err)
		}
	}
	return f.Close()
}
