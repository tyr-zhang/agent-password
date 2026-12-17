# HTTP API calls (`api call`)

Read this when the task needs a call to an HTTP API whose token is stored in agent-pwd.

## Why this action exists

With `api call`, the daemon makes the HTTP request itself. The token is injected into that one request — it never enters a child process, the tool's output, or the audit record. This is stronger than the `envvar` + `curl` route, where the token is handed to a child as an environment variable.

## Set up the credential

```bash
agent-pwd cred add api github --secret '{"host":"https://api.github.com","token":"ghp_…"}'
```

`host` is not a hostname: it is the whole **origin** every request is pinned to, including scheme and port but with **no path**. It must be `https`; plain `http` is accepted only on `localhost`, for local development. Certificates are verified against the system roots.

`auth` defaults to `bearer`, sending `Authorization: Bearer <token>`. For an `X-Api-Key`-style API:

```bash
agent-pwd cred add api service --secret '{"host":"https://api.example.com","auth":"header","header":"X-Api-Key","token":"…"}'
```

## Call it

```bash
agent-pwd api call --cred github -- '/octocat'
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}' --header 'Content-Type: application/json'
agent-pwd api call --cred github -- 'GET /users?per_page=5' --header 'Accept: application/vnd.github+json'
```

- The request is `METHOD /path`; a bare `/path` means GET. The path must begin with `/` and may not be a full URL — the origin comes only from the credential.
- `--data` is the body; `--header k:v` is repeatable. Never put a secret in `--header` — the credential owns the only header that carries one.
- Redirects are **not followed**: a 3xx with its `Location` is the answer, so the token is never re-sent somewhere else.
- The result is `status`, `body`, `truncated`, `credential_id`. Body output is redacted and capped at 1 MiB like every action's output.

## Boundaries — state these plainly, do not invent restrictions

- The lock is the boundary. There is no approval step, no allowlist of paths and no content filtering in agent-pwd, here or anywhere else. What an agent says to a model is a different layer's job.
- Any method/path under the pinned origin runs as requested, writes included, and is audited before and after it runs. Only run what the user actually asked for.
- If you need `curl` or a client the daemon does not speak, use `env run` with an `envvar` credential — but tell the user that path leaves the token in the child process.

## Failures

| Symptom | Meaning | Next |
|---|---|---|
| exit `20` | daemon absent or vault locked | ask the user to start the daemon and `unlock`; do not retry |
| `api requires an origin such as https://…` | `host` missing or malformed | fix the credential with `cred add api` |
| `api origin … must be https (http only on localhost)` | plain http off loopback | use the https origin, or `localhost` for local development |
| `api path … must name a path, not a full URL` | request included scheme/host | pass only `METHOD /path` |
| `api requires a token` | no token stored | the human must add it; never invent one |
| a TLS verification error | certificate is not trusted by system roots | report it; do not disable verification |
| `3xx` as a normal result | redirect not followed, by design | follow it yourself with a new explicit request only if the user asked |
