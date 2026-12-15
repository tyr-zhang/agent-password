package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// held is what a test archive holds: a regular file, a directory, or a link.
type held struct {
	name string
	body string
	dir  bool
	link string
}

// customArchive is an archive for this system holding exactly what is listed.
func customArchive(t *testing.T, entries ...held) []byte {
	t.Helper()
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		for _, entry := range entries {
			header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
			if entry.dir {
				header.Name += "/"
				header.SetMode(os.ModeDir | 0o755)
			} else {
				header.SetMode(0o755)
			}
			w, err := zw.CreateHeader(header)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(entry.body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Mode: 0o755, Size: int64(len(entry.body)), Typeflag: tar.TypeReg}
		switch {
		case entry.dir:
			header.Typeflag, header.Size = tar.TypeDir, 0
		case entry.link != "":
			header.Typeflag, header.Size, header.Linkname = tar.TypeSymlink, 0, entry.link
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// anArchive writes an archive for this system to disk and returns its path.
func anArchive(t *testing.T, body []byte) string {
	t.Helper()
	asset, err := AssetName("v1.1.0", runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), asset)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnpackTakesTheOneBinary(t *testing.T) {
	path := anArchive(t, customArchive(t, held{name: binaryName(), body: "the binary"}))
	var out bytes.Buffer
	if err := Unpack(path, binaryName(), &out, 1<<20); err != nil {
		t.Fatal(err)
	}
	if out.String() != "the binary" {
		t.Errorf("unpacked %q", out.String())
	}
}

func TestUnpackRefusesAnythingElse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		archive  func(t *testing.T) []byte
		max      int64
		tarOnly  bool // zip has no way to hold a link
		mayWrite bool // bytes may arrive before the size cap says no
	}{
		{"a second file", func(t *testing.T) []byte {
			return customArchive(t, held{name: binaryName(), body: "one"}, held{name: "extra", body: "two"})
		}, 1 << 20, false, false},
		{"the binary under another name", func(t *testing.T) []byte {
			return customArchive(t, held{name: "not-it" + exeSuffix, body: "one"})
		}, 1 << 20, false, false},
		{"an empty archive", func(t *testing.T) []byte {
			return customArchive(t)
		}, 1 << 20, false, false},
		{"a path in front of the name", func(t *testing.T) []byte {
			return customArchive(t, held{name: "./" + binaryName(), body: "one"})
		}, 1 << 20, false, false},
		{"a directory next to it", func(t *testing.T) []byte {
			return customArchive(t, held{name: binaryName(), body: "one"}, held{name: "dir/", dir: true})
		}, 1 << 20, false, false},
		{"a link in its place", func(t *testing.T) []byte {
			return customArchive(t, held{name: binaryName(), link: "/etc/passwd"})
		}, 1 << 20, true, false},
		{"a binary larger than allowed", func(t *testing.T) []byte {
			return customArchive(t, held{name: binaryName(), body: "more than four bytes"})
		}, 4, false, true},
		{"a truncated archive", func(t *testing.T) []byte {
			body := customArchive(t, held{name: binaryName(), body: "the binary"})
			return body[:len(body)/2]
		}, 1 << 20, false, false},
		{"not an archive", func(t *testing.T) []byte {
			return []byte("<html>a login page</html>")
		}, 1 << 20, false, false},
		{"an extension no release has", func(t *testing.T) []byte {
			return []byte("x")
		}, 1 << 20, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.tarOnly && runtime.GOOS == "windows" {
				t.Skip("a zip archive cannot hold a link")
			}
			asset, _ := AssetName("v1.1.0", runtime.GOOS, runtime.GOARCH)
			if tc.name == "an extension no release has" {
				asset = asset[:len(asset)-len(".tar.gz")] + ".rar"
			}
			path := filepath.Join(t.TempDir(), asset)
			if err := os.WriteFile(path, tc.archive(t), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := Unpack(path, binaryName(), &out, tc.max)
			if !errors.Is(err, ErrArchive) {
				t.Fatalf("want ErrArchive, got %v", err)
			}
			if !tc.mayWrite && out.Len() != 0 {
				t.Errorf("a refused archive still wrote %q", out.String())
			}
		})
	}
}
