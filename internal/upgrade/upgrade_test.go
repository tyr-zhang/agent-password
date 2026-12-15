package upgrade

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// selfBinary is this test binary, which answers as version when run (see
// TestMain): a release holding it can be downloaded, staged, probed and
// installed for real.
func selfBinary(t *testing.T, version string) []byte {
	t.Helper()
	this, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(this)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_UPGRADE_TEST_VERSION", version)
	return body
}

// publishRelease stores a release whose archive holds this test binary, which
// answers as version.
func publishRelease(t *testing.T, srv *releaseServer, tag, version string) {
	t.Helper()
	asset, archive := buildArchive(t, "", selfBinary(t, version))
	srv.publish(tag, releaseFiles(t, asset, archive))
}

// wiring is the surroundings of one Run of an upgrade: an installed binary in
// a temp dir, the release server's source, and the daemon fakes from the
// restart tests. start is nil when nothing can start a daemon.
func wiring(t *testing.T, srv *releaseServer, build Build, daemon *fakeDaemon,
	services *fakeServices, start func(string) error) (Deps, Target) {
	t.Helper()
	target := installed(t, "the previous build")
	return Deps{
		Exe:      func() (string, error) { return target.Path, nil },
		Build:    build,
		Source:   srv.source(),
		Daemon:   daemon,
		Services: services,
		Start:    start,
		Waits:    quickWaits(),
	}, target
}

// leftBehind names everything a directory holds, staging files included.
func leftBehind(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestRunReportsWhatItWouldInstall(t *testing.T) {
	ctx := context.Background()
	srv := newReleaseServer(t)
	srv.latest = "v1.1.0"
	publishRelease(t, srv, "v1.1.0", "v1.1.0")

	// Only the newest release is named: nothing is fetched, nothing touched.
	deps, target := wiring(t, srv, Build{Version: "v1.0.0", Commit: "c", Date: "d"},
		&fakeDaemon{}, &fakeServices{}, nil)
	res, err := Run(ctx, deps, Options{Check: true})
	if err != nil || res.Status != StatusAvailable || res.LatestVersion != "v1.1.0" ||
		res.Version != "v1.1.0" || res.CurrentVersion != "v1.0.0" {
		t.Fatalf("check: %+v, %v", res, err)
	}
	if res.Path != "" || res.PreviousPath != "" {
		t.Errorf("a check named paths: %q %q", res.Path, res.PreviousPath)
	}
	if readFile(t, target.Path) != "the previous build" {
		t.Error("a check installed something")
	}
	if srv.hit("GET /releases/download/v1.1.0/checksums.txt") != 0 {
		t.Error("a check downloaded an asset")
	}

	// The running release is the newest one.
	srv.latest = "v1.0.0"
	res, err = Run(ctx, deps, Options{})
	if err != nil || res.Status != StatusCurrent || res.LatestVersion != "v1.0.0" {
		t.Fatalf("current: %+v, %v", res, err)
	}

	// A development build is left alone until a release is named.
	deps, target = wiring(t, srv, Build{Version: "dev"}, &fakeDaemon{}, &fakeServices{}, nil)
	res, err = Run(ctx, deps, Options{})
	if err != nil || res.Status != StatusDevBuild || res.Next != NextExplicit {
		t.Fatalf("a development build: %+v, %v", res, err)
	}
	if readFile(t, target.Path) != "the previous build" {
		t.Error("a development build was replaced")
	}

	// A target that is not a release tag names nothing to install.
	if _, err := Run(ctx, deps, Options{Version: "main"}); err == nil {
		t.Error("a non-tag target was accepted")
	}
}

func TestRunInstallsTheRelease(t *testing.T) {
	ctx := context.Background()
	srv := newReleaseServer(t)
	srv.latest = "v1.1.0"
	publishRelease(t, srv, "v1.1.0", "v1.1.0")

	// A daemon runs the old release; its service brings it back on the new one.
	daemon := &fakeDaemon{running: true, version: "v1.0.0"}
	services := &fakeServices{daemon: daemon, version: "v1.1.0"}
	started := 0
	deps, target := wiring(t, srv, Build{Version: "v1.0.0"}, daemon, services,
		func(string) error { started++; return nil })
	res, err := Run(ctx, deps, Options{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Status != StatusUpgraded || res.Version != "v1.1.0" || res.Warning != "" {
		t.Fatalf("status: %+v", res)
	}
	// The installed binary is the release: it runs and reports as it.
	if err := VersionProbe(target.Path, "v1.1.0"); err != nil {
		t.Errorf("the installed file is not the release: %v", err)
	}
	if got := readFile(t, target.PreviousPath()); got != "the previous build" {
		t.Errorf("the previous build was kept as %q", got)
	}
	// Run resolves the real file behind the temp dir's symlinked path, as it
	// would behind a symlink on PATH.
	located, err := Locate(target.Path)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != located.Path || res.PreviousPath != located.PreviousPath() {
		t.Errorf("paths: %q %q, want %q %q", res.Path, res.PreviousPath,
			located.Path, located.PreviousPath())
	}
	// The daemon was asked to stop and its service restarted it; the start
	// was never needed.
	if daemon.stops != 1 || services.calls != 1 || started != 0 {
		t.Errorf("stops=%d services=%d starts=%d", daemon.stops, services.calls, started)
	}
	if res.Daemon != DaemonRestarted || res.DaemonVersion != "v1.1.0" ||
		res.Next != NextUnlock || res.ExitCode() != 0 {
		t.Errorf("daemon: %+v", res)
	}

	// Without a daemon there is nothing to bring back, and none is started;
	// the daemon field says nothing at all, as it does whenever no daemon
	// was running to be brought back.
	daemon, services = &fakeDaemon{}, &fakeServices{}
	deps, target = wiring(t, srv, Build{Version: "v1.0.0"}, daemon, services,
		func(string) error { started++; return nil })
	res, err = Run(ctx, deps, Options{})
	if err != nil || res.Status != StatusUpgraded || res.Daemon != "" ||
		res.ExitCode() != 0 || services.calls != 0 || started != 0 {
		t.Fatalf("no daemon: %+v, %v", res, err)
	}
	if err := VersionProbe(target.Path, "v1.1.0"); err != nil {
		t.Errorf("the installed file is not the release: %v", err)
	}
}

func TestRunWarnsAboutWhatItInstalls(t *testing.T) {
	ctx := context.Background()
	srv := newReleaseServer(t)
	srv.latest = "v1.1.0"
	publishRelease(t, srv, "v1.1.0", "v1.1.0")

	// An older release named explicitly.
	deps, _ := wiring(t, srv, Build{Version: "v1.2.0"}, &fakeDaemon{}, &fakeServices{}, nil)
	res, err := Run(ctx, deps, Options{Version: "v1.1.0"})
	if err != nil || res.Status != StatusUpgraded || res.Warning != WarningDowngrade {
		t.Fatalf("a downgrade: %+v, %v", res, err)
	}
	// A development build replaced by the release it names.
	deps, _ = wiring(t, srv, Build{Version: "dev"}, &fakeDaemon{}, &fakeServices{}, nil)
	res, err = Run(ctx, deps, Options{Version: "v1.1.0"})
	if err != nil || res.Status != StatusUpgraded || res.Warning != WarningDevBuild {
		t.Fatalf("a replaced development build: %+v, %v", res, err)
	}
	// A plain newer release asks to be looked at twice less.
	deps, _ = wiring(t, srv, Build{Version: "v1.0.0"}, &fakeDaemon{}, &fakeServices{}, nil)
	res, err = Run(ctx, deps, Options{})
	if err != nil || res.Warning != "" {
		t.Fatalf("a plain upgrade warned: %+v, %v", res, err)
	}
}

func TestRunChangesNothingWhenItCannot(t *testing.T) {
	ctx := context.Background()

	// A daemon that cannot even be asked about: nothing is downloaded.
	srv := newReleaseServer(t)
	srv.latest = "v1.1.0"
	publishRelease(t, srv, "v1.1.0", "v1.1.0")
	deps, target := wiring(t, srv, Build{Version: "v1.0.0"},
		&fakeDaemon{probeErr: errors.New("the socket is gone")}, &fakeServices{}, nil)
	if _, err := Run(ctx, deps, Options{}); err == nil ||
		!strings.Contains(err.Error(), "cannot tell whether the daemon is running") {
		t.Fatalf("an unaskable daemon: %v", err)
	}
	if srv.hit("GET /releases/download/v1.1.0/checksums.txt") != 0 {
		t.Error("an upgrade that cannot see the daemon downloaded a release")
	}
	if got := leftBehind(t, target.Dir); len(got) != 1 || got[0] != target.Name() {
		t.Errorf("left behind: %v", got)
	}

	// A release that is not what its checksums say: turned away before
	// anything is staged.
	asset, archive := buildArchive(t, "", selfBinary(t, "v1.1.0"))
	files := releaseFiles(t, asset, archive)
	files["checksums.txt"] = []byte(strings.Repeat("cd", 32) + "  " + asset + "\n")
	srv.publish("v1.1.0", files)
	deps, target = wiring(t, srv, Build{Version: "v1.0.0"}, &fakeDaemon{}, &fakeServices{}, nil)
	_, err := Run(ctx, deps, Options{})
	var checksum *ChecksumError
	if !errors.As(err, &checksum) {
		t.Fatalf("a tampered release: %v", err)
	}
	if readFile(t, target.Path) != "the previous build" {
		t.Error("a failed checksum installed something")
	}
	if got := leftBehind(t, target.Dir); len(got) != 1 || got[0] != target.Name() {
		t.Errorf("left behind: %v", got)
	}

	// A release whose binary does not run as the version it is installed as:
	// turned away before anything on disk changes.
	publishRelease(t, srv, "v1.1.0", "v1.1.1")
	deps, target = wiring(t, srv, Build{Version: "v1.0.0"}, &fakeDaemon{}, &fakeServices{}, nil)
	if _, err := Run(ctx, deps, Options{}); !errors.Is(err, ErrSmokeTest) {
		t.Fatalf("a release answering as another version: %v", err)
	}
	if readFile(t, target.Path) != "the previous build" {
		t.Error("a failed probe installed something")
	}
	if got := leftBehind(t, target.Dir); len(got) != 1 || got[0] != target.Name() {
		t.Errorf("left behind: %v", got)
	}

	// A named release that was never published.
	deps, target = wiring(t, srv, Build{Version: "v1.0.0"}, &fakeDaemon{}, &fakeServices{}, nil)
	if _, err := Run(ctx, deps, Options{Version: "v1.2.0"}); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("a missing release: %v", err)
	}
	if readFile(t, target.Path) != "the previous build" {
		t.Error("a missing release installed something")
	}
}
