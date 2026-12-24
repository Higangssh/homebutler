//go:build linux || darwin

package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// inode names a file with more than one name.
type inode struct{ dev, ino uint64 }

func statOf(info fs.FileInfo) *syscall.Stat_t { return info.Sys().(*syscall.Stat_t) }

func inodeOf(info fs.FileInfo) inode {
	st := statOf(info)
	return inode{uint64(st.Dev), st.Ino}
}

// measure is the space the units take. It refuses what a copy on this disk and a
// rename back cannot stand for: another disk, or a mount, inside them.
func (j fileJob) measure(ctx context.Context) (size int64, err error) {
	top, err := os.Lstat(j.Dir)
	if err != nil {
		return 0, err
	}
	mounts := mountPoints()
	seen := map[inode]bool{}
	for _, u := range j.Units {
		root := filepath.Join(j.Dir, u)
		for _, m := range mounts {
			if m == root || strings.HasPrefix(m, root+"/") {
				return 0, fmt.Errorf("%s is a mount of its own", j.shown(m))
			}
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil {
				err = ctx.Err()
			}
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			// Asked of folders only: overlayfs gives files other device numbers.
			if d.IsDir() && inodeOf(info).dev != inodeOf(top).dev {
				return fmt.Errorf("%s is on another disk than the app's folder", j.shown(path))
			}
			if flag, off := lockedBy(path, info); flag != "" {
				return fmt.Errorf("%s is %s, so a rollback could not move it. %s takes that off", j.shown(path), flag, off)
			}
			if !seen[inodeOf(info)] {
				seen[inodeOf(info)] = true
				size += statOf(info).Blocks * 512
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return size, nil
}

// shown is a path without the container's name for the app's folder.
func (j fileJob) shown(path string) string {
	if rel, err := filepath.Rel(j.Dir, path); err == nil {
		return rel
	}
	return path
}

// copier copies files and folders with everything a file has beside its
// contents: owner, mode, times, extended attributes and with them ACLs, holes,
// and the names that share one file, in whichever of the folders it copies.
// Sockets are left out: they belong to a process that has ended.
type copier struct {
	ctx    context.Context
	linked map[inode]string
}

func newCopier(ctx context.Context) *copier {
	return &copier{ctx: ctx, linked: map[inode]string{}}
}

func (c *copier) copy(from, to string) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	st := statOf(info)
	if !info.IsDir() && st.Nlink > 1 {
		if first, ok := c.linked[inodeOf(info)]; ok {
			return os.Link(first, to)
		}
		c.linked[inodeOf(info)] = to
	}
	switch info.Mode().Type() {
	case fs.ModeDir:
		if err := os.Mkdir(to, 0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(from)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := c.copy(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
				return err
			}
		}
	case 0:
		if err := c.contents(from, to, info.Size()); err != nil {
			return fmt.Errorf("copy %s: %w", from, err)
		}
	case fs.ModeSymlink:
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, to); err != nil {
			return err
		}
	case fs.ModeSocket:
		return nil
	default: // a named pipe or a device
		if err := unix.Mknod(to, uint32(st.Mode), int(st.Rdev)); err != nil {
			return &fs.PathError{Op: "mknod", Path: to, Err: err}
		}
	}
	return copyMeta(from, to, info)
}

// contents copies a file, and leaves out what was never written to it.
//
// It reads and writes on APFS too. A clone would take no time and no space there,
// but now and then, on a busy disk, the clone of a file that had just been written
// held a piece of some other file where the original reads as zeros.
func (c *copier) contents(from, to string, size int64) error {
	src, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := dst.Truncate(size); err != nil {
		return err
	}
	for at := int64(0); at < size; {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		end := size
		data, err := src.Seek(at, unix.SEEK_DATA)
		switch {
		case errors.Is(err, unix.ENXIO):
			return dst.Close() // a hole up to the end
		case err != nil:
			data = at // this filesystem does not say
		default:
			if end, err = src.Seek(data, unix.SEEK_HOLE); err != nil {
				return err
			}
		}
		end = min(end, data+64<<20, size) // so that a signal is not kept waiting
		if _, err := src.Seek(data, io.SeekStart); err != nil {
			return err
		}
		if _, err := dst.Seek(data, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(dst, src, end-data); err != nil {
			return err
		}
		at = end
	}
	return dst.Close()
}

// copyMeta gives a copy what the original has beside its contents. The order
// matters: a change of owner takes the set-user bit and the file's capabilities
// away, and anything written changes the times.
func copyMeta(from, to string, info fs.FileInfo) error {
	st := statOf(info)
	if err := os.Lchown(to, int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		if err := copyXattrs(from, to); err != nil {
			return fmt.Errorf("copy the extended attributes of %s: %w", from, err)
		}
		if err := chmod(to, uint32(st.Mode)&0o7777); err != nil {
			return &fs.PathError{Op: "chmod", Path: to, Err: err}
		}
	}
	atime, mtime := timesOf(st)
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, to, []unix.Timespec{atime, mtime}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return &fs.PathError{Op: "set the times of", Path: to, Err: err}
	}
	return nil
}

// chmod does not follow a link put where the copy was. Linux before 6.6 has no
// call for that, and a container may not be let use it, so then the link is only
// looked for first.
func chmod(path string, mode uint32) error {
	err := unix.Fchmodat(unix.AT_FDCWD, path, mode, unix.AT_SYMLINK_NOFOLLOW)
	if err != nil {
		var st unix.Stat_t
		if unix.Lstat(path, &st) == nil && st.Mode&unix.S_IFMT != unix.S_IFLNK {
			err = unix.Chmod(path, mode)
		}
	}
	return err
}

func copyXattrs(from, to string) error {
	names, err := listXattrs(from)
	if errors.Is(err, unix.ENOTSUP) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, name := range names {
		value, err := getXattr(from, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		// A new file may have been given it already, as an SELinux label is.
		if have, err := getXattr(to, name); err == nil && bytes.Equal(have, value) {
			continue
		}
		if err := unix.Lsetxattr(to, name, value, 0); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func listXattrs(path string) ([]string, error) {
	n, err := unix.Llistxattr(path, nil)
	if err != nil || n == 0 {
		return nil, err
	}
	buf := make([]byte, n)
	if n, err = unix.Llistxattr(path, buf); err != nil {
		return nil, err
	}
	return strings.FieldsFunc(string(buf[:n]), func(r rune) bool { return r == 0 }), nil
}

func getXattr(path, name string) ([]byte, error) {
	n, err := unix.Lgetxattr(path, name, nil)
	if err != nil || n == 0 {
		return nil, err
	}
	buf := make([]byte, n)
	n, err = unix.Lgetxattr(path, name, buf)
	return buf[:max(n, 0)], err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return toDisk(d)
}

// diskFree is what this user may still write on the disk that holds dir.
func diskFree(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// giveTo makes a file belong to whoever owns the folder it is for. With sudo it
// would otherwise be root's, and the user who installed the app could neither
// read it nor run the next update.
func giveTo(path, folder string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(folder)
	if err != nil {
		return err
	}
	return os.Lchown(path, int(statOf(info).Uid), int(statOf(info).Gid))
}
