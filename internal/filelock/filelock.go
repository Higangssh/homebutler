// Package filelock is the operating system's exclusive lock on an open file:
// flock, or LockFileEx on Windows. A process that dies lets go of it without
// anyone cleaning up.
package filelock

import "errors"

// Held says whether an error from Try is that somebody else has the lock. Any
// other error is that this file cannot be locked, as on a network home
// without a lock service, and trying again will not change it.
func Held(err error) bool { return errors.Is(err, errHeld) }
