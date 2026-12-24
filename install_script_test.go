package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// install.sh put whatever it had downloaded in place. This runs it with a curl
// that answers from a folder, and with its folders moved under the test's own,
// so nothing is fetched and nothing outside is written to.
func TestInstallScriptChecksTheDownload(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("install.sh is for Linux and macOS")
	}
	script, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	zipped := gzip.NewWriter(&archive)
	files := tar.NewWriter(zipped)
	binary := []byte("#!/bin/sh\necho new\n")
	if err := files.WriteHeader(&tar.Header{Name: "homebutler", Mode: 0o755, Size: int64(len(binary))}); err != nil {
		t.Fatal(err)
	}
	if _, err := files.Write(binary); err != nil {
		t.Fatal(err)
	}
	if files.Close() != nil || zipped.Close() != nil {
		t.Fatal("could not write the archive")
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
	name := fmt.Sprintf("homebutler_9.9.9_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)

	for _, c := range []struct {
		name, checksums, hasher string
		want                    string // "" when it installs
	}{
		{"right", "00  other.tar.gz\n" + sum + "  " + name + "\n", "", ""},
		{"right, with shasum", sum + "  " + name + "\n", "shasum", ""},
		{"right, with sha256sum", sum + "  " + name + "\n", "sha256sum", ""},
		{"wrong", strings.Repeat("0", 64) + "  " + name + "\n", "", "is wrong"},
		{"another file's", sum + "  " + name + ".sbom\n", "", "has no line for"},
		{"no checksums.txt", "", "", "cannot be checked"},
		{"nothing to check with", sum + "  " + name + "\n", "none", "Neither sha256sum nor shasum"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(path string, content []byte, mode os.FileMode) string {
				path = filepath.Join(dir, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, content, mode); err != nil {
					t.Fatal(err)
				}
				return path
			}
			write("web/latest", []byte("  \"tag_name\": \"v9.9.9\",\n"), 0o644)
			write("web/"+name, archive.Bytes(), 0o644)
			if c.checksums != "" {
				write("web/checksums.txt", []byte(c.checksums), 0o644)
			}
			// The last part of the address is the file; none is a 404.
			write("bin/curl", []byte(`#!/bin/sh
out=/dev/stdout
while [ $# -gt 0 ]; do
  case $1 in -o) out=$2; shift ;; http*) url=$1 ;; esac
  shift
done
[ -f "$WEB/${url##*/}" ] || exit 22
cat "$WEB/${url##*/}" > "$out"
`), 0o755)
			write("bin/sudo", []byte("#!/bin/sh\nexit 1\n"), 0o755)

			// Only what the script needs, so the hasher is the one of the case.
			tools := []string{"sh", "uname", "tr", "grep", "sed", "mktemp", "rm", "tar", "gzip", "awk", "mv", "chmod", "cat", "mkdir", "basename"}
			switch c.hasher {
			case "":
				tools = append(tools, "sha256sum", "shasum")
			case "none":
			default:
				if _, err := exec.LookPath(c.hasher); err != nil {
					t.Skipf("no %s here", c.hasher)
				}
				tools = append(tools, c.hasher)
			}
			for _, tool := range tools {
				if path, err := exec.LookPath(tool); err == nil {
					if err := os.Symlink(path, filepath.Join(dir, "bin", tool)); err != nil {
						t.Fatal(err)
					}
				}
			}

			target := write("usr/bin/homebutler", []byte("old"), 0o755)
			moved := strings.NewReplacer("/usr/local/bin", filepath.Dir(target), "/opt/homebrew/bin", dir+"/brew").Replace(string(script))
			if strings.Contains(moved, "/usr/local") || strings.Contains(moved, "/opt/") {
				t.Fatal("the script writes to a folder this test did not move")
			}
			cmd := exec.Command(filepath.Join(dir, "bin/sh"), write("install.sh", []byte(moved), 0o644))
			cmd.Env = []string{"HOME=" + filepath.Join(dir, "home"), "PATH=" + filepath.Join(dir, "bin"), "WEB=" + filepath.Join(dir, "web"), "TMPDIR=" + dir}
			out, err := cmd.CombinedOutput()

			got, readErr := os.ReadFile(target)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if c.want == "" {
				if err != nil || string(got) != string(binary) {
					t.Errorf("%v, installed %q\n%s", err, got, out)
				}
				return
			}
			if err == nil || string(got) != "old" || !strings.Contains(string(out), c.want) || !strings.Contains(string(out), "Nothing was installed") {
				t.Errorf("%v, and the binary is %q\n%s", err, got, out)
			}
			if _, err := os.Stat(filepath.Join(dir, "home")); err == nil {
				t.Error("something was put in the home folder")
			}
			if left, _ := filepath.Glob(dir + "/tmp.*"); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}
