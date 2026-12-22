package chat

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Higangssh/homebutler/internal/appendfile"
)

// stateMax is far more than a state file ever holds.
const stateMax = 4096

// readState reads a small file this package wrote. The path is opened as the
// audit log is, so a planted link cannot make it read another file and a pipe
// cannot hang it. what is the file in an error, as in "a digest state file".
func readState(path, what string) ([]byte, error) {
	f, err := appendfile.OpenNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("%s %w", path, appendfile.OpenError(err, auditName))
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > stateMax {
		return nil, fmt.Errorf("%s is %d bytes, too large to be %s", path, info.Size(), what)
	}
	return io.ReadAll(io.LimitReader(f, stateMax))
}

// writeState writes data to a temporary file 0600 beside path and renames it
// over path, so a crash leaves the old state or the new one.
func writeState(path, pattern string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(append(data, '\n'))
	if werr == nil {
		werr = f.Chmod(0o600)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

// overwriteState writes data over old inside the file at path, for when
// writeState has no room or no right to make a file. It takes no more space
// than old did, and changes nothing if the file holds anything else. Spaces
// fill what is left, so that it is one write and the file stays JSON.
func overwriteState(path string, old, data []byte) error {
	f, err := appendfile.OpenNoFollow(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	held, err := io.ReadAll(io.LimitReader(f, stateMax))
	if err != nil {
		return err
	}
	if !bytes.Equal(bytes.TrimRight(held, " \n"), old) || len(data) > len(old) {
		return errors.New("it holds something else")
	}
	line := append(bytes.Clone(data), bytes.Repeat([]byte(" "), len(old)-len(data))...)
	if _, err := f.WriteAt(line, 0); err != nil {
		return err
	}
	return f.Sync()
}
