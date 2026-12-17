# API 调用(`api call`)

当任务需要用 agent-pwd 中存着的令牌调用 HTTP API 时读这份。

## 为什么有这个动作

`api call` 让 daemon 自己发 HTTP 请求。令牌只注入那一个请求——不进入子进程、工具输出或审计记录。这比 `envvar` + `curl` 路线更强：后者把令牌作为环境变量交给子进程。

## 建凭据

```bash
agent-pwd cred add api github --secret '{"host":"https://api.github.com","token":"ghp_…"}'
```

`host` 不是主机名：它是每个请求锁定的**完整 origin**,含 scheme 和端口,**不能有路径**。必须是 `https`；明文 `http` 仅 `localhost` 可用(本机开发)。证书按系统根验证。

`auth` 默认 `bearer`,发 `Authorization: Bearer <token>`。`X-Api-Key` 风格：

```bash
agent-pwd cred add api service --secret '{"host":"https://api.example.com","auth":"header","header":"X-Api-Key","token":"…"}'
```

## 调用

```bash
agent-pwd api call --cred github -- '/octocat'
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}' --header 'Content-Type: application/json'
agent-pwd api call --cred github -- 'GET /users?per_page=5' --header 'Accept: application/vnd.github+json'
```

- 请求写 `METHOD /path`；只写 `/path` 就是 GET。路径必须以 `/` 开头,不能是完整 URL——origin 只来自凭据。
- `--data` 是请求体；`--header k:v` 可重复。绝不要把密钥写进 `--header`——唯一带令牌的头由凭据负责。
- **不跟随重定向**：3xx 连同 `Location` 就是答案,令牌不会被重发到别处。
- 答案是 `status`、`body`、`truncated`、`credential_id`；body 与其他动作一样脱敏并截断到 1 MiB。

## 边界——照直说,不要自己发明限制

- 锁就是边界。agent-pwd 这里和别处一样：没有审批环节、没有路径白名单、没有内容过滤。agent 该对模型说什么,那是另一层的事。
- 锁定 origin 下的任何方法/路径都按请求执行,写操作也一样,执行前后都有审计。只运行用户真正要求的事。
- 若需要 `curl` 或 daemon 不直接支持的客户端,用 `env run` 配 `envvar` 凭据——但要告诉用户那条路线会把令牌留在子进程里。

## 失败怎么办

| 现象 | 含义 | 下一步 |
|---|---|---|
| 退出 `20` | 没有 daemon 或 vault 锁定 | 请用户启动 daemon 并 `unlock`;不要重试 |
| `api requires an origin such as https://…` | `host` 缺失或格式错 | 用 `cred add api` 修凭据 |
| `api origin … must be https (http only on localhost)` | 非回环的明文 http | 用 https origin,或本机开发的 localhost |
| `api path … must name a path, not a full URL` | 请求里带了 scheme/主机 | 只传 `METHOD /path` |
| `api requires a token` | 没有存令牌 | 必须由人来加;绝不要自己编一个 |
| TLS 验证错误 | 系统根不信任该证书 | 如实报告;不要关闭验证 |
| 结果是 `3xx` | 按设计不跟随重定向 | 只有用户明确要求时,自己对新地址另发一次请求 |
