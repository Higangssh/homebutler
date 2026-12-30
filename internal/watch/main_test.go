package watch

import (
	"os"
	"testing"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/testhome"
)

// No test here asks the docker of this machine what other users' jobs hold.
func init() { deliberate.SharedHolds = func() ([]deliberate.SharedHold, error) { return nil, nil } }

// Alerts that cannot be sent are kept in this user's home.
func TestMain(m *testing.M) { os.Exit(testhome.Run(m)) }
