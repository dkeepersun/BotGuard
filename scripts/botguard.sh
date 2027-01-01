#!/usr/bin/env bash
# BotGuard 服务管理：编译、启停、迁移、日志，以及安装 systemd 服务（Linux）或 launchd 服务（macOS）。
# 装了服务后，start/stop/restart/status/logs 都转给 systemctl/journalctl 或 launchctl，
# 不会和它们拉起的进程重复启动；没装时用 nohup 在后台运行，日志写 logs/。
# 要兼容 macOS 自带的 bash 3.2：不用关联数组、mapfile 等 bash 4 特性，也不用 GNU 专有参数。
# 同一个脚本既用于源码目录（build/rebuild/update），也随 GitHub Release 发布包分发（upgrade）。
# 说明见 docs/deploy.md。
set -euo pipefail
# cron 等环境的 PATH 里没有 sbin，而 runuser、systemctl 可能在那里。
PATH="$PATH:/usr/local/sbin:/usr/sbin:/sbin"

# 安装脚本会把 botguard 命令链接到这里，先解开链接再定位程序目录（旧版 macOS 的 readlink 没有 -f）。
resolve_path() {
  local p="$1" dir
  while [[ -L "$p" ]]; do
    dir="$(cd "$(dirname "$p")" && pwd)"
    p="$(readlink "$p")"
    [[ "$p" == /* ]] || p="$dir/$p"
  done
  echo "$p"
}
SCRIPT_PATH="$(resolve_path "${BASH_SOURCE[0]}")"
SCRIPT_DIR="$(cd "$(dirname "$SCRIPT_PATH")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
BIN_DIR="$ROOT_DIR/bin"
LOG_DIR="$ROOT_DIR/logs"
TEMPLATE_FILE="$ROOT_DIR/deploy/systemd/botguard.service.tmpl"
UNIT_DIR=/etc/systemd/system
RELEASE_BASE="${BOTGUARD_RELEASE_BASE:-https://github.com/dkeepersun/BotGuard/releases}"
# 维护者可在此固定官方发布公钥（<key_id>:<base64>，多把用逗号分隔）；
# 也可通过环境变量 BOTGUARD_RELEASE_PUBKEY 或 /etc/botguard/release-pubkey 配置。
DEFAULT_RELEASE_PUBKEY="rel2027:+Cow9yC+PZa9GTKjUCmddh5vm6M5bkzehi6x/NZzWwk="
OS="$(uname -s)"
# init 生成的配置和 SQLite 数据目录。Linux 是系统级安装；macOS 按当前用户安装，
# 都放在程序目录里，服务注册为 launchd 的 LaunchAgent（登录后自动运行）。
if [[ "$OS" == Darwin ]]; then
  ETC_DIR="$ROOT_DIR/etc"
  DATA_DIR="$ROOT_DIR/data"
else
  ETC_DIR=/etc/botguard
  DATA_DIR=/var/lib/botguard
fi
# systemd 服务（例如 botguard-update）里没有 HOME。
AGENT_DIR="${HOME:-}/Library/LaunchAgents"
PLIST_TEMPLATE="$ROOT_DIR/deploy/launchd/botguard.plist.tmpl"

# 有 go.mod 是源码目录；发布包里只有编译好的二进制和 VERSION 文件。
if [[ -f "$ROOT_DIR/go.mod" ]]; then
  FROM_SOURCE=1
else
  FROM_SOURCE=0
fi

# 备份目录。没有 init 过的源码目录（本机开发）放在程序目录里。
if [[ "$OS" != Darwin && -f "$ETC_DIR/gateway.yaml" ]]; then
  BACKUP_DIR="${BOTGUARD_BACKUP_DIR:-/var/backups/botguard}"
else
  BACKUP_DIR="${BOTGUARD_BACKUP_DIR:-$ROOT_DIR/backups}"
fi
KEEP_AUTO_BACKUPS=5
UPGRADE_MARK="$ROOT_DIR/.upgrade-pending"

# gateway 先启动、后停止：admin-web 会检查 gateway 的 /readyz。
ALL_SERVICES="gateway admin-web"

# 用 init 生成的配置（Linux 的 /etc/botguard，macOS 的程序目录 etc/）；没有时是本机开发，
# 用仓库里的 configs/ 和 .env。
if [[ -z "${BOTGUARD_CONF_DIR:-}" ]]; then
  if [[ -f "$ETC_DIR/gateway.yaml" ]]; then
    BOTGUARD_CONF_DIR="$ETC_DIR"
  else
    BOTGUARD_CONF_DIR="$ROOT_DIR/configs"
  fi
fi
if [[ -z "${BOTGUARD_ENV_FILE:-}" ]]; then
  if [[ -e "$ETC_DIR/botguard.env" ]]; then
    BOTGUARD_ENV_FILE="$ETC_DIR/botguard.env"
  else
    BOTGUARD_ENV_FILE="$ROOT_DIR/.env"
  fi
fi

# macOS 按当前用户安装，不需要 sudo。
SUDO=""
if [[ "$OS" != Darwin && "$(id -u)" -ne 0 ]] && command -v sudo >/dev/null 2>&1; then
  SUDO="sudo"
fi

usage() {
  cat <<USAGE
用法: scripts/botguard.sh <命令> [服务]

服务: gateway | admin-web | all（默认 all）

命令:
  start [服务]          启动；二进制不存在时先编译
  stop [服务]           停止
  restart [服务]        重启，不重新编译
  rebuild [服务]        源码目录：编译 → 迁移库结构 → 重启
  update [服务]         源码目录：git pull --ff-only → 编译 → 备份 → 迁移 → 重启 → 确认可用
  build [服务]          源码目录：只编译到 bin/（同时编译 botguard-ctl）
  upgrade [版本]        发布包：下载 GitHub Release（默认最新版）→ 校验 → 备份 → 替换 → 迁移 → 重启 → 确认可用
  finish-upgrade        接着做没有完成的升级（备份、迁移或启动失败，处理好之后执行）
  backup                备份 SQLite 数据库和配置到 ${BACKUP_DIR}，服务不用停
  restore [备份] [--with-config] [--no-start] [-y]
                        从备份恢复数据库（会停止服务）；不带参数时列出备份。
                        --with-config 同时恢复配置和密钥，--no-start 恢复后不启动
  migrate               执行 botguard-ctl migrate up
  ctl <参数...>          加载环境变量后执行 botguard-ctl，例如 ctl admin create -username admin
                        装了 systemd 服务时以服务的运行用户执行（SQLite 文件属于它）
  status [服务]         运行状态、PID 和 /readyz
  logs <服务> [-n 行数] [-f]
  run <服务>            在前台运行（launchd 服务用它启动，也可用于调试）
  init [-y] [--user 用户] [--public-endpoint 地址] [--listen 地址]
                        生成配置：$ETC_DIR 下的配置和密钥、$DATA_DIR 数据目录；
                        Linux 上还会创建运行用户。已有的文件不覆盖，只改参数指定的项
  install-systemd [--user 用户] [--group 组] [--no-start]
                        Linux：安装 systemd 服务并设为开机自启，默认装完立即（重新）启动
  uninstall-systemd     停止、禁用并删除 systemd 服务（不删二进制、配置和日志）
  self-update           执行管理后台提交的升级请求；由 botguard-update.service 以 root 调用，不要手动执行
  install-launchd [--no-start]
                        macOS：安装 launchd 服务（当前用户登录后自动运行），默认立即（重新）启动
  uninstall-launchd     停止并删除 launchd 服务（不删二进制、配置和日志）

当前配置:
  配置目录  $BOTGUARD_CONF_DIR
  环境变量  $BOTGUARD_ENV_FILE

环境变量:
  BOTGUARD_CONF_DIR       gateway.yaml / admin-web.yaml 所在目录
  BOTGUARD_ENV_FILE       密钥与 DSN 文件（KEY='value' 格式，不写 export）
  BOTGUARD_BACKUP_DIR     备份目录，默认 $BACKUP_DIR
  BOTGUARD_SKIP_BACKUP=1  update/upgrade 时跳过备份
  BOTGUARD_SKIP_MIGRATE=1 rebuild/update/upgrade 时跳过迁移
  BOTGUARD_RELEASE_BASE   upgrade 的下载地址，默认 $RELEASE_BASE
  BOTGUARD_RELEASE_PUBKEY upgrade 校验 checksums.txt.sig 的 Ed25519 公钥（id:base64，或写在 $ETC_DIR/release-pubkey）
  BOTGUARD_REQUIRE_SIGNATURE=1
                          upgrade 时强制要求校验发布签名
  GO_BUILD_FLAGS          额外的 go build 参数
USAGE
}

die() {
  echo "错误: $*" >&2
  exit 1
}

# ---------- 公共 ----------

parse_services() {
  case "${1:-all}" in
    all) echo "$ALL_SERVICES" ;;
    gateway | admin-web) echo "$1" ;;
    *) die "未知服务: $1（可选 gateway、admin-web、all）" ;;
  esac
}

reverse_words() {
  local out="" w
  for w in $1; do out="$w $out"; done
  echo "$out"
}

unit_name() {
  echo "botguard-$1"
}

uses_systemd() {
  command -v systemctl >/dev/null 2>&1 && [[ -f "$UNIT_DIR/$(unit_name "$1").service" ]]
}

# ---------- launchd（macOS） ----------

launchd_label() { echo "com.botguard.$1"; }
plist_file() { echo "$AGENT_DIR/$(launchd_label "$1").plist"; }
launchd_domain() { echo "gui/$(id -u)"; }
launchd_target() { echo "$(launchd_domain)/$(launchd_label "$1")"; }

uses_launchd() {
  [[ "$OS" == Darwin && -f "$(plist_file "$1")" ]]
}

launchd_loaded() {
  launchctl print "$(launchd_target "$1")" >/dev/null 2>&1
}

launchd_start() {
  if launchd_loaded "$1"; then
    launchctl kickstart "$(launchd_target "$1")"
  else
    launchctl bootstrap "$(launchd_domain)" "$(plist_file "$1")"
  fi
}

launchd_restart() {
  if launchd_loaded "$1"; then
    launchctl kickstart -k "$(launchd_target "$1")"
  else
    launchctl bootstrap "$(launchd_domain)" "$(plist_file "$1")"
  fi
}

# bootout 发出 SIGTERM 就返回，不等进程退出；等它真正退出，紧接着的 start 才不会
# 撞上还没释放的端口，uninstall 返回时服务也确实停了。
launchd_stop() {
  local pid
  launchd_loaded "$1" || return 0
  pid="$(launchd_field "$1" pid)"
  launchctl bootout "$(launchd_target "$1")" 2>/dev/null || true
  [[ -n "$pid" ]] || return 0
  for _ in $(seq 1 40); do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.5
  done
  echo "警告: ${1}（PID ${pid}）20 秒内没有退出" >&2
}

# launchctl print 里的 "state = running" 和 "pid = 123"。
launchd_field() {
  launchctl print "$(launchd_target "$1")" 2>/dev/null | awk -v k="$2" '$1 == k && $2 == "=" { print $3; exit }'
}

conf_file() {
  echo "$BOTGUARD_CONF_DIR/$1.yaml"
}

# 从 yaml 顶层读 Host/Port，拼出本机能访问的地址。
service_url() {
  local file host port
  file="$(conf_file "$1")"
  [[ -f "$file" ]] || return 1
  # yaml 的值可以带引号，文件也可能是 Windows 换行。
  host="$(awk '/^Host:/{print $2; exit}' "$file" | tr -d "\"'\r")"
  port="$(awk '/^Port:/{print $2; exit}' "$file" | tr -d "\"'\r")"
  [[ -n "$port" ]] || return 1
  case "$host" in "" | 0.0.0.0 | "::") host=127.0.0.1 ;; esac
  echo "http://$host:$port"
}

# 把环境变量文件导入当前 shell；文件只有 root 可读时借 sudo 读取。
load_env() {
  [[ -e "$BOTGUARD_ENV_FILE" ]] || die "环境变量文件不存在: $BOTGUARD_ENV_FILE"
  set -a
  if [[ -r "$BOTGUARD_ENV_FILE" ]]; then
    # shellcheck disable=SC1090
    . "$BOTGUARD_ENV_FILE"
  elif [[ -n "$SUDO" ]]; then
    # shellcheck disable=SC1090
    . <($SUDO cat "$BOTGUARD_ENV_FILE")
  else
    set +a
    die "没有权限读取 $BOTGUARD_ENV_FILE"
  fi
  set +a
}

# ---------- 编译 ----------

require_go() {
  if ! command -v go >/dev/null 2>&1 && [[ -x /usr/local/go/bin/go ]]; then
    PATH="/usr/local/go/bin:$PATH"
  fi
  command -v go >/dev/null 2>&1 || die "找不到 go 命令"
}

build_one() {
  local name="$1" tmp flags=()
  # 不是 git 仓库（或仓库属主不同）时 go build 取不到 VCS 信息会直接失败。
  if ! git -C "$ROOT_DIR" rev-parse --git-dir >/dev/null 2>&1; then
    flags+=(-buildvcs=false)
  fi
  tmp="$BIN_DIR/.$name.$$"
  echo "编译 $name ..."
  # 先写临时文件再改名，运行中的进程不受影响，编译失败也不会留下半个二进制。
  # shellcheck disable=SC2086
  if ! (cd "$ROOT_DIR" && go build -trimpath ${flags[@]+"${flags[@]}"} ${GO_BUILD_FLAGS:-} -o "$tmp" "./cmd/$name"); then
    rm -f "$tmp"
    die "编译 $name 失败，运行中的服务没有改动"
  fi
  chmod 0755 "$tmp"
  mv -f "$tmp" "$BIN_DIR/$name"
}

build() {
  local svc
  [[ "$FROM_SOURCE" -eq 1 ]] || die "这是发布包，没有源码，不能编译；升级用 scripts/botguard.sh upgrade [版本]"
  require_go
  mkdir -p "$BIN_DIR"
  for svc in $1; do build_one "$svc"; done
  build_one botguard-ctl
}

ensure_built() {
  local svc missing=""
  for svc in $1; do
    [[ -x "$BIN_DIR/$svc" ]] || missing="$missing $svc"
  done
  if [[ -n "$missing" ]]; then build "$missing"; fi
}

# systemd 服务的运行用户；没装服务时返回失败。
service_user() {
  local unit user
  unit="$UNIT_DIR/$(unit_name gateway).service"
  [[ -f "$unit" ]] || return 1
  user="$(awk -F= '/^User=/{print $2; exit}' "$unit")"
  [[ -n "$user" ]] || return 1
  echo "$user"
}

# botguard-ctl 和服务用同一个 SQLite 文件：以服务的运行用户执行，root 不会留下
# 服务读写不了的文件；工作目录和服务一致，相对路径的数据库指向同一个文件。
run_ctl() {
  local user vars
  cd "$ROOT_DIR"
  user="$(service_user 2>/dev/null || true)"
  if [[ -z "$user" || "$user" == "$(id -un)" ]]; then
    "$BIN_DIR/botguard-ctl" "$@"
  elif [[ "$(id -u)" -eq 0 ]]; then
    # runuser 不加 -l 时保留环境变量。
    runuser -u "$user" -- "$BIN_DIR/botguard-ctl" "$@"
  elif [[ -n "$SUDO" ]]; then
    vars="$(compgen -e | grep '^BOTGUARD_' | paste -sd, -)"
    $SUDO ${vars:+--preserve-env="$vars"} -u "$user" -- "$BIN_DIR/botguard-ctl" "$@"
  else
    die "服务以 $user 运行，需要 root 或 sudo 才能以它的身份执行 botguard-ctl"
  fi
}

migrate() {
  [[ -x "$BIN_DIR/botguard-ctl" ]] || build ""
  load_env
  echo "迁移库结构 ..."
  (run_ctl migrate up)
}

ctl() {
  [[ -x "$BIN_DIR/botguard-ctl" ]] || build ""
  load_env
  run_ctl "$@"
}

# ---------- 健康检查 ----------

wait_healthy() {
  local svc="$1" url
  command -v curl >/dev/null 2>&1 || return 0
  url="$(service_url "$svc")" || return 0
  for _ in $(seq 1 20); do
    if curl -fsS --noproxy '*' -m 2 "$url/healthz" >/dev/null 2>&1; then
      echo "$svc 已就绪: $url"
      return 0
    fi
    sleep 1
  done
  echo "警告: $svc 20 秒内没有响应 $url/healthz，查看日志: scripts/botguard.sh logs $svc -n 50" >&2
  return 1
}

# 升级和恢复之后用它确认：/healthz 只说明进程在，数据库连不上或库结构落后要看 /readyz。
wait_ready() {
  local svc="$1" url body=""
  command -v curl >/dev/null 2>&1 || {
    echo "警告: 没有 curl，不能确认 $svc 是否就绪" >&2
    return 0
  }
  url="$(service_url "$svc")" || {
    echo "读不到 $svc 的端口: $(conf_file "$svc")" >&2
    return 1
  }
  for _ in $(seq 1 "${BOTGUARD_READY_TIMEOUT:-60}"); do
    body="$(curl -s --noproxy '*' -m 3 "$url/readyz" 2>/dev/null || true)"
    if [[ "$body" == *'"ready"'* ]]; then return 0; fi
    sleep 1
  done
  echo "$svc 没有就绪: $url/readyz → ${body:-（无响应）}" >&2
  return 1
}

all_ready() {
  local svc rc=0
  for svc in $1; do wait_ready "$svc" || rc=1; done
  return "$rc"
}

readyz() {
  local url body
  command -v curl >/dev/null 2>&1 || return 0
  url="$(service_url "$1")" || return 0
  body="$(curl -s --noproxy '*' -m 2 "$url/readyz" 2>/dev/null || true)"
  echo "  /readyz  $url → ${body:-（无响应）}"
}

# ---------- 前台脚本方式（未安装 systemd 服务时） ----------

pid_file() { echo "$LOG_DIR/$1.pid"; }
log_file() { echo "$LOG_DIR/$1.log"; }

is_our_pid() {
  local pid="$1" svc="$2" args
  [[ "$pid" =~ ^[0-9]+$ ]] || return 1
  kill -0 "$pid" 2>/dev/null || return 1
  args="$(ps -p "$pid" -o args= 2>/dev/null || true)"
  [[ "$args" == "$BIN_DIR/$svc "* || "$args" == "$BIN_DIR/$svc" ]]
}

running_pid() {
  local svc="$1" pid
  if [[ -f "$(pid_file "$svc")" ]]; then
    pid="$(cat "$(pid_file "$svc")" 2>/dev/null || true)"
    if is_our_pid "$pid" "$svc"; then
      echo "$pid"
      return 0
    fi
    rm -f "$(pid_file "$svc")"
  fi
  for pid in $(pgrep -f "^$BIN_DIR/$svc( |$)" 2>/dev/null || true); do
    if is_our_pid "$pid" "$svc"; then
      echo "$pid" > "$(pid_file "$svc")"
      echo "$pid"
      return 0
    fi
  done
  return 1
}

manual_start() {
  local svc="$1" pid conf
  mkdir -p "$LOG_DIR"
  if pid="$(running_pid "$svc")"; then
    echo "$svc 已在运行 (PID $pid)"
    return 0
  fi
  conf="$(conf_file "$svc")"
  [[ -f "$conf" ]] || die "配置文件不存在: $conf"
  echo "启动 $svc ..."
  (
    load_env
    cd "$ROOT_DIR"
    if command -v setsid >/dev/null 2>&1; then
      setsid "$BIN_DIR/$svc" -f "$conf" >> "$(log_file "$svc")" 2>&1 < /dev/null &
    else
      nohup "$BIN_DIR/$svc" -f "$conf" >> "$(log_file "$svc")" 2>&1 < /dev/null &
    fi
    echo "$!" > "$(pid_file "$svc")"
  )
  sleep 1
  if ! pid="$(running_pid "$svc")"; then
    echo "错误: $svc 启动失败，最近日志:" >&2
    tail -n 20 "$(log_file "$svc")" >&2 || true
    return 1
  fi
  echo "$svc 已启动 (PID $pid)，日志 $(log_file "$svc")"
  wait_healthy "$svc" || true
}

manual_stop() {
  local svc="$1" pid
  if ! pid="$(running_pid "$svc")"; then
    echo "$svc 未运行"
    return 0
  fi
  echo "停止 $svc (PID $pid) ..."
  kill "$pid" 2>/dev/null || true
  for _ in $(seq 1 20); do
    if ! kill -0 "$pid" 2>/dev/null; then
      rm -f "$(pid_file "$svc")"
      echo "$svc 已停止"
      return 0
    fi
    sleep 1
  done
  echo "$svc 20 秒内没有退出，强制结束"
  kill -9 "$pid" 2>/dev/null || true
  rm -f "$(pid_file "$svc")"
}

# ---------- 对外命令 ----------

start() {
  local svc
  ensure_built "$1"
  for svc in $1; do
    if uses_systemd "$svc"; then
      # 连续失败达到次数限制后，要先清掉计数才能再启动。
      $SUDO systemctl reset-failed "$(unit_name "$svc")" >/dev/null 2>&1 || true
      $SUDO systemctl start "$(unit_name "$svc")"
      wait_healthy "$svc" || true
    elif uses_launchd "$svc"; then
      launchd_start "$svc"
      wait_healthy "$svc" || true
    else
      manual_start "$svc"
    fi
  done
}

stop() {
  local svc
  for svc in $(reverse_words "$1"); do
    if uses_systemd "$svc"; then
      $SUDO systemctl stop "$(unit_name "$svc")"
      echo "$svc 已停止"
    elif uses_launchd "$svc"; then
      launchd_stop "$svc"
      echo "$svc 已停止"
    else
      manual_stop "$svc"
    fi
  done
}

restart() {
  local svc
  ensure_built "$1"
  for svc in $1; do
    if uses_systemd "$svc"; then
      echo "重启 $svc ..."
      $SUDO systemctl reset-failed "$(unit_name "$svc")" >/dev/null 2>&1 || true
      $SUDO systemctl restart "$(unit_name "$svc")"
      wait_healthy "$svc" || true
    elif uses_launchd "$svc"; then
      echo "重启 $svc ..."
      launchd_restart "$svc"
      wait_healthy "$svc" || true
    else
      manual_stop "$svc"
      manual_start "$svc"
    fi
  done
}

rebuild() {
  build "$1"
  if [[ "${BOTGUARD_SKIP_MIGRATE:-}" == 1 ]]; then
    echo "跳过迁移（BOTGUARD_SKIP_MIGRATE=1）"
  else
    # 先迁移再换 gateway：新版 gateway 在库结构落后时 /readyz 返回 schema_outdated。
    migrate
  fi
  restart "$1"
}

update() {
  [[ "$FROM_SOURCE" -eq 1 ]] || die "这是发布包，升级用 scripts/botguard.sh upgrade [版本]"
  echo "拉取代码 ..."
  local from to backup last
  from="$(data_version)"
  backup="$(mark_field backup)"
  last="$(mark_field to)"
  git -C "$ROOT_DIR" pull --ff-only
  git -C "$ROOT_DIR" log -1 --format='当前版本 %h %s'
  to="$(program_version)"
  # 重试同一个版本时沿用上次的备份；又拉到新代码时数据可能已经变了，重新备份。
  if [[ "$to" != "$last" ]]; then
    backup=""
  elif [[ -n "$(mark_field from)" ]]; then
    from="$(mark_field from)"
  fi
  write_mark "$from" "$to" "$backup" build
  build "$1"
  write_mark "$from" "$to" "$backup"
  # 拉代码和编译用当前用户，备份、迁移和重启要 root。
  as_root finish-upgrade
  finish_upgrade "$1"
}

# 替换发布包里的程序和脚本；配置目录 configs/ 不动。
UPGRADE_FILES="bin/gateway bin/admin-web bin/botguard-ctl scripts/botguard.sh
  deploy/systemd/botguard.service.tmpl deploy/launchd/botguard.plist.tmpl deploy/botguard.env.example
  docs/deploy.md LICENSE README.md VERSION"

sha256_check() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c --quiet -
  else
    shasum -a 256 -c - >/dev/null
  fi
}

resolve_release_pubkey() {
  local kf content=""
  if [[ "${BOTGUARD_RELEASE_PUBKEY:-}" == "none" ]]; then
    return 0
  fi
  if [[ -n "${BOTGUARD_RELEASE_PUBKEY:-}" ]]; then
    printf '%s' "$BOTGUARD_RELEASE_PUBKEY"
    return 0
  fi
  if [[ -r "$BOTGUARD_ENV_FILE" ]]; then
    content="$(env_value "$BOTGUARD_ENV_FILE" BOTGUARD_RELEASE_PUBKEY)"
    if [[ "$content" == "none" ]]; then
      return 0
    fi
    if [[ -n "$content" ]]; then
      printf '%s' "$content"
      return 0
    fi
  fi
  for kf in "$ETC_DIR/release-pubkey" "$BOTGUARD_CONF_DIR/release-pubkey" /etc/botguard/release-pubkey; do
    if [[ -f "$kf" && -r "$kf" ]]; then
      content="$(sed -e 's/#.*//' "$kf" | tr '\r\n' ',,' | sed -e 's/^[[:space:],]*//' -e 's/[[:space:],]*$//' -e 's/,,*/,/g')"
      if [[ -n "$content" ]]; then
        printf '%s' "$content"
        return 0
      fi
    fi
  done
  if [[ "$RELEASE_BASE" == "https://github.com/dkeepersun/BotGuard/releases" ]]; then
    printf '%s' "$DEFAULT_RELEASE_PUBKEY"
  fi
}

resolve_require_signature() {
  local v="${BOTGUARD_REQUIRE_SIGNATURE:-}"
  if [[ -z "$v" && -r "$BOTGUARD_ENV_FILE" ]]; then
    v="$(env_value "$BOTGUARD_ENV_FILE" BOTGUARD_REQUIRE_SIGNATURE)"
  fi
  printf '%s' "$v"
}

upgrade() {
  local want="${1:-latest}" os arch tag current name tmp f pubkey require_sig
  [[ "$FROM_SOURCE" -eq 0 ]] || die "这是源码目录，升级用 scripts/botguard.sh update（git pull 后重新编译）"
  if [[ -f "$ROOT_DIR/PACKAGED" ]]; then
    die "这是 deb/rpm 包安装的，用系统包管理器升级：sudo apt-get install --only-upgrade botguard 或 sudo dnf upgrade botguard"
  fi
  [[ -w "$ROOT_DIR" ]] || die "没有写 $ROOT_DIR 的权限，请用 sudo 执行"
  command -v curl >/dev/null 2>&1 || die "需要 curl"
  pubkey="$(resolve_release_pubkey)"
  require_sig="$(resolve_require_signature)"
  if [[ "$require_sig" == 1 && -z "$pubkey" ]]; then
    die "已开启强制签名校验（BOTGUARD_REQUIRE_SIGNATURE=1），但未配置发布公钥（BOTGUARD_RELEASE_PUBKEY 或 $ETC_DIR/release-pubkey），已放弃升级"
  fi
  case "$OS" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) die "发布包只提供 Linux 和 macOS 版本" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "发布包没有这个架构: $(uname -m)" ;;
  esac
  if [[ "$want" == latest ]]; then
    # releases/latest 重定向到 releases/tag/vX.Y.Z，不用调 GitHub API。
    tag="$(curl -fsSIL -o /dev/null -w '%{url_effective}' "$RELEASE_BASE/latest" 2>/dev/null || true)"
    tag="${tag##*/}"
    [[ "$tag" == v* ]] || die "查不到最新版本，请指定版本号，例如 upgrade v0.2.0"
  else
    tag="v${want#v}"
  fi
  current="$(cat "$ROOT_DIR/VERSION" 2>/dev/null || echo 未知)"
  if [[ "$tag" == "$current" && -f "$UPGRADE_MARK" ]]; then
    echo "$tag 的程序已经替换，但上次升级没有完成，接着做"
    finish_upgrade
    return 0
  fi
  if [[ "$tag" == "$current" ]]; then
    echo "已经是 $tag"
    return 0
  fi
  echo "升级 $current → $tag"

  name="botguard_${tag#v}_${os}_${arch}"
  # 临时目录放在同一个文件系统里，下面的 mv 才是原子改名。
  tmp="$(mktemp -d "$ROOT_DIR/.upgrade.XXXXXX")"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp'" EXIT
  curl -fL --progress-bar -o "$tmp/$name.tar.gz" "$RELEASE_BASE/download/$tag/$name.tar.gz" || die "下载失败: $RELEASE_BASE/download/$tag/$name.tar.gz"
  curl -fsSL -o "$tmp/checksums.txt" "$RELEASE_BASE/download/$tag/checksums.txt" || die "下载 checksums.txt 失败"
  if [[ -n "$pubkey" ]]; then
    [[ -x "$BIN_DIR/botguard-ctl" ]] || die "程序不存在: $BIN_DIR/botguard-ctl，无法校验发布包签名，已放弃升级"
    curl -fsSL -o "$tmp/checksums.txt.sig" "$RELEASE_BASE/download/$tag/checksums.txt.sig" || die "下载 checksums.txt.sig 失败，已放弃升级，没有改动任何文件"
    "$BIN_DIR/botguard-ctl" verify-release -version "$tag" -file "$tmp/checksums.txt" -sig "$tmp/checksums.txt.sig" -pubkey "$pubkey" >/dev/null || die "发布包签名校验未通过，已放弃升级，没有改动任何文件"
  fi
  (cd "$tmp" && grep " $name.tar.gz\$" checksums.txt | sha256_check) || die "校验和不符，已放弃升级，没有改动任何文件"
  tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
  for f in $UPGRADE_FILES; do
    [[ -e "$tmp/$name/$f" ]] || die "发布包缺少 ${f}，已放弃升级"
  done
  if [[ "${BOTGUARD_SKIP_BACKUP:-}" == 1 ]]; then
    BACKUP_PATH=""
  else
    make_backup auto || die "升级前备份失败，已放弃升级，没有替换程序（确定不要备份时设 BOTGUARD_SKIP_BACKUP=1）"
  fi
  write_mark "$(data_version)" "$tag" "$BACKUP_PATH"
  # 逐个改名替换：运行中的服务和正在执行的本脚本仍持有旧文件，不受影响。
  for f in $UPGRADE_FILES; do
    mkdir -p "$(dirname "$ROOT_DIR/$f")"
    mv -f "$tmp/$name/$f" "$ROOT_DIR/$f"
  done
  echo "程序已替换为 $tag"
  finish_upgrade
}

# ---------- 备份与恢复（docs/deploy.md「备份与恢复」） ----------
# 每份备份是一个目录：botguard.db（SQLite 一致快照）、config/（两个 yaml 和 botguard.env）、
# VERSION。里面有密钥，只有 root（macOS 为当前用户）能读。

# 装好的服务归 root 管：普通用户执行时换成 root，保留 BOTGUARD_ 开头的变量。
as_root() {
  local vars
  if [[ "$OS" == Darwin || "$(id -u)" -eq 0 || ! -f "$ETC_DIR/gateway.yaml" ]]; then return 0; fi
  [[ -n "$SUDO" ]] || die "需要 root 权限"
  vars="$(compgen -e | grep '^BOTGUARD_' | paste -sd, - || true)"
  exec $SUDO ${vars:+--preserve-env="$vars"} "$SCRIPT_PATH" "$@"
}

# 以 root 运行、而服务是另一个用户时，输出这个用户。
other_service_user() {
  local user
  user="$(service_user 2>/dev/null || true)"
  if [[ "$(id -u)" -eq 0 && -n "$user" && "$user" != "$(id -un)" ]]; then echo "$user"; fi
}

program_version() {
  if [[ -f "$ROOT_DIR/VERSION" ]]; then
    cat "$ROOT_DIR/VERSION"
  else
    git -C "$ROOT_DIR" describe --tags --always 2>/dev/null || echo unknown
  fi
}

# 数据库现在对应的程序版本：上次升级换了程序、但还没迁移时，仍是旧版本。
data_version() {
  local from
  from="$(mark_field from)"
  if [[ -n "$from" && "$(mark_field step)" != migrated ]]; then echo "$from"; else program_version; fi
}

backup_stage() {
  local old
  # 上层目录可以进入但不能列出，服务用户才能写自己的那个临时目录。
  [[ -d "$BACKUP_DIR" ]] || install -d -m 0711 "$BACKUP_DIR" || return 1
  # 中途断电等留下的临时目录。
  while IFS= read -r old; do rm -rf "$old"; done < <(find "$BACKUP_DIR" -maxdepth 1 -name '.tmp.*' -mtime +1 2>/dev/null)
  mktemp -d "$BACKUP_DIR/.tmp.XXXXXX"
}

# make_backup manual|auto [版本]：版本是这份数据对应的程序版本，默认按 data_version。
# 成功时把目录写进 BACKUP_PATH。自动备份只留最近几份，手动的不删。
# 每一步都显式检查：调用方写成 make_backup || die，这时 set -e 不起作用。
make_backup() {
  local kind="$1" version="${2:-$(data_version)}" stage user name base n rc=0 f autos=()
  BACKUP_PATH=""
  [[ -x "$BIN_DIR/botguard-ctl" ]] || { echo "程序不存在: $BIN_DIR/botguard-ctl" >&2; return 1; }
  stage="$(backup_stage)" || { echo "不能写备份目录 $BACKUP_DIR" >&2; return 1; }
  user="$(other_service_user)"
  # 服务用户只能写 db 子目录。写完先收回，再只取出数据库这一个文件：他在里面放的
  # 符号链接等别的东西都不会被 root 碰到。
  mkdir -m 0700 "$stage/db" || rc=1
  if [[ "$rc" -eq 0 && -n "$user" ]]; then { chmod 0711 "$stage" && chown "$user" "$stage/db"; } || rc=1; fi
  if [[ "$rc" -eq 0 ]]; then (load_env && run_ctl data backup -out "$stage/db/botguard.db") >/dev/null || rc=$?; fi
  if [[ -n "$user" ]]; then { chown "$(id -u):$(id -g)" "$stage/db" && chmod 0700 "$stage"; } || rc=1; fi
  if [[ "$rc" -eq 0 ]]; then
    if [[ ! -f "$stage/db/botguard.db" || -L "$stage/db/botguard.db" ]]; then
      rc=1
    else
      mv "$stage/db/botguard.db" "$stage/botguard.db" || rc=1
      if [[ -n "$user" ]]; then chown "$(id -u):$(id -g)" "$stage/botguard.db" || rc=1; fi
    fi
  elif [[ "$rc" -eq 3 ]]; then
    echo "这份备份只有配置，没有数据库"
    rc=0
  fi
  rm -rf "$stage/db"
  if [[ "$rc" -eq 0 ]]; then
    mkdir "$stage/config" || rc=1
    for f in $ALL_SERVICES; do
      if [[ -f "$(conf_file "$f")" ]]; then install -m 0600 "$(conf_file "$f")" "$stage/config/$f.yaml" || rc=1; fi
    done
    install -m 0600 "$BOTGUARD_ENV_FILE" "$stage/config/botguard.env" || rc=1
    echo "$version" > "$stage/VERSION" || rc=1
  fi
  base="$(date -u +%Y%m%dT%H%M%SZ)-$(printf %s "$version" | tr -cd '0-9A-Za-z.-')"
  name="$base-$kind"
  n=2
  while [[ -e "$BACKUP_DIR/$name" ]]; do
    name="$base-$n-$kind"
    n=$((n + 1))
  done
  if [[ "$rc" -eq 0 ]]; then mv "$stage" "$BACKUP_DIR/$name" || rc=1; fi
  if [[ "$rc" -ne 0 ]]; then
    rm -rf "$stage"
    echo "备份失败" >&2
    return 1
  fi
  BACKUP_PATH="$BACKUP_DIR/$name"
  echo "已备份到 $BACKUP_PATH"
  # 没做完的升级要靠它记下的那份备份恢复，不算在内。
  for f in "$BACKUP_DIR"/*-auto; do
    if [[ -d "$f" && "$f" != "$(mark_field backup)" ]]; then autos+=("$f"); fi
  done
  # 文件名以时间开头，通配符展开的顺序就是从旧到新。
  for ((n = 0; n < ${#autos[@]} - KEEP_AUTO_BACKUPS; n++)); do rm -rf "${autos[$n]}"; done
}

backup() {
  make_backup manual || exit 1
  echo "备份里有密钥，复制到别处时注意保管。恢复: botguard restore $(basename "$BACKUP_PATH")"
}

list_backups() {
  local d found=0
  for d in "$BACKUP_DIR"/*-auto "$BACKUP_DIR"/*-manual; do
    [[ -d "$d" ]] || continue
    found=1
    if [[ -f "$d/botguard.db" ]]; then
      echo "$(basename "$d")  $(du -sh "$d" | awk '{print $1}')"
    else
      echo "$(basename "$d")  只有配置"
    fi
  done
  if [[ "$found" -eq 0 ]]; then echo "$BACKUP_DIR 里还没有备份"; fi
}

env_value() {
  # shellcheck disable=SC1090
  (unset "$2" && . "$1" && printf '%s' "${!2:-}")
}

# 用备份里的密钥加密的数据，现在的配置能不能解开（KEK 可能轮换过）。
kek_matches() {
  local want now prev k
  want="$(env_value "$1" BOTGUARD_SECRET_KEK)"
  now="$(env_value "$BOTGUARD_ENV_FILE" BOTGUARD_SECRET_KEK)"
  prev="$(env_value "$BOTGUARD_ENV_FILE" BOTGUARD_SECRET_KEK_PREVIOUS)"
  for k in "$now" ${prev//,/ }; do
    if [[ "$k" == "$want" ]]; then return 0; fi
  done
  return 1
}

# 每行一个“备份里的文件|写到哪里|权限”，只列备份里有的。
config_files() {
  local svc
  for svc in $ALL_SERVICES; do
    if [[ -f "$1/config/$svc.yaml" ]]; then echo "$1/config/$svc.yaml|$(conf_file "$svc")|0644"; fi
  done
  if [[ -f "$1/config/botguard.env" ]]; then echo "$1/config/botguard.env|$BOTGUARD_ENV_FILE|0600"; fi
}

# 恢复配置分三步，任何一步失败（例如磁盘满）现有的文件都还是完整的：
# 停服务之前另存原文件并写好新文件，停服务之后只做改名。
# 原文件存为 *后缀，新文件是 *后缀.new，属主和权限跟原文件一样。
prepare_config() {
  local from to mode
  while IFS='|' read -r from to mode; do
    if [[ -e "$to" ]]; then
      { cp -p "$to" "$to$2.tmp" && cmp -s "$to" "$to$2.tmp" && mv "$to$2.tmp" "$to$2" &&
        cp -p "$to" "$to$2.new" && cat "$from" > "$to$2.new"; } || return 1
    else
      { mkdir -p "$(dirname "$to")" && install -m "$mode" "$from" "$to$2.new"; } || return 1
    fi
    cmp -s "$from" "$to$2.new" || return 1
  done < <(config_files "$1")
}

switch_config() {
  local from to mode
  while IFS='|' read -r from to mode; do
    mv -f "$to$2.new" "$to" || return 1
  done < <(config_files "$1")
}

# 换回原来的配置，删掉没用上的文件。没有另存成功的说明还没换过，不动。
undo_config() {
  local from to mode
  while IFS='|' read -r from to mode; do
    if [[ -e "$to$2" ]]; then
      mv -f "$to$2" "$to"
    elif [[ "${3:-}" == switched && ! -e "$to$2.new" ]]; then
      rm -f "$to"
    fi
    rm -f "$to$2.tmp" "$to$2.new"
  done < <(config_files "$1")
}

restore() {
  local dir="" with_config=0 start_now=1 yes=0 answer="" suffix user stage="" in rc=0 f
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --with-config) with_config=1 ;;
      --no-start) start_now=0 ;;
      -y | --yes) yes=1 ;;
      -*) die "restore 不认识的参数: $1" ;;
      *)
        [[ -z "$dir" ]] || die "restore 只接受一份备份"
        dir="$1"
        ;;
    esac
    shift
  done
  if [[ -z "$dir" ]]; then
    list_backups
    echo "恢复其中一份: botguard restore <名称或目录>"
    return 0
  fi
  [[ "$dir" == */* ]] || dir="$BACKUP_DIR/$dir"
  [[ -d "$dir" ]] || die "找不到备份: $dir"
  dir="$(cd "$dir" && pwd)"
  [[ -f "$dir/botguard.db" || "$with_config" -eq 1 ]] || die "这份备份里没有数据库；只恢复配置请加 --with-config"
  if [[ "$with_config" -eq 1 ]]; then
    [[ -f "$dir/config/botguard.env" ]] || die "这份备份里没有配置"
  else
    [[ -e "$BOTGUARD_ENV_FILE" ]] || die "这台机器还没有配置，请加 --with-config 一起恢复"
    if [[ -f "$dir/config/botguard.env" ]] && ! kek_matches "$dir/config/botguard.env"; then
      die "备份里的 BOTGUARD_SECRET_KEK 和现在的配置不同，恢复后应用密钥解不开。请加 --with-config 一起恢复配置"
    fi
  fi
  echo "将从 $dir 恢复（备份时的版本 $(cat "$dir/VERSION" 2>/dev/null || echo 未知)），期间服务会停止；备份之后的改动不再生效"
  if [[ "$yes" -eq 0 ]]; then
    [[ -t 0 ]] || die "没有终端可以确认，确定要恢复请加 -y"
    read -r -p "继续吗？[y/N] " answer || true
    [[ "$answer" == y || "$answer" == Y ]] || die "已取消"
  fi

  suffix=".before-restore-$(date -u +%Y%m%dT%H%M%SZ)"
  in="$dir/botguard.db"
  user="$(other_service_user)"
  if [[ -f "$in" && -n "$user" ]]; then
    # 备份只有 root 能读，先给服务用户一份副本。
    stage="$(backup_stage)" || die "不能写备份目录 $BACKUP_DIR"
    # shellcheck disable=SC2064
    trap "rm -rf '$stage'" EXIT
    for f in botguard.db botguard.db-wal; do
      if [[ -f "$dir/$f" ]]; then install -m 0600 -o "$user" "$dir/$f" "$stage/$f" || die "复制备份失败"; fi
    done
    chmod 0711 "$stage"
    in="$stage/botguard.db"
  fi
  if [[ "$with_config" -eq 1 ]] && ! prepare_config "$dir" "$suffix"; then
    undo_config "$dir" "$suffix"
    die "写不了配置文件（磁盘满或没有权限？），没有任何改动，服务也没有停"
  fi

  stop "$ALL_SERVICES"
  if [[ "$with_config" -eq 1 ]]; then switch_config "$dir" "$suffix" || rc=1; fi
  if [[ "$rc" -eq 0 && -f "$in" ]]; then (load_env && run_ctl data restore -in "$in") || rc=$?; fi
  if [[ "$rc" -ne 0 ]]; then
    if [[ "$with_config" -eq 1 ]]; then undo_config "$dir" "$suffix" switched; fi
    echo "恢复失败，原来的数据没有改动，重新启动服务" >&2
    (start "$ALL_SERVICES") || true
    exit 1
  fi
  if [[ "$with_config" -eq 1 ]]; then echo "已恢复配置，原来的文件另存为 *$suffix"; fi
  if [[ "$start_now" -eq 0 ]]; then
    echo "服务没有启动，完成后执行: botguard start"
    return 0
  fi
  # 备份来自旧版本时，库结构要先跟上现在的程序。备份还在，不用再留快照。
  if ! (export BOTGUARD_SKIP_SNAPSHOT=1 && migrate); then die "数据已恢复，但迁移失败，服务没有启动"; fi
  (start "$ALL_SERVICES") || true
  all_ready "$ALL_SERVICES" || die "数据已恢复，但服务没有就绪，查看日志: botguard logs gateway -n 50"
  echo "恢复完成"
}

# ---------- 完成升级 ----------
# 替换程序之前写下 UPGRADE_MARK，服务确认可用后才删除。它还在就说明升级没做完，
# 这时重新执行升级命令会从备份、迁移这一步接着做，而不是只说“已经是最新版”。

mark_field() {
  sed -n "s/^$1=//p" "$UPGRADE_MARK" 2>/dev/null | head -n 1 || true
}

# write_mark <旧版本> <新版本> <备份> [step]：step=build 表示源码已更新、程序还没编译好，
# step=migrated 表示数据库已经迁移，只差重启和确认。
write_mark() {
  printf 'from=%s\nto=%s\nbackup=%s\nstep=%s\n' "$1" "$2" "$3" "${4:-}" > "$UPGRADE_MARK"
}

# 服务当前的进程号，没在运行时为空。用来确认重启真的换了进程。
service_pid() {
  local pid
  if uses_systemd "$1"; then
    pid="$(systemctl show -p MainPID "$(unit_name "$1")" 2>/dev/null | cut -d= -f2)"
  elif uses_launchd "$1"; then
    pid="$(launchd_field "$1" pid)"
  else
    pid="$(running_pid "$1" || true)"
  fi
  if [[ "$pid" != 0 ]]; then echo "$pid"; fi
}

# finish_upgrade [服务]：程序已经是新版本，备份 → 迁移 → 重启 → 确认可用。
finish_upgrade() {
  local services="${1:-$ALL_SERVICES}" backup from to user svc before="" step retry="botguard finish-upgrade"
  step="$(mark_field step)"
  [[ "$step" != build ]] || die "代码已更新，但还没有编译成功。处理后重新执行: botguard update"
  if [[ "$OS" != Darwin ]]; then retry="sudo $retry"; fi
  from="$(mark_field from)"
  # 包的安装后脚本不写 to；源码目录由 root 执行时 git 可能拒绝读取版本，用记下的。
  to="$(mark_field to)"
  if [[ "$FROM_SOURCE" -eq 0 || -z "$to" ]]; then
    [[ -z "$to" || "$to" == "$(program_version)" ]] || die "程序没有全部替换成 ${to}，请重新执行: botguard upgrade $to"
    to="$(program_version)"
  fi
  backup="$(mark_field backup)"
  if [[ "${BOTGUARD_SKIP_BACKUP:-}" == 1 ]]; then
    echo "跳过备份（BOTGUARD_SKIP_BACKUP=1）"
  elif [[ -n "$backup" && -d "$backup" ]]; then
    echo "升级前的备份: $backup"
  else
    make_backup auto "$from" || die "升级前备份失败，没有迁移，也没有重启，正在运行的服务不受影响。处理后执行: ${retry}（确定不要备份时设 BOTGUARD_SKIP_BACKUP=1）"
    backup="$BACKUP_PATH"
  fi
  write_mark "$from" "$to" "$backup" "$step"
  if [[ "${BOTGUARD_SKIP_MIGRATE:-}" == 1 ]]; then
    echo "跳过迁移（BOTGUARD_SKIP_MIGRATE=1）"
  else
    # 先迁移再重启：新版 gateway 在库结构落后时 /readyz 返回 schema_outdated。
    if ! (
      if [[ -f "$backup/botguard.db" ]]; then export BOTGUARD_SKIP_SNAPSHOT=1; fi
      migrate
    ); then
      die "数据库迁移失败，没有重启，正在运行的服务仍是旧版本。处理后执行: $retry"
    fi
  fi
  write_mark "$from" "$to" "$backup" migrated
  for svc in $services; do before="$before $svc=$(service_pid "$svc")"; done
  if [[ -f "$ROOT_DIR/PACKAGED" ]] && user="$(service_user)"; then
    # deb/rpm：重新生成单元文件，沿用原来的运行用户。出错由下面的检查发现。
    BOTGUARD_FINISHING=1 "$SCRIPT_PATH" install-systemd --user "$user" || true
  else
    (restart "$services") || true
  fi
  all_ready "$services" || die "新版本 $to 没有就绪，升级没有完成。查看日志: botguard logs gateway -n 50。处理后执行: $retry${backup:+；升级前的备份在 $backup}"
  # 没能重启时，旧进程同样会回答“就绪”。
  for svc in $services; do
    case "$before " in
      *" $svc= "*) ;;
      *" $svc=$(service_pid "$svc") "*) die "$svc 没有重启，运行的仍是旧程序，升级没有完成（原因见上面的输出）。处理后执行: $retry" ;;
    esac
  done
  rm -f "$UPGRADE_MARK"
  echo "已升级到 $to"
}

# ---------- 管理后台一键升级（docs/admin.md「一键升级」） ----------
# 管理后台以服务的运行用户把升级请求写到 UPDATE_REQUEST；botguard-update.path 发现后以 root
# 启动 botguard-update.service，执行 self-update。请求里只用到版本号，而且它必须是 GitHub 上
# 的最新正式版本、比当前版本新。进度写在 root 所有的 UPDATE_DIR，管理后台只能读。
UPDATE_REQUEST="$DATA_DIR/update-request"
UPDATE_DIR=/var/lib/botguard-update
UPDATE_UNIT=botguard-update

install_method() {
  if [[ -f "$ROOT_DIR/PACKAGED" ]]; then echo package; else echo binary; fi
}

now_utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# JSON 字符串。值都由本脚本生成或已校验，这里再去掉引号、反斜杠和控制字符。
json_str() {
  printf '"%s"' "$(printf '%s' "$1" | tr -d '"\\' | tr -d '\000-\037')"
}

# update_status <state> <from> <to> <requested_by> <message> <started_at> <finished_at>
# 先写临时文件再改名，管理后台不会读到半个文件。
update_status() {
  local group="$UPDATE_GROUP" tmp
  tmp="$(mktemp "$UPDATE_DIR/.status.XXXXXX")"
  printf '{"state":%s,"method":%s,"from":%s,"to":%s,"requested_by":%s,"message":%s,"started_at":%s,"finished_at":%s}\n' \
    "$(json_str "$1")" "$(json_str "$(install_method)")" "$(json_str "$2")" "$(json_str "$3")" "$(json_str "$4")" \
    "$(json_str "$5")" "$(json_str "$6")" "$(json_str "$7")" > "$tmp"
  chmod 0640 "$tmp"
  chgrp "$group" "$tmp"
  mv -f "$tmp" "$UPDATE_DIR/status.json"
}

# target（正式版本）是否比 current 新；current 可能是 v0.6.0-rc.1 这样的预发布。
version_newer() {
  local t="${1#v}" c="${2#v}" core
  core="${c%%-*}"
  if [[ "$t" == "$core" ]]; then
    [[ "$c" == *-* ]]
    return
  fi
  [[ "$(printf '%s\n%s\n' "$t" "$core" | sort -V | tail -n 1)" == "$t" ]]
}

self_update() {
  local user raw target="" by current latest started log rc=0 installed resume=0
  [[ "$OS" == Linux && "$(id -u)" -eq 0 ]] || die "self-update 由 botguard-update.service 以 root 执行"
  [[ "$FROM_SOURCE" -eq 0 ]] || die "源码部署不支持一键升级，用 botguard update"
  user="$(service_user)" || die "没有安装 systemd 服务"
  UPDATE_GROUP="$(id -gn "$user")"
  install -d -m 0750 -o root -g "$UPDATE_GROUP" "$UPDATE_DIR"
  log="$UPDATE_DIR/update.log"
  : > "$log"
  chmod 0640 "$log"
  chgrp "$UPDATE_GROUP" "$log"

  # 以运行用户的身份读取请求：文件由它写入，换成符号链接也读不到它本来读不到的内容。
  raw="$(runuser -u "$user" -- head -c 512 "$UPDATE_REQUEST" 2>/dev/null || true)"
  rm -f "$UPDATE_REQUEST"
  target="$(printf '%s\n' "$raw" | sed -n 's/^version=//p' | head -n 1)"
  by="$(printf '%s\n' "$raw" | sed -n 's/^requested_by=//p' | head -n 1 | tr -cd 'a-z0-9_.-' | cut -c 1-32)"
  current="$(cat "$ROOT_DIR/VERSION" 2>/dev/null || echo 未知)"
  started="$(now_utc)"

  update_fail() {
    echo "失败: $1" >> "$log"
    update_status failed "$current" "$target" "$by" "$1" "$started" "$(now_utc)"
    exit 1
  }
  [[ "$target" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || {
    target=""
    update_fail "升级请求无效"
  }
  update_status running "$current" "$target" "$by" "正在确认版本" "$started" ""
  echo "== $(date '+%Y-%m-%d %H:%M:%S') 升级 $current → ${target}（$(install_method)），请求人 ${by:-未知}" >> "$log"

  # 只装 GitHub 上的最新正式版本，管理后台被攻破也不能指定旧版本或预发布。
  latest="$(curl -fsSIL -m 30 -o /dev/null -w '%{url_effective}' "$RELEASE_BASE/latest" 2>/dev/null || true)"
  latest="${latest##*/}"
  [[ "$latest" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || latest=""
  [[ "$latest" == "$target" ]] || update_fail "$target 不是 GitHub 上的最新正式版本（最新：${latest:-查询失败}）"
  # 程序已替换但升级没做完时，可以再次提交同一个版本。
  if [[ "$target" == "$current" && -f "$UPGRADE_MARK" ]]; then
    resume=1
    current="$(mark_field from)"
  fi
  [[ "$resume" -eq 1 ]] || version_newer "$target" "$current" || update_fail "$target 不比当前的 $current 新"

  update_status running "$current" "$target" "$by" "正在安装 ${target}，完成后会重启服务" "$started" ""
  if [[ "$resume" -eq 1 ]]; then
    "$SCRIPT_PATH" finish-upgrade >> "$log" 2>&1 || rc=$?
  elif [[ "$(install_method)" == package ]]; then
    # 包的安装后脚本会备份、迁移数据库并重启服务。
    if command -v dnf >/dev/null 2>&1; then
      dnf -y --refresh --setopt=install_weak_deps=False install "botguard-${target#v}" >> "$log" 2>&1 || rc=$?
    elif command -v apt-get >/dev/null 2>&1; then
      { apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --only-upgrade \
        -o Dpkg::Options::=--force-confold "botguard=${target#v}*"; } >> "$log" 2>&1 || rc=$?
    else
      update_fail "找不到 dnf 或 apt-get"
    fi
  else
    # 单独的进程：写成 (upgrade) || rc=$? 时里面的 set -e 不起作用，出错后会接着往下执行。
    "$SCRIPT_PATH" upgrade "$target" >> "$log" 2>&1 || rc=$?
  fi
  [[ "$rc" -eq 0 ]] || update_fail "安装失败（退出码 ${rc}），见日志"
  installed="$(cat "$ROOT_DIR/VERSION" 2>/dev/null || echo 未知)"
  [[ "$installed" == "$target" ]] || update_fail "安装后版本是 ${installed}，不是 $target"
  # 包的安装后脚本失败时包管理器仍可能返回成功，以标记为准。
  [[ ! -f "$UPGRADE_MARK" ]] || update_fail "程序已更新，但备份、迁移或启动检查没有通过，见日志；处理后可以重试"
  all_ready "$ALL_SERVICES" >> "$log" 2>&1 || update_fail "升级后服务没有就绪，见日志"
  echo "完成: 已升级到 $target" >> "$log"
  update_status succeeded "$current" "$target" "$by" "已升级到 $target" "$started" "$(now_utc)"
}

# install-systemd 时安装：只有发布包和 deb/rpm 安装支持一键升级。
install_updater() {
  local group="$1" tmp
  tmp="$(mktemp)"
  cat > "$tmp" <<UNIT
# 由 botguard install-systemd 生成。管理后台写入升级请求时，以 root 执行一键升级。
[Unit]
Description=BotGuard upgrade requests from the admin console

[Path]
PathExists=$UPDATE_REQUEST
Unit=$UPDATE_UNIT.service

[Install]
WantedBy=multi-user.target
UNIT
  $SUDO install -m 0644 "$tmp" "$UNIT_DIR/$UPDATE_UNIT.path"
  cat > "$tmp" <<UNIT
# 由 botguard install-systemd 生成，由 $UPDATE_UNIT.path 启动，见 docs/admin.md「一键升级」。
[Unit]
Description=BotGuard upgrade requested from the admin console

[Service]
Type=oneshot
ExecStart=$ROOT_DIR/scripts/botguard.sh self-update
# 不论成败都删掉请求，否则 path 单元会反复触发，直到撞上启动次数限制。
ExecStopPost=/bin/rm -f $UPDATE_REQUEST
TimeoutStartSec=20min
UNIT
  $SUDO install -m 0644 "$tmp" "$UNIT_DIR/$UPDATE_UNIT.service"
  rm -f "$tmp"
  $SUDO install -d -m 0750 -o root -g "$group" "$UPDATE_DIR"
  # 已有状态（例如上次升级的结果）保留；没有时写 ready，管理后台据此显示「升级」按钮。
  if ! $SUDO test -f "$UPDATE_DIR/status.json"; then
    printf '{"state":"ready","method":%s}\n' "$(json_str "$(install_method)")" | $SUDO tee "$UPDATE_DIR/status.json" >/dev/null
    $SUDO chmod 0640 "$UPDATE_DIR/status.json"
    $SUDO chgrp "$group" "$UPDATE_DIR/status.json"
  fi
  echo "已安装 $UNIT_DIR/$UPDATE_UNIT.path（管理后台一键升级）"
}

uninstall_updater() {
  [[ -f "$UNIT_DIR/$UPDATE_UNIT.path" ]] || return 0
  $SUDO systemctl disable --now "$UPDATE_UNIT.path" >/dev/null 2>&1 || true
  $SUDO rm -f "$UNIT_DIR/$UPDATE_UNIT.path" "$UNIT_DIR/$UPDATE_UNIT.service"
  $SUDO rm -rf "$UPDATE_DIR"
  echo "已停止并删除 $UPDATE_UNIT"
}

status() {
  local svc pid state
  if [[ -f "$UPGRADE_MARK" && -z "${BOTGUARD_FINISHING:-}" ]]; then
    echo "注意: 升级到 $(mark_field to) 没有完成，处理后执行 botguard finish-upgrade" >&2
  fi
  if [[ -x "$BIN_DIR/gateway" ]]; then
    echo "版本 $("$BIN_DIR/gateway" -version 2>/dev/null | cut -d' ' -f2-)"
  fi
  for svc in $1; do
    if uses_systemd "$svc"; then
      state="$(systemctl is-active "$(unit_name "$svc")" 2>/dev/null || true)"
      pid="$(systemctl show -p MainPID --value "$(unit_name "$svc")" 2>/dev/null || true)"
      echo "$svc  [systemd $(unit_name "$svc")]  $state  PID ${pid:-0}"
    elif uses_launchd "$svc"; then
      state="$(launchd_field "$svc" state)"
      pid="$(launchd_field "$svc" pid)"
      echo "$svc  [launchd $(launchd_label "$svc")]  ${state:-未加载}  PID ${pid:-0}"
    elif pid="$(running_pid "$svc")"; then
      echo "$svc  [脚本]  运行中  PID $pid"
    else
      echo "$svc  [脚本]  未运行"
    fi
    readyz "$svc"
  done
}

logs() {
  local svc="${1:-}" lines=200 follow=0
  case "$svc" in
    gateway | admin-web) shift ;;
    *) die "logs 需要指定服务: gateway 或 admin-web" ;;
  esac
  while [[ $# -gt 0 ]]; do
    case "$1" in
      -n | --lines)
        [[ $# -ge 2 && "$2" =~ ^[0-9]+$ ]] || die "行数无效"
        lines="$2"
        shift 2
        ;;
      -f | --follow)
        follow=1
        shift
        ;;
      *) die "logs 不认识的参数: $1" ;;
    esac
  done
  if uses_systemd "$svc"; then
    if [[ "$follow" -eq 1 ]]; then
      $SUDO journalctl -u "$(unit_name "$svc")" -n "$lines" -f
    else
      $SUDO journalctl -u "$(unit_name "$svc")" -n "$lines" --no-pager
    fi
  else
    # 标准输出（启动信息、崩溃）在 logs/<服务>.log；配置为 Mode: file 时，
    # 程序日志在 logs/<服务>/ 下，按大小切分。
    local files=() f
    for f in "$(log_file "$svc")" "$LOG_DIR/$svc/access.log" "$LOG_DIR/$svc/error.log" "$LOG_DIR/$svc/severe.log"; do
      if [[ -f "$f" ]]; then files+=("$f"); fi
    done
    [[ "${#files[@]}" -gt 0 ]] || die "还没有日志: $LOG_DIR/$svc*"
    if [[ "$follow" -eq 1 ]]; then
      tail -n "$lines" -F "${files[@]}"
    else
      tail -n "$lines" "${files[@]}"
    fi
  fi
}

# 前台运行一个服务：加载环境变量后 exec，launchd 用它启动服务。
run_service() {
  local svc conf
  svc="$(parse_services "${1:-}")"
  [[ "$svc" != *" "* ]] || die "run 需要指定服务: gateway 或 admin-web"
  conf="$(conf_file "$svc")"
  [[ -f "$conf" ]] || die "配置文件不存在: $conf"
  [[ -x "$BIN_DIR/$svc" ]] || die "程序不存在: $BIN_DIR/$svc"
  load_env
  cd "$ROOT_DIR"
  exec "$BIN_DIR/$svc" -f "$conf"
}

# ---------- 服务器初始化 ----------

random_key() {
  head -c 32 /dev/urandom | base64 | tr -d '\n'
}

# 本机对外的 IPv4 地址，拼默认的公开地址用。
default_ip() {
  local ip=""
  if command -v ip >/dev/null 2>&1; then
    ip="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "src") { print $(i + 1); exit }}')"
  fi
  [[ -n "$ip" ]] || ip="$(hostname -I 2>/dev/null | awk '{print $1}')"
  # macOS
  [[ -n "$ip" ]] || ip="$(ipconfig getifaddr en0 2>/dev/null || true)"
  echo "${ip:-127.0.0.1}"
}

is_loopback() {
  case "$1" in 127.* | localhost | ::1) return 0 ;; *) return 1 ;; esac
}

# ask 变量名 提示 默认值：交互时读一行，直接回车用默认值；-y 或没有终端时用默认值。
ask() {
  local answer=""
  if [[ "$INIT_INTERACTIVE" -eq 1 ]]; then
    read -r -p "$2 [$3]: " answer || true
  fi
  printf -v "$1" '%s' "${answer:-$3}"
}

# 改 KEY='value' 文件里的一项，没有就追加；先写临时文件再改名。
set_env_value() {
  local file="$1" key="$2" value="$3" tmp
  [[ "$value" != *"'"* ]] || die "$key 的值不能包含单引号"
  tmp="$(mktemp "$file.XXXXXX")"
  if grep -q "^$key=" "$file"; then
    awk -v k="$key" -v line="$key='$value'" 'index($0, k "=") == 1 { print line; next } { print }' "$file" > "$tmp"
  else
    cat "$file" > "$tmp"
    echo "$key='$value'" >> "$tmp"
  fi
  chmod 0600 "$tmp"
  mv -f "$tmp" "$file"
}

create_system_user() {
  local nologin
  nologin="$(command -v nologin 2>/dev/null || echo /usr/sbin/nologin)"
  if command -v useradd >/dev/null 2>&1; then
    useradd --system --user-group --home-dir "$DATA_DIR" --no-create-home --shell "$nologin" "$1"
  elif command -v adduser >/dev/null 2>&1; then
    # BusyBox（Alpine）
    addgroup -S "$1"
    adduser -S -D -H -h "$DATA_DIR" -s "$nologin" -G "$1" "$1"
  else
    die "找不到 useradd 或 adduser，请先手动创建用户 $1"
  fi
  echo "已创建系统用户 $1"
}

# 从 configs/ 渲染 $ETC_DIR 下的配置：gateway 监听指定的地址；发行版自带的 Redis 常是 7.0，
# 不发 7.2 才有的 CLIENT SETINFO。Linux 上日志改为输出到标准输出（systemd 收进 journal）；
# macOS 保留按大小切分的日志文件（程序目录的 logs/）。其余保持样例的默认值。
render_conf() {
  local svc="$1" listen="$2" args=()
  if [[ "$OS" != Darwin ]]; then
    args+=(-e '/^Log:/,/^[^[:space:]]/ s/^\([[:space:]]*Mode:\) file/\1 console/')
  fi
  args+=(-e 's/^\([[:space:]]*DisableIdentity:\) false/\1 true/')
  if [[ "$svc" == gateway ]]; then
    args+=(-e "s|^Host:.*|Host: $listen|")
  fi
  sed "${args[@]}" "$ROOT_DIR/configs/$svc.yaml"
}

# 改 yaml 顶层的 Host（BSD sed 没有 GNU 的 sed -i 用法，用临时文件）。
set_yaml_host() {
  local file="$1" host="$2" tmp
  tmp="$(mktemp "$file.XXXXXX")"
  awk -v line="Host: $host" '/^Host:/ { print line; next } { print }' "$file" > "$tmp"
  chmod 0644 "$tmp"
  mv -f "$tmp" "$file"
}

init_server() {
  local orig=("$@") run_user=botguard yes=0 endpoint="" listen="" port group env_file svc conf gateway_host trusted tmp
  while [[ $# -gt 0 ]]; do
    case "$1" in
      -y | --yes)
        yes=1
        shift
        ;;
      --user | --public-endpoint | --listen)
        [[ $# -ge 2 && -n "$2" ]] || die "$1 需要参数"
        case "$1" in
          --user) run_user="$2" ;;
          --public-endpoint) endpoint="$2" ;;
          --listen) listen="$2" ;;
        esac
        shift 2
        ;;
      *) die "init 不认识的参数: $1" ;;
    esac
  done
  if [[ "$OS" == Darwin ]]; then
    # macOS 按当前用户安装，服务以当前用户运行。
    [[ "$(id -u)" -ne 0 ]] || die "macOS 上请用普通用户执行（不要 sudo），服务会以当前用户运行"
    run_user="$(id -un)"
  elif [[ "$(id -u)" -ne 0 ]]; then
    [[ -n "$SUDO" ]] || die "init 需要 root"
    exec $SUDO "$SCRIPT_PATH" init ${orig[@]+"${orig[@]}"}
  fi
  [[ -z "$listen" || "$listen" =~ ^[0-9A-Za-z.:_-]+$ ]] || die "监听地址无效: $listen"
  [[ -z "$endpoint" || "$endpoint" =~ ^https?://[^[:space:]\']+$ ]] || die "公开地址应以 http:// 或 https:// 开头: $endpoint"
  INIT_INTERACTIVE=0
  if [[ "$yes" -eq 0 && -t 0 ]]; then INIT_INTERACTIVE=1; fi
  env_file="$ETC_DIR/botguard.env"
  port="$(awk '/^Port:/{print $2; exit}' "$ROOT_DIR/configs/gateway.yaml")"

  if [[ ! -f "$ETC_DIR/gateway.yaml" && -z "$listen" ]]; then
    if [[ "$OS" == Darwin ]]; then
      [[ "$INIT_INTERACTIVE" -eq 0 ]] || echo "gateway 监听地址：只在本机访问填 127.0.0.1；要让手机等局域网设备访问填 0.0.0.0。"
      ask listen "监听地址" 127.0.0.1
    else
      [[ "$INIT_INTERACTIVE" -eq 0 ]] || echo "gateway 监听地址：直接对外提供服务填 0.0.0.0；放在 nginx 等反向代理后面填 127.0.0.1。"
      ask listen "监听地址" 0.0.0.0
    fi
  fi
  if [[ ! -e "$env_file" && -z "$endpoint" ]]; then
    if is_loopback "${listen:-127.0.0.1}"; then
      if [[ "$OS" == Darwin ]]; then
        endpoint="http://127.0.0.1:$port"
      else
        endpoint="https://$(hostname -f 2>/dev/null || hostname)"
      fi
    else
      endpoint="http://$(default_ip):$port"
    fi
    [[ "$INIT_INTERACTIVE" -eq 0 ]] || echo "gateway 公开地址：浏览器和 SDK 用它访问 gateway，会写进管理后台给出的接入代码，之后可以改。"
    ask endpoint "公开地址" "$endpoint"
    [[ "$endpoint" =~ ^https?://[^[:space:]\']+$ ]] || die "公开地址应以 http:// 或 https:// 开头: $endpoint"
  fi

  install -d -m 0755 "$ETC_DIR"
  # 数据库里有加密的应用密钥和密码哈希，只有运行用户能进。
  if [[ "$OS" == Darwin ]]; then
    install -d -m 0700 "$DATA_DIR"
  else
    if ! id "$run_user" >/dev/null 2>&1; then create_system_user "$run_user"; fi
    group="$(id -gn "$run_user")"
    install -d -m 0750 -o "$run_user" -g "$group" "$DATA_DIR"
  fi

  for svc in $ALL_SERVICES; do
    conf="$ETC_DIR/$svc.yaml"
    if [[ ! -f "$conf" ]]; then
      tmp="$(mktemp "$conf.XXXXXX")"
      render_conf "$svc" "${listen:-0.0.0.0}" > "$tmp"
      chmod 0644 "$tmp"
      mv -f "$tmp" "$conf"
      echo "已生成 $conf"
    elif [[ "$svc" == gateway && -n "$listen" ]]; then
      set_yaml_host "$conf" "$listen"
      echo "已更新 ${conf}：Host: $listen"
    fi
  done

  if [[ ! -e "$env_file" ]]; then
    gateway_host="${listen:-0.0.0.0}"
    case "$gateway_host" in 0.0.0.0 | "::") gateway_host=127.0.0.1 ;; esac
    # 只在本机监听时，请求只可能来自同机的反向代理。
    trusted=""
    if is_loopback "${listen:-0.0.0.0}"; then trusted="127.0.0.1/32,::1/128"; fi
    tmp="$(mktemp "$env_file.XXXXXX")"
    cat > "$tmp" <<ENV
# 由 botguard init 生成于 $(date '+%Y-%m-%d %H:%M:%S')。各项说明见 $ROOT_DIR/deploy/botguard.env.example。
# 格式 KEY='value'，不要写 export：systemd 的 EnvironmentFile 不认。
# 两个密钥生成后不要改：KEK 改了已有的应用密钥对就解不开了，轮换方法见 docs/deploy.md「更换 KEK」。

BOTGUARD_DB_DRIVER='sqlite'
BOTGUARD_DB_DSN='$DATA_DIR/botguard.db'

BOTGUARD_CHALLENGE_KEY_K1='$(random_key)'
BOTGUARD_SECRET_KEK='k1:$(random_key)'
BOTGUARD_SECRET_KEK_PREVIOUS=''

# 本机 Redis 设了 requirepass 时填上。
BOTGUARD_REDIS_PASSWORD=''

# 反向代理的地址或网段，逗号分隔。gateway 前面有 nginx 时必须填，否则所有用户共用一个 IP 的限流额度。
BOTGUARD_TRUSTED_PROXIES='$trusted'

BOTGUARD_PUBLIC_ENDPOINT='$endpoint'
BOTGUARD_GATEWAY_URL='http://$gateway_host:$port'
ENV
    chmod 0600 "$tmp"
    mv -f "$tmp" "$env_file"
    echo "已生成 ${env_file}（随机密钥，SQLite 数据库 $DATA_DIR/botguard.db）"
  elif [[ -n "$endpoint" ]]; then
    set_env_value "$env_file" BOTGUARD_PUBLIC_ENDPOINT "$endpoint"
    echo "已更新 ${env_file}：BOTGUARD_PUBLIC_ENDPOINT='$endpoint'"
  else
    echo "$env_file 已存在，保持不变"
  fi
  echo "运行用户 ${run_user}，数据目录 $DATA_DIR"
}

# ---------- systemd ----------

require_systemd() {
  [[ "$OS" != Darwin ]] || die "macOS 上用 install-launchd / uninstall-launchd"
  command -v systemctl >/dev/null 2>&1 || die "找不到 systemctl，这台机器不是 systemd 系统"
  [[ "$(id -u)" -eq 0 || -n "$SUDO" ]] || die "需要 root 或 sudo"
}

escape_sed() {
  printf '%s' "$1" | sed -e 's/[\/&|]/\\&/g'
}

install_systemd() {
  local run_user="${SUDO_USER:-$(id -un)}" run_group="" start_now=1 svc conf tmp unit
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --user)
        [[ $# -ge 2 ]] || die "--user 需要参数"
        run_user="$2"
        shift 2
        ;;
      --group)
        [[ $# -ge 2 ]] || die "--group 需要参数"
        run_group="$2"
        shift 2
        ;;
      --no-start)
        start_now=0
        shift
        ;;
      *) die "install-systemd 不认识的参数: $1" ;;
    esac
  done
  require_systemd
  id "$run_user" >/dev/null 2>&1 || die "用户不存在: $run_user"
  [[ -n "$run_group" ]] || run_group="$(id -gn "$run_user")"
  [[ -f "$TEMPLATE_FILE" ]] || die "找不到模板: $TEMPLATE_FILE"
  [[ "$BOTGUARD_ENV_FILE" == /* && "$BOTGUARD_CONF_DIR" == /* ]] || die "BOTGUARD_ENV_FILE 和 BOTGUARD_CONF_DIR 必须是绝对路径"
  [[ -e "$BOTGUARD_ENV_FILE" ]] || die "环境变量文件不存在: ${BOTGUARD_ENV_FILE}（参考 deploy/botguard.env.example）"
  # systemd 的 EnvironmentFile 不认 export，带 export 的行会被忽略，服务因缺密钥起不来。
  if $SUDO grep -qE '^[[:space:]]*export[[:space:]]' "$BOTGUARD_ENV_FILE"; then
    die "$BOTGUARD_ENV_FILE 里有 export 开头的行，systemd 不识别。去掉: sudo sed -i 's/^[[:space:]]*export[[:space:]]*//' $BOTGUARD_ENV_FILE"
  fi
  for svc in $ALL_SERVICES; do
    conf="$(conf_file "$svc")"
    [[ -f "$conf" ]] || die "配置文件不存在: $conf"
  done
  ensure_built "$ALL_SERVICES"

  tmp="$(mktemp)"
  # shellcheck disable=SC2064
  trap "rm -f '$tmp'" EXIT
  for svc in $ALL_SERVICES; do
    unit="$(unit_name "$svc")"
    # 脚本方式启动的进程先停掉，否则和 systemd 抢端口。
    if ! uses_systemd "$svc" && running_pid "$svc" >/dev/null; then manual_stop "$svc"; fi
    sed \
      -e "s|__PROJECT_DIR__|$(escape_sed "$ROOT_DIR")|g" \
      -e "s|__RUN_USER__|$(escape_sed "$run_user")|g" \
      -e "s|__RUN_GROUP__|$(escape_sed "$run_group")|g" \
      -e "s|__ENV_FILE__|$(escape_sed "$BOTGUARD_ENV_FILE")|g" \
      -e "s|__CONF_DIR__|$(escape_sed "$BOTGUARD_CONF_DIR")|g" \
      -e "s|__SERVICE__|$svc|g" \
      "$TEMPLATE_FILE" > "$tmp"
    $SUDO install -m 0644 "$tmp" "$UNIT_DIR/$unit.service"
    echo "已安装 $UNIT_DIR/$unit.service"
  done
  if [[ "$FROM_SOURCE" -eq 0 ]]; then install_updater "$run_group"; fi
  $SUDO systemctl daemon-reload
  for svc in $ALL_SERVICES; do
    $SUDO systemctl enable "$(unit_name "$svc")" >/dev/null 2>&1
  done
  if [[ "$FROM_SOURCE" -eq 0 ]]; then
    # 重新安装能把撞上启动次数限制而停下的 path 单元恢复过来。
    $SUDO systemctl reset-failed "$UPDATE_UNIT.path" "$UPDATE_UNIT.service" >/dev/null 2>&1 || true
    $SUDO systemctl enable --now "$UPDATE_UNIT.path" >/dev/null 2>&1
  fi
  echo "代码目录 ${ROOT_DIR}，运行用户 $run_user:$run_group"
  echo "配置目录 ${BOTGUARD_CONF_DIR}，环境变量 $BOTGUARD_ENV_FILE"
  echo "已设为开机自启"
  if [[ "$start_now" -eq 1 ]]; then
    restart "$ALL_SERVICES"
    status "$ALL_SERVICES"
  fi
}

uninstall_systemd() {
  local svc unit
  require_systemd
  uninstall_updater
  for svc in $(reverse_words "$ALL_SERVICES"); do
    unit="$(unit_name "$svc")"
    if [[ ! -f "$UNIT_DIR/$unit.service" ]]; then
      echo "$unit 没有安装"
      continue
    fi
    $SUDO systemctl disable --now "$unit" >/dev/null 2>&1 || true
    $SUDO rm -f "$UNIT_DIR/$unit.service"
    $SUDO systemctl reset-failed "$unit" >/dev/null 2>&1 || true
    echo "已停止并删除 $unit"
  done
  $SUDO systemctl daemon-reload
}

# ---------- launchd ----------

# 路径写进 XML：转义 &、<、>，再转义 sed 替换串里的特殊字符。
# 不用 ${v//&/...}：bash 5.2 起替换串里的 & 表示匹配到的文本。
escape_plist() {
  escape_sed "$(printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g')"
}

install_launchd() {
  local start_now=1 svc conf plist tmp
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --no-start)
        start_now=0
        shift
        ;;
      *) die "install-launchd 不认识的参数: $1" ;;
    esac
  done
  [[ "$OS" == Darwin ]] || die "install-launchd 只用于 macOS；Linux 用 install-systemd"
  [[ "$(id -u)" -ne 0 ]] || die "请用普通用户执行（不要 sudo），服务会以当前用户运行"
  [[ -f "$PLIST_TEMPLATE" ]] || die "找不到模板: $PLIST_TEMPLATE"
  [[ -e "$BOTGUARD_ENV_FILE" ]] || die "环境变量文件不存在: ${BOTGUARD_ENV_FILE}（先执行 botguard init）"
  for svc in $ALL_SERVICES; do
    conf="$(conf_file "$svc")"
    [[ -f "$conf" ]] || die "配置文件不存在: $conf"
  done
  ensure_built "$ALL_SERVICES"
  mkdir -p "$AGENT_DIR" "$LOG_DIR"
  for svc in $ALL_SERVICES; do
    plist="$(plist_file "$svc")"
    # 脚本方式启动的进程先停掉，否则和 launchd 抢端口；已加载的旧服务先卸下，新的 plist 才会生效。
    if uses_launchd "$svc"; then
      launchd_stop "$svc"
    elif running_pid "$svc" >/dev/null; then
      manual_stop "$svc"
    fi
    tmp="$(mktemp "$plist.XXXXXX")"
    sed \
      -e "s|__PROJECT_DIR__|$(escape_plist "$ROOT_DIR")|g" \
      -e "s|__SERVICE__|$svc|g" \
      "$PLIST_TEMPLATE" > "$tmp"
    chmod 0644 "$tmp"
    mv -f "$tmp" "$plist"
    echo "已安装 $plist"
  done
  echo "程序目录 ${ROOT_DIR}，以当前用户 $(id -un) 运行，登录后自动启动"
  echo "配置目录 ${BOTGUARD_CONF_DIR}，环境变量 ${BOTGUARD_ENV_FILE}，日志 $LOG_DIR"
  if [[ "$start_now" -eq 1 ]]; then
    for svc in $ALL_SERVICES; do
      launchd_start "$svc"
      wait_healthy "$svc" || true
    done
    status "$ALL_SERVICES"
  fi
}

uninstall_launchd() {
  local svc plist
  [[ "$OS" == Darwin ]] || die "uninstall-launchd 只用于 macOS"
  for svc in $(reverse_words "$ALL_SERVICES"); do
    plist="$(plist_file "$svc")"
    if [[ ! -f "$plist" ]]; then
      echo "$(launchd_label "$svc") 没有安装"
      continue
    fi
    launchd_stop "$svc"
    rm -f "$plist"
    echo "已停止并删除 $(launchd_label "$svc")"
  done
}

main() {
  local cmd="${1:-help}"
  [[ $# -gt 0 ]] && shift
  case "$cmd" in
    start | stop | restart | rebuild | update | build | status)
      [[ $# -le 1 ]] || die "$cmd 只接受一个服务参数"
      "$cmd" "$(parse_services "${1:-all}")"
      ;;
    migrate) migrate ;;
    upgrade)
      [[ $# -le 1 ]] || die "upgrade 只接受一个版本参数"
      upgrade "${1:-latest}"
      ;;
    finish-upgrade)
      [[ $# -eq 0 ]] || die "finish-upgrade 不接受参数"
      as_root finish-upgrade
      if [[ -f "$UPGRADE_MARK" ]]; then finish_upgrade; else echo "没有未完成的升级"; fi
      ;;
    backup)
      [[ $# -eq 0 ]] || die "backup 不接受参数"
      as_root backup
      backup
      ;;
    restore)
      as_root restore "$@"
      restore "$@"
      ;;
    ctl) ctl "$@" ;;
    logs) logs "$@" ;;
    init) init_server "$@" ;;
    run)
      [[ $# -eq 1 ]] || die "run 需要指定服务: gateway 或 admin-web"
      run_service "$1"
      ;;
    self-update) self_update ;;
    install-systemd) install_systemd "$@" ;;
    install-launchd) install_launchd "$@" ;;
    uninstall-launchd) uninstall_launchd ;;
    uninstall-systemd) uninstall_systemd ;;
    help | -h | --help) usage ;;
    *)
      usage
      die "未知命令: $cmd"
      ;;
  esac
}

main "$@"
