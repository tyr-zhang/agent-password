package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const fakeCLI = `#!/usr/bin/env bash
printf '%s\n' "$@" >> "$FAKE_LOG"
if [ "$1" = "--vault" ] && [ "$3" = "status" ]; then
  if [ -f "$FAKE_STATE" ]; then
    echo '{"unlocked":true}'
  else
    echo '{"unlocked":false}'
  fi
  exit 0
fi
if [ "$1" = "--vault" ] && [ "$3" = "unlock" ]; then
  : > "$FAKE_STATE"
  echo '{"status":"unlocked"}'
  exit 0
fi
if [ "$1" = "--vault" ] && [ "$3" = "fill" ] && [ "$4" = "--cred" ]; then
  echo '{"handle":"opaque-handle"}'
  exit 0
fi
echo '{"ok":true,"action":"done"}'
`

type harness struct {
	dir   string
	bin   string
	log   string
	state string
}

func newHarness(t *testing.T) harness {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "agent-pwd")
	if err := os.WriteFile(bin, []byte(fakeCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	return harness{dir: dir, bin: bin, log: filepath.Join(dir, "calls.log"), state: filepath.Join(dir, "state")}
}

func masterEnvName(vault string) string {
	var b strings.Builder
	b.WriteString("AGENT_PWD_")
	for _, r := range strings.ToUpper(vault) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func masterEnvFromArgs(args []string) string {
	for i, a := range args {
		if a == "--vault" && i+1 < len(args) {
			return masterEnvName(args[i+1])
		}
		if strings.HasPrefix(a, "--vault=") {
			return masterEnvName(strings.TrimPrefix(a, "--vault="))
		}
	}
	return "AGENT_PWD_"
}

func (h harness) run(t *testing.T, name string, unlocked bool, master string, args ...string) (string, string, int) {
	t.Helper()
	if unlocked {
		if err := os.WriteFile(h.state, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join("..", "scripts", name)
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(),
		"AGENT_PWD_BIN="+h.bin, masterEnvFromArgs(args)+"="+master,
		"FAKE_LOG="+h.log, "FAKE_STATE="+h.state)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return stdout.String(), stderr.String(), code
}

func calls(t *testing.T, h harness) string {
	t.Helper()
	b, err := os.ReadFile(h.log)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestScriptsSyntax(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are macOS/Linux only")
	}
	files, err := filepath.Glob(filepath.Join("..", "scripts", "*.sh"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no scripts found: %v", err)
	}
	files = append(files, filepath.Join("..", "scripts", "lib", "common.sh"))
	for _, f := range files {
		cmd := exec.Command("bash", "-n", f)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", f, err, out)
		}
	}
}

func TestSQLScriptUnlocksThenRunsAction(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are macOS/Linux only")
	}
	h := newHarness(t)
	out, _, code := h.run(t, "sql.sh", false, "master-value",
		"--vault", "jarvis", "--cred", "prod", "--", "SELECT 1")
	if code != 0 || !strings.Contains(out, `"action":"done"`) {
		t.Fatalf("sql script: %d %s", code, out)
	}
	log := calls(t, h)
	for _, want := range []string{"unlock", "--password", "master-value", "sql", "query", "SELECT 1"} {
		if !strings.Contains(log, want) {
			t.Fatalf("call log missing %q: %s", want, log)
		}
	}
	if strings.Contains(out, "master-value") {
		t.Fatal("script printed the master password")
	}
}

func TestVaultNameMapsToEnvironmentVariable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are macOS/Linux only")
	}
	h := newHarness(t)
	_, _, code := h.run(t, "sql.sh", false, "mapped-value",
		"--vault", "work-eu", "--cred", "prod", "--", "SELECT 1")
	if code != 0 {
		t.Fatalf("sql script exited %d", code)
	}
	if !strings.Contains(calls(t, h), "mapped-value") {
		t.Fatal("script did not use AGENT_PWD_WORK_EU")
	}
}

func TestScriptSkipsUnlockWhenAlreadyOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are macOS/Linux only")
	}
	h := newHarness(t)
	_, _, code := h.run(t, "redis.sh", true, "master-value",
		"--vault", "jarvis", "--cred", "cache", "--", "GET key")
	if code != 0 {
		t.Fatalf("redis script exited %d", code)
	}
	if strings.Contains(calls(t, h), "unlock") {
		t.Fatal("script unlocked an already unlocked vault")
	}
}

func TestScriptRequiresPasswordWhenLocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are macOS/Linux only")
	}
	h := newHarness(t)
	out, errOut, code := h.run(t, "sql.sh", false, "",
		"--vault", "jarvis", "--cred", "prod", "--", "SELECT 1")
	if code != 20 || !strings.Contains(out+errOut, `"code":20`) || !strings.Contains(errOut, "AGENT_PWD_JARVIS") {
		t.Fatalf("expected locked error naming AGENT_PWD_JARVIS, got %d %s%s", code, out, errOut)
	}
	if strings.Contains(calls(t, h), "sql") {
		t.Fatal("script ran an action on a locked vault")
	}
}

func TestScriptForwardsFlags(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are macOS/Linux only")
	}
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"api.sh", []string{"--vault", "v", "--cred", "svc", "--data", "body", "--header", "k:v", "--", "GET /v1/x"}, []string{"api", "call", "--data", "body", "--header", "k:v"}},
		{"env.sh", []string{"--vault", "v", "--cred", "vars", "--", "printenv", "TOKEN"}, []string{"env", "run", "printenv"}},
		{"ssh.sh", []string{"--vault", "v", "--cred", "host", "--", "uptime"}, []string{"ssh", "exec", "uptime"}},
		{"fill.sh", []string{"--vault", "v", "--cred", "web", "--field", "password", "--", "printenv"}, []string{"fill", "apply", "--handle", "opaque-handle", "printenv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hh := newHarness(t)
			_, errOut, code := hh.run(t, tc.name, true, "unused", tc.args...)
			if code != 0 {
				t.Fatalf("%s exited %d: %s", tc.name, code, errOut)
			}
			log := calls(t, hh)
			for _, want := range tc.want {
				if !strings.Contains(log, want) {
					t.Fatalf("%s log missing %q: %s", tc.name, want, log)
				}
			}
		})
	}
}
