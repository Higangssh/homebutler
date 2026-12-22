//go:build windows

package backup

// syncDir does nothing: Windows has no sync for a folder.
func syncDir(string) error { return nil }
