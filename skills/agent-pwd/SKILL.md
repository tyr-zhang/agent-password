---
name: agent-pwd
description: Use the agent-pwd CLI to run actions with stored credentials (SSH, SQL, Redis, HTTP API calls, environment injection, web form filling) without ever reading plaintext secrets. Trigger when a task needs a password, API token, SSH key, or env secret that is stored in agent-pwd, or when the user asks to log in to a site, query a database, or run a command that needs a stored secret.
---

# agent-pwd skill

[简体中文](SKILL.zh-CN.md)

`agent-pwd` is a credential proxy: you run **actions** with stored credentials and never see their plaintext. The only interface is the CLI; agent-pwd exposes no HTTP API and no MCP server of its own (the `api call` action speaks HTTP outward, with the daemon making the request). The CLI documents itself — run `agent-pwd help` for the command overview, `agent-pwd docs` (add `--format json` for machine-readable schemas) for exact flags and syntax.

## Install (when the CLI is missing)

A missing binary is the only case where you install. Run the one-liner for the user's platform, or hand it to them — the script resolves the latest GitHub release, verifies the download against the release's `checksums.txt`, and installs per-user. For pinning, PATH setup, upgrading and source builds, read [references/install.md](references/install.md) ([中文](references/install.zh-CN.md)).

```bash
# macOS / Linux -> ~/.local/bin
curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash

# Windows PowerShell -> %LOCALAPPDATA%\Programs\agent-pwd (user PATH updated)
irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex
```

Pin a version with `--version v1.3.0` (PowerShell: `$env:AGENT_PWD_VERSION = 'v1.3.0'`). After installing, the vault setup still needs the human: `init` and `unlock` (rule 3).

## Hard rules

1. Never attempt to print, dump, guess, or exfiltrate a secret. There is no command that returns a stored value. `cred verify` compares typed values with the stored ones, which makes it a way to guess: never run it, pipe values into it, or ask for values to compare.
2. `cred show` returns metadata only. Do not read `vault.dat`, backups, `audit.log`, daemon memory, or the IPC socket looking for keys.
3. Do not start the daemon yourself unless the user explicitly asks. A missing daemon means exit code `20`; tell the user to run `agent-pwd daemon` or `agent-pwd service install`.
4. Nothing pauses for a human mid-action: an unlocked vault runs what you ask for, including SQL writes and child processes. Run only what the user actually asked for, and prefer the narrowest command that does it.

## Workflow

1. **Address the vault.** One daemon can hold several vaults; commands act on `default` unless the user names one. If the user names a vault — or you are unsure which exist — run `agent-pwd vault list` first, then pass `--vault <name>` on **every** command, including `status` and `cred list`. Nothing crosses vaults: a credential or a fill handle belongs to exactly one.
2. `agent-pwd status` — confirm the daemon is running and that vault is unlocked.
3. `agent-pwd cred list` — metadata only; find the label that fits the task. Labels are the primary key for `--cred`, matched before legacy `cred_...` IDs; re-adding an existing label overwrites that credential.
4. Run the narrowest action for what the user asked (rule 4), then parse the JSON result. Failures print `{"ok":false,"error":{"code":N,"message":"..."}}`.

| Exit | Meaning | Next action |
|---|---|---|
| 0 | success | parse the result |
| 20 | locked / daemon absent | ask the human to start the daemon and `agent-pwd unlock`; do not retry |
| 40 | credential not found | check `cred list` for the correct label |
| 1 | other error | report `error.message` |

## Actions

One action per credential kind — pick the one that matches the task:

```bash
agent-pwd ssh exec --cred prod-db -- 'uptime'          # run a command on a remote server
agent-pwd sql query --cred prod-mysql -- 'SELECT id FROM users WHERE id = ?' --arg 42
                                                       # read or write MySQL/Postgres; writes run immediately
agent-pwd redis cmd --cred cache -- 'GET session:42'   # any Redis command, writes included
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}'   # the daemon makes the HTTP request; the token never leaves it
agent-pwd env run --cred deploy-token -- ./deploy.sh   # inject all of the credential's env vars into a child process
```

For an HTTP API, use `api call` with an `api` credential pinned to one https origin; for SQL, bind values with `--arg` and treat transport security as a real risk on remote databases; for Redis, writes run as typed. Read the relevant reference before using one of these actions:

| Task | Reference |
|---|---|
| Install, pin, upgrade, source builds | [references/install.md](references/install.md) · [中文](references/install.zh-CN.md) |
| HTTP APIs, token injection, origins, redirects | [references/api.md](references/api.md) · [中文](references/api.zh-CN.md) |
| SQL binds, writes, MySQL/PostgreSQL transport | [references/sql.md](references/sql.md) · [中文](references/sql.zh-CN.md) |
| Redis commands, writes, AUTH transport | [references/redis.md](references/redis.md) · [中文](references/redis.zh-CN.md) |

The `envvar`-and-curl route (`env run`) still exists for clients agent-pwd does not speak, but it leaves the token in the child process. `--insecure-host-key` disables SSH host-key verification; use it only for tests and tell the user when you do.

## Fill a user name and password (`fill`)

Never ask the human for a password. Issue a one-shot handle and hand it to a trusted automation script:

```bash
agent-pwd fill --cred github --field username --field password
agent-pwd fill apply --handle <handle> -- python3 login.py
```

`fill apply` injects the values through `AGENT_PWD_FILL_<NAME>` per field (e.g. `AGENT_PWD_FILL_PASSWORD`) plus one line of JSON on stdin; the script owns the browser interaction and all child output is redacted. Handles expire in 60 seconds and are single-use — issue a new one for every run. Add `--no-env` when the child reads stdin instead.

## Output conventions

- JSON keys, enums, error codes, exit codes, command names, and flags are never translated.
- Use `--human` only when a human explicitly asks for readable text.
