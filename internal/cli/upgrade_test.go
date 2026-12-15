package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/i18n"
	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/upgrade"
)

// TestMain lets this test binary stand in for a release binary: `upgrade`
// stages a copy of the program it runs in and asks it for its version (see
// upgrade.VersionProbe). Given AGENT_PWD_UPGRADE_TEST_VERSION, it answers as
// that version; it never gets as far as a test.
func TestMain(m *testing.M) {
	if want := os.Getenv("AGENT_PWD_UPGRADE_TEST_VERSION"); want != "" {
		args := os.Args[1:]
		if len(args) != 3 || args[0] != "--lang" || args[2] != "version" {
			os.Exit(3)
		}
		fmt.Printf("{\"commit\":\"test\",\"date\":\"test\",\"version\":%q}\n", want)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeUpgradeDeps swaps what `upgrade` reaches through for fakes that stay
// inside the test, and puts the real ones back when it ends.
func fakeUpgradeDeps(t *testing.T, src *upgrade.Source) {
	t.Helper()
	exe, source := upgradeDeps.Exe, upgradeDeps.Source
	t.Cleanup(func() { upgradeDeps.Exe, upgradeDeps.Source = exe, source })
	binary := filepath.Join(t.TempDir(), "agent-pwd")
	if err := os.WriteFile(binary, []byte("not a real binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	upgradeDeps.Exe = func() (string, error) { return binary, nil }
	if src != nil {
		upgradeDeps.Source = func() *upgrade.Source { return src }
	}
}

// TestUpgradeSeesTheDaemonOverTheSocket covers the only view `upgrade` has of
// a running daemon: the CLI's own transport, with each answer translated to
// what an upgrade can act on.
func TestUpgradeSeesTheDaemonOverTheSocket(t *testing.T) {
	over := overSocket{}

	// A daemon answers with its version.
	stubDaemon(t, func(op string, _ map[string]any) (map[string]any, *CallError) {
		if op != "status" {
			t.Errorf("asked for %q, not status", op)
		}
		return map[string]any{"version": "v1.0.0"}, nil
	})
	if running, version, err := over.Probe(); !running || version != "v1.0.0" || err != nil {
		t.Errorf("probe: %v %q %v", running, version, err)
	}

	// No daemon runs: that is an answer, not an error.
	stubDaemon(t, func(string, map[string]any) (map[string]any, *CallError) {
		return nil, &CallError{Code: protocol.CodeNoDaemon, Message: "no daemon"}
	})
	if running, version, err := over.Probe(); running || version != "" || err != nil {
		t.Errorf("no daemon: %v %q %v", running, version, err)
	}

	// Anything else is a failure to see it at all.
	stubDaemon(t, func(string, map[string]any) (map[string]any, *CallError) {
		return nil, &CallError{Code: protocol.CodeInternal, Message: "socket broken"}
	})
	if _, _, err := over.Probe(); err == nil {
		t.Error("a broken socket probed cleanly")
	}

	// The daemon stops on request.
	stubDaemon(t, func(op string, _ map[string]any) (map[string]any, *CallError) {
		if op != "daemon.stop" {
			t.Errorf("asked for %q, not daemon.stop", op)
		}
		return map[string]any{"status": "stopping"}, nil
	})
	if err := over.Stop(); err != nil {
		t.Errorf("stop: %v", err)
	}

	// A daemon that predates `daemon.stop` answers it as an unknown operation
	// or as a locked vault; either way it cannot stop itself.
	for _, code := range []string{protocol.CodeBadArgs, protocol.CodeLocked} {
		code := code
		stubDaemon(t, func(string, map[string]any) (map[string]any, *CallError) {
			return nil, &CallError{Code: code, Message: "old daemon"}
		})
		if err := over.Stop(); !errors.Is(err, upgrade.ErrStopUnsupported) {
			t.Errorf("an old daemon's %s: %v, want ErrStopUnsupported", code, err)
		}
	}

	// Locking everything is asked with all=true.
	stubDaemon(t, func(op string, args map[string]any) (map[string]any, *CallError) {
		if op != "lock" || args["all"] != true {
			t.Errorf("asked %q with %v, not lock with all=true", op, args)
		}
		return nil, nil
	})
	if err := over.LockAll(); err != nil {
		t.Errorf("lock all: %v", err)
	}
}

// textContext is a Context for one command's output, in lang.
func textContext(t *testing.T, lang i18n.Lang) (*Context, *bytes.Buffer) {
	t.Helper()
	out := &bytes.Buffer{}
	return &Context{Lang: lang, Flags: map[string]string{}, Multi: map[string][]string{},
		Bools: map[string]bool{}, Stdout: out, Stderr: out}, out
}

// TestUpgradeReportsWhatItCameTo says what `upgrade` prints: machine tokens
// for scripts, translated sentences for the two things a person reads.
func TestUpgradeReportsWhatItCameTo(t *testing.T) {
	res := upgrade.Result{
		Status: upgrade.StatusUpgraded, CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0",
		Version: "v1.1.0", Path: "/where/agent-pwd", PreviousPath: "/where/agent-pwd.prev",
		Daemon: upgrade.DaemonRestarted, DaemonVersion: "v1.1.0",
		Warning: upgrade.WarningDowngrade, Next: upgrade.NextUnlock,
	}
	c, out := textContext(t, i18n.EN)
	if code := emitUpgrade(c, res); code != 0 {
		t.Fatalf("a restart that came back: exit %d", code)
	}
	var printed map[string]any
	if err := json.Unmarshal(out.Bytes(), &printed); err != nil {
		t.Fatal(err)
	}
	// Machine tokens are printed as they are, untranslated.
	for key, want := range map[string]string{
		"status": upgrade.StatusUpgraded, "daemon": string(upgrade.DaemonRestarted),
		"version": "v1.1.0", "daemon_version": "v1.1.0", "previous_path": "/where/agent-pwd.prev",
	} {
		if got, _ := printed[key].(string); got != want {
			t.Errorf("%s: %v, want %q", key, printed[key], want)
		}
	}
	// The warning and the next step are the two sentences, translated.
	if warning, _ := printed["warning"].(string); !strings.Contains(warning, "older release") {
		t.Errorf("warning: %q", warning)
	}
	if next, _ := printed["next"].(string); !strings.Contains(next, "unlock") {
		t.Errorf("next: %q", next)
	}

	// In Chinese the sentences are Chinese; the tokens are not.
	c, out = textContext(t, i18n.ZHCN)
	if code := emitUpgrade(c, res); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if err := json.Unmarshal(out.Bytes(), &printed); err != nil {
		t.Fatal(err)
	}
	if warning, _ := printed["warning"].(string); !strings.Contains(warning, "较旧") {
		t.Errorf("Chinese warning: %q", warning)
	}
	if next, _ := printed["next"].(string); !strings.Contains(next, "unlock") {
		t.Errorf("Chinese next keeps the command name: %q", next)
	}

	// The binary changed and the daemon did not follow: a failure to act on.
	for _, state := range []upgrade.DaemonState{
		upgrade.DaemonStale, upgrade.DaemonStartFailed, upgrade.DaemonVersionMismatch,
	} {
		res.Daemon = state
		c, _ := textContext(t, i18n.EN)
		if code := emitUpgrade(c, res); code != 1 {
			t.Errorf("daemon %s: exit %d, want 1", state, code)
		}
	}
}

// TestUpgradeNamesWhatStoppedIt says which words a person gets for each way an
// upgrade can fail, each naming what to do about it.
func TestUpgradeNamesWhatStoppedIt(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("x: %w", upgrade.ErrRoot), "not as root"},
		{fmt.Errorf("%s: %w", "/opt/agent-pwd", upgrade.ErrNotWritable), "installer"},
		{upgrade.ErrUnsupportedPlatform, "no release build"},
		{upgrade.ErrRateLimited, "limiting requests"},
		{&upgrade.HTTPError{Status: 403, URL: "u", RetryAt: until}, "until"},
		{upgrade.ErrNoRelease, "no such release"},
		{&upgrade.HTTPError{Status: 503, URL: "u"}, "answered 503"},
		{&upgrade.ChecksumError{Asset: "a.tar.gz", Want: "aa", Got: "bb"}, "checksum mismatch"},
		{&url.Error{Op: "Get", URL: "https://x", Err: errors.New("refused")}, "could not reach"},
		{errors.New("something else"), "nothing was changed"},
	} {
		c, _ := textContext(t, i18n.EN)
		if got := describeUpgradeError(c, tc.err); !strings.Contains(got, tc.want) {
			t.Errorf("%v: %q does not say %q", tc.err, got, tc.want)
		}
	}
	// When the limit ends is in it, in the caller's own timezone.
	c, _ := textContext(t, i18n.EN)
	got := describeUpgradeError(c, &upgrade.HTTPError{Status: 403, URL: "u", RetryAt: until})
	if !strings.Contains(got, until.Local().Format(time.RFC3339)) {
		t.Errorf("when the limit ends: %q", got)
	}
}

// TestUpgradeChecksForARelease runs `upgrade --check` against a release
// service in the test: the whole command, short of touching anything on disk.
func TestUpgradeChecksForARelease(t *testing.T) {
	latest := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			http.Redirect(w, r, "/releases/tag/v1.1.0", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	defer latest.Close()
	roots := latest.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	src := &upgrade.Source{Latest: latest.URL + "/releases/latest",
		Base: latest.URL + "/releases/download", Client: upgrade.NewClient(roots)}
	fakeUpgradeDeps(t, src)
	// A check does not ask the daemon; should it ever, there is none to ask.
	stubDaemon(t, func(string, map[string]any) (map[string]any, *CallError) {
		t.Error("a check reached for the daemon")
		return nil, &CallError{Code: protocol.CodeNoDaemon, Message: "no daemon"}
	})

	// The test binary reports a version without a v, which is no release:
	// a check on it names the release it would need to be told to install.
	code, out, _ := runCLI("upgrade", "--check")
	if code != 0 {
		t.Fatalf("upgrade --check exit %d: %s", code, out)
	}
	var printed map[string]any
	if err := json.Unmarshal([]byte(out), &printed); err != nil {
		t.Fatal(err)
	}
	if status, _ := printed["status"].(string); status != upgrade.StatusDevBuild {
		t.Fatalf("status: %v, want %q", printed["status"], upgrade.StatusDevBuild)
	}
	if next, _ := printed["next"].(string); !strings.Contains(next, "--version") {
		t.Errorf("next: %q", next)
	}
	if got, _ := printed["latest_version"].(string); got != "v1.1.0" {
		t.Errorf("latest_version: %v", printed["latest_version"])
	}

	// A release named by hand is what the check reports on.
	code, out, _ = runCLI("upgrade", "--check", "--version", "v1.1.0")
	if code != 0 {
		t.Fatalf("upgrade --check --version exit %d: %s", code, out)
	}
	printed = nil
	if err := json.Unmarshal([]byte(out), &printed); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"status":          upgrade.StatusAvailable,
		"version":         "v1.1.0",
		"current_version": "1.0.0", // what the test binary reports of itself
	} {
		if got, _ := printed[key].(string); got != want {
			t.Errorf("%s: %v, want %q", key, printed[key], want)
		}
	}
	for _, key := range []string{"path", "previous_path", "daemon"} {
		if _, there := printed[key]; there {
			t.Errorf("a check printed %q", key)
		}
	}

	// The service gone: the error names what to do about it, and nothing was
	// changed.
	latest.Close()
	code, out, _ = runCLI("upgrade", "--check")
	if code != 1 {
		t.Fatalf("a closed service: exit %d", code)
	}
	if !strings.Contains(out, "could not reach the release service") {
		t.Errorf("a closed service: %s", out)
	}
}
