package backup

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

// manifestReadBudget is how much of an archive, uncompressed, ReadManifest
// reads looking for the manifest before giving up. The manifest is written
// beside the volume copies and tar puts entries in the order the directory
// lists them, so it can come after gigabytes of volume data. A question
// doctor asks on every run must not cost a full decompression of the newest
// archive; past the budget the answer is "unknown", and callers fall back to
// what they did without it.
var manifestReadBudget int64 = 256 << 20

// ErrManifestTooDeep is that "unknown". The archive can be a good one.
var ErrManifestTooDeep = errors.New("manifest not found within the read budget")

type manifestKey struct {
	path string
	size int64
	mod  time.Time
}

// An archive does not change once written, so what it holds is read once per
// process. The key carries size and time so a file replaced under the same
// name is read again.
var manifestCache sync.Map // manifestKey -> *Manifest

// ArchiveApps returns the compose services an archive holds, from its
// manifest, without extracting anything.
func ArchiveApps(archivePath string) ([]string, error) {
	m, err := ReadManifest(archivePath)
	if err != nil {
		return nil, err
	}
	apps := make([]string, 0, len(m.Services))
	for _, svc := range m.Services {
		apps = append(apps, svc.Name)
	}
	return apps, nil
}

// ReadManifest reads an archive's manifest without extracting anything. It is
// shared by whoever asks, and not to be changed. Whoever can write to the folder
// can have written what it says.
func ReadManifest(archivePath string) (*Manifest, error) {
	info, err := os.Stat(archivePath)
	if err != nil {
		return nil, err
	}
	key := manifestKey{archivePath, info.Size(), info.ModTime()}
	if v, ok := manifestCache.Load(key); ok {
		return v.(*Manifest), nil
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", archivePath, err)
	}
	defer gz.Close()

	budget := &io.LimitedReader{R: gz, N: manifestReadBudget}
	tr := tar.NewReader(budget)
	for {
		hdr, err := tr.Next()
		if err != nil {
			if budget.N <= 0 {
				return nil, ErrManifestTooDeep
			}
			if errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("no manifest.json in %s", archivePath)
			}
			return nil, fmt.Errorf("read %s: %w", archivePath, err)
		}
		// The archive's own manifest is at its top, or one folder down; a
		// file of that name deeper in is somebody's data.
		name := strings.Trim(path.Clean(hdr.Name), "/")
		if path.Base(name) != "manifest.json" || strings.Count(name, "/") > 1 || hdr.Typeflag != tar.TypeReg {
			continue
		}
		var m Manifest
		if err := json.NewDecoder(io.LimitReader(tr, 4<<20)).Decode(&m); err != nil {
			return nil, fmt.Errorf("read the manifest in %s: %w", archivePath, err)
		}
		manifestCache.Store(key, &m)
		return &m, nil
	}
}
