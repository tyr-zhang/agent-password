package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/daemon"
	"github.com/tyr-zhang/agent-password/internal/platform"
)

const (
	verifyMaster = "cli-verify-master-pass"
	verifySite   = "cli-verify-site-canary-4321"
	verifyToken  = "cli-verify-token-canary-5555"
	verifyTyped  = "cli-verify-typed-value-8765"
)

// fakeTerminal controls what `cred verify` finds on standard input: with
// isTerminal it reports a terminal whose hidden read yields typed or fails
// with readErr, without one there is no terminal at all. It restores the real
// access when the test ends.
func fakeTerminal(t *testing.T, isTerminal bool, typed string, readErr error) {
	t.Helper()
	terminal, read := stdinIsTerminal, readHiddenLine
	t.Cleanup(func() { stdinIsTerminal, readHiddenLine = terminal, read })
	stdinIsTerminal = func() bool { return isTerminal }
	readHiddenLine = func() ([]byte, error) { return []byte(typed), readErr }
}

// runCLI executes one command line against whatever daemon is listening.
func runCLI(args ...string) (code int, out, errOut string) {
	var stdout, stderr bytes.Buffer
	code = Execute(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func mustRunCLI(t *testing.T, args ...string) {
	t.Helper()
	if code, out, errOut := runCLI(args...); code != 0 {
		t.Fatalf("%v exited %d: %s %s", args, code, out, errOut)
	}
}

// startDaemon runs a real daemon over a scratch data directory, so the CLI
// is exercised against the protocol and handlers that ship.
func startDaemon(t *testing.T) {
	t.Helper()
	// The home is kept short on purpose. Once "<home>/agent-pwd.sock" passes
	// 100 bytes, platform falls back to one socket directory shared by every
	// daemon of this user, and this daemon would collide with the one the
	// integration tests start while both test binaries run in parallel.
	home, err := os.MkdirTemp("", "ap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("AGENT_PWD_HOME", home)
	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := platform.Current().Dial()
		if err == nil {
			conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not come up")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// assertClean fails if text carries any of the secrets.
func assertClean(t *testing.T, where, text string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(text, s) {
			t.Fatalf("%s output leaked %q", where, s)
		}
	}
}

// TestCredVerifyRefusesWithoutATerminal covers the only input path of
// `cred verify`: without a terminal nothing is read, so no value can be
// piped or scripted into the comparison.
func TestCredVerifyRefusesWithoutATerminal(t *testing.T) {
	t.Setenv("AGENT_PWD_HOME", t.TempDir())
	fakeTerminal(t, false, "", nil)
	for _, tc := range []struct{ lang, message string }{
		{"en", "cred verify needs a terminal"},
		{"zh-CN", "cred verify 需要终端"},
	} {
		code, out, _ := runCLI("--lang", tc.lang, "cred", "verify", "github")
		// Exit 1 with the refusal; exit 20 would mean the daemon was asked.
		if code != 1 || !strings.Contains(out, tc.message) {
			t.Fatalf("%s: exit %d: %s", tc.lang, code, out)
		}
	}
}

func TestCredVerifyNeedsALabel(t *testing.T) {
	t.Setenv("AGENT_PWD_HOME", t.TempDir())
	// The usage text is inside JSON, where < and > are escaped.
	if code, out, _ := runCLI("cred", "verify"); code != 1 || !strings.Contains(out, "usage: cred verify") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestCredVerifyFlags(t *testing.T) {
	var cmd *Command
	for _, c := range registry {
		if c.Name == "cred verify" {
			cmd = c
		}
	}
	if cmd == nil {
		t.Fatal("cred verify command not registered")
	}
	ctx := &Context{Flags: map[string]string{}, Bools: map[string]bool{}}
	if err := parseFlags(cmd, []string{"site", "--field", "DEPLOY_TOKEN"}, ctx); err != nil {
		t.Fatalf("cred verify flags rejected: %v", err)
	}
	if ctx.Arg(0) != "site" || ctx.String("field", "") != "DEPLOY_TOKEN" {
		t.Fatalf("bad cred verify flags: %+v", ctx)
	}
	ctx = &Context{Flags: map[string]string{}, Bools: map[string]bool{}}
	if err := parseFlags(cmd, []string{"site"}, ctx); err != nil {
		t.Fatalf("cred verify without --field rejected: %v", err)
	}
	// Without --field the daemon picks: the password, or an envvar's only
	// variable. A value can never arrive by flag.
	if ctx.String("field", "") != "" {
		t.Fatalf("--field has a default it should not have: %q", ctx.String("field", ""))
	}
	if err := parseFlags(cmd, []string{"site", "--password", "x"}, ctx); err == nil {
		t.Fatal("cred verify accepts a value flag; it must not")
	}
}

func TestCredVerifyThroughTheDaemon(t *testing.T) {
	startDaemon(t)
	mustRunCLI(t, "init", "--password", verifyMaster)
	mustRunCLI(t, "unlock", "--password", verifyMaster)
	mustRunCLI(t, "cred", "add", "web", "site",
		"--secret", `{"username":"alice","password":"`+verifySite+`"}`)
	mustRunCLI(t, "cred", "add", "envvar", "deploy",
		"--secret", `{"vars":{"DEPLOY_TOKEN":"`+verifyToken+`","OTHER":"other-value"}}`)

	// A match is the result object and exit 0. The prompt names the label
	// and nothing typed is echoed.
	fakeTerminal(t, true, verifySite, nil)
	code, out, errOut := runCLI("cred", "verify", "site")
	if code != 0 || !strings.Contains(out, `"match": true`) {
		t.Fatalf("match: exit %d stdout %q", code, out)
	}
	if !strings.Contains(errOut, "value to compare for site:") || strings.Contains(errOut, verifySite) {
		t.Fatalf("prompt: %q", errOut)
	}
	assertClean(t, "match", out, verifySite)

	// A variable is named with --field; with two variables none is implied.
	fakeTerminal(t, true, verifyToken, nil)
	if code, out, _ := runCLI("cred", "verify", "deploy", "--field", "DEPLOY_TOKEN"); code != 0 || !strings.Contains(out, `"match": true`) {
		t.Fatalf("variable: exit %d: %s", code, out)
	}
	assertClean(t, "variable", out, verifyToken)
	fakeTerminal(t, true, verifyToken, nil)
	if code, out, _ := runCLI("cred", "verify", "deploy"); code != 1 || !strings.Contains(out, "use --field") {
		t.Fatalf("variable without --field: exit %d: %s", code, out)
	}

	// An empty line, an unreadable terminal or an unknown label ends the
	// command before or after the comparison, never inside it.
	for _, read := range []struct {
		typed string
		err   error
		want  string
	}{
		{"", nil, "no value entered"},
		{"", errors.New("io error"), "could not read the value"},
	} {
		fakeTerminal(t, true, read.typed, read.err)
		if code, out, _ := runCLI("cred", "verify", "site"); code != 1 || !strings.Contains(out, read.want) {
			t.Fatalf("%s: exit %d: %s", read.want, code, out)
		}
	}
	fakeTerminal(t, true, verifySite, nil)
	if code, out, _ := runCLI("cred", "verify", "no-such-credential"); code != 40 {
		t.Fatalf("unknown credential: exit %d: %s", code, out)
	}

	// A mismatch is still a complete answer: the result object is printed
	// and the exit code is non-zero.
	fakeTerminal(t, true, verifyTyped, nil)
	code, out, errOut = runCLI("cred", "verify", "site", "--field", "password")
	if code != 1 || !strings.Contains(out, `"match": false`) || !strings.Contains(out, `"retry_after": 1`) {
		t.Fatalf("mismatch: exit %d stdout %q stderr %q", code, out, errOut)
	}
	assertClean(t, "mismatch", out+errOut, verifySite, verifyTyped)

	// The wait applies to the right value too, and is reported as a failure
	// to run rather than as another answer.
	fakeTerminal(t, true, verifySite, nil)
	if code, out, _ := runCLI("cred", "verify", "site"); code != 1 || !strings.Contains(out, `"code": 1`) ||
		!strings.Contains(out, "too many failed attempts") || strings.Contains(out, "match") {
		t.Fatalf("backoff: exit %d stdout %q", code, out)
	}
	fakeTerminal(t, true, verifySite, nil)
	// `--human` follows the command; only --lang and --vault may precede it.
	if code, _, errOut := runCLI("cred", "verify", "site", "--human"); code != 1 || !strings.Contains(errOut, "retry after") {
		t.Fatalf("backoff in --human: exit %d stderr %q", code, errOut)
	}

	// The audit trail holds what happened, not what was compared.
	tailCode, tail, _ := runCLI("audit", "tail", "--n", "50")
	assertClean(t, "audit tail", tail, verifySite, verifyTyped, verifyToken, verifyMaster)
	if tailCode != 0 {
		t.Fatalf("audit tail: exit %d: %s", tailCode, tail)
	}
	for _, want := range []string{`"action": "verify"`, `"outcome": "match"`, `"outcome": "mismatch"`} {
		if !strings.Contains(tail, want) {
			t.Fatalf("audit tail lacks %s: %s", want, tail)
		}
	}

	mustRunCLI(t, "lock")
	fakeTerminal(t, true, verifySite, nil)
	if code, out, _ := runCLI("cred", "verify", "site"); code != 20 {
		t.Fatalf("locked vault: exit %d: %s", code, out)
	}
}
