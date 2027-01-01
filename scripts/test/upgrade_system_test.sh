#!/usr/bin/env bash
# 在一台全新的 systemd 机器上（CI runner 或一次性容器）从上一个正式版真实升级，再从备份恢复。
# 会安装 BotGuard 和 Redis，不要在自己的机器上运行。
# 用法: upgrade_system_test.sh <binary|deb> <起始版本> <新包目录>
#   新包目录里有 v99.0.0、v99.0.1、v99.0.2 三个子目录，内容是 scripts/release.sh 的 dist/。
set -euo pipefail
METHOD="$1" FROM="$2" PKGS="$(cd "$3" && pwd)"
HERE="$(cd "$(dirname "$0")/.." && pwd)"
SITE=http://127.0.0.1:18080
ARCH="$(dpkg --print-architecture)"
SUDO=""
if [[ "$(id -u)" -ne 0 ]]; then SUDO=sudo; fi
MARK=/opt/botguard/.upgrade-pending
BACKUPS=/var/backups/botguard

fail() {
  echo "失败: $*" >&2
  $SUDO journalctl -u botguard-gateway -u botguard-admin-web -n 40 --no-pager >&2 || true
  $SUDO cat /var/lib/botguard-update/update.log >&2 2>/dev/null || true
  exit 1
}
step() { echo; echo "== $*"; }
backups() { $SUDO find "$BACKUPS" -mindepth 1 -maxdepth 1 -name "*-$1" 2>/dev/null | sort; }
apps() { $SUDO botguard ctl app list; }
check() {
  local p body
  [[ "$(cat /opt/botguard/VERSION)" == "$1" ]] || fail "版本是 $(cat /opt/botguard/VERSION)，应为 $1"
  [[ ! -e "$MARK" ]] || fail "升级标记还在"
  for p in 8090 8091; do
    # 首次安装时 Redis 可能比 BotGuard 晚启动。
    for _ in $(seq 1 30); do
      body="$(curl -s -m 3 "http://127.0.0.1:$p/readyz" || true)"
      if [[ "$body" == *'"ready"'* ]]; then break; fi
      sleep 1
    done
    [[ "$body" == *'"ready"'* ]] || fail "$p 没有就绪: $body"
  done
  [[ "$(apps)" == *one* ]] || fail "应用数据丢失"
}
upgrade_to() {
  if [[ "$METHOD" == deb ]]; then
    $SUDO env DEBIAN_FRONTEND=noninteractive apt-get install -y "$PKGS/$1/botguard_${1#v}_$ARCH.deb"
  else
    $SUDO env BOTGUARD_RELEASE_BASE="$SITE" botguard upgrade "$1"
  fi
}

# 代替 GitHub Releases：/download/<版本>/<文件>，/latest 重定向到 v99.0.2。
mkdir -p /tmp/bg-site
ln -sfn "$PKGS" /tmp/bg-site/download
cat > /tmp/bg-site/server.py <<'P'
import http.server, os
os.chdir("/tmp/bg-site")
class H(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *a): pass
    def redirect(self):
        self.send_response(302); self.send_header("Location", "/tag/v99.0.2"); self.end_headers()
    def do_HEAD(self):
        if self.path == "/latest": return self.redirect()
        if self.path.startswith("/tag/"):
            self.send_response(200); self.end_headers(); return
        super().do_HEAD()
http.server.ThreadingHTTPServer(("127.0.0.1", 18080), H).serve_forever()
P
python3 /tmp/bg-site/server.py &
trap 'kill %1 2>/dev/null || true' EXIT

step "安装正式版 $FROM"
if [[ "$METHOD" == deb ]]; then
  curl -fsSL -o /tmp/from.deb "https://github.com/dkeepersun/BotGuard/releases/download/$FROM/botguard_${FROM#v}_$ARCH.deb"
  $SUDO apt-get update -qq
  $SUDO env DEBIAN_FRONTEND=noninteractive apt-get install -y /tmp/from.deb
else
  sh "$HERE/install.sh" --method binary --version "$FROM" -y
fi
$SUDO botguard ctl app create -name one
check "$FROM"

step "$FROM → v99.0.0"
upgrade_to v99.0.0
check v99.0.0

step "v99.0.0 → v99.0.1"
upgrade_to v99.0.1
check v99.0.1
b="$(backups auto | tail -n 1)"
[[ -n "$b" ]] || fail "没有自动备份"
[[ "$($SUDO stat -c '%a %U' "$b")" == "700 root" ]] || fail "备份目录权限不对"
[[ "$b" == *-v99.0.0-auto ]] || fail "备份名应该是升级前的版本: $b"
$SUDO test -s "$b/botguard.db" || fail "备份里没有数据库"
[[ "$($SUDO stat -c '%a %U' "$b/config/botguard.env")" == "600 root" ]] || fail "备份的密钥权限不对"

step "备份和恢复（普通用户用 sudo 权限执行）"
# cron.d 的 PATH 里没有 sbin。
$SUDO env -i PATH=/usr/bin:/bin "$(command -v botguard)" backup
m="$(basename "$(backups manual | tail -n 1)")"
$SUDO botguard ctl app create -name two
botguard restore "$m" -y
check v99.0.1
[[ "$(apps)" != *two* ]] || fail "恢复后还有备份之后的数据"
[[ "$($SUDO stat -c '%a %U' /var/lib/botguard/botguard.db)" == "600 botguard" ]] || fail "数据库属主不对"
[[ -z "$($SUDO find "$BACKUPS" -name '.tmp.*')" ]] || fail "留下了临时目录"

if [[ "$METHOD" == deb ]]; then
  step "没能重启服务：不能报告升级成功"
  $SUDO mv /opt/botguard/deploy/systemd/botguard.service.tmpl /tmp/tmpl
  printf 'from=v99.0.0\nto=v99.0.1\nbackup=%s\n' "$b" | $SUDO tee "$MARK" >/dev/null
  if $SUDO botguard finish-upgrade; then fail "旧进程还在运行，不该报告成功"; fi
  [[ -e "$MARK" ]] || fail "标记应该保留"
  $SUDO mv /tmp/tmpl /opt/botguard/deploy/systemd/botguard.service.tmpl
  $SUDO botguard finish-upgrade
  check v99.0.1
fi

if [[ "$METHOD" == binary ]]; then
  request() {
    local s=""
    printf 'version=v99.0.2\nrequested_by=admin\n' | $SUDO tee /var/lib/botguard/update-request.new >/dev/null
    $SUDO chown botguard /var/lib/botguard/update-request.new
    $SUDO mv /var/lib/botguard/update-request.new /var/lib/botguard/update-request
    for _ in $(seq 1 120); do
      sleep 1
      if $SUDO test -e /var/lib/botguard/update-request; then continue; fi
      s="$($SUDO cat /var/lib/botguard-update/status.json)"
      if [[ "$s" == *'"to":"v99.0.2"'* && "$s" != *'"running"'* ]]; then
        echo "$s"
        [[ "$s" == *"\"state\":\"$1\""* ]] || fail "一键升级的状态应为 $1"
        return 0
      fi
    done
    fail "一键升级没有结束: $s"
  }
  step "一键升级：Redis 停了，新版本不能就绪，报告失败"
  $SUDO install -d /etc/systemd/system/botguard-update.service.d
  printf '[Service]\nEnvironment=BOTGUARD_RELEASE_BASE=%s BOTGUARD_READY_TIMEOUT=5\n' "$SITE" |
    $SUDO tee /etc/systemd/system/botguard-update.service.d/test.conf >/dev/null
  $SUDO systemctl daemon-reload
  $SUDO systemctl stop redis-server
  request failed
  [[ -e "$MARK" ]] || fail "没有留下升级标记"
  step "修好后再次提交同一个版本，接着做完"
  $SUDO systemctl start redis-server
  request succeeded
  check v99.0.2
fi

step "退回 ${FROM}：恢复旧数据，再装旧程序"
$SUDO botguard restore "$(basename "$(backups auto | head -n 1)")" -y --no-start
if [[ "$METHOD" == deb ]]; then
  $SUDO env DEBIAN_FRONTEND=noninteractive apt-get install -y --allow-downgrades /tmp/from.deb
else
  case "$FROM" in
    v0.[0-8].*) $SUDO env BOTGUARD_RELEASE_PUBKEY=none botguard upgrade "$FROM" ;;
    *) $SUDO botguard upgrade "$FROM" ;;
  esac
fi
check "$FROM"
echo
echo "全部通过（${METHOD}）"
