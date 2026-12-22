//go:build windows

package install

import (
	"io/fs"
	"os"
)

func openPlain(path string, flag int) (*os.File, error) { return os.OpenFile(path, flag, 0o600) }

// Another user's apps are not locked here: a folder in their profile cannot be
// opened without being an administrator, and then through links.
func openTheirs(string) (*os.File, error) { return nil, fs.ErrNotExist }

func openLockOf(string) (*os.File, error) { return nil, fs.ErrNotExist }

// keepToOwner has nothing to do: a profile is closed to other users.
func keepToOwner(*os.File, string) {}
