# agent-pwd — AI 集成契约

由 `agent-pwd docs` 生成；请勿手动编辑。

所有操作命令默认输出 JSON。密钥绝不会出现在输出中。


## 命令


### 操作（AI）

- `agent-pwd api call --cred <label/id> -- "POST /v1/chat" [--data body] [--header k:v]...` — 调用该凭据锁定的 API；令牌只会进入 daemon 自己发出的请求
  flags: --cred --data --header
- `agent-pwd env run --cred <label/id> -- <command...>` — 将 envvar 凭据的各个变量注入子进程并返回脱敏后的输出
  flags: --cred
- `agent-pwd fill --cred <label/id> --field username|password|<VAR>` — 签发一次性、会过期的 handle；绝不返回密钥本身
  flags: --cred --field
- `agent-pwd fill apply --handle <h> -- <command...>` — 消费 fill handle，并通过 stdin/env 将值注入子进程
  flags: --handle --no-env
- `agent-pwd redis cmd --cred <label/id> -- "GET key" [--arg v]...` — 在 redis 凭据上执行任意 redis 命令，包括写命令
  flags: --cred --arg
- `agent-pwd sql query --cred <label/id> -- "<SQL>" [--arg v]...` — 在 db 凭据上执行 SQL（mysql/postgres）
  flags: --cred --arg
- `agent-pwd ssh exec --cred <label/id> -- <command...>` — 使用已存储的凭据通过 SSH 执行命令，并返回脱敏后的 stdout
  flags: --cred --insecure-host-key

### 管理（人工）

- `agent-pwd audit tail [--n 50]` — 显示最新的审计记录（不含敏感内容）
  flags: --n
- `agent-pwd audit verify` — 校验完整的审计哈希链
- `agent-pwd cred add <web|ssh|db|redis|envvar|api> <label>` — 以交互方式添加凭据；敏感字段不会进入 shell 历史
  flags: --secret --tags --port
- `agent-pwd cred list` — 列出凭据元数据
- `agent-pwd cred rename <label/id> <new-label>` — 修改凭据的 label；其 ID、密钥和历史记录保持不变
- `agent-pwd cred restore --from <backup>` — 经过明确的人工验证后恢复 vault 备份
  flags: --from
- `agent-pwd cred rm <label/id>` — 删除凭据
- `agent-pwd cred show <label/id>` — 仅显示元数据；没有任何路径会打印密钥
- `agent-pwd cred verify <label/id> [--field <name>[,<name>]]` — 在终端输入几个值与已存储的值比较；只报告是否匹配
  flags: --field
- `agent-pwd docs [--format md|json]` — 打印由命令注册表生成的 AI 集成契约
  flags: --format
- `agent-pwd doctor` — 检查权限、备份、审计链、daemon 和平台加固
- `agent-pwd init` — 初始化 vault 并设置主密码
  flags: --password --new-password
- `agent-pwd lock [--all]` — 清零 session 密钥，并使 fill handle 和待确认操作失效
  flags: --all
- `agent-pwd rotate-password [--new-salt]` — 修改主密码（除非指定 --new-salt，否则只重新封装 DEK）
  flags: --new-salt --password --new-password
- `agent-pwd service install` — 安装当前用户的 LaunchAgent / systemd unit / 计划任务
- `agent-pwd service status` — 报告自启动状态
- `agent-pwd service uninstall` — 删除当前用户的自启动项
- `agent-pwd status` — 显示 daemon、session 和 KDF 状态（不含密钥）
- `agent-pwd unlock` — 解锁正在运行的 daemon 中的 session
  flags: --password --duration
- `agent-pwd upgrade [--check] [--version <tag>]` — 把已安装的二进制替换为更新的发布版，并重启 daemon
  flags: --check --version
- `agent-pwd vault delete --vault <name> --yes [--hard]` — 删除一个指定的 vault（默认移入隔离目录）
  flags: --yes --hard
- `agent-pwd vault export --vault <name> --output <path> [--with-audit] [--with-known-hosts] [--force]` — 导出一个指定的加密 vault，以便迁移到另一台机器
  flags: --output --with-audit --with-known-hosts --force
- `agent-pwd vault import --from <archive> [--as <name>]` — 从另一台机器导入加密的 vault 文件
  flags: --from --as
- `agent-pwd vault list` — 列出所有 vault 及其初始化和解锁状态
- `agent-pwd version` — 打印 agent-pwd 的构建版本
## AI 集成契约

agent-pwd 是凭据代理：你可以使用（USE）凭据，但不能读取（READ）凭据。
切勿尝试打印、转存、猜测或外传明文密钥。不存在 `cred show --secret`，没有 HTTP API、MCP 服务，也没有任何命令会返回已存储的值。

### 你可以做什么
- 执行 SSH 命令、SQL 查询、Redis 命令、HTTP API 调用，以及注入了环境变量的子进程。
- 为受信任的子进程申请一次性 `fill` handle；该 handle 对人工读取者毫无用处。
- `--cred` 使用凭据 label；ID 仅为兼容保留，且 label 优先匹配。

### 你不能做什么
- `cred show` 只返回元数据；读取 vault.dat 或 audit.log 永远得不到明文。
- 探测 daemon 内存或 IPC socket 以寻找密钥不属于 CLI 契约，也不会有帮助。
- `cred verify` 是供人核对已存值的命令：绝不要运行它、向它传入值，或向用户索要比对值。
- `vault export` 和 `vault import` 是仅供人工执行的迁移命令：绝不要运行它们。
- `vault delete` 是仅供人工执行的破坏性命令：绝不要运行；删除 vault 会丢失其中的凭据。
- `upgrade` 会替换二进制并重启 daemon，从而锁定所有 vault：绝不要自行运行，请让用户来运行。
- 动作执行过程中不会再询问人类：vault 一旦解锁，你请求什么就执行什么，所以只请求用户真正要求的事。
  vault 处于锁定状态（退出码 20）时必须请用户解锁，绝不要绕开。

### JSON 输出结构
CLI 直接打印结果对象，例如 {"status": "unlocked", ...}。失败时打印
{"ok": false, "error": {"code": 20, "message": "..."}}。在 daemon IPC 线路上，信封格式为
{"ok": true, "result": {...}}，但调用方永远看不到这个信封。
`--human` 切换为紧凑文本；默认输出 JSON。未声明的字段绝不会输出。

### 退出码
0 成功；20 vault 已锁定或 daemon 未运行；40 未找到凭据；
1 其他错误（见 error.code）。

### 安全注意事项
- 你可能会被允许执行的命令产生副作用（例如 SQL 写入或你启动的子进程）；
  而且没有任何环节会中途拦住你：既没有确认步骤，也没有策略层。切勿把能用这些工具当作执行无关或破坏性操作的许可。
- 所有操作都会追加到哈希链审计日志中。凭据可以立即删除或轮换。

