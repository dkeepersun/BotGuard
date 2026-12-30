#!/usr/bin/env bash
# Docker Compose 部署：从上一个正式版升级到本地构建的镜像，再备份、恢复。
# 会创建名为 botguard 的 compose 项目并占用 8090/8091，只在 CI 或一次性环境里运行。
# 用法: upgrade_docker_test.sh <起始版本> <新版本>；新版本的镜像要先构建好。
set -euo pipefail
FROM="$1" TO="$2"
SRC="$(cd "$(dirname "$0")/../.." && pwd)"
[[ -z "$(docker ps -aq --filter label=com.docker.compose.project=botguard)$(docker volume ls -q --filter name='^botguard_')" ]] || {
  echo "这台机器已经有 BotGuard 的容器或数据卷，不能运行" >&2
  exit 1
}
W="$(mktemp -d)"
D="$W/app"
DATA=/var/lib/botguard
dc() { docker compose -f "$D/compose.yml" --env-file "$D/.env" "$@"; }
ctl() { dc exec -T gateway botguard-ctl "$@"; }
fail() {
  echo "失败: $*" >&2
  dc logs --tail 40 >&2 || true
  exit 1
}
check() {
  local p
  for p in 8090 8091; do
    [[ "$(curl -s -m 3 "http://127.0.0.1:$p/readyz" || true)" == *'"ready"'* ]] || fail "$p 没有就绪"
  done
  [[ "$(ctl app list)" == *one* ]] || fail "应用数据丢失"
}

echo "== 安装正式版 $FROM"
sh "$SRC/scripts/install.sh" --method docker --version "$FROM" --dir "$D" -y
ctl app create -name one
check

echo "== $FROM → $TO"
mkdir -p "$W/raw/$TO/deploy/docker"
cp "$SRC/deploy/docker/compose.yml" "$W/raw/$TO/deploy/docker/"
BOTGUARD_RAW_BASE="file://$W/raw" sh "$SRC/scripts/install.sh" --method docker --version "$TO" --dir "$D" -y
[[ "$(dc images gateway)" == *"${TO#v}"* ]] || fail "没有换成新镜像"
check

echo "== 备份和恢复"
ctl data backup -out "$DATA/test.db"
ctl app create -name two
if dc exec -T gateway botguard-ctl data restore -in "$DATA/test.db"; then fail "服务运行时不该允许恢复"; fi
dc stop gateway admin-web
dc run --rm -T --no-deps gateway botguard-ctl data restore -in "$DATA/test.db"
dc up -d --wait
check
[[ "$(ctl app list)" != *two* ]] || fail "恢复后还有备份之后的数据"

echo "全部通过（docker）"
