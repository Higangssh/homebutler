package watch

import "github.com/Higangssh/homebutler/internal/deliberate"

// No test here asks the docker of this machine what other users' jobs hold.
func init() { deliberate.SharedHolds = func() ([]deliberate.SharedHold, error) { return nil, nil } }
