//go:build !darwin

package service

import "time"

// processStart is only needed for launchd, which only runs on macOS.
func processStart(int) time.Time { return time.Time{} }
