# Redis commands (`redis cmd`)

Read this when a task needs to talk to Redis with a stored `redis` credential.

## Set up the credential

```bash
agent-pwd cred add redis my-cache
# prompts: host, port (optional), password (optional)
```

The default port is `6379`. The password is optional: an unauthenticated Redis is common, and the executor simply skips `AUTH` when there is none. A `db` credential is refused here; use a `redis` credential.

## Run commands

```bash
agent-pwd redis cmd --cred my-cache -- 'GET session:42'
agent-pwd redis cmd --cred my-cache -- 'HGETALL user:42'
agent-pwd redis cmd --cred my-cache -- 'LRANGE queue:jobs' --arg 0 --arg 9
```

- Everything after `--` is the command; `--arg` appends arguments, so values need not be concatenated into the command text.
- The command runs **as typed, writes included** (`SET`, `DEL`, `FLUSHALL` all work): the read-only allowlist is gone by explicit decision, matching the SQL and SSH actions. An unlocked vault runs what was asked, and every command is audited before and after it runs. Only run what the user actually asked for.
- The result carries `output`, `truncated`, `credential_id`, `exit_code`. Output is redacted and capped at 1 MiB.
- RESP replies are rendered line by line; a `(nil)` reply is printed as such.

## Transport security

Redis `AUTH` sends the password in cleartext over the connection — that is the protocol, not a setting agent-pwd can change. On `localhost` there is no network to sniff; on a remote network, treat the session as unencrypted and tell the user if they are relying on it for secrecy. Do not weaken any setting yourself.

## Failures

| Symptom | Meaning | Next |
|---|---|---|
| exit `20` | daemon absent or vault locked | ask the user to start the daemon and `unlock` |
| `requires a credential of kind redis` | wrong kind passed | use a `redis` credential, or `cred add redis` |
| `credential not found` (40) | wrong label | check `cred list` |
| connection refused / timeout | host, port or network | verify with the user; never guess credentials |
| `AUTH` error | wrong stored password | ask the human to fix the credential — do not guess it |
| Redis error reply | the server rejected the command | report the server's message; fix the command, do not retry blindly |
