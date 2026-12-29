#!/usr/bin/env bash
set -euo pipefail

repo="babyluoye/EasyTierTui"
api_url="https://api.github.com/repos/${repo}/releases/latest"
install_dir="${ETT_INSTALL_DIR:-${EASYTIER_TUI_INSTALL_DIR:-$HOME/.local/bin}}"

if ! command -v curl >/dev/null 2>&1; then
  echo "错误：需要 curl。" >&2
  exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "错误：需要 Python 3 来读取 GitHub Release 信息。" >&2
  exit 1
fi

case "$(uname -s)" in
  Linux) release_os="linux" ;;
  Darwin) release_os="darwin" ;;
  *)
    echo "错误：此脚本支持 Linux 和 macOS；当前系统为 $(uname -s)。" >&2
    exit 1
    ;;
esac

case "$(uname -m)" in
  x86_64|amd64) release_arch="amd64" ;;
  aarch64|arm64) release_arch="arm64" ;;
  *)
    echo "错误：不支持的 CPU 架构：$(uname -m)" >&2
    exit 1
    ;;
esac

release_json="$(curl -fsSL --retry 3 --connect-timeout 15 "$api_url")" || {
  echo "错误：无法获取 GitHub 最新 Release 信息。" >&2
  exit 1
}
asset_url="$(ETT_RELEASE_OS="$release_os" ETT_RELEASE_ARCH="$release_arch" python3 -c '
import json, os, sys
try:
    release = json.load(sys.stdin)
except Exception as exc:
    print(f"无法解析 GitHub Release 响应：{exc}", file=sys.stderr)
    raise SystemExit(1)

os_name = os.environ["ETT_RELEASE_OS"]
arch = os.environ["ETT_RELEASE_ARCH"]
expected = f"_{os_name}_{arch}.tar.gz"
for asset in release.get("assets", []):
    name = asset.get("name", "")
    if name.startswith("ett_") and name.endswith(expected):
        print(asset.get("browser_download_url", ""))
        raise SystemExit(0)
tag = release.get("tag_name", "?")
print(f"Release {tag} 中没有 {os_name}/{arch} 安装包。", file=sys.stderr)
raise SystemExit(1)
' <<<"$release_json")" || {
  echo "错误：未找到当前平台的 EasyTierTui 安装包。" >&2
  exit 1
}

if [[ -z "$asset_url" ]]; then
  echo "错误：Release 资产没有下载地址。" >&2
  exit 1
fi

work_dir="$(mktemp -d)"
trap 'rm -rf "$work_dir"' EXIT
archive="$work_dir/release.tar.gz"
temporary_binary="$work_dir/ett"

echo "正在下载最新版本（${release_os}/${release_arch}）..."
curl -fL --retry 3 --connect-timeout 15 "$asset_url" -o "$archive"

if ! tar -tzf "$archive" | grep -Fxq 'ett'; then
  echo "错误：发布包中未找到预期的 ett 可执行文件。" >&2
  exit 1
fi
tar -xOzf "$archive" ett > "$temporary_binary"
chmod 0755 "$temporary_binary"

mkdir -p "$install_dir"
install -m 0755 "$temporary_binary" "$install_dir/ett"
echo "安装完成：$install_dir/ett"
case ":${PATH:-}:" in
  *":$install_dir:"*) echo "现在可以运行：ett" ;;
  *)
    echo "请先将 $install_dir 加入 PATH，然后运行：ett"
    ;;
esac
