package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/tyr-zhang/agent-password/internal/build"
	"github.com/tyr-zhang/agent-password/internal/platform"
	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/upgrade"
)

// upgradeDeps is what `upgrade` uses to reach its surroundings. Tests replace
// every piece of it, so no test here starts a daemon or touches a service.
var upgradeDeps = struct {
	Exe      func() (string, error)
	Source   func() *upgrade.Source
	Services func() upgrade.Services
	Start    func(exe string) error
}{
	Exe:      os.Executable,
	Source:   upgrade.DefaultSource,
	Services: func() upgrade.Services { return platform.Current() },
	Start:    detachDaemon,
}

// overSocket is the upgrade's view of the running daemon, over the transport
// the CLI's own commands use.
type overSocket struct{}

func (overSocket) Probe() (bool, string, error) {
	result, e := callDaemon("status", nil)
	if e != nil {
		if e.Code == protocol.CodeNoDaemon {
			return false, "", nil
		}
		return false, "", e
	}
	version, _ := result["version"].(string)
	return true, version, nil
}

func (overSocket) Stop() error {
	_, e := callDaemon("daemon.stop", nil)
	switch {
	case e == nil:
		return nil
	case e.Code == protocol.CodeBadArgs, e.Code == protocol.CodeLocked:
		// A daemon that predates `daemon.stop`: an unknown operation to it,
		// or a locked vault answering first.
		return fmt.Errorf("%w: %s", upgrade.ErrStopUnsupported, e.Message)
	}
	return e
}

func (overSocket) LockAll() error {
	_, e := callDaemon("lock", map[string]any{"all": true})
	if e != nil {
		return e
	}
	return nil
}

func cmdUpgrade(c *Context) int {
	// Long enough for a slow download and for a daemon to come back.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	res, err := upgrade.Run(ctx, upgrade.Deps{
		Exe:      upgradeDeps.Exe,
		Build:    upgrade.Build{Version: build.Version, Commit: build.Commit, Date: build.Date},
		Source:   upgradeDeps.Source(),
		Daemon:   overSocket{},
		Services: upgradeDeps.Services(),
		Start:    upgradeDeps.Start,
	}, upgrade.Options{Check: c.Bool("check"), Version: c.String("version", "")})
	if err != nil {
		return c.Fail(1, describeUpgradeError(c, err))
	}
	return emitUpgrade(c, res)
}

// emitUpgrade prints what an upgrade came to. What it holds is machine
// tokens, so that scripts can read them; the two that speak to a person are
// translated here.
func emitUpgrade(c *Context, res upgrade.Result) int {
	out := map[string]any{
		"status":          res.Status,
		"current_version": res.CurrentVersion,
		"current_commit":  res.CurrentCommit,
		"current_date":    res.CurrentDate,
	}
	for key, value := range map[string]string{
		"latest_version": res.LatestVersion,
		"version":        res.Version,
		"path":           res.Path,
		"previous_path":  res.PreviousPath,
		"daemon":         string(res.Daemon),
		"daemon_version": res.DaemonVersion,
		"daemon_error":   res.DaemonError,
	} {
		if value != "" {
			out[key] = value
		}
	}
	if res.Warning != "" {
		out["warning"] = upgradeWarning(c, res.Warning)
	}
	if res.Next != "" {
		out["next"] = upgradeNext(c, res.Next)
	}
	code := emit(c, out, nil)
	if code == 0 {
		code = res.ExitCode()
	}
	return code
}

func upgradeWarning(c *Context, token string) string {
	switch token {
	case upgrade.WarningDevBuild:
		return c.T("a development build was replaced by a release, which may lack its changes and may not read the current vault")
	case upgrade.WarningDowngrade:
		return c.T("an older release was installed, which may not read the vault the newer one has written")
	}
	return token
}

func upgradeNext(c *Context, token string) string {
	switch token {
	case upgrade.NextUnlock:
		return c.T("run agent-pwd unlock: the daemon was restarted and every vault is locked")
	case upgrade.NextExplicit:
		return c.T("use --version <tag> to replace a development build")
	}
	return token
}

// describeUpgradeError names what stopped an upgrade in words a person can
// act on. Every error here is one that left the installed binary untouched.
func describeUpgradeError(c *Context, err error) string {
	var status *upgrade.HTTPError
	var checksum *upgrade.ChecksumError
	var unreachable *url.Error
	switch {
	case errors.Is(err, upgrade.ErrRoot):
		return c.T("run agent-pwd upgrade as the user who installed it, not as root")
	case errors.Is(err, upgrade.ErrNotWritable):
		return c.T("the installed binary cannot be replaced by this user; install again with the installer or your package manager")
	case errors.Is(err, upgrade.ErrUnsupportedPlatform):
		return c.T("there is no release build for this system")
	case errors.Is(err, upgrade.ErrRateLimited):
		if at, ok := upgrade.RateLimitedUntil(err); ok {
			return c.T("GitHub is limiting requests from this network until %s; name the release to install with --version <tag>",
				at.Local().Format(time.RFC3339))
		}
		return c.T("GitHub is limiting requests from this network; name the release to install with --version <tag>")
	case errors.Is(err, upgrade.ErrNoRelease):
		return c.T("no such release; name a published tag with --version <tag>")
	case errors.As(err, &status):
		return c.T("the release service answered %d", status.Status)
	case errors.As(err, &checksum):
		return c.T("checksum mismatch for %s (expected %s, got %s)", checksum.Asset, checksum.Want, checksum.Got)
	case errors.As(err, &unreachable):
		return c.T("could not reach the release service: %v", err)
	}
	return c.T("%v; nothing was changed", err)
}
