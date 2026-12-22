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

	"github.com/Higangssh/homebutler/internal/util"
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
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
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
	if err := gz.Close(); err != nil {
		return err
	}
	return out.Close()
}

// restoreFile puts a single-file mount back as the file it was.
//
// The payload was built by whoever built the archive, and only target was
// permitted, so nothing in it chooses a name: it must hold one regular file,
// and that file is written to target. Unpacking it into target's folder would
// let a second member write beside it.
func restoreFile(payload, target, sourceArchive string) error {
	if info, err := os.Lstat(target); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%s was a file when it was backed up and is not one now; move it away and restore again", target)
	}
	f, err := os.Open(payload)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("read archive %s: %w", payload, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	hdr, err := tr.Next()
	if err != nil {
		return fmt.Errorf("read archive %s: %w", payload, err)
	}
	if hdr.Typeflag != tar.TypeReg {
		return fmt.Errorf("archive %s: %q is not a regular file", payload, hdr.Name)
	}

	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fileHint(target, sourceArchive, err)
	}
	// Written beside the target and renamed over it, so a restore that stops
	// half way leaves the file that was there.
	tmp, err := os.CreateTemp(dir, ".homebutler-restore-*")
	if err != nil {
		return fileHint(target, sourceArchive, err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := io.Copy(tmp, tr); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	if _, err := tr.Next(); err != io.EOF {
		if err == nil {
			err = errors.New("it holds more than one file")
		}
		return fmt.Errorf("archive %s: %w", payload, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	if err := applyMetadata(tmp.Name(), hdr.ModTime, hdr.Uid, hdr.Gid, os.Geteuid() == 0); err != nil {
		return err
	}
	// After the owner: changing it clears bits from the mode.
	if err := os.Chmod(tmp.Name(), hdr.FileInfo().Mode().Perm()); err != nil {
		return fmt.Errorf("set mode on %s: %w", target, err)
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return fmt.Errorf("replace %s: %w", target, err)
	}
	return nil
}

func fileHint(target, sourceArchive string, err error) error {
	if util.IsPermissionError(err) {
		return util.NewHintError("cannot write "+target, err, "sudo homebutler restore "+util.ShellQuote(sourceArchive)+" --allow-bind "+util.ShellQuote(target))
	}
	return fmt.Errorf("write %s: %w", target, err)
}

// payloadStem is a payload's file name without its ending.
func payloadStem(payload string) string {
	return strings.TrimSuffix(filepath.Base(payload), archiveSuffix)
}
