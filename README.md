# agent-pwd

[![CI](https://github.com/tyr-zhang/agent-password/actions/workflows/ci.yml/badge.svg)](https://github.com/tyr-zhang/agent-password/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00ADD8.svg)](https://go.dev/)

English | [简体中文](README.zh-CN.md)

A personal credential proxy for AI agents. Secrets are stored encrypted in a single file; agents receive **actions**, never plaintext. The CLI is the only interface — no HTTP API, no MCP server, no GUI.

**[Website](https://tyr-zhang.github.io/agent-password/en/) · [官网](https://tyr-zhang.github.io/agent-password/)**

## Why

Traditional password managers optimize for humans reading secrets. This project optimizes for the opposite: an AI can *use* a credential to complete a task but cannot read the credential itself.

- Six credential kinds: `web`, `ssh`, `db`, `redis`, `envvar`, `api`.
- Multiple vaults in one daemon: `--vault work` (default `default`), each with its own master password, session and audit chain.
- Audit log with SHA-256 hash chaining; every action is traceable and revocable.
- Single Go binary, `CGO_ENABLED=0`, macOS / Windows / Linux.

## Install

One-liner (macOS / Linux):

```bash
curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex
```

Both resolve the latest GitHub release, verify the download against the release's `checksums.txt`, and install per-user: `~/.local/bin` on macOS/Linux, `%LOCALAPPDATA%\Programs\agent-pwd` on Windows (user PATH is updated). Pin a version with `--version v1.5.0` (PowerShell: `$env:AGENT_PWD_VERSION = 'v1.5.0'`).

Build from source instead:

```bash
git clone https://github.com/tyr-zhang/agent-password.git
cd agent-password
make build                         # bin/agent-pwd
cp bin/agent-pwd ~/.local/bin/agent-pwd
```

## Quick start

```bash
agent-pwd init                     # interactive master password
agent-pwd service install          # optional: LaunchAgent / systemd / scheduled task
agent-pwd daemon &                 # or: agent-pwd daemon --foreground
agent-pwd unlock
agent-pwd status
```

Credentials are entered field by field; sensitive fields are hidden and never enter shell history:

```bash
agent-pwd cred add web github
agent-pwd cred add ssh bastion
agent-pwd cred add db prod-mysql              # port is prompted like other fields
agent-pwd cred add redis cache
agent-pwd cred add envvar deploy-token
agent-pwd cred list
agent-pwd cred show <label/id>     # metadata only; no secret output path exists
agent-pwd cred verify <label/id>  # type the login; learn only whether it matches the stored one
```

A credential **label is the primary key**. Adding the same label overwrites that credential while preserving its ID and `created_at`. Everywhere a credential is referenced (`--cred`, `cred show`, `cred rm`), use the label or the legacy `cred_...` ID; if a label happens to equal another credential's ID, the **label wins**.

For automation, put every connection field — including `port` — in `--secret`; `--port` is kept only as a compatibility alias:

```bash
agent-pwd cred add db prod-mysql \
  --secret '{"protocol":"mysql","host":"127.0.0.1","port":3306,"server_user":"app","password":"<password>","database":"appdb"}'
```

Actions:

```bash
agent-pwd ssh exec --cred <label/id> -- 'uptime'
agent-pwd sql query --cred <label/id> -- 'SELECT count(*) FROM users'
agent-pwd redis cmd --cred <label/id> -- 'GET session:42'
agent-pwd env run --cred <label/id> -- ./deploy.sh
agent-pwd fill --cred <label/id> --field password
agent-pwd fill apply --handle <handle> -- ./browser-automation
```

An unlocked vault runs every action immediately: there is no approval step and no policy engine, so lock the vault (`agent-pwd lock`) when you are not using it.

Exit codes: `0` success, `20` locked or daemon not running, `40` credential not found, `1` other error.

## AI integration

```bash
agent-pwd docs > ~/.claude/agent-pwd-contract.md
```

Embed the generated contract in `CLAUDE.md` or an agent skill description. It documents capabilities, limits, JSON schemas and exit codes — including the explicit rule that the AI cannot read secrets.

A ready-to-use skill is provided at [`skills/agent-pwd/SKILL.md`](skills/agent-pwd/SKILL.md). The complete operator manual is [`docs/manual.md`](docs/manual.md). Copy-paste command examples for every scenario live in [`samples/README.md`](samples/README.md) — browser automation, SSH, SQL, Redis, env injection, fill and ops.

## Languages

The CLI and generated documents support English and Simplified Chinese:

```bash
agent-pwd --lang zh-CN docs
AGENT_PWD_LANG=zh-CN agent-pwd help
```

Precedence: `--lang` > `AGENT_PWD_LANG` > `en`. Machine-readable values (JSON keys, enums, exit codes, error codes) are never translated. See [docs/i18n.md](docs/i18n.md) and the generated [English](docs/contract.md) / [Chinese](docs/contract.zh-CN.md) contracts.

## Data locations

| Platform | Directory |
|---|---|
| macOS | `~/Library/Application Support/agent-pwd/` |
| Windows | `%APPDATA%\agent-pwd\` |
| Linux | `$XDG_DATA_HOME/agent-pwd/` (default `~/.local/share/agent-pwd/`) |

`AGENT_PWD_HOME` overrides the directory. Vault, backups and audit log live there; files are `0600` and directories `0700` (Windows uses a per-user ACL).

## Migration

One encrypted vault can be moved to another machine. The vault must be named explicitly:

```bash
agent-pwd vault export --vault default --output ~/jarvis-vaults.tar.gz
# copy the archive to the new machine by hand
agent-pwd vault import --from ~/jarvis-vaults.tar.gz
agent-pwd --vault <name> unlock   # use the source machine's master password
```

There is no default vault and no bulk export: `vault export` always names exactly one vault. The target vault must be unlocked before export — the lock is the boundary. The archive contains only `vault.dat` by default; add `--with-audit` or `--with-known-hosts` to carry those optional files, and `--force` to replace an existing archive. Backups are never included, and neither is the master password or any plaintext credential. Import refuses vault names that already exist and targets that are unlocked; there is no merge. Use `--as <name>` to rename a single-vault archive. To use a different master password on the new machine, `unlock` with the original one and then `rotate-password`. These are human-only commands: agents must not run them. To delete a vault, use `agent-pwd vault delete --vault <name> --yes`; by default its directory is moved to `<data-dir>/.deleted/<name>-<timestamp>` and can be restored by moving it back. Add `--hard` to delete it permanently. The vault must be locked first.

Session defaults: 8 hours idle, one year (8760h) hard cap, 60-second fill handle. Override at daemon startup with `AGENT_PWD_IDLE_TIMEOUT`, `AGENT_PWD_HARD_TIMEOUT`, `AGENT_PWD_FILL_TTL` (Go durations such as `12h`). `agent-pwd status` shows the effective values.

## Security model

Protects against context injection reading plaintext, copied vault files, and retrospective audit tampering. **Out of scope:** malware running as the same OS user, which can read process memory, replace the binary, or access the local socket; and anything an unlocked vault is asked to do — without an approval step, the lock is the control. The operating-system account is the real security boundary.

See [SECURITY.md](SECURITY.md) for reporting instructions and the full [design document](docs/design/2026-11-26-personal-ai-credential-proxy-design.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) and [CHANGELOG.md](CHANGELOG.md).

```bash
make test       # unit + real-daemon integration + security regressions
make race
make vet
make cross      # darwin/windows/linux, CGO_ENABLED=0
make docs-check # verify both generated contracts
```
