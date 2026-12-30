#!/usr/bin/env bash
# Offline integration tests. Run: bash scripts/test-install-latest.sh
# Requires Bash, jq, and the standard tools listed below. Nothing is installed.
# The real installer/tar/install/jq run only against temporary fixtures; its PATH
# contains no real curl, wget, Python, or other fallback network client.
set -uo pipefail

fail_setup() { printf '测试准备失败：%s\n' "$*" >&2; exit 1; }
for tool in bash jq env tar gzip install grep mktemp rm chmod mkdir ln cp cat cmp find dirname; do
  command -v "$tool" >/dev/null 2>&1 || {
    printf '缺少测试依赖 %s，请自行安装后重试；测试不会自动安装依赖。\n' "$tool" >&2
    exit 1
  }
done
BASH_BIN=$(command -v bash)
ENV_BIN=$(command -v env)
JQ_BIN=$(command -v jq)
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd) || exit 1
INSTALLER="$SCRIPT_DIR/../install-latest.sh"
[[ -f "$INSTALLER" ]] || fail_setup "找不到 $INSTALLER"

# Read the literal declaration as data, never source the installer. No repository
# name is baked into either the API fixture or the full raw-script URL tests.
repo=''
while IFS= read -r line; do
  if [[ "$line" == repo=\"*\" || "$line" == repo=\'*\' ]]; then
    repo=${line#*=}
    repo=${repo:1:${#repo}-2}
    break
  fi
done < "$INSTALLER"
[[ -n "$repo" ]] || fail_setup '无法读取安装脚本的 repo 字面量声明'
API_URL="https://api.github.com/repos/$repo/releases/latest"
ASSET_NAME=ett_fixture_linux_amd64.tar.gz
ASSET_URL="https://github.com/$repo/releases/download/v0.0.0-fixture/$ASSET_NAME"
RAW_SCRIPT_URL="https://raw.githubusercontent.com/$repo/main/install-latest.sh"
PROXY=https://proxy.example
PATH_PROXY="$PROXY/mirror/github"

ROOT=$(mktemp -d "${TMPDIR:-/tmp}/ett-install-tests.XXXXXXXX") || exit 1
trap 'rm -rf -- "$ROOT"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir -p "$ROOT/bin" "$ROOT/no-jq" "$ROOT/empty" "$ROOT/payload" || fail_setup mkdir

# Curated PATHs, not the host PATH with a few commands prepended. In particular,
# no-jq cannot accidentally find a system jq, and empty tests dependency-free help.
for tool in bash jq tar gzip install grep mktemp rm chmod mkdir cp cat; do
  executable=$(command -v "$tool") || fail_setup "$tool"
  [[ "$executable" == /* ]] || fail_setup "依赖必须是可执行文件的绝对路径：$tool"
  ln -s "$executable" "$ROOT/bin/$tool" || fail_setup "link $tool"
  if [[ "$tool" != jq ]]; then
    ln -s "$executable" "$ROOT/no-jq/$tool" || fail_setup "link $tool without jq"
  fi
done

{
  printf '#!%s\n' "$BASH_BIN"
  cat <<'CURL'
set -uo pipefail
url='' output='' error='' count=0
while (( $# )); do
  case "$1" in
    -o|--output|--url|--retry|--connect-timeout|--max-time|--retry-delay|--retry-max-time)
      option=$1
      if (( $# < 2 )); then error="missing value for $option"; break; fi
      case "$option" in
        -o|--output) output=$2 ;;
        --url) url=$2; count=$((count + 1)) ;;
      esac
      shift 2 ;;
    --output=*) output=${1#*=}; shift ;;
    --url=*) url=${1#*=}; count=$((count + 1)); shift ;;
    --retry=*|--connect-timeout=*|--max-time=*|--retry-delay=*|--retry-max-time=*) shift ;;
    --fail|--location|--silent|--show-error|--retry-all-errors|--retry-connrefused) shift ;;
    --*) error="unsupported fake curl option: $1"; break ;;
    -*)
      flags=${1#-}
      if [[ -z "$flags" || "$flags" == *[!fLsS]* ]]; then
        error="unsupported fake curl option: $1"; break
      fi
      shift ;;
    *) url=$1; count=$((count + 1)); shift ;;
  esac
done
# Record even rejected invocations, so forbidden requests cannot go unnoticed.
printf '%s\n' "${url:-<missing URL>}" >> "$FIXTURE_REQUESTS"
role=''
if [[ -z "$error" ]]; then
  if (( count != 1 )); then error='expected exactly one URL'
  elif [[ "$url" == "$FIXTURE_API" ]]; then role=api
  elif [[ "$url" == "$FIXTURE_ASSET" ]]; then role=asset
  else error="not an allowed offline fixture URL: $url"
  fi
fi
if [[ -n "$error" ]]; then
  printf '%s\n' "$error" >> "$FIXTURE_VIOLATIONS"
  printf '%s\n' "$error" >&2
  exit 97
fi
if [[ "$FIXTURE_FAIL" == "$role" ]]; then
  printf 'offline fixture: simulated curl failure for %s\n' "$role" >&2
  exit 22
fi
if [[ "$role" == api ]]; then source=$FIXTURE_RELEASE; else source=$FIXTURE_ARCHIVE; fi
if [[ -n "$output" ]]; then cp -- "$source" "$output"; else cat -- "$source"; fi
CURL
} > "$ROOT/bin/curl" || fail_setup 'write fake curl'
{
  printf '#!%s\n' "$BASH_BIN"
  cat <<'UNAME'
case "$*" in
  -s) printf 'Linux\n' ;;
  -m) printf 'x86_64\n' ;;
  *) printf 'unexpected uname arguments\n' >&2; exit 2 ;;
esac
UNAME
} > "$ROOT/bin/uname" || fail_setup 'write fake uname'
chmod 0755 "$ROOT/bin/curl" "$ROOT/bin/uname" || fail_setup chmod
for tool in curl uname; do
  ln -s "$ROOT/bin/$tool" "$ROOT/no-jq/$tool" || fail_setup "link fake $tool"
done
printf '#!/bin/sh\nprintf "%%s\\n" "ett offline fixture"\n' > "$ROOT/payload/ett"
chmod 0755 "$ROOT/payload/ett" || fail_setup 'chmod fixture'
tar -czf "$ROOT/archive.tar.gz" -C "$ROOT/payload" ett || fail_setup 'build archive'
printf 'ett offline fixture\n' > "$ROOT/expected-smoke"

TOTAL=0 FAILED=0
# Each test gets fresh request logs, home, TMPDIR and install destination.
run_case() {
  local name=$1
  shift
  TOTAL=$((TOTAL + 1))
  CASE_DIR="$ROOT/case-$TOTAL"
  mkdir -p "$CASE_DIR/home" "$CASE_DIR/tmp" || fail_setup 'mkdir case'
  : > "$CASE_DIR/requests"
  : > "$CASE_DIR/violations"
  : > "$CASE_DIR/expected-requests"
  ENV_SET=0 ENV_PROXY='' PREFIX='' ALREADY_PROXIED=0 FAILURE='' TOOLS=bin STATUS=0
  if "$@"; then
    printf 'ok %d - %s\n' "$TOTAL" "$name"
  else
    FAILED=$((FAILED + 1))
    printf 'not ok %d - %s (installer exit %s)\n' "$TOTAL" "$name" "$STATUS" >&2
    for log in stdout stderr requests violations; do
      printf '%s:\n' "$log" >&2
      if [[ -f "$CASE_DIR/$log" ]]; then cat "$CASE_DIR/$log" >&2; fi
    done
  fi
}

run_installer() {
  local api=$API_URL asset=$ASSET_URL release_asset=$ASSET_URL
  local -a environment runner
  if [[ -n "$PREFIX" ]]; then api="$PREFIX/$api"; asset="$PREFIX/$asset"; fi
  if (( ALREADY_PROXIED )); then release_asset=$asset; fi
  "$JQ_BIN" -n --arg name "$ASSET_NAME" --arg url "$release_asset" \
    '{tag_name:"v0.0.0-fixture", assets:[{name:$name, browser_download_url:$url}]}' \
    > "$CASE_DIR/release.json" || fail_setup 'build Release JSON'
  environment=("$ENV_BIN" -i "PATH=$ROOT/$TOOLS" "HOME=$CASE_DIR/home"
    "TMPDIR=$CASE_DIR/tmp" LANG=C LC_ALL=C
    "ETT_INSTALL_DIR=$CASE_DIR/destination" "EASYTIER_TUI_INSTALL_DIR=$CASE_DIR/destination"
    "FIXTURE_REQUESTS=$CASE_DIR/requests" "FIXTURE_VIOLATIONS=$CASE_DIR/violations"
    "FIXTURE_API=$api" "FIXTURE_ASSET=$asset" "FIXTURE_RELEASE=$CASE_DIR/release.json"
    "FIXTURE_ARCHIVE=$ROOT/archive.tar.gz" "FIXTURE_FAIL=$FAILURE")
  if (( ENV_SET )); then environment+=("ETT_GITHUB_PROXY=$ENV_PROXY"); fi
  # Keep the runner array nonempty: Bash 3.2 with nounset rejects expansion
  # of an empty array (notably on macOS, where timeout is usually absent).
  runner=("${environment[@]}" "$BASH_BIN" --noprofile --norc "$INSTALLER" "$@")
  # Use a watchdog when available, without making nonstandard timeout a dependency.
  if command -v timeout >/dev/null 2>&1; then
    runner=("$(command -v timeout)" 10 "${runner[@]}")
  fi
  if (cd "$CASE_DIR" && "${runner[@]}") \
      > "$CASE_DIR/stdout" 2> "$CASE_DIR/stderr"; then
    STATUS=0
  else
    STATUS=$?
  fi
}

check_requests() {
  : > "$CASE_DIR/expected-requests"
  if (( $# )); then printf '%s\n' "$@" > "$CASE_DIR/expected-requests"; fi
  cmp -s "$CASE_DIR/expected-requests" "$CASE_DIR/requests" || {
    printf '请求不符合预期；预期：\n' >&2
    cat "$CASE_DIR/expected-requests" >&2
    return 1
  }
  [[ ! -s "$CASE_DIR/violations" ]] || return 1
}
check_absent() { [[ ! -e "$CASE_DIR/destination/ett" && ! -L "$CASE_DIR/destination/ett" ]]; }
check_success() {
  local api=$API_URL asset=$ASSET_URL binary="$CASE_DIR/destination/ett"
  [[ "$STATUS" == 0 ]] || return 1
  if [[ -n "$PREFIX" ]]; then api="$PREFIX/$api"; asset="$PREFIX/$asset"; fi
  check_requests "$api" "$asset" || return 1
  [[ -f "$binary" && ! -L "$binary" ]] || return 1
  cmp -s "$ROOT/payload/ett" "$binary" || return 1
  [[ "$(find "$binary" -prune -type f -perm 0755 -print)" == "$binary" ]] || return 1
  # Only execute after verifying the installed bytes are our harmless fixture.
  "$ENV_BIN" -i "PATH=$ROOT/bin" "HOME=$CASE_DIR/home" "$binary" \
    > "$CASE_DIR/smoke" 2> "$CASE_DIR/smoke-stderr" || return 1
  cmp -s "$ROOT/expected-smoke" "$CASE_DIR/smoke" || return 1
}
check_rejected() {
  check_requests || return 1
  [[ "$STATUS" != 0 && "$STATUS" != 124 ]] || return 1
  check_absent || return 1
  [[ -s "$CASE_DIR/stdout" || -s "$CASE_DIR/stderr" ]] || return 1
}

success() { run_installer "$@"; check_success; }
with_prefix() { PREFIX=$1; shift; success "$@"; }
with_env() { ENV_SET=1; ENV_PROXY=$1; PREFIX=$2; shift 2; success "$@"; }
invalid() { run_installer "$@"; check_rejected; }
invalid_env() { ENV_SET=1; ENV_PROXY=$1; run_installer; check_rejected; }
help_without_dependencies() {
  TOOLS=empty
  run_installer --help
  check_requests || return 1
  [[ "$STATUS" == 0 ]] || return 1
  check_absent || return 1
  grep -q -- '--proxy' "$CASE_DIR/stdout" || return 1
}
missing_jq() {
  TOOLS=no-jq
  run_installer
  check_rejected || return 1
  grep -qi 'jq' "$CASE_DIR/stderr" || return 1
  grep -q '自行安装' "$CASE_DIR/stderr" || return 1
}
request_failure() {
  PREFIX=$1 FAILURE=$2
  run_installer --proxy "$PREFIX"
  if [[ "$FAILURE" == api ]]; then check_requests "$PREFIX/$API_URL" || return 1
  else check_requests "$PREFIX/$API_URL" "$PREFIX/$ASSET_URL" || return 1
  fi
  [[ "$STATUS" != 0 && "$STATUS" != 124 ]] || return 1
  check_absent || return 1
  grep -q 'simulated curl failure' "$CASE_DIR/stderr" || return 1
}
already_proxied() { PREFIX=$1 ALREADY_PROXIED=1; success --proxy "$PREFIX"; }

run_case 'default direct download' success
run_case 'empty environment means direct' with_env '' ''
run_case 'help works with no external dependencies' help_without_dependencies
run_case 'missing jq explains manual installation before any request' missing_jq
for prefix in "$PROXY" http://proxy.example "$PATH_PROXY" https://proxy.example:8443/cache; do
  run_case "prefix: $prefix" with_prefix "$prefix" --proxy "$prefix"
done
run_case '--proxy=URL' with_prefix "$PATH_PROXY" "--proxy=$PATH_PROXY"
for prefix in "$PROXY" "$PATH_PROXY"; do
  for suffix in / ///; do
    run_case "normalize $prefix$suffix" with_prefix "$prefix" --proxy "$prefix$suffix"
  done
  run_case "full proxied script: $prefix" with_prefix "$prefix" --proxy "$prefix/$RAW_SCRIPT_URL"
  run_case "already proxied asset: $prefix" already_proxied "$prefix"
  for failure in api asset; do
    run_case "no direct fallback on $failure failure: $prefix" request_failure "$prefix" "$failure"
  done
done
run_case 'full direct raw script URL' success --proxy "$RAW_SCRIPT_URL"
run_case 'environment prefix' with_env "$PATH_PROXY" "$PATH_PROXY"
run_case 'environment trailing slash' with_env "$PATH_PROXY/" "$PATH_PROXY"
run_case 'environment full proxied script URL' with_env "$PATH_PROXY/$RAW_SCRIPT_URL" "$PATH_PROXY"
run_case 'environment direct raw script URL' with_env "$RAW_SCRIPT_URL" ''
run_case 'CLI overrides environment' with_env https://env-proxy.example "$PATH_PROXY" --proxy "$PATH_PROXY"
run_case 'CLI equals overrides environment' with_env https://env-proxy.example "$PATH_PROXY" "--proxy=$PATH_PROXY"
run_case 'CLI overrides invalid environment' with_env 'not a URL' "$PROXY" --proxy "$PROXY"
run_case 'explicit empty argument disables env proxy' with_env "$PROXY" '' --proxy ''
run_case 'explicit empty equals disables env proxy' with_env "$PROXY" '' --proxy=
run_case 'explicit empty overrides invalid environment' with_env 'not a URL' '' --proxy=
run_case 'direct raw script CLI disables env proxy' with_env "$PROXY" '' --proxy "$RAW_SCRIPT_URL"
run_case 'missing proxy argument' invalid --proxy
run_case 'unknown option' invalid --unknown
run_case 'unexpected positional argument' invalid unexpected
run_case 'unknown option following valid proxy' invalid --proxy "$PROXY" --unknown
run_case 'positional argument following valid proxy' invalid "--proxy=$PROXY" unexpected

invalid_proxies=(
  proxy.example //proxy.example ftp://proxy.example file:///tmp/proxy
  http:// https:///missing-host https://:443 'https://?query'
  https://user@proxy.example 'https://user:pass@proxy.example' https://@proxy.example
  "$PROXY?token=value" "$PROXY?" "$PROXY#fragment" "$PROXY#"
  " $PROXY" "$PROXY " 'https://proxy.ex ample' "$PROXY/bad path"
  "$PROXY/"$'\ttab' "$PROXY/"$'\nnewline' "$PROXY/"$'\rreturn'
  "$PROXY/"$'\001control' "$PROXY/"$'\177delete'
  'https:\proxy.example' "$PROXY\\path" 'https://proxy.example\@other.example'
  https://proxy.example:abc https://proxy.example:-1 https://proxy.example:65536
  https://proxy.example:443:80 'https://[::1'
  "$PROXY/https://other.example/install-latest.sh"
  "$PROXY/https://github.com/$repo/install-latest.sh"
  "$PROXY/https://raw.githubusercontent.com"
  "$PROXY/https://another-proxy.example/$RAW_SCRIPT_URL"
  "$PROXY/http://other.example/archive.tar.gz"
)
for value in "${invalid_proxies[@]}"; do
  printf -v label '%q' "$value"
  run_case "invalid --proxy argument: $label" invalid --proxy "$value"
  run_case "invalid --proxy= argument: $label" invalid "--proxy=$value"
  run_case "invalid environment: $label" invalid_env "$value"
done

printf '\n结果：%d 个用例，%d 通过，%d 失败（全程离线）。\n' "$TOTAL" "$((TOTAL - FAILED))" "$FAILED"
(( FAILED == 0 ))
