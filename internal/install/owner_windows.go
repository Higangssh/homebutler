//go:build windows

package install

import "io/fs"

// fileOwner has no answer on Windows, where nobody is uid 0 either.
func fileOwner(fs.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
