# Redis 命令(`redis cmd`)

当任务需要用存着的 `redis` 凭据操作 Redis 时读这份。

## 建凭据

```bash
agent-pwd cred add redis my-cache
# 提示:host、port(可选)、password(可选)
```

默认端口 `6379`。密码可选：无认证的 Redis 很常见,没有密码时执行器直接跳过 `AUTH`。这里拒绝 `db` 凭据；请用 `redis` 凭据。

## 执行命令

```bash
agent-pwd redis cmd --cred my-cache -- 'GET session:42'
agent-pwd redis cmd --cred my-cache -- 'HGETALL user:42'
agent-pwd redis cmd --cred my-cache -- 'LRANGE queue:jobs' --arg 0 --arg 9
```

- `--` 之后就是命令；`--arg` 追加参数,值不必拼进命令文本。
- 命令**按原样执行,包括写操作**(`SET`、`DEL`、`FLUSHALL` 都能跑)：只读白名单已按明确决定移除,与 SQL、SSH 动作同一模型。vault 一旦解锁就按请求执行,每条命令前后都有审计。只运行用户真正要求的事。
- 结果是 `output`、`truncated`、`credential_id`、`exit_code`；输出脱敏并截断到 1 MiB。
- RESP 回复按行呈现；`(nil)` 会原样打印。

## 传输安全

Redis 的 `AUTH` 以明文发送密码——这是协议本身,不是 agent-pwd 可改的设置。在 `localhost` 上没有网络可嗅探；远程网络上请把会话当作未加密,若用户指望它保密就要说明。不要自行削弱任何设置。

## 失败怎么办

| 现象 | 含义 | 下一步 |
|---|---|---|
| 退出 `20` | 没有 daemon 或 vault 锁定 | 请用户启动 daemon 并 `unlock` |
| `requires a credential of kind redis` | 传错 kind | 用 `redis` 凭据,或 `cred add redis` |
| `credential not found`(40) | label 不对 | 查 `cred list` |
| 连接被拒/超时 | host、端口或网络问题 | 与用户核实；绝不猜凭据 |
| `AUTH` 错误 | 存的密码不对 | 请人修凭据——不要猜 |
| Redis 错误回复 | 服务端拒绝该命令 | 如实报告服务端消息；修命令,不要盲目重试 |
