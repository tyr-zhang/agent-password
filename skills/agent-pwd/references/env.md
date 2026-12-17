# Environment injection (`env run`)

Read this when a task needs a script or CLI that gets its secrets as environment variables.

## Set up the credential

```bash
agent-pwd cred add envvar deploy-token
# prompts key/value pairs until you enter an empty key
# or, for automation:
agent-pwd cred add envvar deploy-token --secret '{"vars":{"DEPLOY_TOKEN":"…","REGISTRY_USER":"…"}}'
```

One credential can hold any number of variables. Variable names must match `[A-Za-z_][A-Za-z0-9_]*`; values are registered with the redactor, and names are injected in sorted order. A legacy `key`/`value` pair is still readable; `vars` wins when both name the same variable.

## Run a child with the variables

```bash
agent-pwd env run --cred deploy-token -- ./deploy.sh
agent-pwd env run --cred deploy-token -- python3 -c 'import os; print(len(os.environ["DEPLOY_TOKEN"]))'
```

- The result carries `output`, `exit_code`, `credential_id`, `truncated` and `vars` — the injected **names**, never their values.
- The child starts in the caller's directory, not the daemon's.
- Output is redacted against every secret in the vault (including transforms like hex/base64/URL-encoding) and capped at 1 MiB.

## The boundary, stated plainly

The token **lives in the child process's environment**. A script can print it, pass it on, or write it out — agent-pwd cannot stop a process it does not control. That is why the child must be trusted code: never let an agent write a script on the fly and then hand it secrets.

If the child merely needs to call an SSH host, a database, Redis or an HTTP API, do **not** give it the secret at all: use `agent-pwd ssh exec`, `sql query`, `redis cmd` or `api call` instead. Of these, only `env run` (and `fill apply`) put a plaintext secret into a child process.

## Failures

| Symptom | Meaning | Next |
|---|---|---|
| exit `20` | daemon absent or vault locked | ask the user to start the daemon and `unlock`; do not retry |
| `requires a credential of kind envvar` | wrong kind passed | use an `envvar` credential |
| `credential not found` (40) | wrong label | check `cred list` |
| the child fails | the script's own error is in `exit_code` and `output` | fix the script or its inputs; the secret is not the first thing to suspect |
| a value appears in output anyway | an unusual encoding evaded the redactor | report it and stop; never paste the raw output anywhere |

## Read next

- [fill.md](fill.md) — one-shot handles when only a few fields are needed
- [api.md](api.md) — when the client only needs an HTTP API call, give it no secret at all
