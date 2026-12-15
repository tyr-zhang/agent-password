//go:build windows

package upgrade

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// exeSuffix is what a file needs to be runnable on Windows.
const exeSuffix = ".exe"

// PreviousPath is where the binary being replaced is kept, for putting back
// by hand. Each upgrade replaces the previous one.
func (t Target) PreviousPath() string {
	return strings.TrimSuffix(t.Path, exeSuffix) + ".prev" + exeSuffix
}

// Swap cannot write over a running image on Windows. It renames the old
// binary out of the way, which Windows allows while it runs, renames the new
// one in, and puts the old one back when that fails.
func (t Target) Swap(staged string) error {
	prev := t.PreviousPath()
	if err := os.Remove(prev); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("upgrade: the previous binary %s is still running: %w", prev, err)
	}
	if err := os.Rename(t.Path, prev); err != nil {
		return err
	}
	if err := os.Rename(staged, t.Path); err != nil {
		if err := os.Rename(prev, t.Path); err != nil {
			return fmt.Errorf("upgrade: %w; the previous binary is at %s", err, prev)
		}
		return err
	}
	return nil
}
