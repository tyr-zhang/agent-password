# SSH commands (`ssh exec`)

Read this when a task needs a remote shell command with a stored `ssh` credential.

## Set up the credential

```bash
agent-pwd cred add ssh prod-db
# prompts: host, port (optional), server_user, password (or leave empty for a key),
#          private_key, key_path, passphrase — the last three optional
```

## Host-key verification is on by default

The data directory must contain `known_hosts` with the remote host key. Trusting a host for the first time is a human action: the agent must not silently bypass it. `--insecure-host-key` disables verification and is for tests only — use it only when the user explicitly asks, and tell them you did. This guard exists because it is the SSH counterpart of an active MITM: without it, the password goes to whoever answered first.

## Run commands

```bash
agent-pwd ssh exec --cred prod-db -- 'uptime'
agent-pwd ssh exec --cred prod-db -- 'tail -n 50 /var/log/syslog'
agent-pwd ssh exec --cred prod-db -- 'docker ps --format "table {{.Names}}\t{{.Status}}"'
```

- Everything after `--` is the remote command; quote it so the local shell does not expand it.
- The result carries `output`, `exit_code`, `truncated`. Child output is redacted against every secret in the vault and capped at 1 MiB.
- The password, key and passphrase never appear in the result or the audit log; only the credential ID and the command are recorded.
- An unlocked vault runs the command immediately — no approval step. Only run what the user asked; prefer a narrow, read-only command when that is enough.

## Failures

| Symptom | Meaning | Next |
|---|---|---|
| exit `20` | daemon absent or vault locked | ask the user to start the daemon and `unlock`; do not retry |
| `no known_hosts` / host-key mismatch | unknown or changed host key | ask the human to verify and trust it; do not pass `--insecure-host-key` on your own |
| `requires a credential of kind ssh` | wrong kind passed | use an `ssh` credential, or `cred add ssh` |
| `credential not found` (40) | wrong label | check `cred list` |
| authentication failed | wrong stored password/key or server policy | ask the human to fix the credential; do not guess or retry repeatedly |
| connection refused / timeout | host, port, network or firewall | verify with the user; never guess credentials |
