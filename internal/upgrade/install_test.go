package upgrade

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// installed is a file standing in for the installed binary in a temp dir.
func installed(t *testing.T, content string) Target {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent-pwd"+exeSuffix)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return Target{Path: path, Dir: filepath.Dir(path), Mode: 0o755}
}

func TestLocateResolvesToTheRealFile(t *testing.T) {
	installed := installed(t, "the binary")
	located, err := Locate(installed.Path)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	// On macOS /var is itself a link to /private/var, so the real path is
	// what is compared with, as on any other symlinked directory.
	real, err := filepath.EvalSymlinks(installed.Path)
	if err != nil {
		t.Fatal(err)
	}
	if located.Path != real || located.Dir != filepath.Dir(real) {
		t.Errorf("located %+v, want the real file %s", located, real)
	}
	if runtime.GOOS != "windows" && located.Mode != 0o755 {
		// On Windows no mode bit distinguishes a runnable file, so there is
		// nothing the real file's mode should read as.
		t.Errorf("located mode %v, want what will replace the target", located.Mode)
	}
	if located.Name() != "agent-pwd"+exeSuffix {
		t.Errorf("the archive is expected to hold %q", located.Name())
	}
	// Started through a symlink, the real file behind it is the target: the
	// service names that path, and the link keeps pointing at it.
	if err == nil {
		link := filepath.Join(t.TempDir(), "link"+exeSuffix)
		if err := os.Symlink(real, link); err == nil {
			if through, err := Locate(link); err != nil || through.Path != real {
				t.Errorf("through a link: %+v, %v", through, err)
			}
		}
	}
	for name, path := range map[string]string{
		"nothing":     "",
		"a file gone": filepath.Join(t.TempDir(), "gone"),
		"a directory": t.TempDir(),
	} {
		if _, err := Locate(path); err == nil {
			t.Errorf("%s was located as the binary", name)
		}
	}
}

func TestWritable(t *testing.T) {
	// Root would leave a root-owned binary and restart a service of root's.
	if os.Geteuid() == 0 {
		if err := installed(t, "x").Writable(); !errors.Is(err, ErrRoot) {
			t.Errorf("as root: %v, want ErrRoot", err)
		}
		return
	}
	if err := installed(t, "x").Writable(); err != nil {
		t.Errorf("a directory of this user's: %v", err)
	}
	if runtime.GOOS != "windows" {
		// On Windows a directory's mode bits do not stop a new file.
		readonly := installed(t, "x")
		if err := os.Chmod(readonly.Dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(readonly.Dir, 0o700) })
		if err := readonly.Writable(); !errors.Is(err, ErrNotWritable) {
			t.Errorf("a read-only directory: %v, want ErrNotWritable", err)
		}
	}
}

func TestStageAndSwap(t *testing.T) {
	target := installed(t, "the previous build")
	// What a daemon still running the old file holds: its open copy. On
	// Windows a plain handle refuses the rename outright (a running image is
	// held by the loader, not by a file handle), so there the daemon's copy
	// is left to what the swap keeps of it.
	var running *os.File
	if runtime.GOOS != "windows" {
		f, err := os.Open(target.Path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		running = f
	}

	staged, err := target.Stage(of("the new build"))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if filepath.Dir(staged) != target.Dir {
		t.Errorf("staged in %s, not next to the target", filepath.Dir(staged))
	}
	if runtime.GOOS != "windows" {
		// On Windows no mode bit distinguishes a runnable file.
		if st, _ := os.Stat(staged); st.Mode()&0o111 == 0 {
			t.Errorf("the staged file is not executable: %v", st.Mode())
		}
	}
	if err := target.Swap(staged); err != nil {
		t.Fatalf("swap: %v", err)
	}

	if got := readFile(t, target.Path); got != "the new build" {
		t.Errorf("installed %q", got)
	}
	if got := readFile(t, target.PreviousPath()); got != "the previous build" {
		t.Errorf("the previous build was kept as %q", got)
	}
	// The daemon running the old file is not touched: read through the
	// handle it opened before the swap, not through the path.
	if running != nil {
		if _, err := running.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(running); string(got) != "the previous build" {
			t.Errorf("the running file was changed under the daemon: %q", got)
		}
	}
	// The staging file is gone, having been renamed into place.
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there", staged)
	}
	// A second upgrade keeps the one before it, not the one before that.
	staged, err = target.Stage(of("the build after"))
	if err != nil {
		t.Fatal(err)
	}
	if err := target.Swap(staged); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, target.PreviousPath()); got != "the new build" {
		t.Errorf("the previous build after a second upgrade: %q", got)
	}

	// A staging file is removed when what fills it fails.
	staged, err = target.Stage(func(w io.Writer) error { return errors.New("no good") })
	if err == nil || staged != "" {
		t.Errorf("a failed fill gave %q, %v", staged, err)
	}
	// Nothing else is left in the directory: the target and its predecessor.
	names, _ := filepath.Glob(filepath.Join(target.Dir, "*"))
	if strings.Join(names, "|") != target.Path+"|"+target.PreviousPath() {
		t.Errorf("left behind: %v", names)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestVersionProbe(t *testing.T) {
	this, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// This test binary reports whatever it is told to; it is what the
	// archives in these tests hold.
	t.Setenv("AGENT_PWD_UPGRADE_TEST_VERSION", "v9.9.9")
	if err := VersionProbe(this, "v9.9.9"); err != nil {
		t.Errorf("a binary reporting the wanted version: %v", err)
	}
	if err := VersionProbe(this, "v1.0.0"); !errors.Is(err, ErrSmokeTest) {
		t.Errorf("a binary reporting another version: %v", err)
	}

	dir := t.TempDir()
	broken := filepath.Join(dir, "broken"+exeSuffix)
	if err := os.WriteFile(broken, []byte("this is not a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VersionProbe(broken, "v1.0.0"); !errors.Is(err, ErrSmokeTest) {
		t.Errorf("a file that cannot run: %v", err)
	}
	if err := VersionProbe(filepath.Join(dir, "gone"+exeSuffix), "v1.0.0"); !errors.Is(err, ErrSmokeTest) {
		t.Errorf("no file at all: %v", err)
	}
}

// of is a fill that writes fixed content.
func of(content string) func(w io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, content)
		return err
	}
}
