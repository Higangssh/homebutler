//go:build !linux && !darwin

package backup

func copyXattrs(string, string) {}
