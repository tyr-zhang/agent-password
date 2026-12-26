# agent-pwd Operation Manual

[简体中文](manual.zh-CN.md)

This is the complete operator manual for `agent-pwd`, a personal credential proxy for AI agents. Secrets are stored encrypted in one local file; agents request **actions**, never plaintext. The CLI is the only interface: there is no HTTP API, no MCP server, and no GUI. All commands, flags, JSON keys, enums, and exit codes below are verbatim machine tokens.

## 1. Overview and concepts

`agent-pwd` is built around a split between a short-lived CLI client and a resident daemon that is the only process that ever holds decrypted keys.

| Component | What it is | Where it lives |
|---|---|---|
| CLI client | Every `agent-pwd ...` invocation; parses flags, talks to the daemon, prints redacted JSON | The binary `bin/agent-pwd` (or its installed copy) |
| Daemon | Resident process holding session keys, executing actions, writing audit records | Started explicitly with `agent-pwd daemon` or installed as a per-user service |
| Vault | `vault.dat`, one AES-256-GCM encrypted body with an Argon2id-wrapped DEK in its header | Platform data directory, mode `0600` |
| Session | In-memory DEK/KEK plus idle/hard timeouts; unlocked only after `agent-pwd unlock` | Daemon memory only; never written to disk |
| Audit | Append-only `audit.log` with a SHA-256 hash chain | Same data directory, mode `0600` |
| Label | The **primary key** of a credential. Unique across the vault; `--cred` accepts a label or a legacy ID | Stored in the vault metadata |

Normal flow:

```bash
agent-pwd init                       # create the vault and master password once
agent-pwd service install            # optional: autostart the daemon
agent-pwd daemon --foreground        # or start it manually in a terminal
agent-pwd unlock                     # unlock the session in the running daemon
agent-pwd status                     # confirm daemon, session, and KDF state
agent-pwd cred add web github        # store a credential by label
agent-pwd ssh exec --cred prod-db -- 'uptime'
agent-pwd audit verify               # check the hash chain
```

Key concepts:

- **CLI only.** An agent cannot open a socket directly; it runs commands. Action commands print JSON by default (`--human` for compact text). The daemon IPC envelope is never exposed to callers.
- **Labels are primary.** `cred add <kind> <label>` with an existing label overwrites that credential: the ID and `created_at` are preserved, `updated_at` and all secret fields are replaced, and older duplicate labels are removed. `--cred`, `cred show`, and `cred rm` accept either the label or the ID.
- **Actions, not values.** There is no `cred show --secret`, no HTTP API, and no command that returns a stored value. The daemon injects secrets into SSH connections, SQL clients, Redis connections, its own HTTP requests, child processes, and one-shot fill handles.
- **Unlocked means allowed.** There is no policy engine and no confirmation step: an unlocked vault runs every action its credential kind supports, and every executor runs what is asked — SQL writes, Redis writes, arbitrary SSH commands, arbitrary child processes. `cred show` still never returns a secret. Lock the vault when you are not using it.
- **Everything is audited.** Started and completed outcomes are appended to a hash-chained log that `audit verify` can check for edits, gaps, and reordering.

Data locations:

| Platform | Directory |
|---|---|
| macOS | `~/Library/Application Support/agent-pwd/` |
| Windows | `%APPDATA%\agent-pwd\` |
| Linux | `$XDG_DATA_HOME/agent-pwd/` (default `~/.local/share/agent-pwd/`) |

`AGENT_PWD_HOME` overrides the directory. Files are created `0600` and directories `0700` (Windows uses a per-user ACL). Each vault owns a subdirectory:

```
<data-dir>/
  vaults/
    default/{vault.dat, vault.dat.bak.1 … .bak.5, audit.log, known_hosts}
    work/{vault.dat, …}
  daemon.log            # when the service is installed
```

A data directory written by an older single-vault version is migrated into `vaults/default/` automatically the first time the new daemon starts; `status` and `doctor` report `migrated_layout: true` for that run. An older binary will not find the vault afterwards.

## 1.1 Multiple vaults

One daemon serves any number of vaults, each with its own master password, session, policies, audit chain and `known_hosts`. Every command addresses exactly one vault:

```bash
agent-pwd --vault work init          # or AGENT_PWD_VAULT=work
agent-pwd --vault work unlock
agent-pwd --vault work cred add ssh bastion
agent-pwd vault list                 # name, initialized, unlocked, expires_at
agent-pwd lock                       # closes the addressed vault only
agent-pwd lock --all                 # closes every open vault
```

Omitting `--vault` (and `AGENT_PWD_VAULT`) addresses the vault named `default`, which is what a single-vault setup has always used. A vault name must match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`; anything else is rejected before any path is built.

Vaults do not share anything: unlocking one leaves the others locked, a credential label in one is invisible in another, a `fill` handle issued in one cannot be applied in another, and each vault's redactor only knows its own secrets. Host keys are per vault too, so the same server must be trusted once per vault.

## 2. Install, upgrade, and service management

Requirements: Go 1.25+ and `make`. The Makefile exports `CGO_ENABLED=0`; `make cross` builds darwin/arm64, darwin/amd64, linux/amd64, and windows/amd64 binaries.

```bash
git clone https://github.com/tyr-zhang/agent-password.git
cd agent-password
make build                           # produces bin/agent-pwd
cp bin/agent-pwd ~/.local/bin/agent-pwd
agent-pwd version                    # {"version": ..., "commit": ..., "date": ...}
```

On Windows, copy `bin/agent-pwd.exe` to a directory on your `PATH`. On Linux, `~/.local/bin` must be on `PATH` if you want to call `agent-pwd` without a full path.

Daemon startup forms:

```bash
agent-pwd daemon --foreground        # stays attached; Ctrl-C stops it
agent-pwd daemon                     # detaches into the background
agent-pwd daemon &                   # equivalent background usage from a shell
```

Action commands **never** start a daemon implicitly. If none is running they exit with code `20` and the error tells you to start one. Use a service for unattended availability:

```bash
agent-pwd service install            # LaunchAgent / systemd user unit / scheduled task
agent-pwd service status             # report autostart status
agent-pwd service uninstall          # remove the per-user autostart entry
```

The service runs `agent-pwd daemon --foreground` using the absolute path of the binary that executed `service install`. It installs a macOS LaunchAgent `com.tyrzhang.agent-pwd`, a systemd user unit `agent-pwd`, or a Windows scheduled task `agent-pwd`. If you later move or replace the binary, reinstall the service so the stored path stays correct.

Upgrade procedure:

```bash
agent-pwd upgrade --check            # name the newest release without installing it
agent-pwd upgrade                    # install it and restart the daemon
agent-pwd upgrade --version v1.5.0   # install a specific release
```

`upgrade` downloads from this project's GitHub releases and verifies the archive against the release's `checksums.txt` before anything on disk changes. The new binary is run once to confirm it reports the version it is about to be installed as. The previous binary is kept next to it as `agent-pwd.prev` for putting back by hand. A running daemon is asked to stop (which locks every vault) and brought back on the new binary; run `agent-pwd unlock` afterwards. A development build (version `dev`) is never replaced without `--version`, and an older release named explicitly is warned about: either may be unable to read the current vault. Run it as the user who installed `agent-pwd`, not as root. On a network GitHub rate-limits, name the release with `--version <tag>` and try again later.

From source instead:

```bash
git -C agent-password pull
cd agent-password && make build
cp bin/agent-pwd ~/.local/bin/agent-pwd
agent-pwd version
agent-pwd doctor
```

The vault format is versioned; copying a new binary over the old one does not change `vault.dat`. Restart the daemon after upgrading so it runs the new code. A daemon restart locks the session (keys live only in memory), so run `agent-pwd unlock` again.

Useful build checks:

```bash
make test                            # unit, real-daemon integration, security regressions
make race
make vet
make cross
make docs-check                      # verify both generated contracts are in sync
```

## 3. First run and sessions

Initialize the vault once (interactive input is preferred so the master password never enters shell history):

```bash
agent-pwd init
# prompts: master password, then confirm master password
```

`init` accepts `--password` / `--new-password` for automation; both mean the master password. It creates the data directory and writes the encrypted `vault.dat`. The master password is never stored: losing it means losing the vault.

Start the daemon, unlock, then check state:

```bash
agent-pwd daemon --foreground        # in one terminal, or use service install
agent-pwd unlock                     # prompts for the master password
agent-pwd status
agent-pwd lock
```

- `unlock` accepts `--password` (interactive prompt is preferred) and returns the number of credentials loaded.
- `unlock --duration <Go duration>` (e.g. `unlock --duration 30m`) makes that unlock valid for the given time. It is an absolute deadline from unlock time and suspends the 8h idle timeout for that unlock. Expiry is detected on the next command, which locks the session (keys zeroized, fill handles invalidated). It cannot exceed the daemon's hard timeout: a larger value fails with `BAD_ARGS` (exit 1) and does not count as a failed password attempt. Without `--duration`, the default idle/hard timeouts apply.
- `status` reports `unlocked`, `version`, `data_dir`, `vault` (the name), `vault_path`, `failures`, `session_id`, effective timeouts in `*_seconds`, `pending`, `service`, `audit_ok`, and `expires_at`. It never prints secrets.
- `lock` zeroizes session keys, resets the redactor, and cancels fill handles. Unlock again with `agent-pwd unlock`.

Session defaults, all configurable at **daemon startup** with Go duration strings such as `12h` or `30m`:

| Setting | Default | Environment variable |
|---|---|---|
| Idle timeout | 8h | `AGENT_PWD_IDLE_TIMEOUT` |
| Hard cap since unlock | 8760h (one year) | `AGENT_PWD_HARD_TIMEOUT` |
| Fill handle TTL | 60s | `AGENT_PWD_FILL_TTL` |

```bash
AGENT_PWD_IDLE_TIMEOUT=2h AGENT_PWD_HARD_TIMEOUT=12h \
AGENT_PWD_CONFIRM_TTL=10m AGENT_PWD_FILL_TTL=30s \
  agent-pwd daemon --foreground
agent-pwd status                     # shows the effective values in seconds
```

If `AGENT_PWD_HARD_TIMEOUT` is shorter than `AGENT_PWD_IDLE_TIMEOUT`, the daemon raises it to the idle value. Go durations have no `y` unit, so one year is written `8760h`. Invalid or non-positive durations are ignored. Changing these variables requires restarting the daemon; `AGENT_PWD_LANG` is separate and can be set per CLI invocation.

Wrong-password backoff:

- A failed `unlock` (or a wrong old password during `rotate-password`) counts as a failure and locks further attempts for 1s, then 2s, 4s, 8s, 16s, and 32s, capped at 60s.
- The CLI prints `retry after Ns` on stderr with `--human`; the JSON error contains `code` and `message`. `status` shows the running `failures` count.
- After 5 failed attempts the daemon stops itself. Restart it deliberately, then try again; do not automate password guessing.
- A `cred verify` mismatch counts on a counter of its own, with the same delays. It never locks the vault, a later match does not clear the count, and a successful `unlock` does. The fifth mismatch stops the daemon.

## 4. Credential management

`agent-pwd cred add <web|ssh|db|redis|envvar|api> <label>` is interactive by default: fields are read from the terminal/stdin and hidden fields are not echoed, keeping them out of shell history.

```bash
agent-pwd cred add web github
agent-pwd cred add ssh bastion
agent-pwd cred add db prod-mysql
agent-pwd cred add redis cache
agent-pwd cred add envvar deploy-token
agent-pwd cred add api github
```

Interactive field order by kind:

| Kind | Prompted fields | Hidden fields |
|---|---|---|
| `web` | `username`, `password` | `password` |
| `ssh` | `host`, `port (optional)`, `server_user`, `password (or leave empty for key)`, `private_key (optional)`, `key_path (optional)`, `passphrase (optional)` | `password`, `private_key`, `passphrase` |
| `db` | `protocol (mysql/postgres)`, `host`, `port (optional)`, `server_user`, `password`, `database (optional)` | `password` |
| `redis` | `host`, `port (optional)`, `password (optional)` | `password` |
| `envvar` | `key (empty to finish)` + `value`, repeated until you enter an empty key | `value` |
| `api` | `origin`, `token`, `auth (optional)`, `header name (optional)` | `token` |

For automation use `--secret` with a JSON object. All fields are optional at the JSON level but each kind has required fields enforced by the daemon:

| JSON field | Type | Kind | Required | Meaning |
|---|---|---|---|---|
| `username` | string | `web` | yes | Login name |
| `password` | string | `web`, `ssh`, `db`, `redis` | `web`/`db` yes | For `ssh`, one of password/private key/key path is required; optional for `redis` |
| `protocol` | string | `db` | yes | `mysql`, or `postgres`/`postgresql` |
| `host` | string | `ssh`, `db`, `redis` | yes | Hostname or IP |
| `port` | number | `ssh`, `db`, `redis` | no | TCP port; defaults are 22 (ssh), 3306 (mysql), 5432 (postgres), 6379 (redis) |
| `server_user` | string | `ssh`, `db` | yes | SSH or database user |
| `private_key` | string | `ssh` | no | PEM private key contents |
| `key_path` | string | `ssh` | no | Path to a private key file, read by the daemon |
| `passphrase` | string | `ssh` | no | Passphrase for an encrypted private key |
| `database` | string | `db` | no | Database name |
| `key` | string | `envvar` | legacy | Single environment variable name (one pair per credential) |
| `value` | string | `envvar` | legacy | Value for `key` |
| `vars` | object | `envvar` | yes | Map of environment variable names to values, e.g. `{"DEPLOY_TOKEN":"…","REGISTRY_USER":"…"}`; wins over `key`/`value` on a name collision. One of `vars` or `key`/`value` is required |
| `host` | string | `api` | yes | The whole origin every request is pinned to, e.g. `https://api.example.com` (bare `http://` on localhost only) |
| `token` | string | `api` | yes | The API token; reached only by the daemon's own request |
| `auth` | string | `api` | no | `bearer` (the default, an `Authorization: Bearer` header) or `header` |
| `header` | string | `api` | for `auth=header` | The header name the token travels in, e.g. `X-Api-Key` |

Other `cred add` flags: `--tags a,b,c` (comma-separated) and `--port N`. `--port` is only a compatibility alias: it overrides `secret.port`, whether the port came from `--secret` or the interactive prompt. Always put the canonical `port` field inside `--secret` for automation.

Concrete example for every kind:

```bash
# web: interactive (hidden password prompt)
agent-pwd cred add web github --tags work

# web: automation
agent-pwd cred add web github \
  --secret '{"username":"alice@example.com","password":"<password>"}'

# db: interactive (port is prompted like other fields)
agent-pwd cred add db prod-mysql

# db: automation — include port in the JSON secret
agent-pwd cred add db prod-mysql \
  --secret '{"protocol":"mysql","host":"127.0.0.1","port":3306,"server_user":"app","password":"<password>","database":"appdb"}'

# ssh: password authentication
agent-pwd cred add ssh bastion \
  --secret '{"host":"bastion.example.com","port":22,"server_user":"ops","password":"<password>"}'

# ssh: key authentication
agent-pwd cred add ssh bastion \
  --secret '{"host":"bastion.example.com","port":22,"server_user":"ops","key_path":"/Users/me/.ssh/id_ed25519","passphrase":"<passphrase>"}'

# redis: the password is optional
agent-pwd cred add redis cache \
  --secret '{"host":"127.0.0.1","port":6379,"password":"<password>"}'

# envvar: interactive — prompts key/value pairs until you enter an empty key
agent-pwd cred add envvar deploy-token

# envvar: automation — any number of variables in one credential
agent-pwd cred add envvar deploy-token \
  --secret '{"vars":{"DEPLOY_TOKEN":"<value>","REGISTRY_USER":"<value>"}}'

# envvar: the legacy single-pair form still works
agent-pwd cred add envvar deploy-token \
  --secret '{"key":"DEPLOY_TOKEN","value":"<value>"}'
```

Overwrite-by-label semantics:

- The label is the primary key. `cred add web github` followed by `cred add web github` replaces the first entry in place.
- `id` and `created_at` are preserved; `kind`, `tags`, `updated_at`, and the secret fields are replaced.
- If an older vault contains duplicate labels, adding that label keeps one entry and removes the duplicates, so audit IDs remain stable.
- Use `--cred github` (label) or the `cred_...` ID anywhere a credential is referenced. Labels are what humans and agents should use.
- Resolution is deterministic: all labels are checked first, then IDs. If one credential's label equals another credential's ID, the label match wins.

Inspect, rename and remove:

```bash
agent-pwd cred list                  # metadata only: id, kind, label, tags, timestamps
agent-pwd cred show github           # by label; only metadata, no secret output path exists
agent-pwd cred show cred_ab12cd34ef567890
agent-pwd cred rename github gh      # move a credential to a new label
agent-pwd cred rm github             # by label
agent-pwd cred rm cred_ab12cd34ef567890
```

`cred rename <label/id> <new-label>` changes only the label: the ID, the secret, the tags and `created_at` stay, so the audit trail keeps naming the same credential and outstanding references by ID keep working. A label another credential already answers to is refused — a rename replaces nothing; re-adding it with `cred add` is the way to replace one. Labels are per vault, so two vaults can hold the same label.

Check a stored login yourself:

```bash
agent-pwd cred verify github                              # type the user name and the password
agent-pwd cred verify github --field password             # one field on its own
agent-pwd cred verify deploy-token --field DEPLOY_TOKEN   # envvar: name the variable
agent-pwd cred verify bastion --field host,port,passphrase # several fields in one comparison
```

`cred verify` compares values you type in a terminal with the stored ones and answers `{"match": true}` (exit 0), or `{"match": false}` with `retry_after` (exit 1). It does not say which value differs. Nothing else is reported: the values appear in no output and not in `audit.log`. Without `--field` the whole login is compared: `username` and `password` for a `web` credential, `server_user` and `password` for `ssh` and `db`; a `redis` credential has only a `password`, and an `envvar` credential its one variable. With `--field`, any stored field can be compared instead — one field or a list, comma-separated or repeated — in the order the kind spells them: for `ssh` host, port, server_user, password, key_path and passphrase; for `db` protocol, host, port, server_user, password and database; for `redis` host, port and password; for `envvar` any of its variable names. A private key is not typable and is refused, and so is a field nothing is stored for. The command asks the daemon first what to type, so nothing is typed for an unknown label, a locked vault, or the wait left by an earlier mismatch. The values must be typed: they have no flag, and without a terminal the command refuses, so it cannot be piped, scripted or driven by an agent. Values that are not secret — the user names, host, port, protocol, database and key path — are shown while typed; every secret value is hidden. Every mismatch backs the next attempt off, and the fifth stops the daemon (section 3). A match shows that the vault holds what you typed, not that a service still accepts it; for that, use the real action, such as `agent-pwd ssh exec --cred bastion -- true`.

Backups and restore:

- Every vault write rotates up to five encrypted backups: `vault.dat.bak.1` (newest), then `.bak.2` … `.bak.5`. The preceding `.bak.N` is renamed to `.bak.N+1` before the new snapshot is written.
- Backups are encrypted with the same vault keys; keeping the master password safe protects them too.
- Restore is an explicit human action. Verify the candidate first, then run the command; restoring overwrites `vault.dat` and locks the session, so unlock again afterward.

```bash
agent-pwd doctor                     # lists backup count and newest backup timestamp
agent-pwd cred restore --from /path/to/data-dir/vault.dat.bak.2
agent-pwd unlock
```

### Migrating vaults to another machine

These commands are human-only; agents must not run them. The archive is just another copy of the encrypted vault, so keep it private and destroy it when it is no longer needed.

```bash
agent-pwd vault export --vault default --output ~/jarvis-vaults.tar.gz
agent-pwd vault export --vault work --with-audit --with-known-hosts --output ~/work.tar.gz
agent-pwd vault import --from ~/jarvis-vaults.tar.gz
agent-pwd vault import --from ~/one-vault.tar.gz --as work
```

- The vault must be named with `--vault`; there is no default and no bulk export. `AGENT_PWD_VAULT` does not satisfy this requirement.
- The target vault must be unlocked. Export reads only ciphertext, but a locked vault is refused so the lock remains the boundary.
- The archive contains only `vault.dat` unless `--with-audit` / `--with-known-hosts` are given. `.bak.N` backups, the master password and plaintext credentials are never included.
- `--output` is required; an existing file is refused unless `--force`. `--force` still refuses directories and symlinks.
- Import validates schema, entry names, sizes, SHA-256 checksums and vault headers, then commits one vault directory at a time. An already existing vault name is refused, as is an unlocked target; there is no merge. Lock the target first if it is open.
- `--as` renames a single-vault archive and is refused for multi-vault archives.
- The destination is unlocked with the **source** master password. Run `rotate-password` after unlocking if the new machine should use a different one; that does not invalidate an archive that was already exported.
- If you carry over `audit.log`, the destination clock must not be earlier than its last record: `audit.Verify` requires monotonic timestamps. Omit `--with-audit` to start a fresh chain.
- A partial import reports the vaults that were committed. Nothing is written when preflight fails.

### Deleting a vault

```bash
agent-pwd vault delete --vault work --yes
agent-pwd vault delete --vault work --yes --hard
```

`--vault` and `--yes` are both required; there is no default. The vault must be locked, and this is a human-only command. By default the whole directory is moved to `<data-dir>/.deleted/<name>-<timestamp>` with its permissions intact; move it back to restore it. `--hard` removes the directory permanently with no recovery. The daemon's cached state for a deleted vault is discarded.

## 5. Actions

All action commands take `--cred <label/id>`, print JSON by default, and return redacted results. Use `--` to separate CLI options from the remote command or SQL text. Actions have a 30-second execution timeout; output is capped at 1 MiB (`truncated: true` when cut), and SQL results are capped at 1000 rows. Before running any example below, create the credential it references with `agent-pwd cred add <type> <label>` (secret fields are prompted; see section 4).

### SSH execution

`agent-pwd ssh exec --cred <label/id> -- <command...>` requires an `ssh` credential with a password and/or key, and by default a `known_hosts` file in the data directory. The default port is 22. Password, private key, and passphrase never appear in the result.

```bash
agent-pwd ssh exec --cred bastion -- 'uptime'
agent-pwd ssh exec --cred prod-db -- 'systemctl --user status app'
agent-pwd ssh exec --cred bastion --insecure-host-key -- 'uname -a'   # tests only
```

Host keys: strict `known_hosts` verification is the default. If the file does not exist, the action fails with a message giving its path; add the host key to `<data-dir>/known_hosts` first. `--insecure-host-key` disables verification entirely and permits man-in-the-middle attacks — use it only for tests and disclose when you do. The result contains `output`, `exit_code`, and `truncated`.

### SQL: MySQL and PostgreSQL

`agent-pwd sql query --cred <label/id> -- "<SQL>" [--arg v]...` works with `db` credentials whose `protocol` is `mysql` or `postgres`. `--arg` binds values as query parameters (repeat the flag for multiple values) instead of interpolating them into SQL text. Redis has its own command; see below.

```bash
# MySQL: default read allowed by default-sql-read
agent-pwd sql query --cred prod-mysql -- 'SELECT count(*) FROM users'

# PostgreSQL: bound parameters, no string interpolation
agent-pwd sql query --cred analytics -- 'SELECT id, email FROM users WHERE id = $1' --arg 42

# MySQL placeholder style with two bound arguments
agent-pwd sql query --cred prod-mysql -- 'SELECT id FROM users WHERE team = ? AND active = ?' --arg ops --arg 1

# Writes run immediately: nothing asks for approval
agent-pwd sql query --cred prod-mysql -- 'UPDATE users SET active = 0 WHERE id = 42'
```

Rules for every query:

- Reads and writes are both executed as given: there is no read/write classification left. A `DELETE` or `DROP` runs as soon as the vault is unlocked, so treat an unlocked `db` credential as full access for whatever user it connects as.
- MySQL connections set `multiStatements=false`, so one call still runs one statement.
- PostgreSQL uses TLS with `sslmode=require`; its default port is 5432.

### Redis

`agent-pwd redis cmd --cred <label/id> -- "GET key" [--arg v]...` requires a `redis` credential. `--arg` appends extra command arguments, so values never have to be concatenated into the command text.

```bash
agent-pwd redis cmd --cred cache -- 'GET session:42'
agent-pwd redis cmd --cred cache -- 'HGETALL user:42'
agent-pwd redis cmd --cred cache -- 'GET' --arg 'session:42'
agent-pwd redis cmd --cred cache -- 'LRANGE queue:jobs' --arg 0 --arg 9
```

- The command runs as typed, writes included, like the SQL and SSH actions: an unlocked `redis` credential carries the full authority of the account it authenticates as, so treat it accordingly. What runs lands on the audit trail before and after it runs.
- A stored password is sent as `AUTH` automatically; it is optional, because an unauthenticated Redis is common. The default port is 6379.
- Set `"tls":true` in the credential's `--secret` JSON (or answer `y` to the `tls` prompt) for TLS Redis endpoints. TLS 1.2+ is used with certificate verification against the system roots; plain TCP is the default. Both RESP2 and RESP3 replies are supported.
- The result contains `output` and `truncated`; values are redacted before output.
- A `db` credential is refused by this action, and a `redis` credential is refused by `sql query`: the kinds no longer overlap.

### API calls

`agent-pwd api call --cred <label/id> -- "POST /v1/chat" [--data body] [--header k:v]...` requires an `api` credential, and the daemon makes the request itself: the token is injected into its one request and never into any child process, output or audit record. The request names a method and a path (`/v1/chat` alone is a GET) under the origin the credential pins, and the answer is `status` plus the `body`, redacted and capped like every other action's output.

```bash
agent-pwd cred add api github --secret '{"host":"https://api.github.com","token":"ghp_…"}'
agent-pwd api call --cred github -- '/octocat'
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}' --header 'Content-Type: application/json'
```

- The origin is a property of the credential, not a policy decision: every request goes there and nowhere else. It must be an `https` origin; plain `http` survives only on `localhost`, for the local development kind, and certificates are verified against the system roots.
- `auth` defaults to `bearer` (an `Authorization: Bearer <token>` header); `header` puts the token in a header the `header` field names, for the `X-Api-Key` style.
- Redirects are not followed — a 3xx with its `Location` is the answer, so the token is never re-sent anywhere.
- There is no approval step, no allowlist of paths and no content filtering here, as nowhere else in agent-pwd: the lock is the boundary, and what runs is audited. What an agent may say to a model is a different layer's job.
- An `envvar` credential still serves the `curl` route (`env run`), which leaves the token in a child process; the `api` action does not.

### Environment variable injection

`agent-pwd env run --cred <label/id> -- <command...>` sets every environment variable stored on the credential in a child process and returns redacted combined output with `exit_code` and `vars` (the injected names, never their values). Variable names must match `[A-Za-z_][A-Za-z0-9_]*`, are injected in sorted order, and a name present in both `vars` and the legacy `key`/`value` pair takes its value from `vars`.

```bash
agent-pwd env run --cred deploy-token -- ./deploy.sh
agent-pwd env run --cred deploy-token -- python3 -c 'import os; print("token set:", bool(os.getenv("DEPLOY_TOKEN")))'
```

There is no command to print the stored values. If a child echoes one, the daemon's redactor replaces it with `[REDACTED]`; variable names are not redacted, because a name is not secret material. The child process itself is trusted with the values: anything it deliberately exfiltrates is outside the proxy's guarantees.

Child processes (`env run` and `fill apply`) start in the directory you ran the command from, so relative paths like `./deploy.sh` work even though the daemon's own working directory is `/`.

### Web login filling with `fill`

`fill` never returns a secret. It issues an opaque, one-shot, expiring handle; `fill apply` consumes it and injects the value into a trusted child process through both `stdin` and `AGENT_PWD_FILL`.

```bash
agent-pwd fill --cred github --field password
# -> {"handle":"<handle>","field":"password","fields":["password"],"expires_at":"...","note":"..."}

agent-pwd fill apply --handle <handle> -- ./browser-login.sh alice@example.com

# the user name and the password in one child process
agent-pwd fill --cred github --field username --field password
# -> {"handle":"<handle>","fields":["username","password"],...}
agent-pwd fill apply --handle <handle> -- python3 ./login.py
```

Repeat `--field` to put several values of one credential in a single handle (at most 8). All values share one TTL and one consumption; the result of `fill apply` reports the injected field names as `fields`. How the child receives them:

| Handle holds | Environment | stdin |
|---|---|---|
| one field | `AGENT_PWD_FILL` and `AGENT_PWD_FILL_<NAME>` | the raw value plus a newline |
| several fields | `AGENT_PWD_FILL_<NAME>` for each field | one line of JSON, e.g. `{"username":"…","password":"…"}` |
| any, with `--no-env` | nothing | as above |

`<NAME>` is the field name upper-cased with every non-alphanumeric character replaced by `_`: `password` → `AGENT_PWD_FILL_PASSWORD`, an `envvar` variable `DEPLOY_TOKEN` → `AGENT_PWD_FILL_DEPLOY_TOKEN`. Two fields that would collide on one variable name are rejected when the handle is issued. Because `AGENT_PWD_FILL_<NAME>` is set in the single-field case too, a child script can be written once and work for either shape.

`fill apply --no-env` injects through `stdin` only. Prefer it when the child can read a pipe: environment variables are inherited by every descendant process and are dumped by some frameworks and crash handlers, while a value read once from a pipe is not visible in the process environment at all.

Field mapping:

| Credential kind | Supported `--field` values |
|---|---|
| `web` | `username`, `password` |
| `ssh`, `db`, `redis` | `password` |
| `envvar` | a stored variable name (`--field DEPLOY_TOKEN`), or `value` when the credential holds exactly one variable |

Handles expire after 60 seconds by default (`AGENT_PWD_FILL_TTL` at daemon startup), are bound to the session and client that requested them, and are consumed even if the child later fails. `fill apply` requires a command after `--`. Browser navigation and DOM interaction belong to the child automation script, not to `agent-pwd`.

### Why no command prints plaintext

- `cred list` and `cred show` return `PublicCredential` objects with no `Secret` field at all; JSON output uses only declared fields.
- The daemon registers every stored secret with a redactor that replaces plain, URL-escaped, hex, base64, and quoted forms with `[REDACTED]` in SSH output, SQL cells, HTTP headers/bodies, and child-process output. Patterns such as `Bearer ...` and `password=...` are redacted too.
- Fill values and one-time tokens stay in daemon memory; only opaque handles and pointers to results cross the CLI boundary.
- Size caps and row limits reduce accidental leakage through very large responses. They are defense in depth, not a substitute for reviewing what child processes do.

## 6. Audit and operations

### Audit log

```bash
agent-pwd audit tail --n 50         # latest records, default 50, no secret material
agent-pwd audit verify              # full hash-chain check
```

Each `audit.log` line is JSON with `seq`, `ts`, `credential_id`, `action`, `outcome`, `result_code`, `detail_hash`, `client`, `prev_hash`, and `hash`. The `decision`, `confirm_source` and `policy_rule` fields are still emitted but always empty: the hash chain covers the parsed record, so dropping them would invalidate records written before the policy engine was removed. The hash is SHA-256 over the previous hash plus the canonical record. `audit verify` detects malformed lines, sequence gaps, `prev_hash` mismatches, hash mismatches, and non-monotonic timestamps; it reports `ok`, `records`, `first_seq`, `last_seq`, and a `problem` string when broken. The daemon verifies a vault's chain the first time that vault is used and refuses `unlock` with `CORRUPT` if it is broken. Writes are append-only, locked, and fsynced; a failed audit write prevents the action or locks the session if it fails after execution.

### Health check and password rotation

```bash
agent-pwd doctor                    # permissions, backups, audit chain, daemon, platform hardening
agent-pwd rotate-password           # prompts for current and new master password
agent-pwd rotate-password --new-salt
```

`doctor` reports `data_dir`, `dir_permissions`, `vault` (the name), `vault_path`, `vault_exists`, `audit_ok`, `audit_records`, `audit_problem`, `backups`, `newest_backup`, `daemon`, `service`, `platform`, `security_note`, and `unlocked`. Rotation requires an unlocked session and verifies the old password (wrong attempts share the backoff described in section 3). Without `--new-salt`, only the DEK is rewrapped under a new KEK; with `--new-salt` a fresh DEK is derived and all credentials are re-encrypted.

### Service, backups, and i18n

```bash
agent-pwd service install
agent-pwd service status
agent-pwd service uninstall

agent-pwd doctor                    # confirms backup rotation status
agent-pwd cred restore --from /path/to/data-dir/vault.dat.bak.1

agent-pwd --lang zh-CN status
agent-pwd status --lang zh-CN
AGENT_PWD_LANG=zh-CN agent-pwd docs
agent-pwd docs --format json
```

Language precedence is `--lang` > `AGENT_PWD_LANG` > `en`. `--lang zh-CN` and `--lang=zh-CN` are equivalent; aliases `zh`, `zh-cn`, `zh_cn`, `zh-hans`, and `zh_hans` map to `zh-CN`, and unsupported values fall back to `en`. The OS locale is never consulted. Only human-facing prose is translated: commands, flags, JSON keys, enums, decisions, exit/error codes, IDs, tokens, and file paths stay verbatim. `make docs` regenerates the two contract files; `make docs-check` verifies they are in sync. `--json` is the default output mode and `--human` switches to compact text.

## 7. Troubleshooting

| Symptom | Likely cause | What to do |
|---|---|---|
| Exit `20`, error `NO_DAEMON`, message "daemon is not running" | No daemon listening on the Unix socket / named pipe | Run `agent-pwd service install` or `agent-pwd daemon`; check `agent-pwd service status`. The CLI never starts it for you. |
| Exit `20`, "vault is locked; run agent-pwd unlock" | Session idle (8h), hard (one year), or `--duration` timeout elapsed, `lock` was called, or a daemon restart cleared memory | Run `agent-pwd unlock`; review `AGENT_PWD_IDLE_TIMEOUT` / `AGENT_PWD_HARD_TIMEOUT` at startup. |
| "too many failed attempts; retry in Ns" | A wrong master password or a `cred verify` mismatch triggered backoff | Wait the indicated seconds; `status` shows `failures` for master-password attempts only. Five failures of one kind stop the daemon — restart it deliberately. |
| "wrong master password" during `rotate-password` | Supplied current password is wrong | Use the current password; the failure also counts toward backoff. |
| `cred verify` reports "needs a terminal" | Standard input is not a terminal: the values were piped, or a script or agent ran the command | Run it yourself in a terminal. The values have no flag on purpose. |
| `cred verify` prints `"match": false` | A typed value differs from the stored one, or the credential holds another value than expected | Retype carefully. Each mismatch lengthens the wait; a successful `unlock` starts the count over. |
| Exit `40` / `NOT_FOUND`, "credential not found" | Wrong `--cred` value, or the credential was removed/overwritten | Check `agent-pwd cred list`; use the current label or the `cred_...` ID. |
| `CORRUPT` on unlock, `audit_ok: false` | Broken audit hash chain | Run `agent-pwd audit verify` and inspect `doctor`; restore a reviewed backup if needed. Do not edit `audit.log`. |
| "unknown, used or expired fill handle" | Handle already consumed, expired (60s default), or session/client changed | Issue a new `fill` handle and apply it with the same client within the TTL; check `AGENT_PWD_FILL_TTL`. |
| Two entries for one label, or unexpected overwrite | Legacy vault with duplicate labels; `cred add` now treats label as primary key | Re-run `cred add <kind> <label>` with the desired data to deduplicate, then verify with `cred list`. |
| SSH fails with "no known_hosts at ..." | Strict host-key verification found no trust store | Add the host key to `<data-dir>/known_hosts`; avoid `--insecure-host-key` outside tests. |
| SSH/SQL/Redis returns exit `1` with an executor error | Wrong credential kind for the action, wrong `protocol`, or a remote error | Match credential kind to action (`ssh`+`ssh exec`, `db`+`sql query`, `redis`+`redis cmd`, `envvar`+`env run`); inspect `error.message`. |
| macOS: service keeps restarting or loses session | Service launched the detaching daemon form | Reinstall the service; it must run `daemon --foreground` (LaunchAgent handles this automatically). |
| Windows: cannot reach daemon | Named pipe ACL allows only the current user and SYSTEM | Run the CLI as the same user that started the daemon; check `service status`. |

Platform notes: macOS uses a LaunchAgent; Linux uses a systemd user unit (or manual start), with `PR_SET_DUMPABLE=0` blocking core dumps but not same-user `ptrace`; Windows uses a scheduled task and a named-pipe ACL. Data directories and paths are listed in section 1; `AGENT_PWD_HOME` overrides them.

## 8. Security boundaries

Protected by design:

- Plaintext secrets never enter CLI output, `cred show`, `vault.dat`, `audit.log`, or the AI context; all outbound text is redacted.
- Every action is audited before and after execution, so nothing an agent did is invisible afterwards.
- A copied vault cannot be read without the master password; Argon2id protects it offline.
- Audit rewriting, deletion, or reordering is detectable through the hash chain.
- Session keys are zeroized on lock, idle timeout, hard timeout, daemon stop, and failed audit writes.
- `cred verify` answers one bit per attempt, only for values typed at a terminal, at most five times per unlock, with every attempt audited.

Explicitly out of scope:

- Malware running as the **same OS user**, which can read process memory, attach with `ptrace`, replace the binary, or use the local socket/pipe and data directory.
- Direct access to the daemon socket/named pipe or data directory by another process of the same user; those processes are inside the trust boundary.
- Account compromise, physical access, coercion, or a malicious child process that a human deliberately authorized to receive injected secrets.
- Misuse of a `fill` handle by a child process already allowed to run. `fill` is a capability: the guarantee is that `agent-pwd` itself never prints the value and that the action is auditable and revocable (`lock`, `cred rm`).

There is no approval step and no policy engine: an unlocked vault executes whatever an agent asks for, including SQL writes, Redis writes, arbitrary SSH commands and arbitrary child processes. The controls that remain are the lock (keep the vault locked when not in use), the fact that no command returns a plaintext secret, and the audit trail for after the fact. If you need an action to be impossible, remove or do not store that credential. The operating-system account is the real security floor. Report suspected vulnerabilities privately as described in [SECURITY.md](../SECURITY.md).

## 9. Quick command reference and links

| Task | Command |
|---|---|
| Build / upgrade | `make build`; copy `bin/agent-pwd` to your `PATH` |
| Check build | `agent-pwd version` |
| Install / remove autostart | `agent-pwd service install` / `agent-pwd service uninstall` / `agent-pwd service status` |
| Start daemon | `agent-pwd daemon --foreground` or `agent-pwd daemon` |
| Initialize / unlock / lock / inspect | `agent-pwd init` / `agent-pwd unlock` / `agent-pwd lock [--all]` / `agent-pwd status` |
| Vaults | `agent-pwd --vault <name> <command>` (default `default`, also `AGENT_PWD_VAULT`); `agent-pwd vault list` |
| Add credentials | `agent-pwd cred add <web|ssh|db|redis|envvar|api> <label> [--secret JSON] [--tags a,b] [--port N]` |
| List / show / rename / remove / restore | `agent-pwd cred list` / `agent-pwd cred show <label/id>` / `agent-pwd cred rename <label/id> <new-label>` / `agent-pwd cred rm <label/id>` / `agent-pwd cred restore --from <backup>` |
| Export / import vaults (human only) | `agent-pwd vault export --vault <name> --output <path>` / `agent-pwd vault import --from <archive> [--as <name>]` |
| Delete a vault (human only) | `agent-pwd vault delete --vault <name> --yes [--hard]` |
| Check a stored login | `agent-pwd cred verify <label/id> [--field <name>[,<name>]]` (type the values; terminal only) |
| SSH | `agent-pwd ssh exec --cred <label/id> -- '<command>' [--insecure-host-key]` |
| SQL | `agent-pwd sql query --cred <label/id> -- '<SQL>' [--arg v]...` |
| Redis | `agent-pwd redis cmd --cred <label/id> -- '<command>' [--arg v]...` |
| API | `agent-pwd api call --cred <label/id> -- "METHOD /path" [--data body] [--header k:v]...` |
| Environment injection | `agent-pwd env run --cred <label/id> -- <command...>` |
| Fill / apply | `agent-pwd fill --cred <label/id> --field username|password|<VAR>` (repeatable); `agent-pwd fill apply --handle <h> [--no-env] -- <command...>` |
| Audit / health | `agent-pwd audit tail [--n 50]` / `agent-pwd audit verify` / `agent-pwd doctor` |
| Change master password | `agent-pwd rotate-password [--new-salt]` |
| Machine contract / help / language | `agent-pwd docs [--format md|json]`; `agent-pwd help`; `agent-pwd --lang en|zh-CN <command>` |

Related documents:

- [AI integration contract](contract.md) — generated by `agent-pwd docs`; the exact command registry and JSON contract.
- [Localization guide](i18n.md) — supported languages and untranslatable machine tokens.
- [agent-pwd skill](../skills/agent-pwd/SKILL.md) — agent-facing hard rules and usage patterns.
- [Runnable samples](../samples/README.md) — copy-paste commands for browser automation, SSH, SQL, Redis, env, fill and ops.
- [README](../README.md) — install quick start and project overview.
- [Security policy](../SECURITY.md) — trust boundary and private vulnerability reporting.
