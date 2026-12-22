//go:build windows

package install

import (
	"io/fs"
	"os"
)

// Another user's apps are not locked here: a folder in their profile cannot be
// opened without being an administrator, and then through links.
func openTheirs(string) (*os.File, error) { return nil, fs.ErrNotExist }

func openLockOf(string, string) (*os.File, error) { return nil, fs.ErrNotExist }
