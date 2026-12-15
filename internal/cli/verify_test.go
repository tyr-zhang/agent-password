package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/protocol"
)

const (
	verifyUser  = "alice@example.com"
	verifySite  = "cli-verify-site-canary-4321"
	verifyToken = "cli-verify-token-canary-5555"
	verifyTyped = "cli-verify-typed-value-8765"
)

// fakeTerminal controls what `cred verify` finds on standard input: with
// isTerminal it reports a terminal whose hidden read yields hidden and whose
// echoed read yields shown, both failing with readErr when it is set; without
// one there is no terminal at all. It restores the real access when the test
// ends.
func fakeTerminal(t *testing.T, isTerminal bool, hidden, shown string, readErr error) {
	t.Helper()
	terminal, hiddenRead, echoedRead := stdinIsTerminal, readHiddenLine, readEchoedLine
	t.Cleanup(func() { stdinIsTerminal, readHiddenLine, readEchoedLine = terminal, hiddenRead, echoedRead })
	stdinIsTerminal = func() bool { return isTerminal }
	readHiddenLine = func() ([]byte, error) { return []byte(hidden), readErr }
	readEchoedLine = func() ([]byte, error) { return []byte(shown), readErr }
}

type verdict func(args map[string]any) (map[string]any, *CallError)

// stubDaemon stands in for the daemon behind `cred verify`: it answers each
// request from answer and counts the requests that reach it. No test in this
// package starts a real daemon (see callDaemon).
func stubDaemon(t *testing.T, answer func(op string, args map[string]any) (map[string]any, *CallError)) *int {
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

// listed is what the wire makes of a list of field names: []any, as
// json.Unmarshal does.
func listed(fields []string) []any {
	out := make([]any, 0, len(fields))
	for _, field := range fields {
		out = append(out, field)
	}
	return out
}

// naming is a daemon that answers the request for field names with fields and
// every request carrying values with decide.
func naming(fields []string, decide verdict) func(string, map[string]any) (map[string]any, *CallError) {
	return func(_ string, args map[string]any) (map[string]any, *CallError) {
		if _, typed := args["values"]; !typed {
			return map[string]any{"fields": listed(fields)}, nil
		}
		return decide(args)
	}
}

func answered(result map[string]any) verdict {
	return func(map[string]any) (map[string]any, *CallError) { return result, nil }
}

func refused(code, message string, retryAfter int) verdict {
	return func(map[string]any) (map[string]any, *CallError) {
		return nil, &CallError{Code: code, Message: message, RetryAfter: retryAfter}
	}
}

// everyCall answers whatever the request is with the given error.
func everyCall(code, message string, retryAfter int) func(string, map[string]any) (map[string]any, *CallError) {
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
			t.Fatalf("%s output carries %q", where, s)
		}
	}
}

var (
	matchAnswer   = answered(map[string]any{"match": true})
	matchMismatch = map[string]any{"match": false, "retry_after": 1}
	login         = []string{"username", "password"}
	passwordOnly  = []string{"password"}
)

// TestCredVerifyRefusesWithoutATerminal covers the only input path of
// `cred verify`: without a terminal nothing is typed and the daemon is not
// asked, so no value can be piped or scripted into the comparison.
func TestCredVerifyRefusesWithoutATerminal(t *testing.T) {
	calls := stubDaemon(t, nil)
	fakeTerminal(t, false, verifySite, verifyUser, nil)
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
	if err := parseFlags(cmd, []string{"site", "--field", "username"}, ctx); err != nil {
		t.Fatalf("cred verify flags rejected: %v", err)
	}
	if ctx.Arg(0) != "site" || ctx.String("field", "") != "username" {
		t.Fatalf("bad cred verify flags: %+v", ctx)
	}
	ctx = &Context{Flags: map[string]string{}, Bools: map[string]bool{}}
	if err := parseFlags(cmd, []string{"site"}, ctx); err != nil {
		t.Fatalf("cred verify without --field rejected: %v", err)
	}
	// Without --field the daemon decides what is compared and names it back.
	// A value can never arrive by flag.
	if ctx.String("field", "") != "" {
		t.Fatalf("--field has a default it should not have: %q", ctx.String("field", ""))
	}
	if err := parseFlags(cmd, []string{"site", "--password", "x"}, ctx); err == nil {
		t.Fatal("cred verify accepts a value flag; it must not")
	}
}

// TestCredVerifyTypesWhatTheDaemonNames covers both steps: the daemon names
// the fields, each is typed at its own prompt in that order, and the typed
// values go back under exactly those names.
func TestCredVerifyTypesWhatTheDaemonNames(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string // the command line after `cred verify`
		fields     []string // what the daemon names
		hidden     string   // what the hidden read yields
		shown      string   // what the echoed read yields
		prompts    []string // the prompts, in order
		wantValues map[string]any
		wantField  string // the field both requests carry; none when empty
	}{
		{"the whole login", []string{"site"}, login, verifySite, verifyUser,
			[]string{"username (site): ", "password (site): "},
			map[string]any{"username": verifyUser, "password": verifySite}, ""},
		{"the password on its own", []string{"site", "--field", "password"}, passwordOnly, verifySite, verifyTyped,
			[]string{"password (site): "}, map[string]any{"password": verifySite}, "password"},
		{"the user name on its own", []string{"site", "--field", "username"}, []string{"username"}, verifyTyped, verifyUser,
			[]string{"username (site): "}, map[string]any{"username": verifyUser}, "username"},
		{"a variable", []string{"deploy", "--field", "DEPLOY_TOKEN"}, []string{"DEPLOY_TOKEN"}, verifyToken, verifyUser,
			[]string{"DEPLOY_TOKEN (deploy): "}, map[string]any{"DEPLOY_TOKEN": verifyToken}, "DEPLOY_TOKEN"},
		// A comma-separated list: the request carries it as it was typed, and
		// each field is read the way it is typed — the host shown, the
		// password hidden.
		{"a list of fields", []string{"site", "--field", "host,password"}, []string{"host", "password"}, verifySite, verifyUser,
			[]string{"host (site): ", "password (site): "},
			map[string]any{"host": verifyUser, "password": verifySite}, "host,password"},
		{"a list given one field at a time", []string{"site", "--field", "host", "--field", "password"},
			[]string{"host", "password"}, verifySite, verifyUser,
			[]string{"host (site): ", "password (site): "},
			map[string]any{"host": verifyUser, "password": verifySite}, "host,password"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent map[string]any
			calls := stubDaemon(t, func(op string, args map[string]any) (map[string]any, *CallError) {
				if op != "cred.verify" || args["id"] != tc.args[0] {
					t.Errorf("the request is %s %v, not the credential named", op, args)
				}
				if field, withField := args["field"]; withField != (tc.wantField != "") ||
					(withField && field != tc.wantField) {
					t.Errorf("the request carries field %v (present: %v), want %q", field, withField, tc.wantField)
				}
				values, typed := args["values"].(map[string]any)
				if !typed {
					return map[string]any{"fields": listed(tc.fields)}, nil
				}
				sent = values
				return map[string]any{"match": true}, nil
			})
			fakeTerminal(t, true, tc.hidden, tc.shown, nil)
			code, out, errOut := runCLI(append([]string{"cred", "verify"}, tc.args...)...)
			if code != 0 || !strings.Contains(out, `"match": true`) {
				t.Fatalf("exit %d: %s %s", code, out, errOut)
			}
			if *calls != 2 {
				t.Fatalf("the daemon was asked %d times, want once for the names and once with the values", *calls)
			}
			at := -1
			for _, prompt := range tc.prompts {
				i := strings.Index(errOut[at+1:], prompt)
				if i < 0 {
					t.Fatalf("stderr lacks %q in order: %q", prompt, errOut)
				}
				at += 1 + i
			}
			if len(sent) != len(tc.wantValues) {
				t.Fatalf("typed %v, want %v", sent, tc.wantValues)
			}
			for name, want := range tc.wantValues {
				if sent[name] != want {
					t.Fatalf("typed %v, want %v", sent, tc.wantValues)
				}
			}
			// A prompt names the field and the label. Nothing typed is shown
			// or reported by the CLI itself.
			assertClean(t, "cli", out+errOut, verifySite, verifyUser, verifyToken)
		})
	}
}

// TestCredVerifyRendersEveryAnswer covers how each kind of daemon answer
// reaches the person at the terminal, and that none of them carries the
// typed value.
func TestCredVerifyRendersEveryAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer verdict
		typed  string
		human  bool
		code   int
		out    []string // must appear on stdout
		stderr []string // must appear on stderr
		absent string   // must appear nowhere
	}{
		{"match", matchAnswer, verifySite, false, 0,
			[]string{`"match": true`}, []string{"password (site): "}, verifySite},
		{"match in --human", matchAnswer, verifySite, true, 0,
			[]string{"match: true"}, []string{"password (site): "}, verifySite},
		{"mismatch", answered(matchMismatch), verifyTyped, false, 1,
			[]string{`"match": false`, `"retry_after": 1`}, []string{"password (site): "}, verifyTyped},
		{"mismatch in --human", answered(matchMismatch), verifyTyped, true, 1,
			[]string{"match: false", "retry_after: 1"}, []string{"password (site): "}, verifyTyped},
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
			stubDaemon(t, naming(passwordOnly, tc.answer))
			fakeTerminal(t, true, tc.typed, verifyUser, nil)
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

// When the daemon stops the command at the first step, nothing is prompted
// for and no value is ever sent: an unknown label, a locked vault, the wait
// left by an earlier mismatch, or an answer that names nothing.
func TestCredVerifyStopsBeforeTypingWhenTheDaemonDoes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(string, map[string]any) (map[string]any, *CallError)
		code   int
		want   string
	}{
		{"unknown credential", everyCall(protocol.CodeNotFound, "credential not found", 0), 40, "credential not found"},
		{"locked vault", everyCall(protocol.CodeLocked, `vault "default" is locked`, 0), 20, "is locked"},
		{"a wait left by an earlier mismatch", everyCall(protocol.CodeMismatch, "too many failed attempts; retry in 1s", 1),
			1, "too many failed attempts"},
		{"nothing named", func(string, map[string]any) (map[string]any, *CallError) {
			return map[string]any{}, nil
		}, 1, "daemon response names nothing to compare"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubDaemon(t, tc.answer)
			fakeTerminal(t, true, verifySite, verifyUser, nil)
			code, out, errOut := runCLI("cred", "verify", "site")
			if code != tc.code || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want %q: %s %s", code, tc.want, out, errOut)
			}
			if *calls != 1 {
				t.Fatalf("the daemon was asked %d times, want once for the names only", *calls)
			}
			if strings.Contains(errOut, "(site): ") {
				t.Fatalf("a prompt was shown after the daemon stopped the command: %q", errOut)
			}
		})
	}
}

// An empty line or an unreadable terminal ends the command before the
// comparison; the typed values are never sent.
func TestCredVerifyStopsBeforeSendingValuesWhenNothingWasTyped(t *testing.T) {
	for _, tc := range []struct {
		name    string
		hidden  string
		readErr error
		want    string
	}{
		{"an empty line", "", nil, "no value entered"},
		{"an unreadable terminal", "", errors.New("io error"), "could not read the value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubDaemon(t, naming(passwordOnly, func(map[string]any) (map[string]any, *CallError) {
				t.Fatal("nothing was typed, yet values were sent")
				return nil, nil
			}))
			fakeTerminal(t, true, tc.hidden, verifyUser, tc.readErr)
			if code, out, _ := runCLI("cred", "verify", "site"); code != 1 || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want %q: %s", code, tc.want, out)
			}
			if *calls != 1 {
				t.Fatalf("the daemon was asked %d times, want once for the names only", *calls)
			}
		})
	}
}

func TestCredVerifyPromptIsTranslated(t *testing.T) {
	stubDaemon(t, naming(login, matchAnswer))
	fakeTerminal(t, true, verifySite, verifyUser, nil)
	// A user name is shown while typed, so the Chinese prompt names it the
	// same way the English one does, field first and label second.
	if code, _, errOut := runCLI("--lang", "zh-CN", "cred", "verify", "site"); code != 0 ||
		!strings.Contains(errOut, "username（site）：") || !strings.Contains(errOut, "password（site）：") {
		t.Fatalf("exit %d: %q", code, errOut)
	}
}
