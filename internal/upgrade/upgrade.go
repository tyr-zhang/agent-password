// Package upgrade replaces the installed agent-pwd binary with a release from
// this project's GitHub releases and brings the daemon onto it. It holds no
// translated text: everything it returns is a machine token, and the CLI
// turns those into what a person reads.
package upgrade

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// What an upgrade did. Machine tokens; the CLI translates.
const (
	StatusUpgraded  = "upgraded"
	StatusCurrent   = "already-current"
	StatusAvailable = "update-available"
	StatusDevBuild  = "dev-build"
)

// Warnings, by token, for the CLI to translate.
const (
	// WarningDevBuild: a development build was replaced by a release, which
	// may lack its changes and may be unable to read its vault.
	WarningDevBuild = "dev-build-replaced"
	// WarningDowngrade: the target is older than the running release, which
	// may be unable to read the vault the newer one has written.
	WarningDowngrade = "downgrade"
)

// What comes next, by token.
const (
	// NextUnlock: the daemon was restarted, so every vault is locked.
	NextUnlock = "unlock"
	// NextExplicit: only naming the release replaces a development build.
	NextExplicit = "explicit-version"
)

// Build is what the running binary reports about itself.
type Build struct {
	Version, Commit, Date string
}

// Deps is everything an upgrade needs from its surroundings. The CLI wires
// the real ones; tests wire fakes that never reach the system or the network.
type Deps struct {
	// Exe says where the running binary is.
	Exe func() (string, error)
	// Build is what it reports about itself.
	Build Build
	// Source is where releases come from.
	Source *Source
	// Daemon and Services talk to a running daemon and its autostart service.
	Daemon   DaemonClient
	Services Services
	// Start brings a daemon back when no service does. It receives the path
	// of the binary that was just installed: on Linux, os.Executable() would
	// name the previous one after the swap. Nil when it cannot be started.
	Start func(exe string) error
	// Waits bounds the restart; tests shorten them.
	Waits Waits
}

type Options struct {
	// Check only reports what would be installed.
	Check bool
	// Version names the release to install. It is the only way to replace a
	// development build, and it may name an older release, with a warning.
	Version string
}

// Result is what an upgrade came to. Every string is JSON-ready.
type Result struct {
	Status         string `json:"status"`
	CurrentVersion string `json:"current_version"`
	CurrentCommit  string `json:"current_commit"`
	CurrentDate    string `json:"current_date"`
	// LatestVersion is set when the newest release was looked up.
	LatestVersion string `json:"latest_version,omitempty"`
	// Version is the target, and what was installed on an upgrade.
	Version string `json:"version,omitempty"`
	// Path, PreviousPath and Daemon are set when something was installed.
	Path         string      `json:"path,omitempty"`
	PreviousPath string      `json:"previous_path,omitempty"`
	Daemon       DaemonState `json:"daemon,omitempty"`
	// DaemonVersion is what the daemon runs once it answered again, and
	// DaemonError why it could not be restarted, when it could not.
	DaemonVersion string `json:"daemon_version,omitempty"`
	DaemonError   string `json:"daemon_error,omitempty"`
	// Warning, by token, when the upgrade should be looked at twice.
	Warning string `json:"warning,omitempty"`
	// Next, by token, is what the person should do now.
	Next string `json:"next,omitempty"`
}

// ExitCode is 0 unless the binary changed and the daemon did not follow.
func (r Result) ExitCode() int {
	switch r.Daemon {
	case DaemonStale, DaemonStartFailed, DaemonVersionMismatch:
		return 1
	}
	return 0
}

// Run upgrades the binary that deps.Exe names to the release in opt, and
// reports what it came to. Nothing on disk changes before the download has
// matched its published checksum, and the installed binary itself changes
// only after the new one has run and reported the right version.
func Run(ctx context.Context, deps Deps, opt Options) (Result, error) {
	res := Result{
		CurrentVersion: deps.Build.Version,
		CurrentCommit:  deps.Build.Commit,
		CurrentDate:    deps.Build.Date,
	}
	explicit := strings.TrimSpace(opt.Version) != ""
	var target string
	var err error
	if explicit {
		if target, err = NormalizeTag(opt.Version); err != nil {
			return res, err
		}
	} else {
		if target, err = deps.Source.LookupLatest(ctx); err != nil {
			return res, err
		}
		res.LatestVersion = target
	}
	res.Version = target
	decision, err := Decide(deps.Build.Version, target, explicit)
	if err != nil {
		return res, err
	}
	switch decision.Outcome {
	case OutcomeDevBuild:
		res.Status, res.Next = StatusDevBuild, NextExplicit
		return res, nil
	case OutcomeCurrent:
		res.Status = StatusCurrent
		return res, nil
	}
	if opt.Check {
		res.Status = StatusAvailable
		return res, nil
	}
	if decision.DevBuild {
		res.Warning = WarningDevBuild
	} else if decision.Downgrade {
		res.Warning = WarningDowngrade
	}

	exe, err := deps.Exe()
	if err != nil {
		return res, err
	}
	targetFile, err := Locate(exe)
	if err != nil {
		return res, err
	}
	if err := targetFile.Writable(); err != nil {
		return res, fmt.Errorf("%s: %w", targetFile.Path, err)
	}
	// A daemon that cannot even be asked about could not be brought back
	// either, so nothing is downloaded before that is known.
	running, _, err := deps.Daemon.Probe()
	if err != nil {
		return res, fmt.Errorf("upgrade: cannot tell whether the daemon is running: %w", err)
	}

	tmp, err := os.MkdirTemp("", "agent-pwd-upgrade-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmp)
	archive, err := deps.Source.Fetch(ctx, target, tmp)
	if err != nil {
		return res, err
	}
	staged, err := targetFile.Stage(func(w io.Writer) error {
		return Unpack(archive, targetFile.Name(), w, MaxBinary)
	})
	if err != nil {
		return res, err
	}
	if err := VersionProbe(staged, target); err != nil {
		_ = os.Remove(staged)
		return res, err
	}
	if err := targetFile.Swap(staged); err != nil {
		_ = os.Remove(staged)
		return res, err
	}
	res.Status = StatusUpgraded
	res.Path = targetFile.Path
	res.PreviousPath = targetFile.PreviousPath()
	if running {
		// The daemon comes back from the file that was just installed, at
		// the path resolved before the swap.
		var start func() error
		if deps.Start != nil {
			start = func() error { return deps.Start(targetFile.Path) }
		}
		state, version, rerr := Restart(ctx, deps.Daemon, deps.Services, start, target, deps.Waits)
		res.Daemon, res.DaemonVersion = state, version
		if state == DaemonRestarted {
			res.Next = NextUnlock
		}
		if rerr != nil {
			res.DaemonError = rerr.Error()
		}
	}
	return res, nil
}
