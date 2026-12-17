# SQL queries (`sql query`)

Read this when a task needs to query or modify MySQL / PostgreSQL with a stored `db` credential.

## Set up the credential

```bash
agent-pwd cred add db my-db
# prompts: protocol (mysql|postgres), host, port (optional), server_user, password, database (optional)
```

Default ports are `3306` (MySQL) and `5432` (PostgreSQL). A `redis` credential is refused here, and a `db` credential is refused by `redis cmd`: the kinds do not overlap.

## Bind values, never interpolate

```bash
agent-pwd sql query --cred my-db -- 'SELECT id, email FROM users WHERE id = ?' --arg 42
agent-pwd sql query --cred my-pg -- 'SELECT * FROM orders WHERE user_id = $1 AND status = $2' --arg 42 --arg open
```

- Use `?` for MySQL and `$1`, `$2`, … for PostgreSQL, with repeatable `--arg` values. Never interpolate values into the SQL text, and never put a secret in an `--arg`.
- The result carries `output`, `truncated`, `credential_id`, `exit_code`. Output is redacted and capped at 1 MiB.
- MySQL is connected with `multiStatements=false`: one statement per call.

## Writes run immediately

```bash
agent-pwd sql query --cred my-db -- 'UPDATE users SET active = ? WHERE id = ?' --arg 1 --arg 42
```

There is no approval step and no read/write classification: an unlocked vault runs whatever the request says, and every call is audited before and after it runs. Only run what the user actually asked for; prefer `SELECT` when a read is enough. A write on a production database is exactly that.

## Transport security — know what you are using

Be accurate with the user about this, especially on remote databases:

- **MySQL**: the DSN currently has no TLS parameter, so the connection is not encrypted. A passive sniffer on the network path can read all SQL and result rows; an active man-in-the-middle can obtain the password at authentication time by substituting the server's RSA key. On `localhost` the path is inside the machine, so this adds no risk beyond the already-out-of-scope same-user/root attacker. On an office or cloud network it is a real exposure.
- **PostgreSQL**: `sslmode=require` encrypts the connection but does **not** verify the server's certificate identity, so an active MITM with any accepted certificate is still possible.
- The user has decided not to tighten these defaults for now. Report the risk when the target is remote; do not claim the connection is secure, and do not disable or weaken any security setting yourself.

## Failures

| Symptom | Meaning | Next |
|---|---|---|
| exit `20` | daemon absent or vault locked | ask the user to start the daemon and `unlock` |
| `requires a credential of kind db` | wrong kind passed | use a `db` credential, or `cred add db` |
| `credential not found` (40) | wrong label | check `cred list` |
| connection refused / timeout | host, port or network | verify with the user; never guess credentials |
| access denied | wrong stored password or permissions | ask the human to fix the credential — do not try to guess it |
| TLS/certificate error on PostgreSQL | server certificate problem | report it; do not change `sslmode` |
