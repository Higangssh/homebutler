//go:build !windows

package backup

import "os"

// syncDir makes a rename in dir survive a power cut. Syncing the file covers
// its contents; the name belongs to the folder.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
