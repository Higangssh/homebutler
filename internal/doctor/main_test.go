package doctor

import (
	"os"
	"testing"

	"github.com/Higangssh/homebutler/internal/testhome"
)

// The apps doctor asks about are the ones installed in this user's home.
func TestMain(m *testing.M) { os.Exit(testhome.Run(m)) }
