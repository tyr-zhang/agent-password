# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.6.0] - 2026-12-29

### Added

- Redis credentials now support TLS (`"tls":true` in `--secret`, or `y` at the `tls` prompt) using TLS 1.2+ with system-root certificate verification. The RESP client also parses RESP3 reply types (maps, sets, attributes, doubles, booleans, blob errors and more) in addition to RESP2.
- The `agent-pwd` skill now ships macOS/Linux shell scripts for one-shot `sql`, `redis`, `api`, `env`, `ssh` and `fill` actions. When the user supplies `AGENT_PWD_<VAULT>` (the uppercase vault name), a script unlocks that vault only if needed and then runs the action; the password is never printed, logged or stored by the scripts. Without that variable the scripts exit 20 and the agent must ask the human to unlock. `ssh.sh` keeps strict `known_hosts` verification.

### Fixed

- RESP3 map keys are formatted to strings before being used as map keys, preventing a daemon panic when a Redis reply contains an array or map key. `Executor.Run` also recovers panics as action errors so a parser bug cannot take down the daemon.

## [1.5.0] - 2026-12-22

### Added

- `agent-pwd vault delete --vault <name> --yes [--hard]` deletes one named vault. It requires an explicit vault, `--yes`, and a locked vault. By default the directory is moved to `<data-dir>/.deleted/<name>-<timestamp>` so it can be restored; `--hard` deletes it permanently. This is a human-only command and is excluded from the AI contract.

## [1.4.1] - 2026-12-22

### Fixed

- `vault export` now refuses a locked vault. Export only reads ciphertext, but requiring an unlocked session keeps the lock as the boundary.

## [1.4.0] - 2026-12-22

### Added

- `agent-pwd vault export --vault <name> --output <path> [--with-audit] [--with-known-hosts] [--force]` and `agent-pwd vault import --from <archive> [--as <name>]` for one-shot migration of encrypted vaults between machines. Export names exactly one vault — there is no default and no bulk export. The archive contains only `vault.dat` by default; audit logs and `known_hosts` are opt-in, backups are never included, and no master password or plaintext credential is stored in it. Import refuses existing vault names and unlocked targets, validates every entry with its SHA-256 and the vault header before committing, and leaves the destination to be unlocked with the source master password. Both commands are human-only and are excluded from the AI contract.

## [1.3.0] - 2026-12-17

### Added

- `agent-pwd api call --cred <label/id> -- "POST /v1/chat" [--data body] [--header k:v]...` with a new `api` credential kind: the daemon makes the HTTP request itself, so the token is injected into its one request and never into a child process, an output or an audit record. The origin is a property of the credential — every request goes there and nowhere else; it must be `https` (plain `http` survives only on `localhost`), certificates are verified against the system roots, and redirects are not followed, so a 3xx with its Location is the answer. `auth` defaults to a bearer token and can name any header instead. There is no approval step, no path allowlist and no content filtering, as nowhere else in agent-pwd: the lock is the boundary and what runs is audited.

## [1.2.0] - 2026-12-16

### Added

- `cred verify --field` compares any stored fields, not only the login identity: a list, comma-separated or repeated, for `ssh` host, port, server_user, password, key_path and passphrase; for `db` protocol, host, port, server_user, password and database; for `redis` host, port and password; for `envvar` its variable names. The fields are compared together in the order the kind spells them; a private key is refused as not typable, and so is a field nothing is stored for (an unset port counts as nothing). Without `--field` the whole login is still compared. Values that are not secret — the user names, host, port, protocol, database and key path — are shown while typed; every secret value stays hidden. The answer stays one bit per attempt, without saying which value differs.

### Changed

- The one-click installers moved to `scripts/`, so the install commands become `curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash` and `irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex`. The old root paths no longer resolve — raw.githubusercontent.com does not redirect — so update any notes that carry them.

### Removed

- The read-only command allowlist of `redis cmd`. A command now runs as typed, writes included, like the SQL and SSH actions: an unlocked vault runs what its operator asks for, and what runs is on the audit trail before and after it runs. The lock, the credential kinds, host-key verification for SSH, output redaction and the audit chain are unchanged; if an action must be impossible, do not store the credential.

### Fixed

- The one-click installers (`install.sh`, `install.ps1`) resolve the newest release by following where the `releases/latest` page points, as `agent-pwd upgrade` does, instead of asking the GitHub API, which answers 403 to anonymous callers long before the download endpoints refuse anyone. CI now installs through both scripts on every push.

## [1.1.0] - 2026-12-15

### Added

- `agent-pwd upgrade [--check] [--version <tag>]`: replaces the installed binary with a release from this project's GitHub releases and brings a running daemon onto it. Downloads are verified against the release's `checksums.txt` before anything on disk changes, the new binary is run once to confirm its version before it is swapped in, and the previous binary is kept as `agent-pwd.prev`. A running daemon is asked to stop through a new `daemon.stop` operation — answered whatever the vaults' state, stopping it locks every vault — and is brought back through its autostart service or started again from the new binary. A development build is never replaced without `--version <tag>`, and an explicitly named older release is warned about, as either may be unable to read the current vault. `--check` reports the newest release without installing anything.
- `agent-pwd cred rename <label/id> <new-label>`: changes only a credential's label — the ID, the secret, the tags and `created_at` stay, so the audit trail and references by ID keep pointing at the same credential. A label another credential already answers to is refused; labels are per vault.

## [1.0.0] - 2026-12-15

First public release.

### Added

- Single-file encrypted vault: Argon2id key derivation, AES-256-GCM body encryption with an AAD-bound header, atomic writes and encrypted backup rotation, with `cred restore` to put a reviewed backup back.
- A resident daemon that is the only process ever holding decrypted keys. Sessions have idle and hard timeouts, exponential backoff after failed master-password attempts, and stop the daemon after five. `unlock --duration <Go duration>` gives one unlock an absolute validity.
- One daemon serves multiple vaults, each with its own master password, session, audit chain, backups, `known_hosts`, fill handles and redactor. Every command addresses one vault with `--vault <name>` (or `AGENT_PWD_VAULT`), defaulting to `default`; `vault list` shows which exist and which are unlocked, and `lock --all` closes every open one.
- Credential kinds `web` (user name and password), `ssh`, `db` (MySQL and PostgreSQL), `redis` and `envvar` (any number of `KEY`/`VALUE` pairs). A label is the primary key: `cred add` overwrites an existing label in place, and every reference takes the label or the legacy `cred_...` ID.
- Actions that use a credential without ever returning it: `ssh exec` with strict `known_hosts` verification, `sql query` with bound parameters, `redis cmd` limited to a read-only command allowlist, and `env run`, which injects the variables of an `envvar` credential into a child process. Output is redacted and capped at 1 MiB, and child processes start in the caller's directory.
- `fill`: a one-shot handle, expiring after 60 seconds, that carries up to eight fields of a credential into a trusted child process through `AGENT_PWD_FILL_<NAME>` and one line of JSON on stdin. `fill apply --no-env` keeps the values out of the child's environment.
- `cred verify <label/id> [--field <name>]`: a person types a login at a terminal prompt and learns only whether the vault holds the same values. It needs a terminal, each mismatch backs the next attempt off, the fifth stops the daemon, and a match does not clear the count.
- An append-only, hash-chained audit log written before every action, read back with `audit tail` and checked with `audit verify`. A failed audit write denies the action.
- `doctor`, `rotate-password [--new-salt]` and per-user autostart through `service install` (LaunchAgent, systemd user unit or scheduled task).
- JSON output by default with the exit codes `0`, `20`, `40` and `1`; English and Simplified Chinese for human-facing text (`--lang`, `AGENT_PWD_LANG`).
- An AI integration contract generated by `agent-pwd docs` from the command registry, an `agent-pwd` skill under `skills/`, and runnable `samples/` with a Playwright browser demo (`--headless` for machines without a display).
- One-line installers for macOS and Linux (`install.sh`) and Windows (`install.ps1`) that verify the download against the release's `checksums.txt`.
- Translation-coverage checks that fail the build when a source string or command-registration text lacks a Simplified Chinese translation.

### Security model

- Nothing returns a plaintext secret. `cred show` and `cred list` are metadata only, and there is no HTTP API and no MCP server; agents use credentials through actions.
- An unlocked vault runs every action its credential kind supports, immediately. There is no approval step and no policy engine. What still refuses an action is the unlocked session, the credential kind, and what an executor refuses on its own (Redis stays read-only). Keep the vault locked when it is not in use.
- Every action is on the audit trail before and after it runs. Credentials can be removed at once, and the master password can be rotated.

### Notes for earlier development builds (never released)

These builds existed only as local builds from source. Moving from one to 1.0.0 is one-way.

- Vault files moved from the data directory into `<data-dir>/vaults/<name>/`. The move happens automatically the first time the daemon starts. **An older binary will not find the vault afterwards.** Vault names must match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`.
- A label is the primary key: adding an existing label overwrites that credential instead of adding a second one, and `--cred` resolves labels before IDs.
- The approval workflow is gone: `confirm approve`, `confirm deny`, `confirm result`, exit code `10`, and the `poll_token` and `confirmation_id` fields no longer exist. Touch ID and Windows Hello support went with it.
- The policy engine is gone: `policy add`, `policy list`, `policy rm` and the `allow`/`confirm`/`deny` rules a vault used to hold. Rules in an existing vault are ignored and dropped on its next write. Exit code `30` and the `sql_readonly` classifier no longer exist, and SQL writes run as soon as the vault is unlocked.
- `cred add --risk normal|high` and the `risk_level` field are gone.
- The `api call` action and the `apikey` credential kind are gone. Store a token in an `envvar` credential and hand it to a client with `env run`. A stale `apikey` secret is dropped from the vault file on its next write.
- The `server` credential kind is replaced by `ssh`, `db` and `redis`. Such a credential stays listable and removable, but no action accepts it; re-add it with `cred add ssh|db|redis <label>`.
- A web credential no longer carries a TOTP seed or a URL. Values stored by an older build are dropped on the next write, and `fill --field totp` and `--field url` are gone.
- Redis is its own kind with its own action: `sql query` accepts `db` credentials only, and a Redis password is optional.
- Environment variable names are not registered with the output redactor, because a name is not secret material; values still are.
- `audit.log` keeps its `decision`, `confirm_source` and `policy_rule` fields, now always empty, because the hash chain covers the parsed record.
- The session idle timeout defaults to 8 hours and the hard cap to one year, configurable with `AGENT_PWD_IDLE_TIMEOUT` and `AGENT_PWD_HARD_TIMEOUT` at daemon startup.
