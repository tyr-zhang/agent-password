# agent-pwd 示例

下面每个场景都是可以直接粘到终端里执行的命令，不需要先读包装脚本。仓库里**不含任何密钥**：你传入凭据 **label**，由 daemon 注入 secret。

See [English](README.md).

本目录只保留一个文件 [`web_search.py`](web_search.py)：`agent-pwd` 不负责操作浏览器，所以浏览器示例需要一个被信任的子进程。其余场景都是一行命令。

## 准备

```bash
agent-pwd status                                    # daemon 是否运行并已解锁
agent-pwd unlock                                    # 需要时解锁
agent-pwd cred add <web|ssh|db|redis|envvar> <label>   # 敏感字段交互输入，不进入 shell 历史
agent-pwd cred list                                 # 确认刚创建的 label
```

动作默认输出 JSON（`--human` 可切换为紧凑文本）。退出码：`0` 成功、`10` 待确认、`20` 未解锁/daemon 未运行、`30` 策略拒绝、`40` 凭据不存在、`1` 其他错误。

`--cred` 接受 label 或 ID，优先匹配 label，因此 label 胜出。请把下文的 `my-*` label、主机、URL 和路径都换成你自己的。

## SSH

```bash
agent-pwd cred add ssh my-host         # host、server_user、密码和/或私钥

agent-pwd ssh exec --cred my-host -- 'uptime'
agent-pwd ssh exec --cred my-host -- 'tail -n 50 /var/log/syslog'
agent-pwd ssh exec --cred my-host -- 'docker ps --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}"'
```

默认启用严格 `known_hosts` 校验：数据目录中必须有包含该主机公钥的 `known_hosts`。`--insecure-host-key` 会关闭校验，仅用于测试。结果 JSON 包含 `output`、`exit_code` 和 `truncated`；密码、私钥和 passphrase 绝不出现在其中。

## SQL

```bash
agent-pwd cred add db my-db            # protocol=mysql|postgres、host、port、server_user、密码

# 读操作：SELECT / SHOW / DESCRIBE / DESC / EXPLAIN 自动放行
agent-pwd sql query --cred my-db -- 'SELECT id, email, created_at FROM users WHERE id = ?' --arg 42
agent-pwd sql query --cred my-db -- 'SELECT table_name, table_rows FROM information_schema.tables WHERE table_schema = DATABASE() ORDER BY table_rows DESC LIMIT 20'
agent-pwd sql query --cred my-pg -- 'EXPLAIN SELECT * FROM orders WHERE user_id = $1' --arg 42

# 写操作：命中写策略，在人类批准前返回退出码 10
agent-pwd sql query --cred my-db -- 'UPDATE users SET active = ? WHERE id = ?' --arg 1 --arg 42
```

用可重复的 `--arg` 绑定参数，不要把值拼进 SQL 文本，也不要把密钥放进 `--arg`。默认端口分别是 `3306` 和 `5432`；PostgreSQL 以 `sslmode=require` 连接。

## Redis

```bash
agent-pwd cred add redis my-cache      # host、port、password（可选）

agent-pwd redis cmd --cred my-cache -- 'GET session:42'
agent-pwd redis cmd --cred my-cache -- 'HGETALL user:42'
agent-pwd redis cmd --cred my-cache -- 'LRANGE queue:jobs' --arg 0 --arg 9
```

Redis 是独立的 kind、独立的动作：`sql query` 拒绝 `redis` 凭据，反之亦然。只接受只读命令白名单（`GET`、`MGET`、`HGET`、`HGETALL`、`HMGET`、`LRANGE`、`LLEN`、`SMEMBERS`、`SISMEMBER`、`ZRANGE`、`ZSCORE`、`TTL`、`PTTL`、`EXISTS`、`TYPE`、`INFO`、`DBSIZE`）——像 `SET` 这类写命令由执行器直接拒绝，而不是靠策略。默认端口 `6379`，密码可选。

需要调用 HTTP API？没有 `api call` 动作了：把 token 存进 `envvar` 凭据，用 `env run` 交给 `curl`（或任何客户端），或者为可信脚本申请一个 `fill` 句柄。

## 环境变量注入

一个凭据可以存任意数量的变量，`env run` 会把它们全部注入同一个子进程。

```bash
agent-pwd cred add envvar my-deploy-env       # 循环提示 key/value，输入空 key 结束
# 自动化场景：
agent-pwd cred add envvar my-deploy-env \
  --secret '{"vars":{"DEPLOY_TOKEN":"<值>","REGISTRY_USER":"<值>"}}'

# 不打印任何值，只验证存在性
agent-pwd env run --cred my-deploy-env -- bash -c 'echo "lengths: ${#DEPLOY_TOKEN} ${#REGISTRY_USER}"'

# 任何子命令都可以，包括你自己的部署脚本
agent-pwd env run --cred my-deploy-env -- ./deploy.sh --env staging

# 孙进程同样继承这些变量
agent-pwd env run --cred my-deploy-env -- bash -c 'bash -c "echo nested length: \${#DEPLOY_TOKEN}"'
```

`env run` 会注入该凭据存储的所有变量（变量名必须匹配 `[A-Za-z_][A-Za-z0-9_]*`），并返回子进程输出、`exit_code` 以及 `vars`——已注入的变量名，绝不包含值。子进程被信任持有这些值；即使它把某个值打印出来，daemon 的脱敏器也会替换为 `[REDACTED]`。

## fill 句柄

```bash
agent-pwd cred add web my-site                 # password，可选 totp_seed

handle=$(agent-pwd fill --cred my-site --field password | jq -r .handle)
agent-pwd fill apply --handle "$handle" -- bash -c 'echo "value length: ${#AGENT_PWD_FILL}"'

# TOTP 动态码由 daemon 用 totp_seed 生成
handle=$(agent-pwd fill --cred my-site --field totp | jq -r .handle)
agent-pwd fill apply --handle "$handle" -- bash -c 'echo "code length: ${#AGENT_PWD_FILL}"'

# 两个值放进一个句柄，于是同一个子进程能同时拿到
handle=$(agent-pwd fill --cred my-site --field password --field totp | jq -r .handle)
agent-pwd fill apply --handle "$handle" -- \
  bash -c 'echo "password: ${#AGENT_PWD_FILL_PASSWORD} totp: ${#AGENT_PWD_FILL_TOTP}"'

# 只走 stdin——子进程环境里什么都不留
handle=$(agent-pwd fill --cred my-site --field password --field totp | jq -r .handle)
agent-pwd fill apply --handle "$handle" --no-env -- \
  python3 -c 'import json,sys; v=json.load(sys.stdin); print(sorted(v), [len(x) for _,x in sorted(v.items())])'
```

没有 `jq` 时可改用 `python3 -c 'import json,sys; print(json.load(sys.stdin)["handle"])'`。

`fill` 只返回不透明句柄，绝不返回 secret 本身。句柄一次性、默认 60 秒过期（`AGENT_PWD_FILL_TTL`），子进程失败也会被消耗，且必须由同一个客户端消费。`fill apply` 要求 `--` 后面有命令。子进程的 stdout/stderr 会被脱敏。

重复 `--field`（最多 8 次）可以把同一个凭据的多个值放进一个句柄：

| 句柄携带 | 环境变量 | stdin |
|---|---|---|
| 一个字段 | `AGENT_PWD_FILL` 和 `AGENT_PWD_FILL_<NAME>` | 裸值 |
| 多个字段 | 每个字段一个 `AGENT_PWD_FILL_<NAME>` | 一行 JSON |
| 任意数量，加 `--no-env` | 不设置 | 同上 |

`<NAME>` 是字段名转大写、非字母数字字符替换为 `_`。子进程能读管道时优先用 `--no-env`：环境变量会被所有后代进程继承，而从 stdin 读一次的值根本不出现在进程环境里。

`--field` 支持的取值：`web` → `password`（默认）、`totp`、`username`；`ssh`/`db`/`redis` → `password`；`envvar` → 任一已存储的变量名（`--field DEPLOY_TOKEN`），当凭据只有一个变量时也可用 `value`。

## 浏览器自动化

一个任何人都能真正跑起来的示例：搜索词来自凭据，因此 AI 从头到尾看不到被输入页面的那段文本。

```bash
agent-pwd cred add envvar my-search-term       # 一组变量：QUERY = 要搜索的文本
pip install playwright && playwright install chromium

# handle 是一次性的，且 60 秒过期，所以每次运行都重新申请一个。
search() {
  handle=$(agent-pwd fill --cred my-search-term --field QUERY | jq -r .handle)
  agent-pwd fill apply --handle "$handle" -- python3 samples/web_search.py "$@"
}

search
```

[`web_search.py`](web_search.py) 就是那个被信任的子进程：打开 Chromium，把 `AGENT_PWD_FILL` 中的值填入 Google 搜索框，回车，然后只打印页面标题、URL 和前几条结果标题，绝不打印搜索词本身。所有选项都有默认值，可以指向其他搜索引擎或任意表单：

```bash
# 把默认值显式写出来
search --url https://www.google.com/ --input-selector 'textarea[name="q"]' --result-selector 'h3'

# 没有图形环境时（CI、远程 shell）
search --headless
```

这里最常见的错误就是拿同一个 handle 跑第二次：`fill apply` 会消费掉它，于是下一次调用报 `unknown, used or expired fill handle`。`lock`、daemon 重启和 60 秒 TTL 同样会让 handle 失效。

默认显示浏览器窗口，方便你观察填写过程；`--headless` 则不开窗口运行。

Google 会识别自动化浏览器，两种模式下都经常返回同意页或人机验证。这里没有手动过验证的余地——`fill apply` 会在 30 秒后终止子进程——所以脚本会给出提示并以 `1` 退出；但 fill 本身是成功的（值已被输入并提交）。想看到真实结果，就把脚本指向允许自动化的站点，机制完全相同：

```bash
search --headless --url https://en.wikipedia.org/ \
  --input-selector 'input[name="search"]' --result-selector h1
# title: [REDACTED] - Search results - Wikipedia
# url:   https://en.wikipedia.org/w/index.php?search=[REDACTED]&...
```

注意输出里的 `[REDACTED]`：搜索词出现在页面标题和 URL 中，`fill apply` 把它从子进程输出里擦掉了——驱动这一切的 AI 始终不知道自己刚刚用掉的值是什么。

真实登录是同一套模式，只是换选择器：用 `web` 凭据申请 `--field password` 句柄，再交给你自己的 Playwright 脚本去填登录表单。操作浏览器、定位元素的工作被刻意留给这个被信任的子进程，`agent-pwd` 只负责把值交给它。

## 待确认流程

```bash
agent-pwd cred add envvar risky-token --risk high      # 或添加一条命中 `confirm` 的策略规则
agent-pwd env run --cred risky-token -- true           # 退出码 10，打印 confirmation_id 和 poll_token
```

批准步骤只能由人类完成——AI 必须在退出码 `10` 处停下，并把这两个值交给人类：

```bash
agent-pwd confirm approve <confirmation_id>                       # Touch ID / Windows Hello
agent-pwd confirm approve <confirmation_id> --no-biometric        # 主密码回退
agent-pwd confirm result  <confirmation_id> --token <poll_token>  # 一次性取回最终结果
agent-pwd confirm deny    <confirmation_id>                       # 拒绝
```

给 `confirm result` 加 `--wait` 可阻塞等待人类决定（客户端上限约 6 分钟）。待确认动作只存在于 daemon 内存中，默认 5 分钟过期，`lock` 或 daemon 重启都会取消它们。

## 运维与健康检查

```bash
agent-pwd status
agent-pwd doctor
agent-pwd audit tail --n 50
agent-pwd audit verify
agent-pwd policy list
agent-pwd rotate-password                              # 交互输入；需要已解锁的会话
agent-pwd cred restore --from ~/Library/Application\ Support/agent-pwd/vault.dat.bak.1
```

`status`、`doctor`、`audit verify` 和 `cred restore` 不需要已解锁会话，`rotate-password` 需要。`cred restore` 会覆盖 vault——请先人工确认备份文件，恢复后再检查 `audit verify` 仍然通过。

## 安全说明

- 这里的命令都不会打印密钥，整个系统也没有任何命令会返回密钥。`cred show` 只输出元数据。
- 确认只能由人类完成。遇到退出码 `10` 就停下并交给人类，绝不重试或自动批准。
- `lock` 会清零会话密钥，使所有 fill 句柄和待确认动作失效。
- 所有动作都会写入哈希链审计日志，日志中不含任何密钥材料。
