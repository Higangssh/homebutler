package server

import (
	"os"
	"testing"

	"github.com/Higangssh/homebutler/internal/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Run(m)) }
