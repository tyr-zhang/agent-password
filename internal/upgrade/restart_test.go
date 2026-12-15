package upgrade

import (
	"context"
	"errors"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/platform"
)

// fakeDaemon stands in for the daemon an upgrade brings onto the release. It
// answers probes with where it is, and what asking it to stop does is the
// test's to say: a daemon that predates `daemon.stop` cannot stop itself, one
// that its service watches comes straight back. Everything here runs on the
// test's own goroutine; nothing reaches a socket.
type fakeDaemon struct {
	running bool
	version string
	// onStop is what being asked to stop changes; without one the daemon
	// goes away.
	onStop func(*fakeDaemon)
	// stopErr is what Stop answers; ErrStopUnsupported for an old daemon.
	stopErr error
	// probeErr makes even asking where it is fail.
	probeErr error
	stops    int
	locks    int
}

func (d *fakeDaemon) Probe() (bool, string, error) {
	return d.running, d.version, d.probeErr
}

func (d *fakeDaemon) Stop() error {
	d.stops++
	if d.onStop != nil {
		d.onStop(d)
	} else {
		d.running = false
	}
	return d.stopErr
}

func (d *fakeDaemon) LockAll() error {
	d.locks++
	return nil
}

// back puts the daemon back at a version, as a service or a start would.
func (d *fakeDaemon) back(version string) {
	d.running, d.version = true, version
}

// fakeServices stands in for the daemon's autostart service: it answers err,
// and otherwise puts the daemon back at version, as a service that starts the
// binary an upgrade just installed would.
type fakeServices struct {
	daemon  *fakeDaemon
	err     error
	version string
	calls   int
}

func (s *fakeServices) RestartService() error {
	s.calls++
	if s.err != nil {
		return s.err
	}
	s.daemon.back(s.version)
	return nil
}

// TestRestartBringsADaemonOntoTheRelease covers every way a daemon ends up
// running the release: by its service, by the start the caller brought, or by
// itself.
func TestRestartBringsADaemonOntoTheRelease(t *testing.T) {
	ctx := context.Background()

	// No daemon runs: nothing is asked of anyone.
	daemon, services := &fakeDaemon{}, &fakeServices{}
	state, version, err := Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonNotRunning || version != "" || err != nil ||
		daemon.stops != 0 || services.calls != 0 {
		t.Errorf("no daemon: %q %q %v stops=%d services=%d",
			state, version, err, daemon.stops, services.calls)
	}
	// Even asking where it is fails: nothing can be brought back either.
	daemon, services = &fakeDaemon{probeErr: errors.New("the socket is gone")}, &fakeServices{}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonNotRunning || version != "" || err != nil {
		t.Errorf("an unaskable daemon: %q %q %v", state, version, err)
	}

	// The daemon already runs the release: it is left alone.
	daemon, services = &fakeDaemon{running: true, version: "v1.1.0"}, &fakeServices{}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonRestarted || version != "v1.1.0" || err != nil ||
		daemon.stops != 0 || services.calls != 0 {
		t.Errorf("already there: %q %q %v stops=%d services=%d",
			state, version, err, daemon.stops, services.calls)
	}

	// Its service ends it and starts the new binary.
	daemon = &fakeDaemon{running: true, version: "v1.0.0"}
	services = &fakeServices{daemon: daemon, version: "v1.1.0"}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonRestarted || version != "v1.1.0" || err != nil ||
		daemon.stops != 1 || services.calls != 1 {
		t.Errorf("by its service: %q %q %v stops=%d services=%d",
			state, version, err, daemon.stops, services.calls)
	}

	// No service: the start the caller brought starts it, on the binary that
	// was just installed.
	daemon = &fakeDaemon{running: true, version: "v1.0.0"}
	services = &fakeServices{daemon: daemon, err: platform.ErrNoService}
	started := 0
	start := func() error {
		started++
		daemon.back("v1.1.0")
		return nil
	}
	state, version, err = Restart(ctx, daemon, services, start, "v1.1.0", quickWaits())
	if state != DaemonRestarted || version != "v1.1.0" || err != nil || started != 1 {
		t.Errorf("by hand: %q %q %v started=%d", state, version, err, started)
	}

	// A daemon its own service brings back at once, without the stop even
	// being answered: what matters is that it runs the release.
	daemon = &fakeDaemon{running: true, version: "v1.0.0",
		onStop: func(d *fakeDaemon) { d.back("v1.1.0") }}
	services = &fakeServices{daemon: daemon, err: platform.ErrNoService}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonRestarted || version != "v1.1.0" || err != nil {
		t.Errorf("back by itself: %q %q %v", state, version, err)
	}
}

// TestRestartNamesWhatItCouldNotBringBack covers the states an upgrade ends
// in with the daemon not running the release.
func TestRestartNamesWhatItCouldNotBringBack(t *testing.T) {
	ctx := context.Background()

	// A daemon that cannot stop itself, with no service to end it: nothing
	// can make it let go of its socket, so its keys are at least dropped and
	// it is named stale, with the release it still runs.
	daemon := &fakeDaemon{running: true, version: "v1.0.0",
		stopErr: ErrStopUnsupported, onStop: func(*fakeDaemon) {}}
	services := &fakeServices{daemon: daemon, err: platform.ErrNoService}
	state, version, err := Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonStale || version != "v1.0.0" || err != nil || daemon.locks != 1 {
		t.Errorf("cannot stop: %q %q %v locks=%d", state, version, err, daemon.locks)
	}

	// A stop answered but not obeyed reads the same: the daemon is still
	// there, holding its socket.
	daemon = &fakeDaemon{running: true, version: "v1.0.0", onStop: func(*fakeDaemon) {}}
	services = &fakeServices{daemon: daemon, err: platform.ErrNoService}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonStale || version != "v1.0.0" || err != nil || daemon.locks != 1 {
		t.Errorf("never went: %q %q %v locks=%d", state, version, err, daemon.locks)
	}

	// No service and nothing to start one with.
	daemon = &fakeDaemon{running: true, version: "v1.0.0"}
	services = &fakeServices{daemon: daemon, err: platform.ErrNoService}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonStartFailed || version != "" || err != nil {
		t.Errorf("nothing to start: %q %q %v", state, version, err)
	}

	// A start that fails carries why.
	boom := errors.New("no shell to start it from")
	daemon = &fakeDaemon{running: true, version: "v1.0.0"}
	services = &fakeServices{daemon: daemon, err: platform.ErrNoService}
	state, version, err = Restart(ctx, daemon, services, func() error { return boom }, "v1.1.0", quickWaits())
	if state != DaemonStartFailed || version != "" || !errors.Is(err, boom) {
		t.Errorf("a failed start: %q %q %v", state, version, err)
	}

	// A service that fails outright carries why.
	daemon = &fakeDaemon{running: true, version: "v1.0.0"}
	services = &fakeServices{daemon: daemon, err: errors.New("systemctl is gone")}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonStartFailed || version != "" || err == nil {
		t.Errorf("a failed service: %q %q %v", state, version, err)
	}

	// A service that starts a copy other than the one just installed: the
	// daemon answers again, but as what it was.
	daemon = &fakeDaemon{running: true, version: "v1.0.0"}
	services = &fakeServices{daemon: daemon, version: "v1.0.0"}
	state, version, err = Restart(ctx, daemon, services, nil, "v1.1.0", quickWaits())
	if state != DaemonVersionMismatch || version != "v1.0.0" || err != nil {
		t.Errorf("an old copy: %q %q %v", state, version, err)
	}
}
