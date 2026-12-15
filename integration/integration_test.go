package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/cli"
	"github.com/tyr-zhang/agent-password/internal/daemon"
	"github.com/tyr-zhang/agent-password/internal/platform"
	"github.com/tyr-zhang/agent-password/internal/protocol"
)

const (
	master = "integration-master-pass"
	canary = "integration-canary-secret-1234"
)

func run(args ...string) (int, string) {
	var out bytes.Buffer
	code := cli.Execute(args, &out, &out)
	return code, out.String()
}

func mustRun(t *testing.T, args ...string) map[string]any {
	t.Helper()
	code, out := run(args...)
	if code != 0 {
		t.Fatalf("%v exited %d: %s", args, code, out)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("%v produced invalid JSON: %s", args, out)
	}
	return result
}

func waitForDaemon(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := platform.Current().Dial()
		if err == nil {
			conn.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("daemon did not come up")
}

func TestFullCLIAndDaemonFlow(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	if code, out := run("init", "--password", master); code != 0 {
		t.Fatalf("init: %d %s", code, out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitForDaemon(t)
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("daemon did not stop")
		}
	}()

	mustRun(t, "unlock", "--password", master)
	added := mustRun(t, "cred", "add", "envvar", "demo",
		"--secret", `{"key":"TOKEN","value":"`+canary+`"}`)
	id, _ := added["credential"].(map[string]any)["id"].(string)
	if id == "" {
		t.Fatalf("no credential id: %+v", added)
	}
	listed := mustRun(t, "cred", "list")
	if len(listed["credentials"].([]any)) != 1 {
		t.Fatal("credential was not listed")
	}
	shown := mustRun(t, "cred", "show", id)
	shownJSON, _ := json.Marshal(shown)
	if strings.Contains(string(shownJSON), canary) || strings.Contains(string(shownJSON), "value") {
		t.Fatalf("cred show leaked a secret: %s", shownJSON)
	}

	envArgs := append([]string{"env", "run", "--cred", id, "--"}, helper("printenv", "V", "TOKEN")...)
	res := mustRun(t, envArgs...)
	if strings.Contains(mustJSON(res), canary) || !strings.Contains(mustJSON(res), "[REDACTED]") {
		t.Fatalf("env output leaked canary: %v", res)
	}

	// Writes and other side-effecting actions no longer wait for approval:
	// an unlocked vault runs them immediately.
	writeArgs := append([]string{"env", "run", "--cred", id, "--"}, helper("exit0")...)
	if code, out := run(writeArgs...); code != 0 {
		t.Fatalf("action should run without approval: exit %d: %s", code, out)
	}

	verify := mustRun(t, "audit", "verify")
	if verify["ok"] != true || verify["records"].(float64) < 4 {
		t.Fatalf("audit verify: %+v", verify)
	}
	mustRun(t, "lock")
	if code, out := run("env", "run", "--cred", id, "--", "true"); code != 20 {
		t.Fatalf("locked action exit %d: %s", code, out)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestDaemonNotRunningExitCode(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	if code, _ := run("status"); code != 20 {
		t.Fatalf("status without daemon exit %d", code)
	}
}

func TestNoCommandOutputLeaksSecrets(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	mustRun(t, "init", "--password", master)
	ctx, cancel := context.WithCancel(context.Background())
	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitForDaemon(t)
	defer func() {
		cancel()
		<-done
	}()
	mustRun(t, "unlock", "--password", master)

	canaries := []string{
		"web-canary-secret-9876",
		"db-canary-secret-9876",
		"ssh-canary-secret-9876",
		"env-canary-secret-9876",
	}
	adds := [][]string{
		{"cred", "add", "web", "site", "--secret", `{"username":"alice","password":"` + canaries[0] + `"}`},
		{"cred", "add", "db", "database", "--secret", `{"protocol":"mysql","host":"127.0.0.1","server_user":"u","password":"` + canaries[1] + `"}`},
		{"cred", "add", "ssh", "host", "--secret", `{"host":"127.0.0.1","server_user":"u","password":"` + canaries[2] + `"}`},
		{"cred", "add", "envvar", "env", "--secret", `{"key":"CANARY","value":"` + canaries[3] + `"}`},
	}
	var ids []string
	for _, args := range adds {
		res := mustRun(t, args...)
		cred, _ := res["credential"].(map[string]any)
		ids = append(ids, cred["id"].(string))
	}
	res := mustRun(t, "fill", "--cred", ids[0], "--field", "password")
	handle, _ := res["handle"].(string)

	commands := [][]string{
		{"status"}, {"cred", "list"}, {"cred", "show", ids[0]}, {"cred", "show", ids[2]},
		{"audit", "tail"}, {"audit", "verify"}, {"doctor"}, {"docs"}, {"docs", "--lang", "zh-CN"},
		{"fill", "--cred", ids[1], "--field", "password"},
		{"fill", "apply", "--handle", handle, "--", "true"},
		{"env", "run", "--cred", ids[3], "--", "true"},
	}
	for _, args := range commands {
		_, out := run(args...)
		for _, canary := range canaries {
			if strings.Contains(out, canary) {
				t.Fatalf("%v leaked %q: %s", args, canary, out)
			}
		}
	}
	auditData, err := os.ReadFile(filepath.Join(home, "vaults", "default", "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range canaries {
		if strings.Contains(string(auditData), canary) {
			t.Fatalf("audit log leaked %q", canary)
		}
	}
}

func TestDurationUnlock(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	mustRun(t, "init", "--password", master)
	cfg := daemon.DefaultConfig()
	cfg.IdleTimeout = 30 * time.Millisecond
	cfg.HardTimeout = time.Hour
	d, err := daemon.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitForDaemon(t)
	defer func() {
		cancel()
		<-done
	}()

	// Bad durations are rejected before the password check, without consuming attempts.
	for _, bad := range []struct{ value, message string }{
		{"bogus", "invalid --duration"},
		{"0", "invalid --duration"},
		{"2h", "exceeds hard timeout"},
	} {
		code, out := run("unlock", "--password", master, "--duration", bad.value)
		if code != 1 || !strings.Contains(out, bad.message) {
			t.Fatalf("unlock --duration %s: %d %s", bad.value, code, out)
		}
	}
	if failures := mustRun(t, "status")["failures"]; failures != float64(0) {
		t.Fatalf("bad durations consumed unlock attempts: %v", failures)
	}

	mustRun(t, "unlock", "--password", master, "--duration", "500ms")
	status := mustRun(t, "status")
	if status["unlocked"] != true {
		t.Fatalf("duration unlock did not unlock: %v", status)
	}
	if _, ok := status["expires_at"].(string); !ok {
		t.Fatalf("status has no expires_at: %v", status)
	}
	// Well past the configured idle timeout, the per-unlock deadline still holds.
	time.Sleep(120 * time.Millisecond)
	if status = mustRun(t, "status"); status["unlocked"] != true {
		t.Fatalf("idle timeout ended the duration unlock early: %v", status)
	}

	time.Sleep(600 * time.Millisecond)
	for i := 0; i < 10; i++ {
		status = mustRun(t, "status")
		if status["unlocked"] == false {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status["unlocked"] != false {
		t.Fatalf("session did not lock at the duration deadline: %v", status)
	}
	if code, _ := run("cred", "list"); code != 20 {
		t.Fatalf("locked session allowed cred list: %d", code)
	}
	mustRun(t, "unlock", "--password", master, "--duration", "2s")
	if status = mustRun(t, "status"); status["unlocked"] != true {
		t.Fatalf("re-unlock failed: %v", status)
	}
}

func TestPasswordRotationPreservesVault(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	mustRun(t, "init", "--password", master)
	ctx, cancel := context.WithCancel(context.Background())
	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitForDaemon(t)
	defer func() {
		cancel()
		<-done
	}()
	mustRun(t, "unlock", "--password", master)
	added := mustRun(t, "cred", "add", "envvar", "rotate",
		"--secret", `{"key":"K","value":"rotation-canary-1234"}`)
	cred, _ := added["credential"].(map[string]any)
	id := cred["id"].(string)

	const next = "rotated-master-pass-9876"
	mustRun(t, "rotate-password", "--password", master, "--new-password", next)
	mustRun(t, "lock")
	mustRun(t, "unlock", "--password", next)
	listed := mustRun(t, "cred", "list")
	if n := len(listed["credentials"].([]any)); n != 1 {
		t.Fatalf("credentials lost after rotation: %d", n)
	}
	if code, _ := run("unlock", "--password", master); code != 20 {
		t.Fatalf("old password still accepted after rotation: %d", code)
	}
	res := mustRun(t, "env", "run", "--cred", id, "--", "true")
	if res["exit_code"] != float64(0) || res["credential_id"] != id {
		t.Fatalf("credential unusable after rotation: %+v", res)
	}
}

func TestChineseOutputKeepsMachineTokens(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	t.Setenv("AGENT_PWD_LANG", "zh-CN")
	mustRun(t, "init", "--password", master)
	ctx, cancel := context.WithCancel(context.Background())
	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitForDaemon(t)
	defer func() {
		cancel()
		<-done
	}()
	mustRun(t, "unlock", "--password", master)

	status := mustRun(t, "status")
	if status["unlocked"] != true {
		t.Fatalf("status machine token changed: %+v", status)
	}
	added := mustRun(t, "cred", "add", "envvar", "双语",
		"--secret", `{"key":"TOKEN","value":"bilingual-canary-1234"}`)
	cred, _ := added["credential"].(map[string]any)
	id := cred["id"].(string)
	if !strings.HasPrefix(id, "cred_") {
		t.Fatalf("credential id format changed: %q", id)
	}
	res := mustRun(t, "env", "run", "--cred", id, "--", "true")
	if res["credential_id"] != id || res["exit_code"] != float64(0) {
		t.Fatalf("action machine tokens changed: %+v", res)
	}
	if strings.Contains(mustJSON(res), "bilingual-canary-1234") {
		t.Fatal("secret leaked in Chinese mode")
	}
	code, docsOut := run("docs")
	if code != 0 || !strings.Contains(docsOut, "AI 集成契约") || !strings.Contains(docsOut, "cred show") {
		t.Fatalf("Chinese contract: %d %s", code, docsOut)
	}
}

// TestTwoVaultsThroughCLI drives the real CLI: two vaults in one daemon, each
// with its own master password, and no path from one to the other.
func TestTwoVaultsThroughCLI(t *testing.T) {
	const alphaCanary = "alpha-cli-canary-9876"
	const betaCanary = "beta-cli-canary-5432"
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)

	mustRun(t, "init", "--vault", "alpha", "--password", master)
	mustRun(t, "init", "--vault", "beta", "--password", master+"-beta")

	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = d.Run(ctx) }()
	waitForDaemon(t)
	defer func() {
		cancel()
		d.Stop()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("daemon did not stop")
		}
	}()

	mustRun(t, "unlock", "--vault", "alpha", "--password", master)
	mustRun(t, "unlock", "--vault", "beta", "--password", master+"-beta")
	mustRun(t, "cred", "add", "envvar", "shared-label", "--vault", "alpha",
		"--secret", `{"vars":{"TOKEN":"`+alphaCanary+`"}}`)
	mustRun(t, "cred", "add", "envvar", "shared-label", "--vault", "beta",
		"--secret", `{"vars":{"TOKEN":"`+betaCanary+`"}}`)

	// Each vault sees only its own value, and neither output carries the other.
	for _, tc := range []struct{ vault, canary, other string }{
		{"alpha", alphaCanary, betaCanary},
		{"beta", betaCanary, alphaCanary},
	} {
		args := append([]string{"env", "run", "--vault", tc.vault, "--cred", "shared-label", "--"},
			helper("length", "TOKEN")...)
		res := mustRun(t, args...)
		out := mustJSON(res)
		if !strings.Contains(out, "LEN="+strconv.Itoa(len(tc.canary))) {
			t.Fatalf("%s injected the wrong value: %s", tc.vault, out)
		}
		if strings.Contains(out, tc.canary) || strings.Contains(out, tc.other) {
			t.Fatalf("%s leaked a canary: %s", tc.vault, out)
		}
	}

	// A credential that exists only in alpha is unknown in beta.
	mustRun(t, "cred", "add", "envvar", "alpha-only", "--vault", "alpha",
		"--secret", `{"vars":{"TOKEN":"`+alphaCanary+`"}}`)
	if code, out := run("cred", "show", "alpha-only", "--vault", "beta"); code == 0 {
		t.Fatalf("beta resolved alpha's credential: %s", out)
	}

	// vault list reports both; lock --all closes both.
	listed := mustJSON(mustRun(t, "vault", "list"))
	for _, name := range []string{"alpha", "beta"} {
		if !strings.Contains(listed, `"name":"`+name+`"`) {
			t.Fatalf("vault list is missing %s: %s", name, listed)
		}
	}
	mustRun(t, "lock", "--all")
	for _, vault := range []string{"alpha", "beta"} {
		if code, _ := run("cred", "list", "--vault", vault); code != 20 {
			t.Fatalf("%s should be locked after lock --all (exit %d)", vault, code)
		}
	}

	// Audit chains verify independently.
	for _, vault := range []string{"alpha", "beta"} {
		mustRun(t, "audit", "verify", "--vault", vault)
	}
}

// TestCredVerifyThroughIPC drives `cred verify` from the CLI into the daemon
// over the real socket, through Call: the transport the command uses. A
// terminal cannot be faked from outside the cli package, so the terminal
// gate, the prompts and the rendering of answers are covered there, without
// a daemon.
func TestCredVerifyThroughIPC(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	mustRun(t, "init", "--password", master)
	ctx, cancel := context.WithCancel(context.Background())
	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitForDaemon(t)
	defer func() {
		cancel()
		<-done
	}()
	mustRun(t, "unlock", "--password", master)

	const (
		siteUser = "ipc-user@example.com"
		sitePass = "ipc-site-canary-8642"
		token    = "ipc-token-canary-9753"
		typed    = "ipc-typed-value-1357"
	)
	mustRun(t, "cred", "add", "web", "site",
		"--secret", `{"username":"`+siteUser+`","password":"`+sitePass+`"}`)
	mustRun(t, "cred", "add", "envvar", "deploy",
		"--secret", `{"vars":{"DEPLOY_TOKEN":"`+token+`","OTHER":"x"}}`)

	// The first step names what to type. It compares nothing.
	plan, cerr := cli.Call("cred.verify", map[string]any{"id": "site"})
	if cerr != nil {
		t.Fatalf("what site compares: %v", cerr)
	}
	if fields, _ := plan["fields"].([]any); len(fields) != 2 || fields[0] != "username" || fields[1] != "password" {
		t.Fatalf("a web credential should compare the whole login: %v", plan)
	}

	// A match carries the one bit and nothing else, and needs the whole login.
	res, cerr := cli.Call("cred.verify", map[string]any{"id": "site",
		"values": map[string]string{"username": siteUser, "password": sitePass}})
	if cerr != nil || res["match"] != true || len(res) != 1 {
		t.Fatalf("match: %+v %v", res, cerr)
	}
	res, cerr = cli.Call("cred.verify", map[string]any{"id": "deploy", "field": "DEPLOY_TOKEN",
		"values": map[string]string{"DEPLOY_TOKEN": token}})
	if cerr != nil || res["match"] != true || len(res) != 1 {
		t.Fatalf("variable: %+v %v", res, cerr)
	}

	// A request that names nothing comparable, or types too little, is
	// refused without an attempt.
	if _, cerr = cli.Call("cred.verify", map[string]any{"id": "deploy",
		"values": map[string]string{"DEPLOY_TOKEN": token}}); cerr == nil || cerr.Code != protocol.CodeBadArgs {
		t.Fatalf("two variables, none named: %v", cerr)
	}
	if _, cerr = cli.Call("cred.verify", map[string]any{"id": "site",
		"values": map[string]string{"username": siteUser}}); cerr == nil || cerr.Code != protocol.CodeBadArgs {
		t.Fatalf("no password typed: %v", cerr)
	}
	if _, cerr = cli.Call("cred.verify", map[string]any{"id": "missing",
		"values": map[string]string{"password": typed}}); cerr == nil || cerr.Code != protocol.CodeNotFound {
		t.Fatalf("unknown credential: %v", cerr)
	}

	// A wrong user name alone is a mismatch, with the password right.
	res, cerr = cli.Call("cred.verify", map[string]any{"id": "site",
		"values": map[string]string{"username": typed, "password": sitePass}})
	if cerr != nil || res["match"] != false || res["retry_after"] != float64(1) {
		t.Fatalf("mismatch: %+v %v", res, cerr)
	}
	// The wait that follows holds the right values too, and the first step as well.
	right := map[string]string{"username": siteUser, "password": sitePass}
	if _, cerr = cli.Call("cred.verify", map[string]any{"id": "site", "values": right}); cerr == nil ||
		cerr.Code != protocol.CodeMismatch || cerr.RetryAfter < 1 {
		t.Fatalf("the wait let a request through: %v", cerr)
	}
	if _, cerr = cli.Call("cred.verify", map[string]any{"id": "site"}); cerr == nil || cerr.Code != protocol.CodeMismatch {
		t.Fatalf("the wait let the first step name the fields: %v", cerr)
	}

	// The audit trail holds what happened, not what was compared.
	trail := mustJSON(mustRun(t, "audit", "tail", "--n", "50"))
	for _, secret := range []string{siteUser, sitePass, token, typed, master} {
		if strings.Contains(trail, secret) {
			t.Fatalf("audit tail leaked %q: %s", secret, trail)
		}
	}
	for _, want := range []string{`"action":"verify"`, `"outcome":"match"`, `"outcome":"mismatch"`} {
		if !strings.Contains(trail, want) {
			t.Fatalf("audit tail lacks %s: %s", want, trail)
		}
	}

	// A locked vault answers before any comparison.
	mustRun(t, "lock")
	if _, cerr = cli.Call("cred.verify", map[string]any{"id": "site", "values": right}); cerr == nil ||
		cerr.Code != protocol.CodeLocked {
		t.Fatalf("locked vault: %v", cerr)
	}
}
