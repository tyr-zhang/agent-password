# SQL 查询(`sql query`)

当任务需要用存着的 `db` 凭据查改 MySQL / PostgreSQL 时读这份。

## 建凭据

```bash
agent-pwd cred add db my-db
# 提示:protocol (mysql|postgres)、host、port(可选)、server_user、password、database(可选)
```

默认端口 `3306`(MySQL)和 `5432`(PostgreSQL)。这里拒绝 `redis` 凭据,`redis cmd` 也拒绝 `db` 凭据：两种 kind 不重叠。

## 绑定参数,不要插值

```bash
agent-pwd sql query --cred my-db -- 'SELECT id, email FROM users WHERE id = ?' --arg 42
agent-pwd sql query --cred my-pg -- 'SELECT * FROM orders WHERE user_id = $1 AND status = $2' --arg 42 --arg open
```

- MySQL 用 `?`,PostgreSQL 用 `$1`、`$2`…；值用可重复的 `--arg` 传入。绝不把值拼进 SQL 文本,也绝不把密钥放进 `--arg`。
- 结果是 `output`、`truncated`、`credential_id`、`exit_code`；输出脱敏并截断到 1 MiB。
- MySQL 连接设置了 `multiStatements=false`：一次调用一条语句。

## 写操作立即执行

```bash
agent-pwd sql query --cred my-db -- 'UPDATE users SET active = ? WHERE id = ?' --arg 1 --arg 42
```

没有审批环节,也不分读写：vault 一旦解锁就按请求执行,每次调用前后都有审计。只运行用户真正要求的事；能读就优先 `SELECT`。对生产库的写就是真的写。

## 传输安全——要如实说明

尤其目标是远程数据库时,要向用户讲清现状：

- **MySQL**：DSN 目前没有 TLS 参数,连接不加密。网络路径上的被动嗅探能看到所有 SQL 和结果行；主动中间人可以在认证时用自己替换的 RSA 公钥拿到密码。在 `localhost` 上路径在本机内部,除了本就在模型之外的同用户/root 攻击者,不增加风险；在办公网或云内网中则是真实暴露面。
- **PostgreSQL**：`sslmode=require` 会加密但不验证服务端证书身份,持有任意被接受证书的主动中间人仍可行。
- 用户目前决定暂时不收紧这些默认值。目标远程时要报告风险,不要声称连接是安全的,也不要自己关闭或削弱任何安全设置。

## 失败怎么办

| 现象 | 含义 | 下一步 |
|---|---|---|
| 退出 `20` | 没有 daemon 或 vault 锁定 | 请用户启动 daemon 并 `unlock` |
| `requires a credential of kind db` | 传错 kind | 用 `db` 凭据,或 `cred add db` |
| `credential not found`(40) | label 不对 | 查 `cred list` |
| 连接被拒/超时 | host、端口或网络问题 | 与用户核实；绝不猜凭据 |
| 认证被拒 | 存的密码不对或权限不足 | 请人修凭据——不要猜 |
| PostgreSQL 证书错误 | 服务端证书问题 | 如实报告；不要改 `sslmode` |
