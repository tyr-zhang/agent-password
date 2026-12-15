package upgrade

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// Unpack writes the one binary a release archive holds to w. The archive must
// hold that file, plain and within the cap, and nothing else. No name taken
// from the archive is ever used as a path, and no size from it is trusted, so
// a tampered archive cannot say where or how much is written.
func Unpack(archive, name string, w io.Writer, max int64) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	switch {
	case strings.HasSuffix(archive, ".tar.gz"), strings.HasSuffix(archive, ".tgz"):
		return unpackTar(f, name, w, max)
	case strings.HasSuffix(archive, ".zip"):
		return unpackZip(f, archive, name, w, max)
	}
	return fmt.Errorf("%w: %s is neither a tar.gz nor a zip archive", ErrArchive, path.Base(archive))
}

func unpackTar(f *os.File, name string, w io.Writer, max int64) error {
	// A tar archive is a stream, so whether it holds nothing but the binary
	// is known only at its end. It is read through once before anything is
	// written, and the file is then read again for the binary itself.
	if err := scanTar(f, name, max); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	tr := tar.NewReader(zr)
	if _, err := tr.Next(); err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	return copyWithin(w, tr, max)
}

// scanTar reads a tar archive to its end and refuses it unless its first
// entry is the one plain file and it has no other.
func scanTar(f *os.File, name string, max int64) error {
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	tr := tar.NewReader(zr)
	header, err := tr.Next()
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: no %s in the archive", ErrArchive, name)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	// A path in front of the name is still not the name: nothing taken from
	// an archive is trusted, not even where it says it is.
	if header.Name != name || header.Typeflag != tar.TypeReg {
		return fmt.Errorf("%w: unexpected entry %q", ErrArchive, header.Name)
	}
	if header.Size > max {
		return fmt.Errorf("%w: the binary is larger than allowed", ErrArchive)
	}
	switch _, err := tr.Next(); {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return fmt.Errorf("%w: %v", ErrArchive, err)
	default:
		return fmt.Errorf("%w: unexpected entry %q", ErrArchive, header.Name)
	}
}

func unpackZip(f *os.File, archive, name string, w io.Writer, max int64) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	var entry *zip.File
	for _, file := range zr.File {
		if entry != nil || file.Name != name || file.FileInfo().IsDir() {
			return fmt.Errorf("%w: unexpected entry %q", ErrArchive, file.Name)
		}
		entry = file
	}
	if entry == nil {
		return fmt.Errorf("%w: no %s in the archive", ErrArchive, name)
	}
	rc, err := entry.Open()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	defer rc.Close()
	return copyWithin(w, rc, max)
}

// copyWithin copies at most max bytes and reports a larger input as an error.
func copyWithin(w io.Writer, r io.Reader, max int64) error {
	n, err := io.Copy(w, io.LimitReader(r, max+1))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	if n > max {
		return fmt.Errorf("%w: the binary is larger than allowed", ErrArchive)
	}
	return nil
}
