//go:build !windows

package upgrade

import (
	"errors"
	"io"
	"io/fs"
	"os"
)

// exeSuffix is what a file needs to be runnable; nothing on a unix system.
const exeSuffix = ""

// PreviousPath is where the binary being replaced is kept, for putting back
// by hand. Each upgrade replaces the previous one.
func (t Target) PreviousPath() string { return t.Path + ".prev" }

// Swap puts staged in place of the target with one rename: there is never a
// moment without a binary, and the daemon still running the old file keeps
// its own open copy. The file being replaced is kept first, as a hard link
// to it where the filesystem allows that and as a copy where it does not.
func (t Target) Swap(staged string) error {
	prev := t.PreviousPath()
	if err := os.Remove(prev); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Link(t.Path, prev); err != nil {
		if err := copyFile(t.Path, prev, t.Mode); err != nil {
			return err
		}
	}
	if err := os.Rename(staged, t.Path); err != nil {
		return err
	}
	// The rename is on disk once the directory entry is.
	if dir, err := os.Open(t.Dir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func copyFile(from, to string, mode fs.FileMode) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(to)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(to)
		return err
	}
	return nil
}
