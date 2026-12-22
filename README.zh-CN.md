# agent-pwd

[![CI](https://github.com/tyr-zhang/agent-password/actions/workflows/ci.yml/badge.svg)](https://github.com/tyr-zhang/agent-password/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00ADD8.svg)](https://go.dev/)

[English](README.md) | 简体中文

个人自用的 AI 凭据代理：凭据加密存放在单一文件中，AI 只能请求**动作**，拿不到明文。CLI 是唯一入口——没有 HTTP API、没有 MCP Server、没有 GUI。

**[官网](https://tyr-zhang.github.io/agent-password/) · [Website](https://tyr-zhang.github.io/agent-password/en/)**

## 为什么做这个

传统密码管理器以“人方便读出密码”为第一目标；本项目恰好相反：AI 可以*使用*凭据完成任务，但无法读取凭据本身。

- 六类凭据：`web`、`ssh`、`db`、`redis`、`envvar`、`api`。
- 一个 daemon 多个 vault：`--vault work`（默认 `default`），各自独立的主密码与审计链。
- 哈希链审计日志，动作可追溯、凭据可即时吊销。
- 单一 Go 二进制，`CGO_ENABLED=0`，支持 macOS / Windows / Linux。

## 安装

一行命令（macOS / Linux）：

```bash
curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash
```

Windows（PowerShell）：

```powershell
irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex
```

两个脚本都会解析最新 GitHub release，用 release 自带的 `checksums.txt` 校验下载内容，并安装到用户目录：macOS/Linux 为 `~/.local/bin`，Windows 为 `%LOCALAPPDATA%\Programs\agent-pwd`（自动更新用户 PATH）。固定版本用 `--version v1.5.0`（PowerShell：`$env:AGENT_PWD_VERSION = 'v1.5.0'`）。

也可以从源码构建：

```bash
git clone https://github.com/tyr-zhang/agent-password.git
cd agent-password
make build                         # 生成 bin/agent-pwd
cp bin/agent-pwd ~/.local/bin/agent-pwd
```

## 快速开始

```bash
agent-pwd init                     # 交互式设置主密码
agent-pwd service install          # 可选：LaunchAgent / systemd / 计划任务
agent-pwd daemon &                 # 或：agent-pwd daemon --foreground
agent-pwd unlock
agent-pwd status
```

凭据逐字段录入，敏感字段隐藏输入，不会进入 shell 历史：

```bash
agent-pwd cred add web github
agent-pwd cred add ssh bastion
agent-pwd cred add db prod-mysql              # 端口与其他字段一样交互输入
agent-pwd cred add redis cache
agent-pwd cred add envvar deploy-token
agent-pwd cred list
agent-pwd cred show <label/id>     # 仅元数据，不存在输出 secret 的路径
agent-pwd cred verify <label/id>  # 手动输入登录信息；只报告它与已存值是否匹配
```

凭据 **label 是主标识**：再次添加同名 label 会覆盖该凭据，并保留其 ID 和 `created_at`。所有引用凭据的地方（`--cred`、`cred show`、`cred rm`）都可以使用 label 或旧版 `cred_...` ID；如果某个 label 恰好等于另一个凭据的 ID，**label 优先**。

自动化场景下，把所有服务器字段（包括 `port`）放进 `--secret`；`--port` 仅作为兼容别名保留：

```bash
agent-pwd cred add db prod-mysql \
  --secret '{"protocol":"mysql","host":"127.0.0.1","port":3306,"server_user":"app","password":"<密码>","database":"appdb"}'
```

动作命令：

```bash
agent-pwd ssh exec --cred <label/id> -- 'uptime'
agent-pwd sql query --cred <label/id> -- 'SELECT count(*) FROM users'
agent-pwd redis cmd --cred <label/id> -- 'GET session:42'
agent-pwd env run --cred <label/id> -- ./deploy.sh
agent-pwd fill --cred <label/id> --field password
agent-pwd fill apply --handle <handle> -- ./browser-automation
```

vault 一旦解锁，所有动作都会立即执行：没有审批环节，也没有策略引擎，所以不用的时候请 `agent-pwd lock` 锁上。

退出码：`0` 成功，`20` 未解锁或 daemon 未运行，`40` 凭据不存在，`1` 其他错误。

## AI 接入

```bash
agent-pwd docs > ~/.claude/agent-pwd-contract.md
```

把生成的契约嵌入 `CLAUDE.md` 或技能说明。契约包含能力边界、JSON schema 和退出码，并明确声明 AI 不能读取密码。

仓库自带可直接使用的人工技能（英文）：[`skills/agent-pwd/SKILL.md`](skills/agent-pwd/SKILL.md)；完整操作手册见 [`docs/manual.zh-CN.md`](docs/manual.zh-CN.md)。每种场景的命令示例可直接复制粘贴，见 [`samples/README.zh-CN.md`](samples/README.zh-CN.md)：浏览器自动化、SSH、SQL、Redis、环境变量注入、fill 和运维。

## 多语言

CLI 与生成文档支持英文和简体中文：

```bash
agent-pwd --lang zh-CN docs
AGENT_PWD_LANG=zh-CN agent-pwd help
```

优先级：`--lang` > `AGENT_PWD_LANG` > `en`。机器可读值（JSON key、枚举、退出码、错误码）永远不翻译。详见 [docs/i18n.zh-CN.md](docs/i18n.zh-CN.md) 以及生成的[中文](docs/contract.zh-CN.md)/[英文](docs/contract.md)契约。

## 数据位置

| 平台 | 目录 |
|---|---|
| macOS | `~/Library/Application Support/agent-pwd/` |
| Windows | `%APPDATA%\agent-pwd\` |
| Linux | `$XDG_DATA_HOME/agent-pwd/`（默认 `~/.local/share/agent-pwd/`） |

`AGENT_PWD_HOME` 可覆盖目录。Vault、备份和审计日志都在此目录中；文件权限 0600、目录 0700（Windows 使用当前用户 ACL）。

## 迁移

可以把一个加密 vault 迁移到另一台机器，但必须显式指定 vault：

```bash
agent-pwd vault export --vault default --output ~/jarvis-vaults.tar.gz
# 手动把归档拷贝到新机器
agent-pwd vault import --from ~/jarvis-vaults.tar.gz
agent-pwd --vault <name> unlock   # 使用源机器上的主密码
```

没有默认 vault，也不支持批量导出：`vault export` 一次只导出一个指定 vault，且目标 vault 必须先解锁——锁就是边界。归档默认只包含 `vault.dat`；加 `--with-audit` / `--with-known-hosts` 才会带上审计日志和 `known_hosts`，`--force` 可替换已有归档。备份、主密码和明文凭据都不会进入归档。导入会拒绝已存在的 vault 名和已解锁的目标，不做合并；单个 vault 的归档可用 `--as <name>` 改名。若想在新机器上换主密码，请先用源密码 `unlock`，再执行 `rotate-password`。这些是仅供人工执行的命令，agent 不得运行。删除 vault 用 `agent-pwd vault delete --vault <name> --yes`；默认会把目录移到 `<data-dir>/.deleted/<name>-<时间戳>`，移回即可恢复。加 `--hard` 则永久删除。删除前目标 vault 必须已锁定。

会话默认：空闲 8 小时、单次解锁硬上限一年（8760h）、fill 句柄 60 秒。daemon 启动时可用 `AGENT_PWD_IDLE_TIMEOUT`、`AGENT_PWD_HARD_TIMEOUT`、`AGENT_PWD_FILL_TTL` 覆盖（Go duration 格式，如 `12h`）。`agent-pwd status` 显示实际生效值。

## 安全模型

防住：上下文注入读取明文、vault 被拷贝后直接读取、审计被事后篡改。**明确不防**：以同一操作系统用户身份运行的恶意软件——它可以读取进程内存、替换二进制或访问本机 socket；以及已解锁 vault 被要求做的任何事——没有审批环节之后，锁定就是唯一的控制手段。操作系统账户才是真正的安全下限。

漏洞报告方式见 [SECURITY.zh-CN.md](SECURITY.zh-CN.md)，完整设计见[设计文档](docs/design/2026-11-26-personal-ai-credential-proxy-design.md)。

## 参与贡献

见 [CONTRIBUTING.zh-CN.md](CONTRIBUTING.zh-CN.md)、[CODE_OF_CONDUCT.zh-CN.md](CODE_OF_CONDUCT.zh-CN.md) 和 [CHANGELOG.md](CHANGELOG.md)。

```bash
make test       # 单元 + 真实 daemon 集成 + 安全回归
make race
make vet
make cross      # darwin/windows/linux，CGO_ENABLED=0
make docs-check # 校验两种语言生成文档
```
