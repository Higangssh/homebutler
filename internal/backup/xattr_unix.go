//go:build linux || darwin

package backup

import (
	"strings"

	"golang.org/x/sys/unix"
)

// copyXattrs copies what a directory carries beside its mode: the SELinux
// label a container may only read it by, and the default ACL its new files
// take. Restore used to write into the old directory and so kept them; the
// directory that replaces it has to be given them.
//
// What cannot be read or set is left out. A filesystem without them is normal,
// and a user who may not set one could not have done so before either.
func copyXattrs(from, to string) {
	size, err := unix.Listxattr(from, nil)
	if err != nil || size <= 0 {
		return
	}
	names := make([]byte, size)
	if size, err = unix.Listxattr(from, names); err != nil {
		return
	}
	for _, name := range strings.Split(strings.Trim(string(names[:size]), "\x00"), "\x00") {
		if name == "" {
			continue
		}
		n, err := unix.Getxattr(from, name, nil)
		if err != nil {
			continue
		}
		value := make([]byte, n)
		if n > 0 {
			if n, err = unix.Getxattr(from, name, value); err != nil {
				continue
			}
		}
		_ = unix.Setxattr(to, name, value[:n], 0)
	}
}
