# One-shot fill handles (`fill`, `fill apply`)

Read this when a task needs a web login or another trusted script that must receive field values without the agent ever reading them.

## The rule

Never ask the human for a password. Never try to obtain one from `cred show`, a config file or the vault. Issue a one-shot handle instead and hand it to a script the human trusts.

```bash
agent-pwd fill --cred github --field username --field password
# → {"handle":"…","fields":["username","password"],"expires_at":…}

agent-pwd fill apply --handle <handle> -- python3 login.py
```

The handle is the capability: it carries up to eight fields, expires after 60 seconds and is single-use — issue a new one for every run. Never print or log the handle itself.

## What the child receives

`fill apply` puts each field's value in `AGENT_PWD_FILL_<NAME>` (upper-cased; e.g. `AGENT_PWD_FILL_PASSWORD`) and sends one line of JSON on stdin with a key per field. With `--no-env`, no `AGENT_PWD_FILL*` variable is set and stdin is the only channel — use it when the child reads stdin itself.

Which fields exist per kind:

| Kind | Fields |
|---|---|
| `web` | `username`, `password` |
| `envvar` | any stored variable name; `value` is the alias when there is exactly one variable |
| `ssh` / `db` / `redis` / `api` | no fill fields — use `ssh exec`, `sql query`, `redis cmd`, `api call` |

An unknown field is refused; a web credential's old `totp` and `url` fields are gone and cannot be filled.

## The boundary

The receiving script can print or forward the values — agent-pwd cannot control what a trusted child does. It controls its own side: it never prints the values, redacts them from all output, audits the issue and apply, and makes the handle expire and burn after one use. The script owns the browser interaction and all output from it is redacted; see `samples/web_search.py` for the complete pattern.

A handle issued in one vault cannot be applied in another. Locking the vault revokes outstanding handles.

## Failures

| Symptom | Meaning | Next |
|---|---|---|
| exit `20` | daemon absent or vault locked | ask the user to start the daemon and `unlock`; do not retry |
| `handle` rejected or expired | one-shot used already, or past 60 s | issue a new handle; never replay |
| `unknown fill field` | field not stored for this kind | check `cred show` metadata and the table above |
| `credential not found` (40) | wrong label | check `cred list` |
| the login script fails | the script's own error | inspect its redacted output; do not ask the human for the secret |

## Read next

- [env.md](env.md) — injecting a whole credential into a trusted script
- [install.md](install.md) — when the CLI itself is missing
