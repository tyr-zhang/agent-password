# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `agent-pwd cred verify <label/id> [--field password|<VAR>]` lets a person check a stored value without reading it: type the value in a terminal and learn only `{"match": true}`, or `{"match": false}` (exit 1). The value has no flag and cannot be piped; without a terminal the command refuses. Only password-like values are comparable: the password of a `web`, `ssh`, `db` or `redis` credential, or a variable of an `envvar` credential. A mismatch counts on a counter of its own, backs off 1s, 2s, 4s, 8s and stops the daemon on the fifth; a match does not clear the count and a successful `unlock` does. A match shows that the vault holds the typed value, not that a service still accepts it.
- One daemon now serves multiple vaults. Every command addresses one vault with `--vault <name>` (or `AGENT_PWD_VAULT`), defaulting to `default`, and `agent-pwd vault list` shows which exist and which are unlocked. Each vault keeps its own master password, session and timeouts, policies, audit chain, backups, `known_hosts`, fill handles and pending confirmations, and its own output redactor — nothing crosses between vaults. `lock` closes the addressed vault, `lock --all` closes every open one, and locking no longer requires the vault to be unlocked first.
- Vault files move to `<data-dir>/vaults/<name>/`. A single-vault data directory from an older version is migrated into `vaults/default/` automatically on the first start of the new daemon, which reports `migrated_layout: true` in `status` and `doctor` for that run. **An older binary will not find the vault after the move.** Vault names must match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`, so a name can never escape the vaults directory.
- One `fill` handle can carry several fields of a credential: `fill --cred github --field password --field totp` (repeatable, at most 8 fields, one policy decision and one TTL). The child reads `AGENT_PWD_FILL_<NAME>` per field plus one line of JSON on stdin; a single-field handle keeps the original `AGENT_PWD_FILL` and raw-stdin shape. Two fields that would collide on one variable name are rejected at issue time.
- `fill apply --no-env` injects through stdin only, leaving no value in the child's environment, where it would otherwise be inherited by every descendant process.
- An `envvar` credential can hold any number of `KEY`/`VALUE` pairs in `secret.vars`: `cred add envvar` prompts for pairs until an empty key, `env run` injects all of them into one child and reports the injected names as `vars`, and `fill --field <KEY>` picks a single variable. The legacy one-pair `key`/`value` form keeps working, including `fill --field value`.
- `samples/web_search.py --headless` runs the browser demo without a window, for CI or a machine with no display.
- Credential labels are now the primary key: `cred add` overwrites an existing label in place, and `--cred`, `cred show` and `cred rm` accept labels as well as IDs.
- Bilingual operation manuals and an `agent-pwd` AI skill under `skills/agent-pwd/`.
- `samples/` with a bilingual command cookbook for browser automation, SSH, SQL, API, env injection, fill, confirmation and ops: every scenario is a copy-paste `agent-pwd` command, with one Playwright child script for the browser demo, plus a `make samples-check` syntax check.
- Translation-coverage checks that fail when source strings or command-registration prose lack a zh-CN translation.
- `unlock --duration <Go duration>` sets an absolute validity window for that unlock, suspending the idle timeout until the deadline; durations above the daemon hard timeout are rejected.

### Removed

- **Breaking:** the approval workflow is gone. `confirm approve` / `confirm deny` / `confirm result`, the pending-action registry, the `--wait` flag, exit code `10` (`PENDING`) and the `poll_token` / `confirmation_id` fields no longer exist. An unlocked vault executes every action it accepts, immediately.
- **Breaking:** the policy engine is gone, together with `policy add` / `policy list` / `policy rm`, the `allow`/`confirm`/`deny` rules stored in the vault, the `sql_readonly` classifier and exit code `30` (`DENIED`). SQL writes, like every other action, now run as soon as the vault is unlocked. What still refuses an action: the unlocked-session check, the credential-kind pairing, and each executor's own rules (Redis keeps its read-only command allowlist). Policy rules in an existing vault are ignored and dropped on the next write.
- **Breaking:** `cred add --risk normal|high` and the `risk_level` field are removed; risk is no longer judged anywhere.
- Touch ID / Windows Hello support is removed with the approval flow that used it: `internal/platform/biometric_*.go`, the bundled Swift helper (`helpers/touchid/`, `internal/platform/assets/`) and the `make helper` target are gone, as is `AGENT_PWD_CONFIRM_TTL`.
- `audit.log` keeps its `decision`, `confirm_source` and `policy_rule` fields, now always empty: the hash chain is computed over the parsed record, so removing them would invalidate every record written before this change.

- **Breaking:** the `api call` action and the `apikey` credential kind are gone, along with the `http_readonly` policy condition and the `default-api-read`/`default-api-write` rules. Store an API token in an `envvar` credential and hand it to `curl` or any other client with `env run`, or issue a `fill` handle for a trusted script. A stale `apikey` secret is also dropped from the vault file on its next write, because the secret struct no longer carries `base_url`/`header_name`/`token`.
- **Breaking:** the `server` credential kind is replaced by `ssh`, `db` and `redis`. A credential written by an older version stays listable and removable (`cred list`, `cred show`, `cred rm`), but every action and `fill` on it fails with `credential kind "server" is no longer supported; re-add it as ...`. Re-add such credentials with `agent-pwd cred add ssh|db|redis <label>`.

### Changed

- Redis is no longer part of `sql query`: it has its own `agent-pwd redis cmd --cred <label/id> -- "GET key" [--arg v]...` action, its own `redis` credential kind and its own `default-redis-read` policy rule. `sql query` now accepts only `db` credentials (`protocol` `mysql` or `postgres`) and `redis cmd` only `redis` credentials. The read-only command allowlist is unchanged and still enforced by the executor, and a Redis password is now optional.
- Policy actions are `ssh`, `sql`, `redis`, `fill`, `env`; default credential patterns are `ssh:*`, `db:*` and `redis:*` instead of `server:*` and `apikey:*`.
- Environment variable names are no longer registered with the output redactor: a name such as `DEPLOY_TOKEN` is not secret material, and redacting it mangled ordinary child output. Values from both `secret.vars` and the legacy `key`/`value` pair are still redacted everywhere.
- Credential reference resolution checks labels before IDs, so a label that collides with another credential's ID resolves deterministically to the label.
- `server` port is canonical in `secret.port`; `--port` remains a compatibility alias that overrides it.
- Session idle timeout defaults to 8 hours and the hard cap to one year (`8760h`), configurable with `AGENT_PWD_*_TIMEOUT` environment variables at daemon startup.
- Documentation and generated contracts consistently use `--cred <label/id>`; the archived design snapshot carries an implementation note instead of being rewritten.

### Fixed

- `env run` and `fill apply` now start the child process in the directory the caller invoked the command from. The daemon's own working directory is `/` under launchd/systemd, so a relative command path such as `./deploy.sh` or `samples/web_search.py` previously failed with "No such file or directory". An unusable caller directory is ignored rather than failing the action.

## [1.0.0]

### Added

- Initial implementation of the single-file encrypted vault: Argon2id key derivation, AES-256-GCM body encryption with AAD-bound header, atomic writes and backup rotation, with separate `crypto` and `store` modules.
- Session lifecycle with idle and hard timeouts, lock/unlock/status commands, and automatic clearing of the in-memory DEK.
- Policy engine with ordered `allow` / `confirm` / `deny` rules, default rules written at `init`, and `confirm` for unmatched actions.
- Append-only, hash-chained audit log with `audit tail` and `audit verify`; a failed audit write denies the action.
- Action executors for SSH commands, SQL queries, API calls, environment injection (`env run`) and one-time `fill` handles.
- High-risk action confirmation flow with `confirmation_id` and poll token, Touch ID on macOS, Windows Hello on Windows with master-password fallback, and terminal master-password re-entry on Linux.
- macOS, Windows and Linux support, including per-platform IPC and data directories, service installation, and `doctor` self-checks.
- Human-facing localization for English (`en`) and Simplified Chinese (`zh-CN`) via `--lang` / `AGENT_PWD_LANG`, plus an AI integration contract generated by `agent-pwd docs` from the command registry.
- Machine-readable JSON output by default, documented exit codes (`0/10/20/30/40/1`), and redaction so secrets never appear in CLI output.
