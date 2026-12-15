package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Target is the installed binary that an upgrade replaces, resolved to the
// real file behind any symlink it was started through. It is replaced in
// place, which keeps the path an autostart service holds valid.
type Target struct {
	Path string // the real file
	Dir  string // its directory, where the new file is staged
	Mode os.FileMode
}

func Locate(exe string) (Target, error) {
	if exe == "" {
		return Target{}, errors.New("upgrade: cannot tell where this binary is")
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return Target{}, err
	}
	st, err := os.Stat(real)
	if err != nil {
		return Target{}, err
	}
	if !st.Mode().IsRegular() {
		return Target{}, fmt.Errorf("upgrade: %s is not a regular file", real)
	}
	return Target{Path: real, Dir: filepath.Dir(real), Mode: st.Mode().Perm()}, nil
}

// Name is the file the release archive must hold.
func (t Target) Name() string { return filepath.Base(t.Path) }

// Writable says whether this process may replace the target. It is only
// asked once something will be replaced, so a report still works on an
// install the user cannot write to.
func (t Target) Writable() error {
	// Replacing a binary as root leaves a root-owned file and restarts a
	// service of root's, not of the user who installed it.
	if os.Geteuid() == 0 {
		return ErrRoot
	}
	probe, err := os.CreateTemp(t.Dir, ".agent-pwd-probe-*")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotWritable, err)
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

// Stage writes what fill produces to a new executable in the target's
// directory and returns its path. Staging on the same filesystem is what
// makes the rename over the target atomic.
func (t Target) Stage(fill func(w io.Writer) error) (string, error) {
	f, err := os.CreateTemp(t.Dir, ".agent-pwd-*"+exeSuffix)
	if err != nil {
		return "", err
	}
	staged := f.Name()
	if err := fill(f); err != nil {
		_ = f.Close()
		_ = os.Remove(staged)
		return "", err
	}
	if err := f.Chmod(0o755); err != nil {
		_ = f.Close()
		_ = os.Remove(staged)
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(staged)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(staged)
		return "", err
	}
	return staged, nil
}

// VersionProbe runs a staged binary and requires it to report the version it
// is about to be installed as. It is a variable so that tests in other
// packages, whose staged file is not a real release, can stand in for it.
var VersionProbe = probe

// probe runs a staged binary and requires it to report the version it is
// about to be installed as. It runs while the installed binary is still
// intact, so a release that cannot run on this system is turned away before
// anything on disk changes.
func probe(path, want string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--lang", "en", "version").Output()
	if err != nil {
		return fmt.Errorf("%w: %s did not run: %v", ErrSmokeTest, filepath.Base(path), err)
	}
	var reported struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &reported); err != nil || reported.Version == "" {
		return fmt.Errorf("%w: %s did not report a version", ErrSmokeTest, filepath.Base(path))
	}
	if reported.Version != want {
		return fmt.Errorf("%w: %s reports %q, not %q", ErrSmokeTest, filepath.Base(path), reported.Version, want)
	}
	return nil
}
