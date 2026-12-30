//go:build !linux

package notify

import "time"

// sinceBoot is not known here, and the stored times are used as they are.
func sinceBoot() (id string, up time.Duration) { return "", 0 }
