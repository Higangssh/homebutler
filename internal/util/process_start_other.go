//go:build !darwin && !linux

package util

import "time"

// ProcessStart is not known here.
func ProcessStart(int) time.Time { return time.Time{} }
