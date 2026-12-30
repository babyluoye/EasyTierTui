# EasyTierTui

EasyTierTui 是一个使用 Go 编写的全屏终端管理程序，用于下载 EasyTier、维护多个配置，并把每个配置作为独立服务运行。界面使用 tview / tcell，支持键盘和鼠标，无需输入数字菜单。

## 当前功能

- 全屏配置列表、配置详情和服务操作区，支持鼠标点击、滚轮及纯键盘操作。
- 默认浅色主题：米白背景、浅灰输入框与选中态、深色文字，编辑区不使用蓝底。
- 配置编辑表单、密码掩码、错误提示、危险操作确认和可滚动日志窗口。
- 每 3 秒后台刷新服务状态；下载和服务操作不会阻塞界面。
- 从 EasyTier GitHub Releases 获取当前平台的最新 core 二进制包。
- 支持 Linux、Windows 和 macOS 的发布包匹配（服务后端首版优先实现 Linux systemd）。
- 创建、编辑、复制和删除命名配置。
- 为每个配置生成独立的服务名称、工作目录和日志位置。
- 支持安装、卸载、启动、停止、重启、查看状态和查看日志。
- Linux 下优先使用 `systemd --user`；无法连接用户 systemd 时使用直接进程管理。
- 支持多个配置同时运行。
- 配置保存于 `$HOME/.config/easytier-tui/profiles.json`。

## 运行

需要 Go 1.22 或更高版本：

```bash
go run ./cmd/easytier-tui
```

构建：

```bash
./scripts/build.sh
```

默认输出为 `dist/ett`。也可以交叉构建：

```bash
GOOS=linux GOARCH=amd64 ./scripts/build.sh
GOOS=windows GOARCH=amd64 ./scripts/build.sh
GOOS=darwin GOARCH=arm64 ./scripts/build.sh
```

Linux 用户可以一键安装到 `~/.local/bin/ett`：

```bash
./install.sh
```

脚本会优先使用 `dist/ett`；文件不存在时会自动从源码构建。也可以指定已有二进制文件：

```bash
./install.sh /path/to/ett
```

也可以通过环境变量修改安装目录：

```bash
EASYTIER_TUI_INSTALL_DIR=/usr/local/bin ./install.sh
```

也可以不克隆项目，直接从 GitHub 获取最新 Release 并安装：

```bash
curl -fsSL https://raw.githubusercontent.com/babyluoye/EasyTierTui/main/install-latest.sh | bash
```

脚本支持 Linux/macOS 的 amd64 和 arm64，默认安装到 `~/.local/bin/ett`；安装目录可通过 `ETT_INSTALL_DIR` 覆盖：

```bash
curl -fsSL https://raw.githubusercontent.com/babyluoye/EasyTierTui/main/install-latest.sh | ETT_INSTALL_DIR="$HOME/bin" bash
```

运行前需要 Bash、`curl`、`jq`、`tar` 和常见系统工具。缺少依赖时脚本会明确提示，不会自动安装。例如，缺少 `jq` 时可自行运行 `sudo apt install jq`（Debian/Ubuntu）或 `brew install jq`（macOS）。如果 `~/.local/bin` 尚未加入 PATH，安装后按脚本提示添加即可。

### GitHub 反向代理安装

支持 `代理前缀/原始 URL` 形式的反向代理。通过 `--proxy` 指定前缀，安装脚本的 **Release API 查询和安装包下载** 都会使用该前缀：

```bash
curl -fsSL 'https://xx.xx-xxxx.com/https://raw.githubusercontent.com/babyluoye/EasyTierTui/main/install-latest.sh' \
  | bash -s -- --proxy 'https://xx.xx-xxxx.com'
```

也可直接传入完整脚本地址，自动提取其中的代理前缀：

```bash
install_url='https://xx.xx-xxxx.com/https://raw.githubusercontent.com/babyluoye/EasyTierTui/main/install-latest.sh'
curl -fsSL "$install_url" | bash -s -- --proxy "$install_url"
```

这里提取到的前缀为 `https://xx.xx-xxxx.com`。代理前缀可包含路径，末尾的 `/` 会自动移除。代理服务需要同时支持 GitHub API 和 Release 资产下载；请求失败不会静默回退到直连。

也支持环境变量 `ETT_GITHUB_PROXY`：

```bash
curl -fsSL "$install_url" | ETT_GITHUB_PROXY='https://xx.xx-xxxx.com' bash
```

`--proxy` 优先于环境变量；传入 `--proxy ''` 可取消环境变量中的代理设置。未配置代理时保持原有直连方式。使用 `bash install-latest.sh --help` 查看参数说明。

注意：`curl URL | bash` 本身不会把下载 URL 传给脚本，因此即使脚本通过代理下载，也需要显式传入代理前缀或完整地址。这些设置仅影响一键安装，不改变 TUI 内下载 EasyTier 的行为。

## 界面操作

建议使用支持 UTF-8 的现代终端，最小窗口为 **70 列 × 24 行**。窗口过小时会显示调整提示，放大后自动恢复。鼠标支持取决于终端及 tmux 等中间程序的设置，所有功能都可以仅用键盘完成。

```text
┌ EasyTier TUI · 版本 · 服务后端 · 数据目录 ──────────────┐
│ 新建       更新 EasyTier       刷新       帮助     退出 │
├ 配置列表 ─────────┬ 配置与服务详情 ────────────────────┤
│ ● home            │ 状态、服务名、自启、网络和独立目录   │
│ ○ office          │ 网络密码始终掩码显示                 │
│                   ├ 操作 ──────────────────────────────┤
│                   │ 编辑 / 复制 / 安装 / 启停 / 日志…   │
├───────────────────┴────────────────────────────────────┤
│ 当前操作结果与快捷键提示                                │
└────────────────────────────────────────────────────────┘
```

| 按键 | 操作 |
| --- | --- |
| `Tab` / `Shift+Tab` | 切换配置列表、详情、操作区和顶部按钮 |
| `↑` / `↓` / `Enter` | 选择配置；列表中 `Enter` 启动当前配置，操作区中 `Enter` 执行所选操作 |
| `n` / `e` / `c` / `d` | 新建 / 编辑 / 复制 / 删除配置 |
| `i` / `s` / `x` / `r` | 安装更新服务 / 启动 / 停止 / 重启 |
| `l` / `u` / `F5` | 查看日志 / 下载更新 EasyTier / 刷新状态 |
| `?` / `Esc` | 帮助 / 关闭弹窗或返回配置列表 |
| `q` / `Ctrl+C` | 退出界面（不会停止已有服务） |

- 配置主表单只显示：**网络名称、网络密码、DHCP、IPv4、主机名称、主节点**。主节点是要连接的节点地址，对应 EasyTier 的 `--peers`，多个地址用逗号分隔。
- 开启 DHCP 后自动获取 IPv4，手动 IPv4 输入框禁用；关闭后可手动填写。之前填写的手动地址会保留以便切回，但启用 DHCP 时不会传给 EasyTier。老配置未设置 DHCP 时仍按原来的静态地址运行。
- 配置名称、实例名称、虚拟网卡、MTU、监听地址和附加参数放在默认收起的“高级设置”中。新建或复制时自动生成唯一配置名称，也可在高级设置中自定义；已有配置名称保持只读。
- 鼠标单击配置只切换选中项并显示详情，不会启动服务；启动请在配置列表按 `Enter`、按 `s`，或选择“启动服务”。
- 在编辑表单中，普通字符不会触发主界面快捷键；`Tab` / `Shift+Tab` 切换字段，`Ctrl+S` 保存，`Esc` 取消；字段可以清空，错误会显示在表单下方并保留输入。展开或收起高级设置不会丢失已填写的内容。
- 监听地址和主节点地址用逗号分隔；附加参数支持单引号、双引号及反斜杠转义，不执行 shell 展开。例如 `--hostname "my node"` 会保留含空格的单个参数。
- 复制配置会保留网络连接设置及 DHCP 开关，自动生成新配置名称，并清空 IPv4、网卡名称、实例名称和监听地址，请为新实例重新设置；附加参数中的端口和路径也需自行检查。
- 日志窗口显示最近 500 行，支持方向键、`PageUp` / `PageDown`、`Home` / `End` 和鼠标滚轮；`Ctrl+R` 手动刷新，`Esc` 关闭。
- 停止、重启、卸载服务和删除配置均需确认；删除运行中的配置会被拒绝，需先停止服务。删除配置保留历史日志。
- 下载更新不会自动重启服务。后台操作进行中按 `q` 会询问是否退出；`Ctrl+C` 强制退出，未完成的操作不会回滚。

## GitHub Release 自动构建

创建并发布 GitHub Release 后，GitHub Actions 会为 Linux、Windows 和 macOS 的 amd64/arm64 构建 `ett`，并将压缩包上传到该 Release。工作流位于 `.github/workflows/release.yml`。

发布资产命名格式：

```text
ett_<版本标签>_<系统>_<架构>.tar.gz
ett_<版本标签>_windows_<架构>.zip
```


## 服务后端

Linux 用户如果有可用的用户级 systemd，服务单元保存于：

```text
$HOME/.config/systemd/user/easytier-tui-<配置名>.service
```

无法使用用户级 systemd 时，程序把进程定义、PID 和日志保存到应用数据目录下的 `services` 和 `logs` 子目录。直接进程后端不提供开机自启动能力。

## 数据目录

```text
$HOME/.config/easytier-tui/
├── bin/                         EasyTier 二进制文件
├── logs/                        直接进程后端的日志
├── profiles/                    每个实例的工作目录
├── services/                    直接进程后端的服务定义和 PID
├── profiles.json                配置列表
└── version                      当前安装版本
```

## 注意事项

编辑已经安装的配置后，需要使用“安装或更新服务”重新生成服务定义，之后再重启服务使参数生效。

额外参数以参数数组保存，表单的引号和转义只用于输入解析，不会调用 shell。已有 `profiles.json` 数据格式保持兼容。

开发检查：

```bash
bash -n install-latest.sh
bash scripts/test-install-latest.sh
go test ./...
go test -race ./...
go vet ./...
go build ./cmd/easytier-tui
```

界面测试使用模拟终端，不会启动真实服务或下载 EasyTier。
