// Package platform contains the only OS-specific code. All other packages
// share the same business logic and build with CGO_ENABLED=0.
package platform

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Platform interface {
	Name() string
	DataDir() (string, error)
	Listen() (net.Listener, error)
	Dial() (net.Conn, error)
	CheckPeer(net.Conn) error
	HardenProcess() error
	ServiceStatus() (string, error)
	InstallService(execPath string) error
	UninstallService() error
	// RestartService ends the daemon's instance under the autostart service
	// and starts it again on the binary now at the path the service names.
	// It returns ErrNoService when no service is installed.
	RestartService() error
	SecurityNote() string
}

// ErrNoService: no autostart entry is installed for the daemon.
var ErrNoService = errors.New("platform: no autostart entry")

// callService runs a service-manager command and returns what it printed.
// Tests replace it, so that they never touch the system's service manager.
var callService = func(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("platform: %s %s: %w: %s", name, strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return out, nil
}

func runService(name string, args ...string) error {
	_, err := callService(name, args...)
	return err
}

func Current() Platform { return current }

// DataDir resolves the data directory. AGENT_PWD_HOME overrides it for tests
// and for users who want to relocate the vault.
func DataDir() (string, error) {
	if h := os.Getenv("AGENT_PWD_HOME"); h != "" {
		abs, err := filepath.Abs(h)
		if err != nil {
			return "", err
		}
		if err := ensurePrivateDir(abs); err != nil {
			return "", err
		}
		return abs, nil
	}
	return current.DataDir()
}
