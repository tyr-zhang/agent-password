package cli

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/tyr-zhang/agent-password/internal/crypto"
	"github.com/tyr-zhang/agent-password/internal/i18n"
)

func init() {
	register(&Command{
		Name: "ssh exec", Group: "Actions (AI)", Syntax: "agent-pwd ssh exec --cred <label/id> -- <command...>",
		Summary: "run a command over SSH using the stored credential, return redacted stdout",
		Flags: []Flag{{Name: "cred", Summary: "credential label or id"},
			{Name: "insecure-host-key", Bool: true, Summary: "allow unknown host keys (use only for tests)"}},
		Doc: []string{"Passwords/private keys are never returned. Strict known_hosts verification is the default."},
		Run: func(c *Context) int {
			cmd := strings.Join(c.ArgsFrom(0), " ")
			result, e := Call("action.ssh", map[string]any{
				"cred": c.String("cred", ""), "command": cmd,
				"insecure_host_key": c.Bool("insecure-host-key"),
			})
			return emitAction(c, result, e)
		},
	})
	register(&Command{
		Name: "sql query", Group: "Actions (AI)", Syntax: `agent-pwd sql query --cred <label/id> -- "<SQL>" [--arg v]...`,
		Summary: "execute SQL on a db credential (mysql/postgres)",
		Flags:   []Flag{{Name: "cred", Summary: "db credential label or id"}, {Name: "arg", Summary: "bind parameter (repeatable)"}},
		Run: func(c *Context) int {
			result, e := Call("action.sql", map[string]any{
				"cred": c.String("cred", ""), "query": c.Arg(0), "args": c.Strings("arg"),
			})
			return emitAction(c, result, e)
		},
	})
	register(&Command{
		Name: "redis cmd", Group: "Actions (AI)", Syntax: `agent-pwd redis cmd --cred <label/id> -- "GET key" [--arg v]...`,
		Summary: "run any redis command on a redis credential, writes included",
		Flags:   []Flag{{Name: "cred", Summary: "redis credential label or id"}, {Name: "arg", Summary: "extra command argument (repeatable)"}},
		Doc:     []string{"The command runs as typed, like the SQL and SSH actions; what runs is on the audit trail before and after it runs."},
		Run: func(c *Context) int {
			result, e := Call("action.redis", map[string]any{
				"cred": c.String("cred", ""), "query": c.Arg(0), "args": c.Strings("arg"),
			})
			return emitAction(c, result, e)
		},
	})
	register(&Command{
		Name: "api call", Group: "Actions (AI)", Syntax: `agent-pwd api call --cred <label/id> -- "POST /v1/chat" [--data body] [--header k:v]...`,
		Summary: "call the API this credential is pinned to; the token reaches only the daemon's own request",
		Flags: []Flag{{Name: "cred", Summary: "api credential label or id"},
			{Name: "data", Summary: "request body"},
			{Name: "header", Summary: "extra header k:v (repeatable, none carries the token)"}},
		Doc: []string{
			"The daemon makes the request itself: the token is injected into its one request and never into any child process, output or audit record.",
			`The request names a method and a path, as in "POST /v1/chat"; a bare "/v1/chat" is a GET. It goes to the origin the credential pins — an https one, or http on localhost for the local development kind — and nowhere else, and redirects are not followed: a 3xx with its Location is the answer.`,
			"The answer is the status, the body redacted and capped like every other action's output.",
			"There is no approval step, no allowlist of paths and no content filtering here, as nowhere else in agent-pwd: the lock is the boundary, and what runs is audited. What an agent may say to a model is a different layer's job.",
		},
		Run: func(c *Context) int {
			result, e := Call("action.api", map[string]any{
				"cred": c.String("cred", ""), "query": c.Arg(0),
				"data": c.String("data", ""), "headers": c.Strings("header"),
			})
			return emitAction(c, result, e)
		},
	})
	register(&Command{
		Name: "env run", Group: "Actions (AI)", Syntax: "agent-pwd env run --cred <label/id> -- <command...>",
		Summary: "inject an envvar credential's variables into a child process and return redacted output",
		Flags:   []Flag{{Name: "cred", Summary: "envvar credential label or id"}},
		Run: func(c *Context) int {
			result, e := Call("action.env", map[string]any{
				"cred": c.String("cred", ""), "argv": c.ArgsFrom(0),
			})
			return emitAction(c, result, e)
		},
	})
	register(&Command{
		Name: "fill", Group: "Actions (AI)", Syntax: "agent-pwd fill --cred <label/id> --field username|password|<VAR>",
		Summary: "issue a one-shot, expiring handle; never returns the secret itself",
		Flags: []Flag{{Name: "cred", Summary: "credential label or id"},
			{Name: "field", Summary: "field to inject (repeatable; one handle can carry several)", Default: "password"}},
		Doc: []string{"Consume with `fill apply --handle <handle> -- <command>`. The handle expires in 60 seconds.",
			"For an envvar credential with several variables, pass the variable name: --field <KEY>.",
			"Repeat --field to put several values in one handle; the child then reads AGENT_PWD_FILL_<NAME> or one line of JSON on stdin."},
		Run: func(c *Context) int {
			result, e := Call("fill.issue", map[string]any{
				"cred": c.String("cred", ""), "fields": c.Strings("field"),
			})
			return emitAction(c, result, e)
		},
	})
	register(&Command{
		Name: "fill apply", Group: "Actions (AI)", Syntax: "agent-pwd fill apply --handle <h> -- <command...>",
		Summary: "consume a fill handle and inject the value into a child process via stdin/env",
		Flags: []Flag{{Name: "handle", Summary: "opaque handle from `fill`"},
			{Name: "no-env", Bool: true, Summary: "inject through stdin only, setting no environment variable"}},
		Run: func(c *Context) int {
			result, e := Call("fill.apply", map[string]any{
				"handle": c.String("handle", ""), "argv": c.ArgsFrom(0), "no_env": c.Bool("no-env"),
			})
			return emitAction(c, result, e)
		},
	})
}

// emitAction prints an action result. Actions no longer return a pending
// state: an unlocked vault either runs the action or fails.
func emitAction(c *Context, result map[string]any, e *CallError) int {
	return emit(c, result, e)
}

func deriveKEKFromStatus(password string) ([]byte, error) {
	status, e := Call("status", map[string]any{})
	if e != nil {
		return nil, e
	}
	kdf, ok := status["kdf"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s", i18n.T(currentLang, "status response has no KDF parameters"))
	}
	saltText, _ := kdf["salt"].(string)
	saltBytes, err := base64.StdEncoding.DecodeString(saltText)
	if err != nil || len(saltBytes) != crypto.SaltLen {
		return nil, fmt.Errorf("%s", i18n.T(currentLang, "invalid salt in status response"))
	}
	var salt [crypto.SaltLen]byte
	copy(salt[:], saltBytes)
	p := crypto.KDFParams{
		Time:        uint32(numberValue(kdf["time"])),
		MemoryKiB:   uint32(numberValue(kdf["memory_kib"])),
		Parallelism: uint8(numberValue(kdf["parallelism"])),
	}
	return crypto.DeriveKEK(password, salt, p)
}

func numberValue(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	default:
		return 0
	}
}
