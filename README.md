# EasyTierTui

EasyTierTui 是一个使用 Go 编写的终端管理程序，用于下载 EasyTier、维护多个配置，并把每个配置作为独立服务运行。

## 当前功能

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

运行前需要 `curl`、Python 3 和 `tar`。如果 `~/.local/bin` 尚未加入 PATH，安装后按脚本提示添加即可。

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

EasyTier 的额外参数会按空格拆分。包含空格的单个参数应通过 EasyTier 的标准配置文件或后续的专用字段处理。
