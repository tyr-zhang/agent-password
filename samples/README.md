# agent-pwd samples

Every scenario below is a command you can paste into a shell — no wrapper scripts to read first. **No secrets are stored here.** You pass a credential **label**; the daemon injects the secret.

See [简体中文](README.zh-CN.md).

The only file in this directory is [`web_search.py`](web_search.py): `agent-pwd` does not drive browsers, so the browser demo needs a trusted child process. Everything else is a one-liner.

## Setup

```bash
agent-pwd status                                    # daemon running and unlocked?
agent-pwd unlock                                    # unlock if needed
agent-pwd cred add <web|ssh|db|redis|envvar> <label>   # secret fields are prompted, never in shell history
agent-pwd cred list                                 # confirm the label you created
```

Actions emit JSON by default (`--human` for compact text). Exit codes: `0` success, `20` locked or daemon absent, `40` credential not found, `1` other error. An unlocked vault runs every action immediately — there is no approval step.

`--cred` takes a label or an ID; labels are matched first, so the label wins. Replace every `my-*` label, host, URL and path below with your own.

## SSH

```bash
agent-pwd cred add ssh my-host         # host, server_user, password and/or key

agent-pwd ssh exec --cred my-host -- 'uptime'
agent-pwd ssh exec --cred my-host -- 'tail -n 50 /var/log/syslog'
agent-pwd ssh exec --cred my-host -- 'docker ps --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}"'
```

Strict `known_hosts` verification is on by default: the data directory must contain `known_hosts` with the remote host key. `--insecure-host-key` disables it and is for tests only. The result JSON carries `output`, `exit_code` and `truncated`; the password, key and passphrase never appear in it.

## SQL

```bash
agent-pwd cred add db my-db            # protocol=mysql|postgres, host, port, server_user, password

# reads: no classification — any statement runs as typed, writes included
agent-pwd sql query --cred my-db -- 'SELECT id, email, created_at FROM users WHERE id = ?' --arg 42
agent-pwd sql query --cred my-db -- 'SELECT table_name, table_rows FROM information_schema.tables WHERE table_schema = DATABASE() ORDER BY table_rows DESC LIMIT 20'
agent-pwd sql query --cred my-pg -- 'EXPLAIN SELECT * FROM orders WHERE user_id = $1' --arg 42

# write: runs immediately, like any other action
agent-pwd sql query --cred my-db -- 'UPDATE users SET active = ? WHERE id = ?' --arg 1 --arg 42
```

Bind values with repeatable `--arg` instead of interpolating them into the SQL text, and never put a secret in an `--arg`. Default ports are `3306` and `5432`; PostgreSQL connects with `sslmode=require`.

## Redis

```bash
agent-pwd cred add redis my-cache      # host, port, password (optional)

agent-pwd redis cmd --cred my-cache -- 'GET session:42'
agent-pwd redis cmd --cred my-cache -- 'HGETALL user:42'
agent-pwd redis cmd --cred my-cache -- 'LRANGE queue:jobs' --arg 0 --arg 9
```

Redis is its own kind and its own action: `sql query` refuses a `redis` credential and vice versa. The command runs as typed, writes included, and is audited like every other action. The default port is `6379` and the password is optional.

Need to call an HTTP API? Add an `api` credential pinned to its origin — the daemon makes the request itself, so the token reaches only the request it builds:

```bash
agent-pwd cred add api github --secret '{"host":"https://api.github.com","token":"ghp_…"}'
agent-pwd api call --cred github -- '/octocat'
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}' --header 'Content-Type: application/json'
```

The origin must be `https` (plain `http` survives only on `localhost`); `auth` defaults to a `Bearer` token and can be `header` with a `header` name of its own; redirects are not followed and no path outside the origin is reachable. Still want `curl`? Store the token in an `envvar` credential and hand it over with `env run` — that path leaves the token in a child process, the `api` action does not.

## Environment injection

One credential can hold any number of variables, and `env run` injects all of them into the same child.

```bash
agent-pwd cred add envvar my-deploy-env       # prompts key/value pairs until you enter an empty key
# or, for automation:
agent-pwd cred add envvar my-deploy-env \
  --secret '{"vars":{"DEPLOY_TOKEN":"<value>","REGISTRY_USER":"<value>"}}'

# verify presence without printing any value
agent-pwd env run --cred my-deploy-env -- bash -c 'echo "lengths: ${#DEPLOY_TOKEN} ${#REGISTRY_USER}"'

# any child command works, including your own deploy script
agent-pwd env run --cred my-deploy-env -- ./deploy.sh --env staging

# a grandchild inherits the variables
agent-pwd env run --cred my-deploy-env -- bash -c 'bash -c "echo nested length: \${#DEPLOY_TOKEN}"'
```

`env run` sets every variable stored on the credential (names must match `[A-Za-z_][A-Za-z0-9_]*`) and returns the child's output, its `exit_code`, and `vars` — the injected names, never their values. The child is trusted with the values; if it echoes one anyway, the daemon's redactor replaces it with `[REDACTED]`.

## Fill handles

```bash
agent-pwd cred add web my-site                 # user name and password

handle=$(agent-pwd fill --cred my-site --field password | jq -r .handle)
agent-pwd fill apply --handle "$handle" -- bash -c 'echo "value length: ${#AGENT_PWD_FILL}"'

# the user name on its own
handle=$(agent-pwd fill --cred my-site --field username | jq -r .handle)
agent-pwd fill apply --handle "$handle" -- bash -c 'echo "user length: ${#AGENT_PWD_FILL}"'

# both values in one handle, so one child process gets both
handle=$(agent-pwd fill --cred my-site --field username --field password | jq -r .handle)
agent-pwd fill apply --handle "$handle" -- \
  bash -c 'echo "user: ${#AGENT_PWD_FILL_USERNAME} password: ${#AGENT_PWD_FILL_PASSWORD}"'

# stdin only — nothing lands in the child's environment
handle=$(agent-pwd fill --cred my-site --field username --field password | jq -r .handle)
agent-pwd fill apply --handle "$handle" --no-env -- \
  python3 -c 'import json,sys; v=json.load(sys.stdin); print(sorted(v), [len(x) for _,x in sorted(v.items())])'
```

No `jq`? Use `python3 -c 'import json,sys; print(json.load(sys.stdin)["handle"])'` instead.

`fill` returns only an opaque handle, never the secret. The handle is one-shot, expires after 60 seconds (`AGENT_PWD_FILL_TTL`), is consumed even if the child fails, and must be applied by the same client. `fill apply` requires a command after `--`. Child stdout and stderr are redacted.

Repeat `--field` (at most 8 times) to put several values of one credential in a single handle:

| Handle holds | Environment | stdin |
|---|---|---|
| one field | `AGENT_PWD_FILL` and `AGENT_PWD_FILL_<NAME>` | the raw value |
| several fields | `AGENT_PWD_FILL_<NAME>` per field | one line of JSON |
| any, with `--no-env` | nothing | as above |

`<NAME>` is the field name upper-cased, non-alphanumeric characters replaced by `_`. Prefer `--no-env` when the child can read a pipe: environment variables are inherited by every descendant process, while a value read once from stdin never appears in the process environment.

Supported `--field` values: `web` → `username`, `password`; `ssh`/`db`/`redis` → `password`; `envvar` → one of its variable names (`--field DEPLOY_TOKEN`), or `value` when the credential holds exactly one variable.

## Browser automation

A demo anyone can actually run: the search query comes from a credential, so the agent never sees the text that gets typed into the page.

```bash
agent-pwd cred add envvar my-search-term       # one pair: QUERY = the search text
pip install playwright && playwright install chromium

# A handle is one-shot and expires in 60 seconds, so every run issues its own.
search() {
  handle=$(agent-pwd fill --cred my-search-term --field QUERY | jq -r .handle)
  agent-pwd fill apply --handle "$handle" -- python3 samples/web_search.py "$@"
}

search
```

[`web_search.py`](web_search.py) is the trusted child: it opens Chromium, types the value from `AGENT_PWD_FILL` into Google's search box, presses Enter, and prints the page title, URL and the first few result headings — never the query itself. Every option has a default, so you can point it at another engine or at any form:

```bash
# the defaults, spelled out
search --url https://www.google.com/ --input-selector 'textarea[name="q"]' --result-selector 'h3'

# no display available (CI, a remote shell)
search --headless
```

Reusing one handle for a second run is the most common mistake here: `fill apply` consumes it, so the next call fails with `unknown, used or expired fill handle`. `lock`, a daemon restart and the 60-second TTL invalidate handles the same way.

The browser is visible by default so you can watch the fill happen; `--headless` runs it without a window.

Google fingerprints automated browsers and often answers with a consent page or a CAPTCHA — in both modes. There is no room to solve it by hand, because `fill apply` kills the child after 30 seconds, so the script says so and exits `1`; the fill itself still worked (the value was typed and submitted). To see actual results, point the script at a site that allows automation — the mechanism is identical:

```bash
search --headless --url https://en.wikipedia.org/ \
  --input-selector 'input[name="search"]' --result-selector h1
# title: [REDACTED] - Search results - Wikipedia
# url:   https://en.wikipedia.org/w/index.php?search=[REDACTED]&...
```

Note the `[REDACTED]` in that output: the query appears in the page title and URL, and `fill apply` scrubs it out of the child's output — the agent driving this never learns the value it just used.

A real login is the same pattern with different selectors: issue a `--field password` handle from a `web` credential and have your own Playwright script fill the login form. Driving browsers and locating elements is deliberately left to that trusted child; `agent-pwd` only hands it the value.

## Multiple vaults

```bash
agent-pwd --vault work init          # its own master password
agent-pwd --vault work unlock
agent-pwd --vault work cred add ssh bastion
agent-pwd vault list                 # name, initialized, unlocked
agent-pwd lock                       # closes the addressed vault
agent-pwd lock --all                 # closes every open vault
```

Every command addresses one vault; omitting `--vault` (and `AGENT_PWD_VAULT`) means `default`. Vaults share nothing: credentials, fill handles, audit chains and `known_hosts` all belong to exactly one.

## Ops and health

```bash
agent-pwd status
agent-pwd doctor
agent-pwd audit tail --n 50
agent-pwd audit verify
agent-pwd rotate-password                              # interactive; needs an unlocked session
agent-pwd cred restore --from ~/Library/Application\ Support/agent-pwd/vault.dat.bak.1
```

`status`, `doctor`, `audit verify` and `cred restore` work without an unlocked session; `rotate-password` does not. `cred restore` overwrites the vault — verify the backup by hand first, then confirm `audit verify` still passes.

## Safety

- No command here prints a secret, and there is no command anywhere that returns one. `cred show` is metadata only.
- Confirmation is human-only. On exit `10`, stop and ask a human; never retry or auto-approve.
- `lock` zeroizes session keys, invalidating every fill handle and pending action.
- Every action is appended to a hash-chained audit log that contains no secret material.
