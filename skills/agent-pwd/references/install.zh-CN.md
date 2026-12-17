# 安装 agent-pwd

当 CLI 缺失、需要安装/固定版本/升级时读这份。

## 什么时候才装

只在 `agent-pwd` 不在 PATH 上、或用户明确要求安装/升级时。绝不“以防万一”装一个。

```bash
agent-pwd version        # 能跑就别装
```

## 一键安装

安装脚本从 `releases/latest` 的重定向解析最新 release(不用限流的 GitHub API),用 `checksums.txt` 校验后按用户安装。

```bash
# macOS / Linux → ~/.local/bin
curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash

# Windows PowerShell → %LOCALAPPDATA%\Programs\agent-pwd (自动更新用户 PATH)
irm https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.ps1 | iex
```

需要可复现时固定版本：

```bash
bash -s -- --version v1.3.0                # 接在上面的 curl 管道后
$env:AGENT_PWD_VERSION = 'v1.3.0'          # PowerShell,在 irm 管道之前
```

脚本会提示 `~/.local/bin` 不在 PATH；用 `export PATH="$HOME/.local/bin:$PATH"` 加入。Windows 上更新用户 PATH 后需要新开终端。

## 装完还有两件事必须人来做

`init`(设置主密码)和 `unlock` 故意只许人做。绝不要自己运行、索要密码、把密码输进命令。命令退出 `20` 表示没有 daemon 或 vault 锁定：让用户运行 `agent-pwd daemon`(或 `agent-pwd service install`)和 `agent-pwd unlock`。

## 升级

```bash
agent-pwd upgrade --check           # 只报最新发布版,不改任何东西
agent-pwd upgrade                   # 安装并重启 daemon
agent-pwd upgrade --version v1.3.0  # 指定发布版
```

- 下载必须匹配 checksum 才会动磁盘；新二进制必须能运行并报出正确版本才会替换旧文件。上一版保留为 `agent-pwd.prev`。
- 开发构建(`version: dev`)不用 `--version` 绝不会被替换——这是设计。
- 重启会锁定所有 vault,用户必须重新 `unlock`。
- GitHub 限流时用 `--version <tag>` 指定版本,稍后再试。
- 除非用户明确要求,绝不要自己运行 `upgrade`：它会替换二进制并重启 daemon。

## 从源码(仅在被要求时)

需要 Go 1.25+ 和 `make`。`make build` 以 `CGO_ENABLED=0` 产出 `bin/agent-pwd`,复制到 PATH 即可。这种构建通常报告 `dev` 版本,按设计不能隐式自升级。
