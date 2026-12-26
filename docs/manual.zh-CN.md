# agent-pwd 操作手册

[English](manual.md)

本手册是 `agent-pwd` 的完整操作文档。`agent-pwd` 是个人自用的 AI 凭据代理：凭据加密存放于单个本地文件，AI 只能请求**动作**，拿不到明文。CLI 是唯一入口——没有 HTTP API、没有 MCP Server、也没有 GUI。下文所有命令、标志、JSON key、枚举和退出码均为原样机器 token。

## 1. 概览与核心概念

`agent-pwd` 把短生命周期的 CLI 客户端与常驻 daemon 分开：只有 daemon 会持有解密后的密钥。

| 组件 | 说明 | 位置 |
|---|---|---|
| CLI 客户端 | 每一次 `agent-pwd ...` 调用；解析标志、与 daemon 通信、输出脱敏 JSON | 二进制 `bin/agent-pwd`（或其安装副本） |
| daemon | 常驻进程：持有会话密钥、运行动作、写审计记录 | 通过 `agent-pwd daemon` 显式启动，或安装为当前用户服务 |
| Vault | `vault.dat`，单个 AES-256-GCM 加密体，头部含 Argon2id 包裹的 DEK | 平台数据目录，权限 `0600` |
| Session | 内存中的 DEK/KEK 及空闲/硬超时；仅在 `agent-pwd unlock` 后解锁 | 仅存在于 daemon 内存，永不落盘 |
| Audit | 追加写入、带 SHA-256 哈希链的 `audit.log` | 同一数据目录，权限 `0600` |
| Label | 凭据的**主键**，在 vault 内唯一；`--cred` 接受 label 或旧版 ID | 保存在 vault 元数据中 |

典型流程：

```bash
agent-pwd init                       # 一次性创建 vault 与主密码
agent-pwd service install            # 可选：配置 daemon 自启动
agent-pwd daemon --foreground        # 或在终端中手动启动
agent-pwd unlock                     # 解锁运行中 daemon 的会话
agent-pwd status                     # 确认 daemon、会话与 KDF 状态
agent-pwd cred add web github        # 按 label 存放凭据
agent-pwd ssh exec --cred prod-db -- 'uptime'
agent-pwd audit verify               # 校验哈希链
```

核心概念：

- **只有 CLI。** Agent 不能直接打开 socket，只能执行命令。动作命令默认输出 JSON（用 `--human` 切换为紧凑文本）；daemon IPC 信封不会暴露给调用方。
- **Label 是主键。** `cred add <kind> <label>` 遇到已存在的 label 会原地覆盖该凭据：ID 与 `created_at` 保留，`updated_at` 及所有 secret 字段被替换，旧 vault 中重复的 label 会被清理。`--cred`、`cred show` 与 `cred rm` 都接受 label 或 ID。
- **动作而非值。** 不存在 `cred show --secret`，没有 HTTP API，也没有任何命令返回已存储的值。daemon 会把密钥注入 SSH 连接、SQL 客户端、Redis 连接、它自己发出的 HTTP 请求、子进程和一次性 fill handle。
- **解锁即放行。** 没有策略引擎，也没有确认环节：vault 一旦解锁，凭据类型支持的动作都会直接执行，每个执行器都按请求运行——SQL 写入、Redis 写入、任意 SSH 命令、任意子进程。`cred show` 仍然永远不返回密钥。不用的时候请锁上。
- **全程审计。** `started` 与 `completed` 结果都会追加到哈希链日志，`audit verify` 可检测篡改、缺口和顺序变化。

数据目录：

| 平台 | 目录 |
|---|---|
| macOS | `~/Library/Application Support/agent-pwd/` |
| Windows | `%APPDATA%\agent-pwd\` |
| Linux | `$XDG_DATA_HOME/agent-pwd/`（默认 `~/.local/share/agent-pwd/`） |

`AGENT_PWD_HOME` 可覆盖该目录。文件权限为 `0600`、目录为 `0700`（Windows 使用当前用户 ACL）。每个 vault 占一个子目录：

```
<data-dir>/
  vaults/
    default/{vault.dat, vault.dat.bak.1 … .bak.5, audit.log, known_hosts}
    work/{vault.dat, …}
  daemon.log            # 安装服务后出现
```

旧版单 vault 的数据目录会在新 daemon 第一次启动时自动迁移到 `vaults/default/`，该次运行的 `status` 和 `doctor` 会返回 `migrated_layout: true`。迁移之后，旧版本二进制将找不到 vault。

## 1.1 多 vault

一个 daemon 可服务任意多个 vault，每个 vault 有各自的主密码、会话、审计链和 `known_hosts`。每条命令都只作用于一个 vault：

```bash
agent-pwd --vault work init          # 也可用 AGENT_PWD_VAULT=work
agent-pwd --vault work unlock
agent-pwd --vault work cred add ssh bastion
agent-pwd vault list                 # 名称、是否已初始化、是否已解锁、expires_at
agent-pwd lock                       # 只锁当前寻址的 vault
agent-pwd lock --all                 # 锁定所有已解锁的 vault
```

不传 `--vault`（且未设 `AGENT_PWD_VAULT`）时寻址名为 `default` 的 vault，也就是单 vault 用法一直在用的那个。vault 名必须匹配 `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`，不合法的名字在拼接任何路径之前就会被拒绝。

vault 之间不共享任何东西：解锁其中一个不会影响其他；一个 vault 里的凭据 label 在另一个里不可见；在一个 vault 签发的 `fill` 句柄不能在另一个里消费；每个 vault 的脱敏器只知道自己的密钥。主机密钥同样按 vault 划分，所以同一台服务器需要在每个 vault 里各信任一次。

## 2. 安装、升级与服务管理

要求：Go 1.25+ 与 `make`。Makefile 导出 `CGO_ENABLED=0`；`make cross` 会构建 darwin/arm64、darwin/amd64、linux/amd64 与 windows/amd64 二进制。

```bash
git clone https://github.com/tyr-zhang/agent-password.git
cd agent-password
make build                           # 生成 bin/agent-pwd
cp bin/agent-pwd ~/.local/bin/agent-pwd
agent-pwd version                    # {"version": ..., "commit": ..., "date": ...}
```

在 Windows 上把 `bin/agent-pwd.exe` 复制到 `PATH` 中的目录。Linux 上若希望不带完整路径调用 `agent-pwd`，`~/.local/bin` 必须在 `PATH` 中。

daemon 启动方式：

```bash
agent-pwd daemon --foreground        # 保持前台运行；Ctrl-C 停止
agent-pwd daemon                     # 脱离终端在后台运行
agent-pwd daemon &                   # 从 shell 后台运行的等价写法
```

动作命令**绝不会**隐式启动 daemon。如果没有 daemon 在监听，命令以退出码 `20` 退出，并提示启动方法。若需无人值守可用，请安装服务：

```bash
agent-pwd service install            # LaunchAgent / systemd user unit / 计划任务
agent-pwd service status             # 报告自启动状态
agent-pwd service uninstall          # 删除当前用户的自启动项
```

服务会以执行 `service install` 时二进制的绝对路径运行 `agent-pwd daemon --foreground`。它在 macOS 上安装 LaunchAgent `com.tyrzhang.agent-pwd`，在 Linux 上安装 systemd user unit `agent-pwd`，在 Windows 上创建计划任务 `agent-pwd`。若之后移动或替换了二进制文件，请重新安装服务以保持路径正确。

升级步骤：

```bash
agent-pwd upgrade --check            # 只报告最新发布版，不安装
agent-pwd upgrade                    # 安装并重启 daemon
agent-pwd upgrade --version v1.5.0   # 安装指定的发布版
```

`upgrade` 从本项目的 GitHub releases 下载，并在改动磁盘上任何东西之前用发布版的 `checksums.txt` 校验压缩包。新二进制会先试运行一次，确认它报告的版本就是要安装的版本。上一版二进制保留在同目录的 `agent-pwd.prev`，可手工放回。正在运行的 daemon 会被请求停止（这会锁定所有 vault），然后在新二进制上重启；之后请执行 `agent-pwd unlock`。开发构建（version 为 `dev`）不用 `--version` 指定时不会被替换；显式指定更旧的发布版时会给出警告：两者都可能读不了当前的 vault。请以安装 `agent-pwd` 的那个用户运行，不要用 root。在 GitHub 限流的网络上，用 `--version <tag>` 指定发布版，稍后再试。

从源码升级：

```bash
git -C agent-password pull
cd agent-password && make build
cp bin/agent-pwd ~/.local/bin/agent-pwd
agent-pwd version
agent-pwd doctor
```

vault 格式带版本号；用新二进制覆盖旧文件不会修改 `vault.dat`。升级后重启 daemon 以加载新代码。daemon 重启会锁定会话（密钥只在内存中），因此需要重新执行 `agent-pwd unlock`。

常用构建检查：

```bash
make test                            # 单元测试、真实 daemon 集成测试、安全回归测试
make race
make vet
make cross
make docs-check                      # 校验两份生成的契约是否同步
```

## 3. 首次运行与会话

首次初始化 vault（推荐交互式输入，主密码不会进入 shell 历史）：

```bash
agent-pwd init
# 提示：master password，然后 confirm master password
```

`init` 接受 `--password` / `--new-password` 用于自动化，两者都表示主密码。它会创建数据目录并写入加密的 `vault.dat`。主密码永不存储：丢失主密码即丢失整个 vault。

启动 daemon、解锁、检查状态：

```bash
agent-pwd daemon --foreground        # 在某个终端中，或使用 service install
agent-pwd unlock                     # 提示输入主密码
agent-pwd status
agent-pwd lock
```

- `unlock` 接受 `--password`（推荐使用交互式提示），返回已加载的凭据数量。
- `unlock --duration <Go duration>`（如 `unlock --duration 30m`）让本次解锁仅在指定时长内有效：这是从解锁时刻起算的绝对截止时间，期间不再按 8h 空闲超时锁定。到期后在下一条命令时惰性检测并锁定会话（清零密钥、使 fill 句柄失效）。时长不得超过 daemon 的硬上限，超出会以 `BAD_ARGS`（退出码 1）失败，且不计入密码失败次数。不带 `--duration` 时仍使用默认空闲/硬超时。
- `status` 报告 `unlocked`、`version`、`data_dir`、`vault`（名称）、`vault_path`、`failures`、`session_id`、以 `*_seconds` 表示的实际生效超时、`pending`、`service`、`audit_ok` 与 `expires_at`，绝不打印密钥。
- `lock` 清零会话密钥、重置脱敏器，并使 fill handle 失效。之后用 `agent-pwd unlock` 重新解锁。

会话默认值，均可在 **daemon 启动时**用 Go duration 字符串（如 `12h`、`30m`）覆盖：

| 设置 | 默认值 | 环境变量 |
|---|---|---|
| 空闲超时 | 8h | `AGENT_PWD_IDLE_TIMEOUT` |
| 自解锁起的硬上限 | 8760h（一年） | `AGENT_PWD_HARD_TIMEOUT` |
| fill handle TTL | 60s | `AGENT_PWD_FILL_TTL` |

```bash
AGENT_PWD_IDLE_TIMEOUT=2h AGENT_PWD_HARD_TIMEOUT=12h \
AGENT_PWD_CONFIRM_TTL=10m AGENT_PWD_FILL_TTL=30s \
  agent-pwd daemon --foreground
agent-pwd status                     # 以秒显示实际生效值
```

若 `AGENT_PWD_HARD_TIMEOUT` 小于 `AGENT_PWD_IDLE_TIMEOUT`，daemon 会将其提升到空闲超时值。Go duration 没有 `y` 单位，一年应写成 `8760h`。无效或非正的 duration 会被忽略。修改这些变量需要重启 daemon；`AGENT_PWD_LANG` 与之独立，可在每次 CLI 调用时设置。

密码错误退避：

- `unlock` 失败（`rotate-password` 时旧密码错误同理）会累加失败次数，并在 1s、2s、4s、8s、16s、32s 内禁止再次尝试，最长 60s。
- CLI 使用 `--human` 时会在 stderr 打印 `retry after Ns`；JSON 错误包含 `code` 与 `message`。`status` 显示当前的 `failures` 计数。
- 连续 5 次失败后 daemon 自行停止。请有意重启后再试；不要自动化猜测密码。
- `cred verify` 的不匹配计入一个独立的计数器，等待时长相同。它绝不会锁定 vault；之后匹配成功也不会清零，只有 `unlock` 成功才会。第 5 次不匹配会让 daemon 停止。

## 4. 凭据管理

`agent-pwd cred add <web|ssh|db|redis|envvar|api> <label>` 默认交互式录入：字段从终端/stdin 读取，隐藏字段不回显，从而不会进入 shell 历史。

```bash
agent-pwd cred add web github
agent-pwd cred add ssh bastion
agent-pwd cred add db prod-mysql
agent-pwd cred add redis cache
agent-pwd cred add envvar deploy-token
agent-pwd cred add api github
```

各类凭据的交互字段顺序：

| Kind | 提示字段 | 隐藏字段 |
|---|---|---|
| `web` | `username`、`password` | `password` |
| `ssh` | `host`、`port (optional)`、`server_user`、`password (or leave empty for key)`、`private_key (optional)`、`key_path (optional)`、`passphrase (optional)` | `password`、`private_key`、`passphrase` |
| `db` | `protocol (mysql/postgres)`、`host`、`port (optional)`、`server_user`、`password`、`database (optional)` | `password` |
| `redis` | `host`、`port (optional)`、`password (optional)` | `password` |
| `envvar` | `key (empty to finish)` + `value`，循环提示直到输入空 key | `value` |
| `api` | `origin`、`token`、`auth（可选）`、`header 名（可选）` | `token` |

自动化场景使用 `--secret` 加 JSON 对象。JSON 层面所有字段均可省略，但 daemon 会校验每种凭据的必填项：

| JSON 字段 | 类型 | Kind | 必填 | 含义 |
|---|---|---|---|---|
| `username` | string | `web` | 是 | 登录用户名 |
| `password` | string | `web`、`ssh`、`db`、`redis` | `web`/`db` 必填 | `ssh` 只需 password/private key/key path 之一；`redis` 可不填 |
| `protocol` | string | `db` | 是 | `mysql` 或 `postgres`/`postgresql` |
| `host` | string | `ssh`、`db`、`redis` | 是 | 主机名或 IP |
| `port` | number | `ssh`、`db`、`redis` | 否 | TCP 端口；默认 22 (ssh)、3306 (mysql)、5432 (postgres)、6379 (redis) |
| `server_user` | string | `ssh`、`db` | 是 | SSH 或数据库用户名 |
| `private_key` | string | `ssh` | 否 | PEM 私钥内容 |
| `key_path` | string | `ssh` | 否 | 私钥文件路径，由 daemon 读取 |
| `passphrase` | string | `ssh` | 否 | 加密私钥的口令 |
| `database` | string | `db` | 否 | 数据库名 |
| `key` | string | `envvar` | 兼容 | 单个环境变量名（每个凭据一组） |
| `value` | string | `envvar` | 兼容 | `key` 对应的值 |
| `vars` | object | `envvar` | 是 | 环境变量名到值的映射，例如 `{"DEPLOY_TOKEN":"…","REGISTRY_USER":"…"}`；变量名冲突时 `vars` 优先于 `key`/`value`。`vars` 与 `key`/`value` 至少提供一种 |
| `host` | string | `api` | 是 | 请求锁定的完整 origin，如 `https://api.example.com`（仅 localhost 上允许裸 `http://`） |
| `token` | string | `api` | 是 | API 令牌；只有 daemon 自己的请求能碰到它 |
| `auth` | string | `api` | 否 | `bearer`（默认，`Authorization: Bearer` 头）或 `header` |
| `header` | string | `api` | auth=header 时 | 令牌所走的头名称，如 `X-Api-Key` |

`cred add` 其他标志：`--tags a,b,c`（逗号分隔）和 `--port N`。`--port` 仅为兼容别名：无论端口来自 `--secret` 还是交互提示，它都会覆盖 `secret.port`。自动化时请始终把规范的 `port` 字段放进 `--secret`。

每类凭据的具体示例：

```bash
# web：交互式（密码隐藏输入）
agent-pwd cred add web github --tags work

# web：自动化
agent-pwd cred add web github \
  --secret '{"username":"alice@example.com","password":"<密码>"}'

# db：交互式（端口与其他字段一样交互输入）
agent-pwd cred add db prod-mysql

# db：自动化——把 port 放进 secret JSON
agent-pwd cred add db prod-mysql \
  --secret '{"protocol":"mysql","host":"127.0.0.1","port":3306,"server_user":"app","password":"<密码>","database":"appdb"}'

# ssh：密码认证
agent-pwd cred add ssh bastion \
  --secret '{"host":"bastion.example.com","port":22,"server_user":"ops","password":"<密码>"}'

# ssh：密钥认证
agent-pwd cred add ssh bastion \
  --secret '{"host":"bastion.example.com","port":22,"server_user":"ops","key_path":"/Users/me/.ssh/id_ed25519","passphrase":"<口令>"}'

# redis：password 可选
agent-pwd cred add redis cache \
  --secret '{"host":"127.0.0.1","port":6379,"password":"<密码>"}'

# envvar：交互式——循环提示 key/value，输入空 key 结束
agent-pwd cred add envvar deploy-token

# envvar：自动化——一个凭据可包含任意数量的变量
agent-pwd cred add envvar deploy-token \
  --secret '{"vars":{"DEPLOY_TOKEN":"<值>","REGISTRY_USER":"<值>"}}'

# envvar：旧的单组写法依然可用
agent-pwd cred add envvar deploy-token \
  --secret '{"key":"DEPLOY_TOKEN","value":"<值>"}'
```

按 label 覆盖语义：

- label 是主键。先执行 `cred add web github`，再执行一次同名命令，会原地替换第一条记录。
- `id` 与 `created_at` 保留；`kind`、`tags`、`updated_at` 及 secret 字段被替换。
- 如果旧 vault 中存在重复 label，再次添加该 label 会只保留一条并删除重复项，从而使审计 ID 保持稳定。
- 任何引用凭据的地方都可用 `--cred github`（label）或 `cred_...` ID。人和 agent 都应使用 label。
- 解析顺序是确定的：先匹配所有 label，再匹配 ID。如果某个凭据的 label 恰好等于另一个凭据的 ID，label 优先。

查看、改名与删除：

```bash
agent-pwd cred list                  # 仅元数据：id、kind、label、tags、时间戳
agent-pwd cred show github           # 按 label；只有元数据，不存在输出 secret 的路径
agent-pwd cred show cred_ab12cd34ef567890
agent-pwd cred rename github gh      # 把凭据移到新的 label
agent-pwd cred rm github             # 按 label
agent-pwd cred rm cred_ab12cd34ef567890
```

`cred rename <label/id> <new-label>` 只改 label：ID、secret、tags 和 `created_at` 都保持不变，审计日志指向的还是同一个凭据，按 ID 的引用也继续有效。别的凭据已经应答的 label 会被拒绝——改名不替换任何东西；想替换请用 `cred add` 重新添加。label 按 vault 隔离，两个 vault 可以持有相同的 label。

自己核对已存的登录信息：

```bash
agent-pwd cred verify github                              # 输入用户名和密码
agent-pwd cred verify github --field password             # 只比一个字段
agent-pwd cred verify deploy-token --field DEPLOY_TOKEN   # envvar：指定变量名
agent-pwd cred verify bastion --field host,port,passphrase # 一次比较多个字段
```

`cred verify` 把你在终端输入的值与已存的值比较，结果为 `{"match": true}`（退出码 0），或 `{"match": false}` 加上 `retry_after`（退出码 1），不会说明是哪个值不同。除此之外不报告任何信息：这些值不会出现在任何输出中，也不会写进 `audit.log`。不加 `--field` 时比较整条登录信息：`web` 凭据是 `username` 和 `password`，`ssh`、`db` 凭据是 `server_user` 和 `password`；`redis` 凭据只有 `password`，`envvar` 凭据是它唯一的那个变量。加 `--field` 时改为比较任意已存储的字段——单个或用逗号分隔、重复给出的列表，按该类型规定的顺序比较：`ssh` 可比 host、port、server_user、password、key_path、passphrase；`db` 可比 protocol、host、port、server_user、password、database；`redis` 可比 host、port、password；`envvar` 可比任意变量名。私钥无法键入而被拒绝；没有存值的字段同样被拒绝。命令会先问 daemon 需要输入什么，所以遇到未知 label、已锁定的 vault 或上次不匹配留下的等待时，不会让你先输入。值必须手动输入：它们没有对应的 flag，不在终端下运行会直接拒绝，因此不能通过管道、脚本或 agent 驱动。非机密值——用户名、host、port、protocol、database 和 key path——输入时回显，其余密钥值都不回显。每次不匹配都会让下一次等待更久，第 5 次会让 daemon 停止（见第 3 节）。匹配只说明 vault 里存的就是你输入的值，并不说明服务端仍然接受它；要确认这一点，请使用真实动作，例如 `agent-pwd ssh exec --cred bastion -- true`。

备份与恢复：

- 每次写 vault 都会轮转最多五个加密备份：`vault.dat.bak.1`（最新）、`.bak.2` … `.bak.5`。写入新快照前，会把原有 `.bak.N` 改名为 `.bak.N+1`。
- 备份使用同一套 vault 密钥加密；妥善保管主密码同样能保护备份。
- 恢复是明确的人工操作。请先核对候选备份，再执行命令；恢复会覆盖 `vault.dat` 并锁定会话，之后需要重新解锁。

```bash
agent-pwd doctor                     # 列出备份数量与最新备份时间
agent-pwd cred restore --from /path/to/data-dir/vault.dat.bak.2
agent-pwd unlock
```

## 5. 动作

所有动作命令都接受 `--cred <label/id>`，默认输出 JSON，返回脱敏结果。请用 `--` 分隔 CLI 选项与远程命令或 SQL 文本。动作执行超时为 30 秒；输出上限 1 MiB（截断时 `truncated: true`），SQL 结果上限 1000 行。运行下文任何示例前，先用 `agent-pwd cred add <type> <label>` 创建示例引用的凭据（敏感字段通过交互提示输入，见第 4 节）。

### SSH 执行

`agent-pwd ssh exec --cred <label/id> -- <command...>` 需要 `ssh` 凭据、密码和/或密钥，并且默认要求数据目录中有 `known_hosts`。默认端口 22。密码、私钥与口令永远不会出现在结果中。

```bash
agent-pwd ssh exec --cred bastion -- 'uptime'
agent-pwd ssh exec --cred prod-db -- 'systemctl --user status app'
agent-pwd ssh exec --cred bastion --insecure-host-key -- 'uname -a'   # 仅用于测试
```

主机密钥：默认严格校验 `known_hosts`。若文件不存在，动作会失败并提示其路径；请先添加主机密钥到 `<data-dir>/known_hosts`。`--insecure-host-key` 会完全关闭校验，允许中间人攻击——仅限测试，使用时须告知他人。结果包含 `output`、`exit_code` 与 `truncated`。

### SQL：MySQL 与 PostgreSQL

`agent-pwd sql query --cred <label/id> -- "<SQL>" [--arg v]...` 适用于 `protocol` 为 `mysql` 或 `postgres` 的 `db` 凭据。`--arg` 将值绑定为查询参数（多个值请重复该标志），而不是拼接进 SQL 文本。Redis 有独立命令，见下一节。

```bash
# MySQL：默认被 default-sql-read 放行
agent-pwd sql query --cred prod-mysql -- 'SELECT count(*) FROM users'

# PostgreSQL：绑定参数，不做字符串拼接
agent-pwd sql query --cred analytics -- 'SELECT id, email FROM users WHERE id = $1' --arg 42

# MySQL 占位符风格，两个绑定参数
agent-pwd sql query --cred prod-mysql -- 'SELECT id FROM users WHERE team = ? AND active = ?' --arg ops --arg 1

# 写操作直接执行：不再有任何审批环节
agent-pwd sql query --cred prod-mysql -- 'UPDATE users SET active = 0 WHERE id = 42'
```

查询规则：

- 读和写都按原样执行，不再有读写分类。`DELETE`、`DROP` 在 vault 解锁后会立刻生效，所以请把一个已解锁的 `db` 凭据视为它所连用户的完整权限。
- MySQL 连接设置了 `multiStatements=false`，因此一次调用仍然只执行一条语句。
- PostgreSQL 使用 TLS（`sslmode=require`），默认端口 5432。

### Redis

`agent-pwd redis cmd --cred <label/id> -- "GET key" [--arg v]...` 需要 `redis` 凭据。`--arg` 用于追加命令参数，这样值不必拼接进命令文本。

```bash
agent-pwd redis cmd --cred cache -- 'GET session:42'
agent-pwd redis cmd --cred cache -- 'HGETALL user:42'
agent-pwd redis cmd --cred cache -- 'GET' --arg 'session:42'
agent-pwd redis cmd --cred cache -- 'LRANGE queue:jobs' --arg 0 --arg 9
```

- 命令按原样执行，包括写命令，与 SQL 和 SSH 动作一致：已解锁的 `redis` 凭据就是它所认证账号的完整权限，请据此对待。执行前后都会写入审计日志。
- 若凭据中有密码，会自动发送 `AUTH`；密码可选，因为无认证的 Redis 很常见。默认端口 6379。
- TLS Redis 请在凭据的 `--secret` JSON 中设置 `"tls":true`（或交互提示 `tls` 时输入 `y`）。使用 TLS 1.2+，按系统根证书严格校验；默认仍是明文 TCP。RESP2 和 RESP3 回复都支持。
- 结果包含 `output` 与 `truncated`；值在输出前会脱敏。
- 这个动作拒绝 `db` 凭据，`sql query` 也拒绝 `redis` 凭据：两种 kind 不再重叠。

### API 调用

`agent-pwd api call --cred <label/id> -- "POST /v1/chat" [--data body] [--header k:v]...` 需要 `api` 凭据，请求由 daemon 自己发出：令牌只注入它发出的这一个请求，从不进入任何子进程、输出或审计记录。请求写方法和路径（只写 `/v1/chat` 即为 GET），发往凭据锁定的 origin；答案是 `status` 和 `body`，与其他所有动作一样经过脱敏和截断。

```bash
agent-pwd cred add api github --secret '{"host":"https://api.github.com","token":"ghp_…"}'
agent-pwd api call --cred github -- '/octocat'
agent-pwd api call --cred github -- 'POST /gists' --data '{"description":"hi"}' --header 'Content-Type: application/json'
```

- origin 是凭据的属性，不是策略决定：每个请求只去那里、别处不去。必须是 `https` origin；明文 `http` 仅在 `localhost` 上存活（本机开发用），证书按系统根验证。
- `auth` 默认为 `bearer`（`Authorization: Bearer <token>` 头）；`header` 则把令牌放进 `header` 字段指定的头，适配 `X-Api-Key` 风格。
- 不跟随重定向——3xx 连同 `Location` 就是答案，令牌不会被重发到任何地方。
- 这里没有审批环节、没有路径白名单、也没有内容过滤——与 agent-pwd 的所有其他部分一样：锁就是边界，执行必有审计。agent 该对模型说什么，那是另一层的事。
- `envvar` 凭据仍可走 `curl` 路线（`env run`），但那会把令牌留在子进程里；`api` 动作不会。

### 环境变量注入

`agent-pwd env run --cred <label/id> -- <command...>` 在子进程中注入该凭据存储的所有环境变量，返回脱敏后的合并输出、`exit_code` 以及 `vars`（已注入的变量名，绝不包含值）。变量名必须匹配 `[A-Za-z_][A-Za-z0-9_]*`，按名称排序注入；同一个变量名同时出现在 `vars` 和旧的 `key`/`value` 中时，取 `vars` 的值。

```bash
agent-pwd env run --cred deploy-token -- ./deploy.sh
agent-pwd env run --cred deploy-token -- python3 -c 'import os; print("token set:", bool(os.getenv("DEPLOY_TOKEN")))'
```

没有任何命令可以打印已存储的值。如果子进程回显某个值，daemon 的脱敏器会把它替换为 `[REDACTED]`；变量名不会被脱敏，因为变量名本身不是密钥材料。子进程本身已经信任这些值：它主动外传数据不在代理的保证范围内。

子进程（`env run` 与 `fill apply`）在你执行命令时所在的目录中启动，因此 `./deploy.sh` 这类相对路径可以正常工作——尽管 daemon 自身的工作目录是 `/`。

### 用 `fill` 填写网页登录信息

`fill` 绝不返回密钥本身，而是签发一个不透明、一次性、会过期的 handle；`fill apply` 消费该 handle，并通过 `stdin` 和 `AGENT_PWD_FILL` 把值注入受信任的子进程。

```bash
agent-pwd fill --cred github --field password
# -> {"handle":"<handle>","field":"password","fields":["password"],"expires_at":"...","note":"..."}

agent-pwd fill apply --handle <handle> -- ./browser-login.sh alice@example.com

# 用户名和密码一起给同一个子进程
agent-pwd fill --cred github --field username --field password
# -> {"handle":"<handle>","fields":["username","password"],...}
agent-pwd fill apply --handle <handle> -- python3 ./login.py
```

重复 `--field` 可以把同一个凭据的多个值放进一个 handle（最多 8 个）。这些值共享一个 TTL、一次消费；`fill apply` 的结果会用 `fields` 报告注入了哪些字段名。子进程的接收方式：

| handle 携带 | 环境变量 | stdin |
|---|---|---|
| 一个字段 | `AGENT_PWD_FILL` 和 `AGENT_PWD_FILL_<NAME>` | 裸值加一个换行 |
| 多个字段 | 每个字段一个 `AGENT_PWD_FILL_<NAME>` | 一行 JSON，例如 `{"username":"…","password":"…"}` |
| 任意数量，加 `--no-env` | 不设置 | 同上 |

`<NAME>` 是字段名转大写、并把所有非字母数字字符替换为 `_`：`password` → `AGENT_PWD_FILL_PASSWORD`，`envvar` 的变量 `DEPLOY_TOKEN` → `AGENT_PWD_FILL_DEPLOY_TOKEN`。两个字段若映射到同一个变量名，会在签发 handle 时被拒绝。由于单字段时也会设置 `AGENT_PWD_FILL_<NAME>`，子进程脚本可以只写一套逻辑，兼容两种形态。

`fill apply --no-env` 只通过 `stdin` 注入。只要子进程能读管道就优先用它：环境变量会被所有后代进程继承，也可能被某些框架和崩溃处理器整体打印出来，而从管道里读一次的值根本不出现在进程环境中。

字段映射：

| 凭据 Kind | 支持的 `--field` 值 |
|---|---|
| `web` | `username`、`password` |
| `ssh`、`db`、`redis` | `password` |
| `envvar` | 已存储的变量名（`--field DEPLOY_TOKEN`）；当凭据只有一个变量时也可用 `value` |

handle 默认 60 秒过期（daemon 启动时通过 `AGENT_PWD_FILL_TTL` 配置），与申请它的会话和客户端绑定，且即使子进程随后失败也会被消费掉。`fill apply` 要求在 `--` 后提供命令。浏览器导航与 DOM 交互由子自动化脚本负责，不属于 `agent-pwd`。

### 为什么没有命令会打印明文

- `cred list` 与 `cred show` 返回完全没有 `Secret` 字段的 `PublicCredential` 对象；JSON 输出只包含已声明字段。
- daemon 把所有已存储密钥注册到脱敏器，将明文、URL 转义、hex、base64 与带引号形式在 SSH 输出、SQL 单元格、HTTP header/body 和子进程输出中替换为 `[REDACTED]`；`Bearer ...`、`password=...` 等模式同样会被脱敏。
- fill 值与一次性 token 只存在于 daemon 内存中；跨 CLI 边界的只有不透明 handle 和结果引用。
- 大小上限与行数限制可减少超大响应带来的意外泄漏。这些是纵深防御，不能替代审查子进程的行为。

## 6. 审计与运维

### 审计日志

```bash
agent-pwd audit tail --n 50         # 最新记录，默认 50 条，不含敏感内容
agent-pwd audit verify              # 校验完整哈希链
```

`audit.log` 每行都是 JSON，字段包括 `seq`、`ts`、`credential_id`、`action`、`outcome`、`result_code`、`detail_hash`、`client`、`prev_hash` 与 `hash`。`decision`、`confirm_source` 与 `policy_rule` 仍会输出但恒为空：哈希链覆盖的是解析后的记录，删掉这些字段会让策略引擎移除之前写入的记录全部校验失败。哈希是前一条哈希与规范化记录的 SHA-256。`audit verify` 可检测格式错误的行、序号缺口、`prev_hash` 不一致、哈希不匹配及时间戳倒退；正常时返回 `ok`、`records`、`first_seq`、`last_seq`，异常时给出 `problem`。daemon 在某个 vault 首次被使用时校验它的链，若已损坏则拒绝 `unlock` 并返回 `CORRUPT`。写入采用追加、加锁与 fsync；审计写入失败会阻止动作执行，若发生在执行之后则会锁定会话。

### 健康检查与密码轮换

```bash
agent-pwd doctor                    # 权限、备份、审计链、daemon、平台加固状态
agent-pwd rotate-password           # 提示输入当前主密码与新主密码
agent-pwd rotate-password --new-salt
```

`doctor` 报告 `data_dir`、`dir_permissions`、`vault`（名称）、`vault_path`、`vault_exists`、`audit_ok`、`audit_records`、`audit_problem`、`backups`、`newest_backup`、`daemon`、`service`、`platform`、`security_note` 与 `unlocked`。轮换需要会话已解锁并校验旧密码（输错同样计入第 3 节所述退避）。不加 `--new-salt` 时只用新 KEK 重新包裹 DEK；加 `--new-salt` 时会派生全新的 DEK 并重新加密所有凭据。

### 服务、备份与 i18n

```bash
agent-pwd service install
agent-pwd service status
agent-pwd service uninstall

agent-pwd doctor                    # 确认备份轮转状态
agent-pwd cred restore --from /path/to/data-dir/vault.dat.bak.1

agent-pwd vault export --vault default --output ~/jarvis-vaults.tar.gz
agent-pwd vault export --vault work --with-audit --with-known-hosts --output ~/work.tar.gz
agent-pwd vault import --from ~/jarvis-vaults.tar.gz
agent-pwd vault import --from ~/one-vault.tar.gz --as work

agent-pwd --lang zh-CN status
agent-pwd status --lang zh-CN
AGENT_PWD_LANG=zh-CN agent-pwd docs
agent-pwd docs --format json
```

迁移命令仅供人工执行，agent 不得运行。导出必须用 `--vault` 显式指定一个 vault，没有默认 vault，也不支持批量导出；`AGENT_PWD_VAULT` 不算显式指定。目标 vault 必须先解锁：导出虽然只读密文，但锁定的 vault 会被拒绝，锁就是边界。归档只是加密 vault 的另一份副本，请妥善保管，用完销毁。归档默认只带 `vault.dat`；只有指定 `--with-audit` / `--with-known-hosts` 才会带上审计日志和 `known_hosts`。`.bak.N` 备份、主密码和明文凭据永远不会进入归档。`--output` 必填，目标已存在时拒绝，除非加 `--force`（目录和符号链接仍然拒绝）。导入会校验 schema、条目名、大小、SHA-256 和 vault header，然后逐个 vault 提交；同名 vault 和已解锁的目标都会被拒绝，不做合并，目标已打开时请先 `lock`。`--as` 只能给单 vault 归档改名。目标机用**源主密码**解锁，解锁后可用 `rotate-password` 改密码；这不会让已经导出的归档失效。若带上了 `audit.log`，目标机时钟不能早于最后一条记录的时间，否则 `audit.Verify` 会因时间戳非单调而失败；不带 `--with-audit` 则从新的审计链开始。导入前的预检失败时零写入；部分提交会列出已提交的 vault。

删除 vault 用 `agent-pwd vault delete --vault <name> --yes`，`--vault` 和 `--yes` 都必须提供，没有默认 vault；目标 vault 必须已锁定，且这是仅供人工执行的命令。默认把整个目录移到 `<data-dir>/.deleted/<name>-<时间戳>` 并保留权限，移回即可恢复；加 `--hard` 则永久删除、无法恢复。删除后 daemon 会丢弃该 vault 的缓存状态。

语言优先级：`--lang` > `AGENT_PWD_LANG` > `en`。`--lang zh-CN` 与 `--lang=zh-CN` 等价；别名 `zh`、`zh-cn`、`zh_cn`、`zh-hans`、`zh_hans` 映射到 `zh-CN`，不支持的值回退到 `en`。系统区域设置永远不会被读取。只翻译面向人的文字：命令、标志、JSON key、枚举、决策值、退出码/错误码、ID、token 和文件路径都保持原样。`make docs` 重新生成两份契约文件；`make docs-check` 校验它们是否同步。`--json` 是默认输出模式，`--human` 切换为紧凑文本。

## 7. 故障排查

| 现象 | 可能原因 | 处理方式 |
|---|---|---|
| 退出码 `20`，错误 `NO_DAEMON`，提示 "daemon is not running" | 没有 daemon 监听 Unix socket / 命名管道 | 执行 `agent-pwd service install` 或 `agent-pwd daemon`；用 `agent-pwd service status` 检查。CLI 不会代你启动。 |
| 退出码 `20`，"vault is locked; run agent-pwd unlock" | 会话空闲（8h）、硬上限（一年）或 `--duration` 时长到期、调用过 `lock`，或 daemon 重启清空内存 | 执行 `agent-pwd unlock`；启动时检查 `AGENT_PWD_IDLE_TIMEOUT` / `AGENT_PWD_HARD_TIMEOUT`。 |
| "too many failed attempts; retry in Ns" | 主密码错误或 `cred verify` 不匹配触发了退避 | 等待提示的秒数；`status` 的 `failures` 只统计主密码的失败。同类失败 5 次后 daemon 停止，请有意重启。 |
| `rotate-password` 报 "wrong master password" | 提供的当前密码错误 | 输入真正的当前密码；该失败同样计入退避。 |
| `cred verify` 报 "needs a terminal" | 标准输入不是终端：值是通过管道传入的，或命令由脚本/agent 运行 | 请在你自己的终端里运行。这些值有意不提供 flag。 |
| `cred verify` 输出 `"match": false` | 输入的值与已存值不同，或凭据里存的不是你预期的值 | 仔细重新输入。每次不匹配都会延长等待；`unlock` 成功后计数重新开始。 |
| 退出码 `40` / `NOT_FOUND`，"credential not found" | `--cred` 值错误，或凭据被删除/覆盖 | 查看 `agent-pwd cred list`；使用当前 label 或 `cred_...` ID。 |
| unlock 报 `CORRUPT`、`audit_ok: false` | 审计哈希链损坏 | 执行 `agent-pwd audit verify` 并用 `doctor` 检查；必要时恢复已核对的备份。不要编辑 `audit.log`。 |
| "unknown, used or expired fill handle" | handle 已被消费、已过期（默认 60s），或会话/客户端改变 | 重新申请 `fill` handle，并在 TTL 内由同一客户端 apply；检查 `AGENT_PWD_FILL_TTL`。 |
| "invalid poll token" | token 错误，或最终结果已被取走一次 | 使用原退出码 10 响应中的 `poll_token`；最终结果只能取一次。 |
| 一个 label 出现两条记录，或发生意外覆盖 | 旧 vault 有重复 label；现在 label 是主键 | 用期望的数据重新执行 `cred add <kind> <label>` 以去重，再用 `cred list` 核对。 |
| SSH 报 "no known_hosts at ..." | 严格主机密钥校验未找到信任库 | 把主机密钥添加到 `<data-dir>/known_hosts`；测试之外避免使用 `--insecure-host-key`。 |
| SSH/SQL/Redis 返回退出码 `1` 及执行器错误 | 凭据 kind 与动作不匹配、`protocol` 不对或远端报错 | 让凭据 kind 匹配动作（`ssh`+`ssh exec`、`db`+`sql query`、`redis`+`redis cmd`、`envvar`+`env run`）；查看 `error.message`。 |
| macOS：服务反复重启或丢失会话 | 服务启动了会脱离终端的 daemon 形式 | 重新安装服务；它必须运行 `daemon --foreground`（LaunchAgent 已自动处理）。 |
| Windows：连不上 daemon | 命名管道 ACL 仅允许当前用户与 SYSTEM | 用启动 daemon 的同一用户运行 CLI；检查 `service status`。 |

平台说明：macOS 使用 LaunchAgent；Linux 使用 systemd user unit（或手动启动），并通过 `PR_SET_DUMPABLE=0` 阻止 core dump，但无法阻止同用户 `ptrace`；Windows 使用计划任务和命名管道 ACL。数据目录与路径见第 1 节；`AGENT_PWD_HOME` 可覆盖它们。

## 8. 安全边界

设计上受到保护：

- 明文密钥不会进入 CLI 输出、`cred show`、`vault.dat`、`audit.log` 或 AI 上下文；所有对外文本都经过脱敏。
- 每个动作在执行前后都会写审计，agent 做过的事情事后都看得见。
- 复制走的 vault 若无主密码无法读取；Argon2id 提供离线保护。
- 审计被改写、删除或重排都可通过哈希链发现。
- 会话密钥在锁定、空闲超时、硬超时、daemon 停止及审计写入失败后清零。
- `cred verify` 每次尝试只回答 1 bit，只针对在终端输入的这些值，每次解锁最多 5 次，且每次尝试都有审计。

明确不在保护范围内：

- 以**同一操作系统用户**身份运行的恶意软件：它可以读取进程内存、用 `ptrace` 附加、替换二进制，或使用本机 socket/pipe 与数据目录。
- 同一用户的其他进程直接访问 daemon socket/命名管道或数据目录；这些进程位于信任边界之内。
- 账户被攻陷、物理接触、胁迫，或人类明确授权接收注入密钥的恶意子进程。
- 已被允许运行的子进程滥用 `fill` handle。`fill` 是一种能力（capability）：保证的是 `agent-pwd` 自身不打印值，且动作可审计、可吊销（`lock`、`cred rm`）。

现在没有审批环节，也没有策略引擎：vault 一旦解锁，agent 请求什么就执行什么，包括 SQL 写入、Redis 写入、任意 SSH 命令和任意子进程。剩下的控制手段是：不用时锁上 vault、没有任何命令返回明文密钥，以及事后的审计链。如果某个动作必须不可能发生，就不要存那条凭据。操作系统账户才是真正的安全下限。疑似漏洞请按 [SECURITY.zh-CN.md](../SECURITY.zh-CN.md) 中的方式私密报告。

## 9. 常用命令速查与链接

| 任务 | 命令 |
|---|---|
| 构建 / 升级 | `make build`；把 `bin/agent-pwd` 复制到 `PATH` 中 |
| 查看版本 | `agent-pwd version` |
| 安装 / 移除自启动 | `agent-pwd service install` / `agent-pwd service uninstall` / `agent-pwd service status` |
| 启动 daemon | `agent-pwd daemon --foreground` 或 `agent-pwd daemon` |
| 初始化 / 解锁 / 锁定 / 查看 | `agent-pwd init` / `agent-pwd unlock` / `agent-pwd lock [--all]` / `agent-pwd status` |
| 多 vault | `agent-pwd --vault <name> <command>`（默认 `default`，也可用 `AGENT_PWD_VAULT`）；`agent-pwd vault list` |
| 添加凭据 | `agent-pwd cred add <web|ssh|db|redis|envvar|api> <label> [--secret JSON] [--tags a,b] [--port N]` |
| 列表 / 查看 / 改名 / 删除 / 恢复 | `agent-pwd cred list` / `agent-pwd cred show <label/id>` / `agent-pwd cred rename <label/id> <new-label>` / `agent-pwd cred rm <label/id>` / `agent-pwd cred restore --from <backup>` |
| 导出 / 导入 vault（仅供人工） | `agent-pwd vault export --vault <name> --output <path>` / `agent-pwd vault import --from <archive> [--as <name>]` |
| 删除 vault（仅供人工） | `agent-pwd vault delete --vault <name> --yes [--hard]` |
| 核对已存的登录信息 | `agent-pwd cred verify <label/id> [--field <name>[,<name>]]`（手动输入这些值；仅限终端） |
| SSH | `agent-pwd ssh exec --cred <label/id> -- '<command>' [--insecure-host-key]` |
| SQL | `agent-pwd sql query --cred <label/id> -- '<SQL>' [--arg v]...` |
| Redis | `agent-pwd redis cmd --cred <label/id> -- '<命令>' [--arg v]...` |
| API | `agent-pwd api call --cred <label/id> -- "METHOD /path" [--data body] [--header k:v]...` |
| 环境变量注入 | `agent-pwd env run --cred <label/id> -- <command...>` |
| fill / apply | `agent-pwd fill --cred <label/id> --field username|password|<VAR>`（可重复）；`agent-pwd fill apply --handle <h> [--no-env] -- <command...>` |
| 审计 / 健康 | `agent-pwd audit tail [--n 50]` / `agent-pwd audit verify` / `agent-pwd doctor` |
| 修改主密码 | `agent-pwd rotate-password [--new-salt]` |
| 机器契约 / 帮助 / 语言 | `agent-pwd docs [--format md|json]`；`agent-pwd help`；`agent-pwd --lang en|zh-CN <command>` |

相关文档：

- [AI 集成契约](contract.zh-CN.md)——由 `agent-pwd docs` 生成，包含精确的命令注册表与 JSON 契约。
- [本地化指南](i18n.zh-CN.md)——支持的语言与不可翻译的机器 token。
- [agent-pwd 技能](../skills/agent-pwd/SKILL.md)——面向 agent 的硬性规则与用法（英文，细节在 `references/`）。
- [可运行示例](../samples/README.zh-CN.md)——浏览器自动化、SSH、SQL、Redis、env、fill 与运维的可复制命令示例。
- [README](../README.zh-CN.md)——安装快速上手与项目概览。
- [安全政策](../SECURITY.zh-CN.md)——信任边界与漏洞私密报告方式。
