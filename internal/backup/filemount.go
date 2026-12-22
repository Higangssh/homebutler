package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// packFile archives one file as a payload with that file as its only member.
//
// A file that is being written to can change length between being measured and
// being read, and tar needs the length first. That is worth another try, not
// the whole backup.
func packFile(ctx context.Context, source, payload string) error {
	var err error
	for range 3 {
		if err = packFileOnce(ctx, source, payload); !errors.Is(err, io.ErrUnexpectedEOF) {
			return err
		}
	}
	return fmt.Errorf("%s kept getting shorter while it was read", source)
}

func packFileOnce(ctx context.Context, source, payload string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	hdr, err := memberHeader(info, filepath.Base(source))
	if err != nil {
		return err
	}

	out, err := os.Create(payload)
	if err != nil {
		return err
	}
	defer out.Close()
	var to io.WriteCloser = out
	if strings.HasSuffix(payload, ".gz") {
		to = gzip.NewWriter(out)
	}
	tw := tar.NewWriter(to)
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	// Only the length that was measured: a log that grew meanwhile is archived
	// as it was when it was opened.
	n, err := io.Copy(tw, io.LimitReader(ctxReader{ctx, in}, info.Size()))
	if err != nil {
		return err
	}
	if n != info.Size() {
		return io.ErrUnexpectedEOF
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if to != out {
		if err := to.Close(); err != nil {
			return err
		}
	}
	return out.Close()
}

// unpackFile writes the one file a payload holds to dest, where there is nothing
// yet, and reads the payload to its checksum.
//
// The payload was built by whoever built the archive, and only the file it is
// for was permitted, so nothing in it chooses a name: it must hold one regular
// file. Unpacking it into a folder would let a second member write beside it.
//
// made, when set, is called once dest exists and is empty. lostOwner is called
// with the file's owner when this user cannot give it back, and lostGroup with
// its group.
func unpackFile(ctx context.Context, payload, dest string, made func(), lostOwner, lostGroup func(id int)) error {
	f, err := os.Open(payload)
	if err != nil {
		return err
	}
	defer f.Close()
	bad := func(err error) error { return fmt.Errorf("read archive %s: %w", payload, err) }
	gz, err := gzip.NewReader(ctxReader{ctx, f})
	if err != nil {
		return bad(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	hdr, err := tr.Next()
	if err != nil {
		return bad(err)
	}
	if hdr.Typeflag != tar.TypeReg {
		return bad(fmt.Errorf("%q is not a regular file", hdr.Name))
	}

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if made != nil {
		made()
	}
	if _, err := io.Copy(out, tr); err != nil {
		return fmt.Errorf("write %s: %w", dest, err)
	}
	if _, err := tr.Next(); err != io.EOF {
		if err == nil {
			err = errors.New("it holds more than one file")
		}
		return bad(err)
	}
	if err := readToChecksum(gz); err != nil {
		return bad(err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("write %s: %w", dest, err)
	}

	asRoot := os.Geteuid() == 0
	if !asRoot && lostOwner != nil && hdr.Uid != os.Geteuid() {
		lostOwner(hdr.Uid)
	}
	if !asRoot && !giveGroup(dest, hdr.Gid) && lostGroup != nil {
		lostGroup(hdr.Gid)
	}
	mode := hdr.FileInfo().Mode()
	if asRoot {
		mode &= os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky
	} else {
		mode = mode.Perm()
	}
	if err := applyMetadata(dest, hdr.ModTime, hdr.Uid, hdr.Gid, asRoot); err != nil {
		return err
	}
	// After the owner: changing it clears bits from the mode.
	if err := os.Chmod(dest, mode); err != nil {
		return fmt.Errorf("set mode on %s: %w", dest, err)
	}
	return nil
}

// payloadStem is a payload's file name without its ending.
func payloadStem(payload string) string {
	return strings.TrimSuffix(filepath.Base(payload), archiveSuffix)
}
