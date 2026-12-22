package install

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Higangssh/homebutler/internal/composefile"
	"github.com/Higangssh/homebutler/internal/util"
)

// appKeyVar is the variable a Laravel app reads its encryption key from.
const appKeyVar = "APP_KEY"

// appKey is the APP_KEY to write for an app that needs one: the one its
// compose file here has already, since what is encrypted with it cannot be
// read with another, or a new one when there is none.
//
// A compose file that has a key this cannot read is an error, and the file is
// left alone: replacing it would lose the key. No error here holds a key.
func appKey(app App, composeFile string) (string, error) {
	key, err := composefile.Env(composeFile, app.ContainerName(), appKeyVar)
	if util.IsPermissionError(err) {
		return "", util.NewHintError("cannot read "+composeFile+", which holds "+app.Name+"'s "+appKeyVar, err, "sudo homebutler install "+app.Name)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("could not read %s from the compose file of the %s that is installed, and a new one would make its encrypted data unreadable: %w. "+
			"Write the key itself into %s, or move that file away to start with a new one", appKeyVar, app.Name, err, composeFile)
	}
	if key != "" {
		return key, nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("could not generate %s: %w", appKeyVar, err)
	}
	return "base64:" + base64.StdEncoding.EncodeToString(raw), nil
}

// inDoubleQuotes escapes s for a double-quoted YAML string that compose reads.
var inDoubleQuotes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`).Replace

// writeSecretCompose writes a compose file that holds a key: readable by its
// owner only, and by way of a file beside it, because the one it replaces may
// be the only place the key is kept.
func writeSecretCompose(composeFile string, content []byte) error {
	f, err := os.CreateTemp(filepath.Dir(composeFile), ".docker-compose-*.yml") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// With sudo the file would become root's, and whoever installed the app
	// before could not read it any more.
	if old, statErr := os.Stat(composeFile); statErr == nil {
		if uid, gid, ok := fileOwner(old); ok && uid != os.Geteuid() {
			if err := os.Chown(f.Name(), uid, gid); err != nil && !util.IsPermissionError(err) {
				return err
			}
		}
	}
	return os.Rename(f.Name(), composeFile)
}
