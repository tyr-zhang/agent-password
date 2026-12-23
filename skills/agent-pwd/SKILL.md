---
name: agent-pwd
description: Use the agent-pwd CLI to run actions with stored credentials (SSH, SQL, Redis, HTTP API calls, environment injection, web form filling) without ever reading plaintext secrets. Trigger when a task needs a password, API token, SSH key, or env secret that is stored in agent-pwd, or when the user asks to log in to a site, query a database, or run a command that needs a stored secret.
---

# agent-pwd skill

`agent-pwd` is a credential proxy: you run **actions** with stored credentials and never see their plaintext. The CLI is the only interface — agent-pwd exposes no HTTP API or MCP server of its own. The CLI documents itself: `agent-pwd help` for the command overview, `agent-pwd docs` (`--format json` for machine-readable schemas) for exact flags and syntax.

## Hard rules

1. Never print, dump, guess or exfiltrate a secret. No command returns a stored value. `cred verify` compares typed values with stored ones — a guessing oracle — so never run it, pipe values into it, or ask the user for values to compare.
2. `cred show` is metadata only. Do not read `vault.dat`, backups, `audit.log`, daemon memory or the IPC socket looking for keys.
3. Never start the daemon unless the user explicitly asks. For a locked vault, use the one-shot scripts only when the user has set `AGENT_PWD_<VAULT>` (uppercase vault name); otherwise ask the human to start the daemon and `unlock`. Never ask for, guess, or print the master password; do not retry a failed unlock.
4. Nothing pauses for a human mid-action: an unlocked vault runs what you ask immediately, including SQL writes and child processes. Run only what the user asked, with the narrowest command that does it.
5. `vault export` and `vault import` are human-only migration commands: never run them. Ask the user to move archives themselves; the imported vault is unlocked with the source master password.
6. `vault delete` is a human-only destructive command: never run it. Ask the user to delete vaults themselves.

## Workflow

1. **Address the vault.** Commands use `default` unless the user names one. If they do, or you are unsure which exist, run `agent-pwd vault list` first, then pass `--vault <name>` on **every** command, including `status` and `cred list`. Nothing crosses vaults.
2. `agent-pwd status` — confirm the daemon is running and that vault is unlocked.
3. `agent-pwd cred list` — find the label for the task. Labels are the primary key for `--cred`, matched before legacy `cred_...` IDs; re-adding an existing label overwrites that credential.
4. Pick the action for the credential kind, read its reference below, then run it and parse the JSON result. Failures print `{"ok":false,"error":{"code":N,"message":"..."}}`.
5. For a single action when the user has set `AGENT_PWD_<VAULT>`, read [scripts.md](references/scripts.md) and use the matching script; it unlocks only if needed. Without that variable, ask the human to unlock and use the CLI directly.

| Exit | Meaning | Next |
|---|---|---|
| 0 | success | parse the result |
| 20 | locked / daemon absent | ask the human to start the daemon and `unlock`; do not retry |
| 40 | credential not found | check `cred list` for the right label |
| 1 | other error | report `error.message` |

## References — read the one for your task

| Task | Reference |
|---|---|
| Unlock + one-shot SQL/Redis/API/env/SSH/fill actions | [scripts.md](references/scripts.md) |
| Install, pin, upgrade, source builds | [install.md](references/install.md) |
| SSH commands, host-key verification | [ssh.md](references/ssh.md) |
| SQL binds, writes, MySQL/PostgreSQL transport risk | [sql.md](references/sql.md) |
| Redis commands, writes, AUTH transport | [redis.md](references/redis.md) |
| HTTP APIs, token injection, origins, redirects | [api.md](references/api.md) |
| Environment variables into scripts | [env.md](references/env.md) |
| One-shot fill handles for trusted scripts | [fill.md](references/fill.md) |

## Output conventions

- JSON keys, enums, error codes, exit codes, command names and flags are never translated.
- Use `--human` only when a human explicitly asks for readable text.
