package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// devices are the device nodes in the copy of a mount: how many, and the name of
// the first. err is set when the copy could not be read to its end.
type devices struct {
	first string
	n     int
	err   error
}

// warnDevices names the mounts that were archived with a device node in them. A
// restore refuses a bind mount with one, and with it everything it was asked for,
// before it changes anything, and a drill refuses a volume with one too. The owner
// has to hear of that while the data is still there to be backed up in another way.
func warnDevices(j *job, order []*mountCopy, volDir string) []string {
	var out []string
	for _, mc := range order {
		m := mc.mount
		if mc.leftOut != "" || (m.Type != "bind" && m.Type != "volume") {
			continue
		}
		found := mc.devices
		if found == nil {
			found = devicesIn(j.ctx, mountArchivePath(m, volDir))
		}
		if found.err != nil && !j.interrupted() {
			out = append(out, fmt.Sprintf("%s: the copy in this backup could not be read back (%v), so a restore may refuse it. Back up again", mountTarget(m), found.err))
		}
		if found.n == 0 {
			continue
		}
		what := found.first + ", which is a device"
		if found.n > 1 {
			what = fmt.Sprintf("%d devices, such as %s", found.n, found.first)
		}
		if m.Type == "volume" {
			out = append(out, fmt.Sprintf("%s holds %s. restore makes devices again, but backup drill refuses a volume with a device in it, so a drill of this app will fail", mountTarget(m), what))
			continue
		}
		out = append(out, fmt.Sprintf("%s holds %s. restore refuses an archive of a folder with a device in it, so this one cannot be restored as it is. Remove the device, or leave the folder out with --exclude %s, and back up again", m.Source, what, m.Source))
	}
	return out
}

// devicesIn reads what was archived, and not the folder it came from: a container
// may have read that for a user who cannot look into all of it.
func devicesIn(ctx context.Context, payload string) *devices {
	found := &devices{}
	f, err := os.Open(payload)
	if err != nil {
		found.err = err
		return found
	}
	defer f.Close()
	var from io.Reader = f // a tar reader skips the contents in a file
	if strings.HasSuffix(payload, ".gz") {
		if from, found.err = gzip.NewReader(ctxReader{ctx, f}); found.err != nil {
			return found
		}
	}
	tr := tar.NewReader(from)
	for ctx.Err() == nil {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return found
		}
		if err != nil {
			found.err = err
			return found
		}
		if hdr.Typeflag == tar.TypeChar || hdr.Typeflag == tar.TypeBlock {
			if found.n++; found.n == 1 {
				found.first = path.Clean(hdr.Name)
			}
		}
	}
	found.err = ctx.Err()
	return found
}
