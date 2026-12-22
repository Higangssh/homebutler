// Package filelock is the operating system's exclusive lock on an open file:
// flock, or LockFileEx on Windows. A process that dies lets go of it without
// anyone cleaning up.
package filelock
