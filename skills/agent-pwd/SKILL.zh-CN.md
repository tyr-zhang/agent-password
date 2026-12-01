---
name: agent-pwd
description: 通过 agent-pwd CLI 使用已存储的凭据执行动作（SSH、SQL、Redis、环境变量注入、网页填写），而绝不读取明文密钥。当任务需要 agent-pwd 中的密码、API token、SSH 密钥或环境变量，或需要通过代理登录网站、查询数据库、执行需要密钥的命令时使用。
---

# agent-pwd 技能

[English](SKILL.md)

`agent-pwd` 是凭据代理：可以**使用**凭据，但不能**读取**凭据。唯一入口是 CLI，没有 HTTP API，也没有 MCP Server。

需要精确 schema 时，先用 `agent-pwd docs --format json` 读取机器可读契约；完整操作手册见 [`docs/manual.zh-CN.md`](../docs/manual.zh-CN.md)。

## 硬性规则

1. 绝不要尝试打印、转存、猜测或外传密钥。不存在任何返回已存储值的命令。
2. `cred show` 只返回元数据。不要读取 `vault.dat`、备份、`audit.log`、daemon 内存或 IPC socket 来寻找密钥。
3. 除非用户明确要求，不要自行启动 daemon。缺少 daemon 会返回退出码 `20`；请告知用户运行 `agent-pwd daemon` 或 `agent-pwd service install`。
4. 执行过程中不会有任何人工环节：vault 解锁后你请求什么就执行什么，包括 SQL 写入和子进程。只执行用户真正要求的事，并优先选择能达成目的的最小命令。
5. `--cred` 使用凭据 **label**（主标识，优先于 ID 匹配），也兼容旧版 `cred_...` ID。再次添加同名 label 会覆盖原凭据。
6. 一个 daemon 可以持有多个 vault。不指定时所有命令作用于 `default`；用户提到别的 vault 时，每条命令都要带 `--vault <name>`，不确定有哪些就先跑 `agent-pwd vault list`。vault 之间不互通：凭据和 fill 句柄都只属于一个 vault。

## 标准流程

```bash
agent-pwd status                  # daemon 是否运行并已解锁？
agent-pwd cred list               # 只看元数据，找到 label
agent-pwd <动作> --cred <label/id> ...
```

动作命令默认输出 JSON。成功时直接打印结果对象；失败时打印 `{"ok":false,"error":{"code":N,"message":"..."}}`。

| 退出码 | 含义 | 处理方式 |
|---|---|---|
| 0 | 成功 | 解析结果 |
| 20 | 未解锁 / daemon 未运行 | 请人类启动 daemon 并执行 `agent-pwd unlock` |
| 40 | 凭据不存在 | 用 `cred list` 核对 label |
| 1 | 其他错误 | 报告 `error.message` |

## 动作命令

```bash
# SSH：执行远程命令
agent-pwd ssh exec --cred prod-db -- 'uptime'

# SQL：读和写都会立即执行
agent-pwd sql query --cred prod-mysql -- 'SELECT id, email FROM users LIMIT 10'
agent-pwd sql query --cred prod-mysql -- 'SELECT * FROM users WHERE id = ?' --arg 42

# Redis：独立的动作和独立的凭据 kind，只读命令白名单
agent-pwd redis cmd --cred cache -- 'GET session:42'

# 把凭据上的所有环境变量注入子进程
agent-pwd env run --cred deploy-token -- ./deploy.sh

# 没有 HTTP 动作：把 API token 存进 envvar 凭据，用 env run 交给 curl
# （或任何客户端），也可以为可信脚本申请 fill 句柄。
agent-pwd env run --cred openai-token -- ./call-api.sh
```

`--insecure-host-key` 会关闭 SSH 主机密钥校验，仅用于测试；使用时须告知用户。

## 用 `fill` 登录网站

不要索要密码。申请一次性 handle，再交给受信任的自动化脚本：

```bash
agent-pwd fill --cred github --field password
# -> {"handle":"...","field":"password","fields":["password"],"expires_at":"...","note":"..."}

agent-pwd fill apply --handle <handle> -- python3 login.py alice@example.com

# 密码和当前 TOTP 一起给同一个子进程
agent-pwd fill --cred github --field password --field totp
agent-pwd fill apply --handle <handle> -- python3 login.py alice@example.com
```

`fill apply` 通过 `AGENT_PWD_FILL` 和 stdin 将值注入子进程；脚本负责浏览器交互，`agent-pwd` 只提供密钥并对子进程输出脱敏。handle 60 秒过期且一次性，每次运行都要重新申请。

重复 `--field` 可以让一个 handle 携带多个值：子进程按字段读取 `AGENT_PWD_FILL_<NAME>`（如 `AGENT_PWD_FILL_PASSWORD`、`AGENT_PWD_FILL_TOTP`），同时 stdin 会给到一行 JSON。如果子进程能读 stdin，给 `fill apply` 加 `--no-env`，这样不会设置任何环境变量。

## 语言与输出

- `agent-pwd --lang en|zh-CN docs` 选择文档语言；`AGENT_PWD_LANG` 为兜底。
- JSON key、枚举、错误码、退出码、命令名和 flag 永不翻译。
- 只有人类明确要求时才使用 `--human`。

## 相关文档

- AI 契约：[`docs/contract.zh-CN.md`](../docs/contract.zh-CN.md)
- 操作手册：[`docs/manual.zh-CN.md`](../docs/manual.zh-CN.md)
- 多语言指南：[`docs/i18n.zh-CN.md`](../docs/i18n.zh-CN.md)
- 安全政策：[`SECURITY.zh-CN.md`](../SECURITY.zh-CN.md)
