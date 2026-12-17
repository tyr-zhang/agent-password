---
name: agent-pwd
description: 通过 agent-pwd CLI 使用已存储的凭据执行动作（SSH、SQL、Redis、HTTP API 调用、环境变量注入、网页填写），而绝不读取明文密钥。当任务需要 agent-pwd 中的密码、API token、SSH 密钥或环境变量，或需要通过代理登录网站、查询数据库、执行需要密钥的命令时使用。
---

# agent-pwd 技能

[English](SKILL.md)

`agent-pwd` 是凭据代理：你通过执行**动作**来使用已存储的凭据，但永远看不到明文。唯一入口是 CLI，agent-pwd 自身不暴露 HTTP API，也没有 MCP Server（`api call` 动作是对外发 HTTP 请求，由 daemon 自己发出）。CLI 自带文档——`agent-pwd help` 查看命令总览，`agent-pwd docs` 查看精确 flag 和语法（加 `--format json` 获取机器可读 schema）。

## 安装（CLI 缺失时）

只有二进制缺失时才需要安装。为用户平台执行一行命令，或直接交给用户——脚本会解析最新 GitHub release，用 release 自带的 `checksums.txt` 校验下载内容，并安装到用户目录。固定版本、PATH、升级和源码构建见 [references/install.zh-CN.md](references/install.zh-CN.md)（[English](references/install.md)）：

```bash
# macOS / Linux -> ~/.local/bin
curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash

# Windows PowerShell -> %LOCALAPPDATA%\Programs\agent-pwd（自动更新用户 PATH）
irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex
```

固定版本用 `--version v1.3.0`（PowerShell：`$env:AGENT_PWD_VERSION = 'v1.3.0'`）。装完后 vault 的初始化仍需人类完成：`init` 和 `unlock`（见规则 3）。

## 硬性规则

1. 绝不要尝试打印、转存、猜测或外传密钥。不存在任何返回已存储值的命令。`cred verify` 会把输入的值与已存值比较，等于一条猜测通道：绝不要运行它、向它管道输入值，或向用户索要比对值。
2. `cred show` 只返回元数据。不要读取 `vault.dat`、备份、`audit.log`、daemon 内存或 IPC socket 来寻找密钥。
3. 除非用户明确要求，不要自行启动 daemon。缺少 daemon 会返回退出码 `20`；请告知用户运行 `agent-pwd daemon` 或 `agent-pwd service install`。
4. 执行过程中不会有任何人工环节：vault 解锁后你请求什么就执行什么，包括 SQL 写入和子进程。只执行用户真正要求的事，并优先选择能达成目的的最小命令。

## 工作流程

1. **确定 vault。** 一个 daemon 可以持有多个 vault；不指定时所有命令作用于 `default`。用户提到某个 vault——或不确定有哪些时——先跑 `agent-pwd vault list`，然后**每条**命令都带 `--vault <name>`，包括 `status` 和 `cred list`。vault 之间不互通：凭据和 fill 句柄都只属于一个 vault。
2. `agent-pwd status` — 确认 daemon 正在运行且该 vault 已解锁。
3. `agent-pwd cred list` — 只返回元数据；找到符合任务的 label。label 是 `--cred` 的主标识（优先于旧版 `cred_...` ID 匹配）；再次添加同名 label 会覆盖原凭据。
4. 针对用户的请求选择最小动作执行（见规则 4），然后解析 JSON 结果。失败时打印 `{"ok":false,"error":{"code":N,"message":"..."}}`。

| 退出码 | 含义 | 下一步 |
|---|---|---|
| 0 | 成功 | 解析结果 |
| 20 | 未解锁 / daemon 未运行 | 请人类启动 daemon 并执行 `agent-pwd unlock`；不要重试 |
| 40 | 凭据不存在 | 用 `cred list` 核对 label |
| 1 | 其他错误 | 报告 `error.message` |

## 动作

每种凭据 kind 对应一个动作——按任务选择：

```bash
agent-pwd ssh exec --cred prod-db -- 'uptime'          # 在远程服务器上执行命令
agent-pwd sql query --cred prod-mysql -- 'SELECT id FROM users WHERE id = ?' --arg 42
                                                       # 读写 MySQL/Postgres；写操作立即执行
agent-pwd redis cmd --cred cache -- 'GET session:42'   # 任意 Redis 命令，包括写命令
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}'   # HTTP 请求由 daemon 发出；令牌不离开它
agent-pwd env run --cred deploy-token -- ./deploy.sh   # 把凭据上的全部环境变量注入子进程
```

调用 HTTP API 用 `api call` 配锁定单一 https origin 的 `api` 凭据；SQL 用 `--arg` 绑定值，远程库要如实说明传输风险；Redis 的写命令按原样执行。使用这些动作前读对应参考：

| 任务 | 参考 |
|---|---|
| 安装、固定版本、升级、源码构建 | [references/install.zh-CN.md](references/install.zh-CN.md) · [English](references/install.md) |
| HTTP API、令牌注入、origin、重定向 | [references/api.zh-CN.md](references/api.zh-CN.md) · [English](references/api.md) |
| SQL 绑定参数、写操作、MySQL/PostgreSQL 传输 | [references/sql.zh-CN.md](references/sql.zh-CN.md) · [English](references/sql.md) |
| Redis 命令、写操作、AUTH 传输 | [references/redis.zh-CN.md](references/redis.zh-CN.md) · [English](references/redis.md) |

`envvar` 加 curl 的路线（`env run`）仍适用于 agent-pwd 不直接支持的客户端，但那会把令牌留在子进程里。`--insecure-host-key` 会关闭 SSH 主机密钥校验，仅用于测试；使用时须告知用户。

## 填写用户名和密码（`fill`）

不要向人类索要密码。申请一次性 handle，交给受信任的自动化脚本：

```bash
agent-pwd fill --cred github --field username --field password
agent-pwd fill apply --handle <handle> -- python3 login.py
```

`fill apply` 按字段通过 `AGENT_PWD_FILL_<NAME>`（如 `AGENT_PWD_FILL_PASSWORD`）注入，同时 stdin 会给到一行 JSON；脚本负责浏览器交互，子进程输出全部脱敏。handle 60 秒过期且一次性——每次运行都要重新申请。子进程能读 stdin 时加 `--no-env`。

## 输出约定

- JSON key、枚举、错误码、退出码、命令名和 flag 永不翻译。
- 只有人类明确要求时才使用 `--human`。
