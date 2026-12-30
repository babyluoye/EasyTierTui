#!/usr/bin/env bash
set -euo pipefail

repo="babyluoye/EasyTierTui"
api_url="https://api.github.com/repos/${repo}/releases/latest"
install_dir="${ETT_INSTALL_DIR:-${EASYTIER_TUI_INSTALL_DIR:-$HOME/.local/bin}}"
proxy_input="${ETT_GITHUB_PROXY:-}"

usage() {
  printf '%s\n' \
    '用法：bash install-latest.sh [--proxy URL]' \
    '' \
    '  --proxy URL   GitHub 反向代理前缀，或经过该代理的完整 install-latest.sh 地址。' \
    '  -h, --help    显示帮助。' \
    '' \
    '也可设置 ETT_GITHUB_PROXY；命令行参数优先，空值表示直连。' \
    '安装目录可通过 ETT_INSTALL_DIR 设置。'
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --proxy)
      if [[ $# -lt 2 ]]; then
        echo "错误：--proxy 需要代理前缀或完整脚本地址。" >&2
        exit 1
      fi
      proxy_input="$2"
      shift 2
      ;;
    --proxy=*) proxy_input="${1#*=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *)
      echo "错误：未知参数：$1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

for dependency in curl jq tar grep mktemp chmod mkdir install rm uname; do
  if ! command -v "$dependency" >/dev/null 2>&1; then
    echo "错误：缺少依赖 $dependency，请通过系统包管理器自行安装后重试。" >&2
    exit 1
  fi
done

proxy_error() {
  echo "错误：无效的 GitHub 反向代理：$1" >&2
  return 1
}

validate_proxy_url() {
  local value="$1" rest authority port=""
  local host_pattern='^([a-zA-Z0-9._-]+)(:([0-9]+))?$'
  local ipv6_pattern='^\[([[:xdigit:]:.]+)\](:([0-9]+))?$'
  if [[ "$value" == *[[:space:][:cntrl:]]* || "$value" == *\\* || "$value" == *'?'* || "$value" == *'#'* ]]; then
    proxy_error '地址不能包含空白、控制字符、反斜杠、查询参数或片段。'
    return 1
  fi
  case "$value" in
    http://*|https://*) rest="${value#*://}" ;;
    *) proxy_error '请使用包含主机名的 http:// 或 https:// 地址。'; return 1 ;;
  esac
  authority="${rest%%/*}"
  if [[ "$authority" == *@* ]]; then
    proxy_error '地址不能包含用户名或密码。'
    return 1
  fi
  if [[ "$authority" =~ $host_pattern ]]; then
    port="${BASH_REMATCH[3]:-}"
  elif [[ "$authority" =~ $ipv6_pattern && "${BASH_REMATCH[1]}" == *:* ]]; then
    port="${BASH_REMATCH[3]:-}"
  else
    proxy_error '主机名或端口格式不正确。'
    return 1
  fi
  if [[ -n "$port" ]]; then
    while [[ ${#port} -gt 1 && "$port" == 0* ]]; do port="${port#0}"; done
    if [[ ${#port} -gt 5 ]] || (( 10#$port < 1 || 10#$port > 65535 )); then
      proxy_error '端口必须在 1–65535 之间。'
      return 1
    fi
  fi
}

normalize_proxy() {
  local value="$1" source marker='/https://raw.githubusercontent.com/'
  if [[ -z "$value" ]]; then
    return 0
  fi
  validate_proxy_url "$value" || return 1
  while [[ "$value" == */ ]]; do value="${value%/}"; done
  case "$value" in
    *"$marker"*)
      source="${value#*"$marker"}"
      value="${value%%"$marker"*}"
      if [[ "$source" != */install-latest.sh || "$source" == *://* ]]; then
        proxy_error '完整脚本地址必须指向 raw.githubusercontent.com 上的 install-latest.sh。'
        return 1
      fi
      ;;
    https://raw.githubusercontent.com/*/install-latest.sh)
      return 0 # A direct script URL has no reverse-proxy prefix.
      ;;
  esac
  while [[ "$value" == */ ]]; do value="${value%/}"; done
  if [[ "$value" == *'/https://'* || "$value" == *'/http://'* ]]; then
    proxy_error '不支持此嵌套 URL；请传入代理前缀或完整的 raw 脚本地址。'
    return 1
  fi
  validate_proxy_url "$value" || return 1
  printf '%s\n' "$value"
}

github_proxy="$(normalize_proxy "$proxy_input")" || exit 1

proxy_url() {
  if [[ -z "$github_proxy" ]]; then
    printf '%s\n' "$1"
  else
    case "$1" in
      "$github_proxy/"*) printf '%s\n' "$1" ;;
      *) printf '%s/%s\n' "$github_proxy" "$1" ;;
    esac
  fi
}

api_url="$(proxy_url "$api_url")"
if [[ -n "$github_proxy" ]]; then
  echo "使用 GitHub 反向代理：$github_proxy"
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
asset_url="$(jq -er --arg suffix "_${release_os}_${release_arch}.tar.gz" '
  first(
    .assets[]?
    | select(.name | strings | startswith("ett_") and endswith($suffix))
    | .browser_download_url
  )
  | strings
  | select(length > 0)
' <<<"$release_json")" || {
  echo "错误：无法解析 Release 信息，或未找到 ${release_os}/${release_arch} 的有效 EasyTierTui 安装包。" >&2
  exit 1
}

if [[ "$asset_url" != https://* && "$asset_url" != http://* ]] ||
   [[ "$asset_url" == *[[:space:][:cntrl:]]* || "$asset_url" == *\\* ]]; then
  echo "错误：Release 资产没有有效的 HTTP(S) 下载地址。" >&2
  exit 1
fi

work_dir="$(mktemp -d)"
trap 'rm -rf "$work_dir"' EXIT
archive="$work_dir/release.tar.gz"
temporary_binary="$work_dir/ett"

echo "正在下载最新版本（${release_os}/${release_arch}）..."
curl -fL --retry 3 --connect-timeout 15 "$(proxy_url "$asset_url")" -o "$archive"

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
