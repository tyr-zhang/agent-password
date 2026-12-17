# Actions overview

Read this to pick the action that matches the task and the credential kind. Then read the action's own reference for boundaries and failure handling.

One action per credential kind. A mismatched kind is refused before anything runs.

```bash
agent-pwd ssh exec --cred prod-db -- 'uptime'           # ssh credential; known_hosts verified by default
agent-pwd sql query --cred prod-mysql -- 'SELECT id FROM users WHERE id = ?' --arg 42
                                                        # db credential; writes run immediately
agent-pwd redis cmd --cred cache -- 'GET session:42'    # redis credential; writes run as typed
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}'
                                                        # api credential; daemon makes the request itself
agent-pwd env run --cred deploy-token -- ./deploy.sh    # envvar credential; token lives in the child process
```

Never ask the human for a password. Web logins use the one-shot `fill` handle instead:

```bash
agent-pwd fill --cred github --field username --field password
agent-pwd fill apply --handle <handle> -- python3 login.py
```

`fill apply` injects values through `AGENT_PWD_FILL_<NAME>` per field (e.g. `AGENT_PWD_FILL_PASSWORD`) plus one line of JSON on stdin. The script owns the browser interaction; child output is redacted. Handles expire in 60 seconds and are single-use — issue a new one for every run. Use `--no-env` when the child reads stdin instead.

## Boundaries that apply to every action

- No approval step, no policy engine, no content filtering. An unlocked vault runs what was asked and every action is audited before and after it runs. The lock is the boundary.
- Prefer the narrowest command that does the job; a write is a real write, whether SQL, Redis, SSH or HTTP.
- `--insecure-host-key` disables SSH host-key verification; use it only for tests and tell the user when you do.
- The `envvar`-and-curl route (`env run`) exists for clients agent-pwd does not speak, but unlike `api call` it leaves the token in the child process.
- What an agent says to a model — content filtering, injection defense — is a different layer's job; agent-pwd deliberately does none of it.

## Read next

- [api.md](api.md) — HTTP APIs, pinned origins, no redirects, bearer/header tokens
- [sql.md](sql.md) — bound parameters, immediate writes, transport risk on remote databases
- [redis.md](redis.md) — write commands, optional AUTH, cleartext transport
- [install.md](install.md) — when the CLI itself is missing
