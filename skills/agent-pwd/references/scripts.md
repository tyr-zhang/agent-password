# One-shot action scripts

Read this reference when the user provides `AGENT_PWD_<VAULT>` and wants a single command to unlock a vault if needed and run one action. The scripts live in `skills/agent-pwd/scripts/`; they are macOS/Linux shell scripts and are not available on Windows.

## Password contract

- `AGENT_PWD_<VAULT>` is that vault's master password, supplied by the user. The name is the uppercase vault name: `jarvis` uses `AGENT_PWD_JARVIS`, `work-eu` uses `AGENT_PWD_WORK_EU`, and `team.dev` uses `AGENT_PWD_TEAM_DEV`. Characters outside `[A-Za-z0-9]` become `_`. The scripts never ask for the password, print it, write it to a file, or pass it to anything except the CLI's `unlock` command.
- If the vault is already unlocked, no unlock happens and the variable is unused.
- If the vault is locked and its variable is empty, the script exits `20` with `{"ok":false,"error":{"code":20,"message":"..."}}`. Ask the user to unlock or to set that variable; never guess or ask for the password yourself.
- An environment variable can be read by other processes running as the same user, and a password typed into a shell may enter shell history. Prefer setting it from a secret manager and unsetting it afterwards. The scripts do not make this risk disappear.
- `AGENT_PWD_BIN` overrides the binary path; otherwise `agent-pwd` is resolved from `PATH`.

## Scripts

| Script | Use when | Command |
|---|---|---|
| `sql.sh` | Query or write through a `db` credential | `sql.sh --vault <name> --cred <label/id> [--arg v]... -- "<SQL>"` |
| `redis.sh` | Run a Redis command through a `redis` credential | `redis.sh --vault <name> --cred <label/id> [--arg v]... -- "<command>"` |
| `api.sh` | Call the origin pinned by an `api` credential | `api.sh --vault <name> --cred <label/id> [--data body] [--header k:v]... -- "METHOD /path"` |
| `env.sh` | Inject an `envvar` credential into a child process | `env.sh --vault <name> --cred <label/id> -- <command...>` |
| `ssh.sh` | Run a command over an `ssh` credential | `ssh.sh --vault <name> --cred <label/id> -- <command...>` |
| `fill.sh` | Issue a one-shot fill handle and apply it to a child process | `fill.sh --vault <name> --cred <label/id> [--field name]... -- <command...>` |

Every script requires explicit `--vault` and `--cred`. Positional arguments after `--` are passed verbatim to the underlying CLI action; flags such as `--arg`, `--data`, `--header` and `--field` are forwarded to the matching CLI flag. Script flags and exit codes are the same as the CLI's; see `agent-pwd docs` for the authoritative syntax.

`ssh.sh` deliberately does not expose `--insecure-host-key`: strict `known_hosts` verification stays on.

## Output

The scripts emit the CLI's JSON on stdout unchanged, so parse it the same way as a direct CLI call. Unlock failures and argument errors emit the same `{"ok":false,"error":{"code":N,"message":"..."}}` shape on stderr. No script prints a secret or a password.
