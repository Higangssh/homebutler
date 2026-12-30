package notify

import (
	"os"
	"testing"

	"github.com/Higangssh/homebutler/internal/testhome"
)

// What could not be sent is kept in this user's home.
func TestMain(m *testing.M) { os.Exit(testhome.Run(m)) }
