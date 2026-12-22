package main

import (
	"fmt"
	"os"

	"github.com/Higangssh/homebutler/cmd"
	"github.com/Higangssh/homebutler/internal/update"
)

var (
	version   = "dev"
	buildDate = "unknown"
)

func main() {
	if code, mine := update.FileHelper(os.Args[1:]); mine {
		os.Exit(code)
	}
	if err := cmd.Execute(version, buildDate); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(cmd.ExitCode(err))
	}
}
