package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Higangssh/homebutler/internal/composefile"
)

// drillSettings is what docker run gets from the compose file in the archive:
// the user hc.User asks for, and the variables hc.Env and hc.OwnerEnv name. One
// of hc.Env that the archive does not have fails the drill, and says so: the
// app would not start from a restore either.
//
// Those are secrets, so they go in a file in the drill's own folder,
// which only this user can open and which is removed with it, and not on a
// command line anybody can list.
func drillSettings(svc *ServiceInfo, hc HealthCheck, mountDir, extractedDir string) ([]string, error) {
	composeDir := filepath.Join(extractedDir, "compose")
	var args []string
	if hc.User {
		user, err := fromCompose(composeDir, "user", func(path string) (string, error) {
			return composefile.User(path, svc.Name)
		})
		if err != nil {
			return nil, err
		}
		if user != "" {
			args = append(args, "--user", user)
		}
	}
	var file strings.Builder
	for _, name := range hc.OwnerEnv {
		// Without it the app works, and cleanup removes what is not ours.
		if value, _ := fromCompose(composeDir, name, func(path string) (string, error) {
			return composefile.Env(path, svc.Name, name)
		}); value != "" {
			fmt.Fprintf(&file, "%s=%s\n", name, value)
		}
	}
	for _, name := range hc.Env {
		value, err := fromCompose(composeDir, name, func(path string) (string, error) {
			return composefile.Env(path, svc.Name, name)
		})
		if err != nil {
			return nil, err
		}
		if value == "" {
			return nil, fmt.Errorf("%s does not start without %s, and the compose files in this archive do not have it", svc.Name, name)
		}
		fmt.Fprintf(&file, "%s=%s\n", name, value)
	}
	if file.Len() == 0 {
		return args, nil
	}
	f, err := os.CreateTemp(mountDir, "drill-*.env") // 0600
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(file.String())
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	return append(args, "--env-file", f.Name()), nil
}

// removeDrillData removes a drill's copy of an app's data. An image can have
// given it to a user of its own, and then only root may remove it, which a
// container is. What is left all the same is named, since it is a full copy.
func removeDrillData(dir string) {
	if os.RemoveAll(dir) == nil {
		return
	}
	_, err := newJob(context.Background(), "drill", dir).helper(helperRun{
		mounts: []string{dir + ":/drill"},
		script: helperWatchdog + `find /drill -mindepth 1 -maxdepth 1 -exec rm -rf {} +`,
	})
	if rmErr := os.RemoveAll(dir); rmErr == nil {
		return
	} else if err == nil {
		err = rmErr
	}
	fmt.Fprintf(os.Stderr, "warning: the drill's copy of the data is still in %s, remove it with sudo: %v\n", dir, err)
}

// fromCompose asks every file under dir until one has the value: they are in a
// folder per project, or all in one as 1.14.1 and earlier wrote them. The error
// of a file that could not be read is the answer only when no other has it.
func fromCompose(dir, what string, ask func(path string) (string, error)) (value string, err error) {
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".env") {
			return walkErr
		}
		v, askErr := ask(path)
		switch {
		case v != "":
			value = v
			return fs.SkipAll
		case askErr != nil && !errors.Is(askErr, composefile.ErrNoService):
			err = fmt.Errorf("read %s from the archive's compose files: %w", what, trimPath(askErr, dir))
		}
		return nil
	})
	if value != "" {
		return value, nil
	}
	if walkErr != nil && !errors.Is(walkErr, fs.ErrNotExist) {
		return "", walkErr
	}
	return "", err
}

// trimPath takes the drill's temporary folder out of an error, which is gone
// by the time somebody reads it.
func trimPath(err error, dir string) error {
	return errors.New(strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), ""))
}
