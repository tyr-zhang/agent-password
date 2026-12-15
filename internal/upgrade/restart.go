package upgrade

import (
	"context"
	"errors"
	"time"

	"github.com/tyr-zhang/agent-password/internal/platform"
)

// Waits says how long a daemon is given. Tests shorten them.
type Waits struct {
	Stop     time.Duration // to go after it agreed to stop
	Comeback time.Duration // to answer with the new version
	Poll     time.Duration
}

func DefaultWaits() Waits {
	return Waits{Stop: 5 * time.Second, Comeback: 20 * time.Second, Poll: 200 * time.Millisecond}
}

func (w Waits) withDefaults() Waits {
	if w.Stop <= 0 {
		w.Stop = 5 * time.Second
	}
	if w.Comeback <= 0 {
		w.Comeback = 20 * time.Second
	}
	if w.Poll <= 0 {
		w.Poll = 200 * time.Millisecond
	}
	return w
}

// ErrStopUnsupported: the daemon predates the operation that lets it stop
// itself, so only its service can end it.
var ErrStopUnsupported = errors.New("upgrade: the daemon cannot stop itself")

// DaemonClient is how an upgrade sees and talks to the running daemon. The
// CLI supplies one over its socket; tests supply one that never listens.
type DaemonClient interface {
	// Probe says whether a daemon answers and which version it runs.
	Probe() (running bool, version string, err error)
	// Stop asks the daemon to stop and return ErrStopUnsupported when it
	// cannot.
	Stop() error
	// LockAll zeroes every key the daemon holds.
	LockAll() error
}

// Services is the autostart service the daemon may run under.
type Services interface {
	// RestartService restarts the daemon under its service and returns
	// ErrNoService when none is installed.
	RestartService() error
}

type DaemonState string

const (
	DaemonRestarted       DaemonState = "restarted"
	DaemonNotRunning      DaemonState = "not-running"
	DaemonStale           DaemonState = "stale"
	DaemonStartFailed     DaemonState = "start-failed"
	DaemonVersionMismatch DaemonState = "version-mismatch"
)

// healthy says whether the daemon runs the wanted version already.
func healthy(daemon DaemonClient, want string) bool {
	running, version, err := daemon.Probe()
	return err == nil && running && version == want
}

// settle waits until the daemon is gone, or runs want, or the wait is over.
func settle(ctx context.Context, daemon DaemonClient, want string, wait, poll time.Duration) {
	deadline := time.Now().Add(wait)
	for {
		running, version, err := daemon.Probe()
		if err == nil && (!running || version == want) {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
		}
	}
}

// Restart brings a running daemon onto want. A daemon that knows how to stop
// is asked first, so that it locks its vaults and closes its socket in an
// orderly way. A service then makes sure its own instance is the one that
// comes back, even after such a stop: that instance may be holding a socket
// no one can reach. Without a service the daemon is started again by start.
//
// start is nil when the caller cannot start one; the caller binds it to the
// binary that was just installed.
func Restart(ctx context.Context, daemon DaemonClient, services Services, start func() error, want string, waits Waits) (DaemonState, string, error) {
	waits = waits.withDefaults()
	running, version, err := daemon.Probe()
	if err != nil || !running {
		// Nothing to bring back, and nothing is started either.
		return DaemonNotRunning, "", nil
	}
	if version == want {
		return DaemonRestarted, version, nil
	}
	stopErr := daemon.Stop()
	// It is given time to go. One that its service brings back at once may
	// show up again as the wanted version before that, which is as good.
	settle(ctx, daemon, want, waits.Stop, waits.Poll)
	switch err := services.RestartService(); {
	case err == nil:
	case errors.Is(err, platform.ErrNoService):
		if healthy(daemon, want) {
			return DaemonRestarted, want, nil
		}
		if running, version, perr := daemon.Probe(); stopErr != nil || (perr == nil && running) {
			// It never agreed to stop, or it has not gone. Nothing can make it
			// let go of its socket; its keys are at least dropped.
			_ = daemon.LockAll()
			return DaemonStale, version, nil
		}
		if start == nil {
			return DaemonStartFailed, "", nil
		}
		if err := start(); err != nil {
			return DaemonStartFailed, "", err
		}
	default:
		return DaemonStartFailed, "", err
	}
	timer := time.NewTimer(waits.Comeback)
	defer timer.Stop()
	tick := time.NewTicker(waits.Poll)
	defer tick.Stop()
	for {
		if healthy(daemon, want) {
			return DaemonRestarted, want, nil
		}
		select {
		case <-ctx.Done():
			return DaemonStartFailed, "", ctx.Err()
		case <-timer.C:
			running, version, err := daemon.Probe()
			if err == nil && running {
				// The service starts a copy other than the one just installed.
				return DaemonVersionMismatch, version, nil
			}
			return DaemonStartFailed, "", nil
		case <-tick.C:
		}
	}
}
