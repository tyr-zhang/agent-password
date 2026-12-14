package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/protocol"
)

const (
	verifySite  = "cli-verify-site-canary-4321"
	verifyToken = "cli-verify-token-canary-5555"
	verifyTyped = "cli-verify-typed-value-8765"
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

type daemonAnswer func(op string, args map[string]any) (map[string]any, *CallError)

// stubDaemon stands in for the daemon behind `cred verify`: it answers each
// request from answer and counts the requests that reach it. No test in this
// package starts a real daemon (see callDaemon).
func stubDaemon(t *testing.T, answer daemonAnswer) *int {
	t.Helper()
	calls := new(int)
	transport := callDaemon
	t.Cleanup(func() { callDaemon = transport })
	callDaemon = func(op string, args map[string]any) (map[string]any, *CallError) {
		*calls++
		return answer(op, args)
	}
	// Should the stub ever be bypassed, point the CLI at an empty directory
	// rather than at this user's real daemon.
	t.Setenv("AGENT_PWD_HOME", t.TempDir())
	return calls
}

func answered(result map[string]any) daemonAnswer {
	return func(string, map[string]any) (map[string]any, *CallError) { return result, nil }
}

func refused(code, message string, retryAfter int) daemonAnswer {
	return func(string, map[string]any) (map[string]any, *CallError) {
		return nil, &CallError{Code: code, Message: message, RetryAfter: retryAfter}
	}
}

// runCLI executes one command line. Standard input is faked separately.
func runCLI(args ...string) (code int, out, errOut string) {
	var stdout, stderr bytes.Buffer
	code = Execute(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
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

var (
	matchAnswer = answered(map[string]any{"match": true})
	mismatch    = map[string]any{"match": false, "retry_after": 1}
)

// TestCredVerifyRefusesWithoutATerminal covers the only input path of
// `cred verify`: without a terminal nothing is read, so no value can be
// piped or scripted into the comparison.
func TestCredVerifyRefusesWithoutATerminal(t *testing.T) {
	calls := stubDaemon(t, nil)
	fakeTerminal(t, false, "", nil)
	for _, tc := range []struct{ lang, message string }{
		{"en", "cred verify needs a terminal"},
		{"zh-CN", "cred verify 需要终端"},
	} {
		code, out, _ := runCLI("--lang", tc.lang, "cred", "verify", "github")
		// Exit 1 with the refusal; the daemon was never asked.
		if code != 1 || !strings.Contains(out, tc.message) {
			t.Fatalf("%s: exit %d: %s", tc.lang, code, out)
		}
	}
	if *calls != 0 {
		t.Fatalf("the daemon was asked %d times without a terminal", *calls)
	}
}

func TestCredVerifyNeedsALabel(t *testing.T) {
	calls := stubDaemon(t, nil)
	// The usage text is inside JSON, where < and > are escaped.
	if code, out, _ := runCLI("cred", "verify"); code != 1 || !strings.Contains(out, "usage: cred verify") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if *calls != 0 {
		t.Fatal("the daemon was asked without a label")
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

// TestCredVerifySendsWhatWasTyped pins the request: the label, the typed
// value, and a field only when one was named.
func TestCredVerifySendsWhatWasTyped(t *testing.T) {
	var gotOp string
	var gotArgs map[string]any
	calls := stubDaemon(t, func(op string, args map[string]any) (map[string]any, *CallError) {
		gotOp, gotArgs = op, args
		return map[string]any{"match": true}, nil
	})
	for _, tc := range []struct {
		args  []string
		field string
	}{
		{[]string{"site"}, ""},
		{[]string{"site", "--field", "password"}, "password"},
		{[]string{"deploy", "--field", "DEPLOY_TOKEN"}, "DEPLOY_TOKEN"},
	} {
		fakeTerminal(t, true, verifyToken, nil)
		if code, out, _ := runCLI(append([]string{"cred", "verify"}, tc.args...)...); code != 0 || !strings.Contains(out, `"match": true`) {
			t.Fatalf("%v: exit %d: %s", tc.args, code, out)
		}
		if gotOp != "cred.verify" || gotArgs["id"] != tc.args[0] || gotArgs["value"] != verifyToken {
			t.Fatalf("%v reached the daemon as %s %v", tc.args, gotOp, gotArgs)
		}
		field, sent := gotArgs["field"]
		if sent != (tc.field != "") || (sent && field != tc.field) {
			t.Fatalf("%v sent field %v (present: %v), want %q", tc.args, field, sent, tc.field)
		}
	}
	if *calls != 3 {
		t.Fatalf("the daemon was asked %d times, want 3", *calls)
	}
}

// TestCredVerifyRendersEveryAnswer covers how each kind of daemon answer
// reaches the person at the terminal, and that none of them carries the
// typed value.
func TestCredVerifyRendersEveryAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer daemonAnswer
		typed  string
		human  bool
		code   int
		out    []string // must appear on stdout
		stderr []string // must appear on stderr
		absent string   // must appear nowhere
	}{
		{"match", matchAnswer, verifySite, false, 0,
			[]string{`"match": true`}, []string{"value to compare for site:"}, verifySite},
		{"match in --human", matchAnswer, verifySite, true, 0,
			[]string{"match: true"}, []string{"value to compare for site:"}, verifySite},
		{"mismatch", answered(mismatch), verifyTyped, false, 1,
			[]string{`"match": false`, `"retry_after": 1`}, []string{"value to compare for site:"}, verifyTyped},
		{"mismatch in --human", answered(mismatch), verifyTyped, true, 1,
			[]string{"match: false", "retry_after: 1"}, []string{"value to compare for site:"}, verifyTyped},
		{"waiting after a mismatch", refused(protocol.CodeMismatch, "too many failed attempts; retry in 1s", 1), verifySite, false, 1,
			[]string{`"code": 1`, "too many failed attempts"}, nil, "match"},
		{"waiting after a mismatch in --human", refused(protocol.CodeMismatch, "too many failed attempts; retry in 1s", 1), verifySite, true, 1,
			nil, []string{"too many failed attempts", "retry after 1s"}, "match"},
		{"unknown credential", refused(protocol.CodeNotFound, "credential not found", 0), verifyTyped, false, 40,
			[]string{`"code": 40`, "credential not found"}, nil, "match"},
		{"locked vault", refused(protocol.CodeLocked, `vault "default" is locked`, 0), verifyTyped, false, 20,
			[]string{`"code": 20`, "is locked"}, nil, "match"},
		{"an answer with no match bit is not a match", answered(map[string]any{}), verifySite, false, 1, nil, nil, "match"},
		{"no answer at all", answered(nil), verifySite, false, 1, nil, nil, verifySite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubDaemon(t, tc.answer)
			fakeTerminal(t, true, tc.typed, nil)
			args := []string{"cred", "verify", "site"}
			if tc.human {
				args = append(args, "--human")
			}
			code, out, errOut := runCLI(args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d: %s %s", code, tc.code, out, errOut)
			}
			for _, want := range tc.out {
				if !strings.Contains(out, want) {
					t.Errorf("stdout lacks %q: %s", want, out)
				}
			}
			for _, want := range tc.stderr {
				if !strings.Contains(errOut, want) {
					t.Errorf("stderr lacks %q: %s", want, errOut)
				}
			}
			// The prompt may name the label, but no path may carry a value.
			if tc.absent != "" && strings.Contains(out+errOut, tc.absent) {
				t.Errorf("output carries %q: %s %s", tc.absent, out, errOut)
			}
			if tc.typed != "" && tc.typed != tc.absent && strings.Contains(out+errOut, tc.typed) {
				t.Errorf("output carries the typed value: %s %s", out, errOut)
			}
		})
	}
}

func TestCredVerifyPromptIsTranslated(t *testing.T) {
	stubDaemon(t, matchAnswer)
	fakeTerminal(t, true, verifySite, nil)
	if code, _, errOut := runCLI("--lang", "zh-CN", "cred", "verify", "site"); code != 0 ||
		!strings.Contains(errOut, "输入 site 的待比较值：") || strings.Contains(errOut, verifySite) {
		t.Fatalf("exit %d: %q", code, errOut)
	}
}

// An empty line, an unreadable terminal or a missing terminal ends the
// command before the comparison; the daemon is never asked.
func TestCredVerifyStopsBeforeAskingWhenNothingWasTyped(t *testing.T) {
	for _, tc := range []struct {
		name       string
		isTerminal bool
		readErr    error
		want       string
	}{
		{"empty line", true, nil, "no value entered"},
		{"unreadable terminal", true, errors.New("io error"), "could not read the value"},
		{"no terminal", false, nil, "cred verify needs a terminal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubDaemon(t, nil)
			fakeTerminal(t, tc.isTerminal, "", tc.readErr)
			if code, out, _ := runCLI("cred", "verify", "site"); code != 1 || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want %q: %s", code, tc.want, out)
			}
			if *calls != 0 {
				t.Fatalf("the daemon was asked %d times", *calls)
			}
		})
	}
}
