# Installing agent-pwd

Read this when the CLI is missing and you need to install, pin or upgrade it.

## When to install

Only when `agent-pwd` is not on PATH, or when the user explicitly asks to install or upgrade. Never install "just in case".

```bash
agent-pwd version        # if this works, do not install
```

## One-line install

The installers resolve the newest GitHub release from the `releases/latest` redirect (not the rate-limited API), verify the archive against `checksums.txt`, and install per user.

```bash
# macOS / Linux → ~/.local/bin
curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash

# Windows PowerShell → %LOCALAPPDATA%\Programs\agent-pwd (user PATH updated)
irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex
```

Pin a version when reproducibility matters:

```bash
bash -s -- --version v1.5.0                # append to the curl pipeline above
$env:AGENT_PWD_VERSION = 'v1.5.0'          # PowerShell, before the irm pipeline
```

If `~/.local/bin` is not on PATH, the installer says so; add it with `export PATH="$HOME/.local/bin:$PATH"`. A fresh shell is needed on Windows after the installer updates the user PATH.

## After install, the human still has to do two things

`init` (sets the master password) and `unlock` are deliberately human-only. Never run them yourself, never ask for a password, never type one into a command. If a command exits `20`, the daemon is absent or the vault is locked: tell the user to run `agent-pwd daemon` (or `agent-pwd service install`) and `agent-pwd unlock`.

## Upgrading

```bash
agent-pwd upgrade --check           # name the newest release; changes nothing
agent-pwd upgrade                   # install + restart the daemon
agent-pwd upgrade --version v1.5.0  # pin a release
```

- The download must match the release's checksum before anything on disk changes, and the new binary must run and report its version before it replaces the old one. The previous binary is kept as `agent-pwd.prev`.
- A development build (`version: dev`) is never replaced without `--version`.
- A restart locks every vault; the user must `unlock` again.
- If GitHub rate-limits the network, name the release with `--version <tag>` and try later.
- Never run `upgrade` yourself unless the user asked: it replaces the binary and restarts the daemon.

## From source (only when asked)

Needs Go 1.25+ and `make`. `make build` produces `bin/agent-pwd` with `CGO_ENABLED=0`; copy it onto PATH. Such a build reports `dev` as its version unless built from a tag — it cannot self-upgrade implicitly, by design.
