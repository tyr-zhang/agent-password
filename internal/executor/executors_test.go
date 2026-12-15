package executor

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/store"
	"golang.org/x/crypto/ssh"
)

func testExec(secrets ...string) *Executor { return New(NewRedactor(secrets...), "") }

func TestEnvRunInjectsAndRedacts(t *testing.T) {
	const canary = "canary-env-12345678"
	cred := &store.Credential{Kind: store.KindEnvVar, Secret: store.Secret{Key: "SECRET_KEY", Value: canary}}
	res, err := testExec(canary).Run(context.Background(), cred, "env", map[string]any{
		"argv": anyArgs(shell("echo VALUE=$SECRET_KEY")),
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	out := res["output"].(string)
	if contains(out, canary) || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("secret not redacted: %q", out)
	}
}

func TestEnvRunInjectsEveryVariable(t *testing.T) {
	const first = "canary-first-11112222"
	const second = "canary-second-33334444"
	cred := &store.Credential{Kind: store.KindEnvVar, Secret: store.Secret{
		Vars: map[string]string{"FIRST_TOKEN": first, "SECOND_TOKEN": second},
	}}
	res, err := testExec().Run(context.Background(), cred, "env", map[string]any{
		"argv": anyArgs(shell("echo lengths=${#FIRST_TOKEN}:${#SECOND_TOKEN} values=$FIRST_TOKEN,$SECOND_TOKEN")),
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	out := res["output"].(string)
	if !strings.Contains(out, fmt.Sprintf("lengths=%d:%d", len(first), len(second))) {
		t.Fatalf("both variables were not injected: %q", out)
	}
	if contains(out, first) || contains(out, second) {
		t.Fatalf("value not redacted: %q", out)
	}
	names, _ := res["vars"].([]string)
	if len(names) != 2 || names[0] != "FIRST_TOKEN" || names[1] != "SECOND_TOKEN" {
		t.Fatalf("vars should list both names sorted: %#v", res["vars"])
	}
}

func TestFillSelectsEnvVarByName(t *testing.T) {
	const first = "canary-first-55556666"
	const second = "canary-second-77778888"
	multi := &store.Credential{Kind: store.KindEnvVar, Secret: store.Secret{
		Vars: map[string]string{"FIRST_TOKEN": first, "SECOND_TOKEN": second},
	}}
	e := testExec()
	handle, _, _, err := e.IssueFill(multi, []string{"SECOND_TOKEN"}, "sess", "client", 0)
	if err != nil {
		t.Fatalf("issue by name: %v", err)
	}
	if h := e.fillCalls[handle]; h == nil || h.values["SECOND_TOKEN"] != second {
		t.Fatalf("handle holds the wrong variable: %+v", e.fillCalls[handle])
	}
	if _, _, _, err := e.IssueFill(multi, []string{"value"}, "sess", "client", 0); err == nil {
		t.Fatal("--field value should be ambiguous with two variables")
	}
	if _, _, _, err := e.IssueFill(multi, []string{"MISSING"}, "sess", "client", 0); err == nil {
		t.Fatal("accepted an unknown variable name")
	}
	// A legacy single-pair credential keeps answering --field value.
	legacy := &store.Credential{Kind: store.KindEnvVar, Secret: store.Secret{Key: "ONLY_TOKEN", Value: first}}
	handle, _, _, err = e.IssueFill(legacy, []string{"value"}, "sess", "client", 0)
	if err != nil {
		t.Fatalf("legacy --field value: %v", err)
	}
	if h := e.fillCalls[handle]; h == nil || h.values["value"] != first {
		t.Fatalf("legacy handle value: %+v", e.fillCalls[handle])
	}
	if _, _, _, err := e.IssueFill(legacy, []string{"ONLY_TOKEN"}, "sess", "client", 0); err != nil {
		t.Fatalf("legacy pair by name: %v", err)
	}
}

func TestFillCarriesSeveralFields(t *testing.T) {
	const password = "multi-canary-13572468"
	const username = "alice@example.com"
	e := testExec()
	cred := &store.Credential{Kind: store.KindWeb, Secret: store.Secret{
		Username: username, Password: password}}

	handle, fields, _, err := e.IssueFill(cred, []string{"username", "password"}, "sess", "client", 0)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if len(fields) != 2 || fields[0] != "username" || fields[1] != "password" {
		t.Fatalf("issued fields should keep the requested order: %#v", fields)
	}

	res, err := e.Run(context.Background(), cred, "fill.apply", map[string]any{
		"handle": handle,
		"argv": anyArgs(shell(`printf 'u=%s p=%s bare=%s\n' "${#AGENT_PWD_FILL_USERNAME}" ` +
			`"${#AGENT_PWD_FILL_PASSWORD}" "${AGENT_PWD_FILL:-unset}"; read -r line; printf 'stdin=%s\n' "$line"`)),
	}, "sess", "client")
	if err != nil {
		t.Fatal(err)
	}
	out := res["output"].(string)
	if !strings.Contains(out, fmt.Sprintf("u=%d p=%d bare=unset", len(username), len(password))) {
		t.Fatalf("both values should arrive, without the single-value variable: %q", out)
	}
	if contains(out, password) || contains(out, username) {
		t.Fatalf("a value leaked into child output: %q", out)
	}
	// The stdin line is JSON with one key per field; the values are redacted in
	// the echoed output, so only the shape is asserted here.
	for _, want := range []string{`"username":`, `"password":`} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdin should carry JSON with %s: %q", want, out)
		}
	}
	if names, _ := res["fields"].([]string); len(names) != 2 {
		t.Fatalf("result should report the injected fields: %#v", res["fields"])
	}
	if _, err := e.ApplyFill(context.Background(), handle, "sess", "client", FillApply{Argv: []string{"true"}}); err == nil {
		t.Fatal("a multi-field handle must still be one-shot")
	}
}

func TestFillNoEnvUsesStdinOnly(t *testing.T) {
	const password = "noenv-canary-2468"
	e := testExec()
	cred := &store.Credential{Kind: store.KindWeb, Secret: store.Secret{Password: password}}
	handle, _, _, err := e.IssueFill(cred, []string{"password"}, "sess", "client", 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.Run(context.Background(), cred, "fill.apply", map[string]any{
		"handle": handle, "no_env": true,
		"argv": anyArgs(shell(`printf 'env=%s\n' "$(env | grep -c AGENT_PWD_FILL)"; read -r line; printf 'stdin_len=%s\n' "${#line}"`)),
	}, "sess", "client")
	if err != nil {
		t.Fatal(err)
	}
	out := res["output"].(string)
	if !strings.Contains(out, "env=0") {
		t.Fatalf("--no-env must leave no AGENT_PWD_FILL* variable: %q", out)
	}
	if !strings.Contains(out, fmt.Sprintf("stdin_len=%d", len(password))) {
		t.Fatalf("the value should still arrive on stdin: %q", out)
	}
}

func TestFillFieldSetValidation(t *testing.T) {
	e := testExec()
	cred := &store.Credential{Kind: store.KindEnvVar, Secret: store.Secret{
		Vars: map[string]string{"A_B": "one", "A-B": "two", "TOKEN": "three"}}}

	// Duplicates collapse instead of issuing the same value twice.
	_, fields, _, err := e.IssueFill(cred, []string{"TOKEN", "TOKEN"}, "sess", "client", 0)
	if err != nil || len(fields) != 1 {
		t.Fatalf("duplicates should collapse: %#v %v", fields, err)
	}
	// A_B and A-B would both become AGENT_PWD_FILL_A_B.
	if _, _, _, err := e.IssueFill(cred, []string{"A_B", "A-B"}, "sess", "client", 0); err == nil {
		t.Fatal("colliding environment names should be rejected")
	}
	many := make([]string, 0, MaxFillFields+1)
	for i := 0; i <= MaxFillFields; i++ {
		many = append(many, fmt.Sprintf("FIELD_%d", i))
	}
	if _, _, _, err := e.IssueFill(cred, many, "sess", "client", 0); err == nil {
		t.Fatalf("more than %d fields should be rejected", MaxFillFields)
	}
	// No field at all keeps the documented default.
	legacy := &store.Credential{Kind: store.KindWeb, Secret: store.Secret{Password: "default-field-1234"}}
	if _, fields, _, err := e.IssueFill(legacy, nil, "sess", "client", 0); err != nil ||
		len(fields) != 1 || fields[0] != "password" {
		t.Fatalf("empty field list should default to password: %#v %v", fields, err)
	}
}

func TestChildRunsInCallerDirectory(t *testing.T) {
	dir := t.TempDir()
	cred := &store.Credential{Kind: store.KindEnvVar, Secret: store.Secret{Key: "T_TOKEN", Value: "cwd-canary-1234"}}
	e := testExec()

	res, err := e.Run(context.Background(), cred, "env", map[string]any{
		"argv": anyArgs(shell("pwd")), "cwd": dir,
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// macOS reports /private/var for /var, so compare the resolved suffix.
	if out := strings.TrimSpace(res["output"].(string)); !strings.HasSuffix(out, dir) {
		t.Fatalf("env child ignored the caller directory: %q want suffix %q", out, dir)
	}

	handle, _, _, err := e.IssueFill(cred, []string{"value"}, "sess", "client", 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err = e.Run(context.Background(), cred, "fill.apply", map[string]any{
		"handle": handle, "argv": anyArgs(shell("pwd")), "cwd": dir,
	}, "sess", "client")
	if err != nil {
		t.Fatal(err)
	}
	if out := strings.TrimSpace(res["output"].(string)); !strings.HasSuffix(out, dir) {
		t.Fatalf("fill apply child ignored the caller directory: %q want suffix %q", out, dir)
	}

	// An unusable directory is ignored instead of failing the action.
	if _, err := e.Run(context.Background(), cred, "env", map[string]any{
		"argv": anyArgs(shell("true")), "cwd": filepath.Join(dir, "missing"),
	}, "", ""); err != nil {
		t.Fatalf("a missing cwd should not fail the action: %v", err)
	}
}

func TestFillHandleOneShotAndRetiredFields(t *testing.T) {
	const secret = "fill-canary-98765432"
	e := testExec(secret)
	cred := &store.Credential{Kind: store.KindWeb, Secret: store.Secret{Password: secret}}
	handle, _, expires, err := e.IssueFill(cred, []string{"password"}, "sess", "client", 0)
	if err != nil || handle == "" || expires.IsZero() {
		t.Fatalf("issue: %v", err)
	}
	res, err := e.Run(context.Background(), cred, "fill.apply", map[string]any{
		"handle": handle, "argv": anyArgs(shell("printf %s \"$AGENT_PWD_FILL\"")),
	}, "sess", "client")
	if err != nil {
		t.Fatal(err)
	}
	if contains(res["output"].(string), secret) {
		t.Fatal("fill leaked secret into child output")
	}
	if _, err := e.ApplyFill(context.Background(), handle, "sess", "client", FillApply{Argv: []string{"true"}}); err == nil {
		t.Fatal("replayed a one-shot handle")
	}
	// A web credential is its user name and password. The TOTP seed and the
	// URL it once carried are no longer fillable, with any other unknown field.
	for _, field := range []string{"totp", "url", "bogus"} {
		if _, _, _, err := e.IssueFill(cred, []string{field}, "", "", 0); err == nil {
			t.Fatalf("accepted field %q", field)
		}
	}
}

func TestRedisRunsWhatIsAsked(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// One connection per command, as the executor dials a fresh one: the
	// read is answered with a value, the write — which a read-only executor
	// would have refused before connecting at all — with +OK.
	go func() {
		for i, reply := range []string{"$5\r\nhello\r\n", "+OK\r\n"} {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(conn, reply)
			r := bufio.NewReader(conn)
			for j := 0; j < 5+i*2; j++ { // 5 lines for GET, 7 for "SET key v"
				if _, err := r.ReadString('\n'); err != nil {
					break
				}
			}
			conn.Close()
		}
	}()
	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	cred := &store.Credential{Kind: store.KindRedis, Secret: store.Secret{
		Host: host, Port: port,
	}}
	res, err := testExec().Run(context.Background(), cred, "redis", map[string]any{"query": "GET key"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res["output"].(string), "hello") {
		t.Fatalf("redis output: %+v", res)
	}
	res, err = testExec().Run(context.Background(), cred, "redis", map[string]any{"query": "SET key v"}, "", "")
	if err != nil {
		t.Fatalf("a write command was refused: %v", err)
	}
	if !strings.Contains(res["output"].(string), "OK") {
		t.Fatalf("redis write output: %+v", res)
	}
	// The two actions no longer accept each other's credential kind.
	if _, err := testExec().Run(context.Background(), cred, "sql", map[string]any{"query": "GET key"}, "", ""); err == nil {
		t.Fatal("sql accepted a redis credential")
	}
	db := &store.Credential{Kind: store.KindDB, Secret: store.Secret{Protocol: "mysql", Host: host, Port: port}}
	if _, err := testExec().Run(context.Background(), db, "redis", map[string]any{"query": "GET key"}, "", ""); err == nil {
		t.Fatal("redis accepted a db credential")
	}
	if _, err := testExec().Run(context.Background(), cred, "api", map[string]any{}, "", ""); err == nil {
		t.Fatal("the removed api action still dispatches")
	}
}

func TestSSHExecWithMockServer(t *testing.T) {
	t.Setenv("AGENT_PWD_HOME", t.TempDir())
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	_ = pub
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) == "ssh-pass" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sconn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer sconn.Close()
		go ssh.DiscardRequests(reqs)
		for ch := range chans {
			if ch.ChannelType() != "session" {
				ch.Reject(ssh.UnknownChannelType, "no")
				continue
			}
			channel, requests, err := ch.Accept()
			if err != nil {
				return
			}
			go func() {
				for req := range requests {
					if req.Type == "exec" {
						_ = req.Reply(true, nil)
						fmt.Fprintf(channel, "ran:%s", string(req.Payload))
						status := struct{ Status uint32 }{0}
						_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(status))
						channel.Close()
						return
					}
					_ = req.Reply(false, nil)
				}
			}()
		}
	}()
	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	cred := &store.Credential{Kind: store.KindSSH, Secret: store.Secret{
		Host: host, Port: port, ServerUser: "tester", Password: "ssh-pass",
	}}
	res, err := testExec().Run(context.Background(), cred, "ssh", map[string]any{
		"command": "echo hi", "insecure_host_key": true,
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res["output"].(string), "echo hi") {
		t.Fatalf("ssh output: %+v", res)
	}
	if _, err := testExec().Run(context.Background(), cred, "ssh", map[string]any{
		"command": "echo hi",
	}, "", ""); err == nil {
		t.Fatal("strict host key check was skipped")
	}
	ln.Close()
	wg.Wait()
}
