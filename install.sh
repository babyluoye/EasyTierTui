#!/usr/bin/env bash
set -euo pipefail

project_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
install_dir="${EASYTIER_TUI_INSTALL_DIR:-$HOME/.local/bin}"
target="$install_dir/ett"
source_binary="${1:-$project_dir/dist/ett}"
temporary_binary=""

cleanup() {
  if [ -n "$temporary_binary" ]; then
    rm -f "$temporary_binary"
  fi
}
trap cleanup EXIT

if [ ! -f "$source_binary" ]; then
  if ! command -v go >/dev/null 2>&1; then
    echo "错误：未找到可用的二进制文件，也未找到 Go。" >&2
    echo "请先运行 ./scripts/build.sh，或安装 Go 1.22 及更高版本。" >&2
    exit 1
  fi
  temporary_binary="$(mktemp)"
  echo "未找到 $source_binary，正在从源码构建。"
  (
    cd "$project_dir"
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$temporary_binary" ./cmd/easytier-tui
  )
  source_binary="$temporary_binary"
fi

if [ ! -x "$source_binary" ]; then
  chmod 0755 "$source_binary"
fi

mkdir -p "$install_dir"
install -m 0755 "$source_binary" "$target"
echo "EasyTierTui 已安装到：$target"
case ":${PATH:-}:" in
  *":$install_dir:"*) ;;
  *) echo "提示：请把 $install_dir 加入 PATH。" ;;
esac
echo "运行：ett"
