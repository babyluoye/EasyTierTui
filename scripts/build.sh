#!/usr/bin/env bash
set -euo pipefail

project_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$project_dir"

if ! command -v go >/dev/null 2>&1; then
  echo "错误：未找到 Go，请安装 Go 1.22 或更高版本。" >&2
  exit 1
fi

goos="${GOOS:-$(go env GOOS)}"
goarch="${GOARCH:-$(go env GOARCH)}"
output_dir="${OUTPUT_DIR:-$project_dir/dist}"
binary_name="ett"
if [ "$goos" = "windows" ]; then
  binary_name="${binary_name}.exe"
fi
output_path="${OUTPUT:-$output_dir/$binary_name}"

mkdir -p "$(dirname "$output_path")"
echo "正在构建 $goos/$goarch -> $output_path"
CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
  go build -trimpath -ldflags="-s -w" -o "$output_path" ./cmd/easytier-tui
chmod 0755 "$output_path"
echo "构建完成：$output_path"
