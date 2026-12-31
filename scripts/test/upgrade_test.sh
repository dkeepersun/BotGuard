#!/usr/bin/env bash
# 升级、备份、恢复的端到端测试：在临时目录里装一份发布包，用真实的程序和单独的 Redis，
# 逐个制造失败。不碰本机已安装的 BotGuard（HOME 换成临时目录，端口单独分配）。
# 需要 go、redis-server、curl、python3。
# 用法: scripts/test/upgrade_test.sh [release|source]；不带参数时两组同时跑。
set -euo pipefail
if [[ $# -eq 0 ]]; then
  "$0" release &
  a=$!
  "$0" source &
  b=$!
  rc=0
  wait "$a" || rc=1
  wait "$b" || rc=1
  exit "$rc"
fi
GROUP="$1"
export LC_ALL=C.UTF-8
SRC="$(cd "$(dirname "$0")/../.." && pwd)"
[[ ! -e /etc/botguard/gateway.yaml ]] || { echo "这台机器装了 BotGuard，跳过以免影响它" >&2; exit 1; }
W="$(cd "$(mktemp -d)" && pwd -P)"
APP="$W/app dir"
BG="$APP/scripts/botguard.sh"
# 在换 HOME 之前编译，用原来的缓存。
mkdir -p "$W/bin" "$W/home" "$W/site"
for p in gateway admin-web botguard-ctl; do (cd "$SRC" && CGO_ENABLED=0 go build -o "$W/bin/$p" "./cmd/$p"); done
(cd "$SRC" && CGO_ENABLED=0 go build -o "$W/releasesign" ./tools/releasesign)
export HOME="$W/home" BOTGUARD_RELEASE_BASE="file://$W/site" BOTGUARD_READY_TIMEOUT=20
unset BOTGUARD_CONF_DIR BOTGUARD_ENV_FILE BOTGUARD_BACKUP_DIR BOTGUARD_DB_DSN BOTGUARD_DB_DRIVER

cleanup() {
  local rc=$?
  "$BG" stop >/dev/null 2>&1 || true
  if [[ -n "${REDIS_PID:-}" ]]; then kill "$REDIS_PID" 2>/dev/null || true; fi
  if [[ "$rc" -ne 0 ]]; then tail -n 40 "$W/out" "$APP"/logs/*.log 2>/dev/null || true; fi
  rm -rf "$W"
  exit "$rc"
}
trap cleanup EXIT
fail() { echo "失败（${GROUP}）: $*" >&2; exit 1; }
step() { echo "== [$GROUP] $*"; }
# run <期望退出码> 命令...：输出留在 $W/out。
run() {
  local want="$1" rc=0
  shift
  "$@" > "$W/out" 2>&1 < /dev/null || rc=$?
  [[ "$rc" -eq "$want" ]] || fail "$* 退出码 ${rc}，应为 $want"
}
said() { grep -q -- "$1" "$W/out" || fail "输出里没有「$1」"; }
version() { cat "$APP/VERSION"; }
apps() { "$BG" ctl app list; }
count() { find "$APP/backups" -maxdepth 1 -name "*-$1" | wc -l | tr -d ' '; }
pids() { cat "$APP/logs/gateway.pid" "$APP/logs/admin-web.pid"; }

read -r P1 P2 P3 < <(python3 - <<'P'
import socket
s=[socket.socket() for _ in range(3)]
for x in s: x.bind(("127.0.0.1",0))
print(*[x.getsockname()[1] for x in s])
P
)
case "$(uname -s)" in Darwin) os=darwin ;; *) os=linux ;; esac
case "$(uname -m)" in x86_64 | amd64) arch=amd64 ;; *) arch=arm64 ;; esac

# release <版本> [程序 脚本]：组装一个发布包；程序都一样，只有 VERSION 不同。
release() {
  local name="botguard_${1#v}_${os}_${arch}" d
  d="$W/stage/$name"
  mkdir -p "$d/configs" "$d/docs" "$d/deploy/systemd" "$d/deploy/launchd" "$d/scripts" "$W/site/download/$1"
  cp -R "$W/bin" "$d/bin"
  cp "$SRC/scripts/botguard.sh" "$d/scripts/"
  cp "$SRC"/configs/{gateway,admin-web}.yaml "$d/configs/"
  cp "$SRC/deploy/systemd/botguard.service.tmpl" "$d/deploy/systemd/"
  cp "$SRC/deploy/launchd/botguard.plist.tmpl" "$d/deploy/launchd/"
  cp "$SRC/deploy/botguard.env.example" "$d/deploy/"
  cp "$SRC/docs/deploy.md" "$d/docs/"
  cp "$SRC/LICENSE" "$SRC/README.md" "$d/"
  echo "$1" > "$d/VERSION"
  # 换成一个包装，用来制造失败；exec -a 保留原来的进程名，管理脚本靠它认出进程。
  if [[ -n "${2:-}" ]]; then
    rm "$d/bin/$2"
    printf '#!/usr/bin/env bash\n%s\nexec -a "$0" "%s/bin/%s" "$@"\n' "$3" "$W" "$2" > "$d/bin/$2"
    chmod +x "$d/bin/$2"
  fi
  tar -czf "$W/site/download/$1/$name.tar.gz" -C "$W/stage" "$name"
  (cd "$W/site/download/$1" && { sha256sum "$name.tar.gz" 2>/dev/null || shasum -a 256 "$name.tar.gz"; } > checksums.txt)
}
release v1.0.0
release v1.0.1
release v1.0.2 botguard-ctl "if [ \"\$1 \$2\" = 'migrate up' ] && [ -e '$W/fail' ]; then echo boom >&2; exit 1; fi"
release v1.0.3 gateway "if [ -e '$W/fail' ]; then echo boom >&2; exit 1; fi"

redis-server --port "$P3" --bind 127.0.0.1 --save '' --dir "$W" > "$W/redis.log" 2>&1 &
REDIS_PID=$!
mkdir -p "$APP"
cp -R "$W/stage/botguard_1.0.0_${os}_${arch}/." "$APP/"
python3 - "$APP/configs" "$P1" "$P2" "$P3" <<'P'
import re,sys
d,p1,p2,p3=sys.argv[1:]
for f,p in (("gateway",p1),("admin-web",p2)):
    t=open(f"{d}/{f}.yaml",encoding="utf-8").read()
    t=re.sub(r"(?m)^Port:.*",f"Port: {p}",t)
    t=re.sub(r"(?m)^Host:.*",'Host: "127.0.0.1"',t)  # 带引号的写法也要能识别
    t=t.replace("127.0.0.1:6379",f"127.0.0.1:{p3}")
    open(f"{d}/{f}.yaml","w",encoding="utf-8").write(t)
P
key() { head -c 32 /dev/urandom | base64 | tr -d '\n'; }
cat > "$APP/.env" <<ENV
BOTGUARD_CHALLENGE_KEY_K1='$(key)'
BOTGUARD_SECRET_KEK='k1:$(key)'
BOTGUARD_GATEWAY_URL='http://127.0.0.1:$P1'
BOTGUARD_ADMIN_INSECURE_COOKIE='1'
ENV
chmod 600 "$APP/.env"

if [[ "$GROUP" == source ]]; then
  # 源码目录：真实的 git 仓库，go 换成假的，直接拿编译好的程序。
  mkdir -p "$W/fake"
  cat > "$W/fake/go" <<SH
#!/usr/bin/env bash
[[ ! -e "$W/nobuild" ]] || exit 1
while [[ "\$1" != -o ]]; do shift; done
cp "$W/bin/\${3#./cmd/}" "\$2"
SH
  chmod +x "$W/fake/go"
  export PATH="$W/fake:$PATH"
  export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com
  commit() { git -C "$W/dev" commit -q --allow-empty -m "$1" && git -C "$W/dev" tag "$1" && git -C "$W/dev" push -q origin HEAD --tags; }
  rm "$APP/VERSION"
  echo "module example.com/x" > "$APP/go.mod"
  printf '/bin/\n/data/\n/logs/\n/backups/\n/.env\n/.upgrade-pending\n' > "$APP/.gitignore"
  git -C "$APP" init -q -b main
  git -C "$APP" add -A
  git -C "$APP" commit -q -m v1
  git -C "$APP" tag v1
  git clone -q --bare "$APP" "$W/origin.git"
  git -C "$APP" remote add origin "$W/origin.git"
  git -C "$APP" fetch -q
  git -C "$APP" branch -q -u origin/main
  git clone -q "$W/origin.git" "$W/dev"

  step "编译失败：不动服务，finish-upgrade 不会误报完成"
  run 0 "$BG" start
  run 0 "$BG" ctl app create -name one
  old="$(pids)"
  commit v2
  touch "$W/nobuild"
  run 1 "$BG" update
  run 1 "$BG" finish-upgrade
  said "还没有编译成功"
  [[ "$(pids)" == "$old" ]] || fail "不该重启"
  rm "$W/nobuild"

  step "重试后完成，备份记的是升级前的版本"
  run 0 "$BG" update
  said "已升级到 v2"
  [[ "$(pids)" != "$old" && "$(count auto)" == 1 && "$(cat "$APP"/backups/*-auto/VERSION)" == v1 ]] || fail "升级后的状态不对"

  step "没有就绪：重试同一版本沿用备份，拉到新代码则重新备份"
  commit v3
  kill "$REDIS_PID"
  wait "$REDIS_PID" 2>/dev/null || true
  run 1 env BOTGUARD_READY_TIMEOUT=2 "$BG" update
  run 1 env BOTGUARD_READY_TIMEOUT=2 "$BG" update
  [[ "$(count auto)" == 2 ]] || fail "重试不该再备份"
  redis-server --port "$P3" --bind 127.0.0.1 --save '' --dir "$W" > "$W/redis.log" 2>&1 &
  REDIS_PID=$!
  commit v4
  run 0 "$BG" update
  said "已升级到 v4"
  [[ "$(count auto)" == 3 && ! -e "$APP/.upgrade-pending" ]] || fail "新代码应该重新备份"
  [[ "$(cat "$APP"/backups/*-v3-auto/VERSION)" == v3 ]] || fail "备份的版本不对"
  echo "全部通过（source）"
  exit 0
fi

step "启动 v1.0.0"
run 0 "$BG" start
run 0 "$BG" ctl app create -name one

step "正常升级：先备份，完成后没有标记"
run 0 "$BG" upgrade v1.0.1
said "已升级到 v1.0.1"
[[ "$(version)" == v1.0.1 && ! -e "$APP/.upgrade-pending" && "$(count auto)" == 1 ]] || fail "升级后的状态不对"
b="$(echo "$APP"/backups/*-auto)"
[[ -s "$b/botguard.db" && -s "$b/config/botguard.env" && "$(cat "$b/VERSION")" == v1.0.0 ]] || fail "备份不完整"
[[ -z "$(find "$b" -type f -perm -044 -name 'botguard.*')" ]] || fail "备份能被其他用户读取"
run 0 "$BG" upgrade v1.0.1
said "已经是 v1.0.1"

step "备份失败：放弃升级，程序不变"
old="$(pids)"
run 1 env BOTGUARD_BACKUP_DIR="$APP/VERSION" "$BG" upgrade v1.0.2
said "没有替换程序"
[[ "$(version)" == v1.0.1 && ! -e "$APP/.upgrade-pending" && "$(pids)" == "$old" ]] || fail "备份失败后不该有改动"

step "替换到一半失败：finish-upgrade 不会误报完成"
if [[ "$(id -u)" -ne 0 ]]; then
  chmod 500 "$APP/bin"
  run 1 "$BG" upgrade v1.0.0
  chmod 755 "$APP/bin"
  run 1 "$BG" finish-upgrade
  said "没有全部替换"
  run 0 "$BG" upgrade v1.0.0
  run 0 "$BG" upgrade v1.0.1
  rm -r "$APP"/backups/*-v1.0.1*-auto "$APP/backups/$(basename "$b")"
  old="$(pids)"
fi

step "迁移失败：不重启，可以重试"
touch "$W/fail"
run 1 "$BG" upgrade v1.0.2
said "数据库迁移失败"
[[ "$(pids)" == "$old" && -e "$APP/.upgrade-pending" ]] || fail "迁移失败后不该重启"
"$BG" status > "$W/out" 2>&1
said "没有完成"
run 1 "$BG" upgrade v1.0.2
said "接着做"
[[ "$(count auto)" == 2 ]] || fail "重试不该再备份一次"
rm "$W/fail"
run 0 "$BG" upgrade v1.0.2
[[ "$(pids)" != "$old" && ! -e "$APP/.upgrade-pending" ]] || fail "重试后应该重启并完成"
run 0 "$BG" finish-upgrade
said "没有未完成的升级"

step "新版本起不来：报告失败，修好后接着做"
touch "$W/fail"
run 1 env BOTGUARD_READY_TIMEOUT=3 "$BG" upgrade v1.0.3
said "没有就绪"
[[ -e "$APP/.upgrade-pending" ]] || fail "标记应该保留"
rm "$W/fail"
run 0 "$BG" finish-upgrade
said "已升级到 v1.0.3"

step "恢复数据库"
run 0 "$BG" backup
m="$(basename "$(echo "$APP"/backups/*-manual)")"
run 0 "$BG" ctl app create -name two
run 1 "$BG" restore "$m"
said "请加 -y"
run 0 "$BG" restore "$m" -y
said "恢复完成"
apps > "$W/out"
grep -q one "$W/out" && ! grep -q two "$W/out" || fail "恢复后的数据不对"
ls "$APP"/data/*.before-restore-* >/dev/null || fail "原来的数据库应该保留"

step "密钥不同：拒绝只恢复数据库，服务不停"
cp "$APP/.env" "$W/env"
sed "s|^BOTGUARD_SECRET_KEK=.*|BOTGUARD_SECRET_KEK='k1:$(key)'|" "$W/env" > "$APP/.env"
old="$(pids)"
run 1 "$BG" restore "$m" -y
said "with-config"
[[ "$(pids)" == "$old" ]] || fail "拒绝恢复时不该停服务"
run 0 "$BG" restore "$m" -y --with-config
cmp "$APP/.env" "$W/env" || fail "配置没有恢复"

step "配置目录写不进去：现有配置不变，服务不停"
old="$(pids)"
cp "$APP/configs/gateway.yaml" "$W/gateway.yaml"
if [[ "$(id -u)" -ne 0 ]]; then
  chmod 500 "$APP/configs"
  run 1 "$BG" restore "$m" -y --with-config
  chmod 700 "$APP/configs"
  said "没有任何改动"
  cmp "$APP/configs/gateway.yaml" "$W/gateway.yaml" && cmp "$APP/.env" "$W/env" || fail "配置被改动"
  [[ "$(pids)" == "$old" ]] || fail "不该停服务"
fi

step "设了 http_proxy 也能确认就绪"
run 0 env http_proxy=http://127.0.0.1:1 "$BG" restore "$m" -y

step "损坏的备份：恢复失败，数据和配置不变，服务重新启动"
cp -R "$APP/backups/$m" "$APP/backups/bad-manual"
head -c 5000 /dev/urandom > "$APP/backups/bad-manual/botguard.db"
echo "# changed" >> "$APP/backups/bad-manual/config/botguard.env"
run 1 "$BG" restore bad-manual -y --with-config
said "恢复失败"
cmp "$APP/.env" "$W/env" || fail "失败的恢复改动了配置"
curl -fsS "http://127.0.0.1:$P1/readyz" >/dev/null || fail "服务没有重新启动"
apps > "$W/out"
said one

step "自动备份只留 5 份，手动的不删"
for n in 1 2 3 4 5; do mkdir "$APP/backups/2020010${n}T000000Z-v0.1.0-auto"; done
run 0 "$BG" upgrade v1.0.0
[[ ! -e "$APP/backups/20200101T000000Z-v0.1.0-auto" ]] || fail "应该先删最旧的"
[[ "$(count auto)" == 5 && "$(count manual)" == 2 ]] || fail "保留的份数不对: $(count auto) $(count manual)"
[[ -z "$(find "$APP/backups" -name '.tmp.*')" ]] || fail "留下了临时目录"

step "Ed25519 发布签名校验：缺签名、篡改包、跨版本重放均拒绝且不动现有文件，合法签名升级成功"
eval "$("$W/releasesign" keygen -id rel2026)"
eval "$("$W/releasesign" keygen -id rel2025 | sed 's/BOTGUARD_/OLD_BOTGUARD_/')"
old="$(pids)"

# 1. 开启 BOTGUARD_REQUIRE_SIGNATURE=1 但未配置公钥 → 拒绝升级
run 1 env BOTGUARD_REQUIRE_SIGNATURE=1 "$BG" upgrade v1.0.1
said "未配置发布公钥"
[[ "$(version)" == v1.0.0 && "$(pids)" == "$old" && ! -e "$APP/.upgrade-pending" ]] || fail "缺公钥时不该改动任何文件"

# 2. 配置公钥但发布目录缺少 checksums.txt.sig → 拒绝升级
run 1 env BOTGUARD_RELEASE_PUBKEY="$BOTGUARD_RELEASE_PUBKEY" "$BG" upgrade v1.0.1
said "下载 checksums.txt.sig 失败"
[[ "$(version)" == v1.0.0 && "$(pids)" == "$old" && ! -e "$APP/.upgrade-pending" ]] || fail "缺签名文件时不该改动任何文件"

# 3. 跨版本重放攻击：用 v1.0.0 版本标签签 v1.0.1 的 checksums.txt（即使篡改 version= 行也必须失败）
env BOTGUARD_RELEASE_SIGNING_KEY="$BOTGUARD_RELEASE_SIGNING_KEY" \
  "$W/releasesign" sign -version v1.0.0 -in "$W/site/download/v1.0.1/checksums.txt" -out "$W/site/download/v1.0.1/checksums.txt.sig" >/dev/null
run 1 env BOTGUARD_RELEASE_PUBKEY="$BOTGUARD_RELEASE_PUBKEY" "$BG" upgrade v1.0.1
said "发布包签名校验未通过"
sed 's/^version=v1.0.0$/version=v1.0.1/' "$W/site/download/v1.0.1/checksums.txt.sig" > "$W/site/download/v1.0.1/checksums.txt.sig.rewritten"
mv -f "$W/site/download/v1.0.1/checksums.txt.sig.rewritten" "$W/site/download/v1.0.1/checksums.txt.sig"
run 1 env BOTGUARD_RELEASE_PUBKEY="$BOTGUARD_RELEASE_PUBKEY" "$BG" upgrade v1.0.1
said "发布包签名校验未通过"
[[ "$(version)" == v1.0.0 && "$(pids)" == "$old" && ! -e "$APP/.upgrade-pending" ]] || fail "跨版本重放攻击后不该改动任何文件"

# 4. 正确签名后，篡改 checksums.txt 或篡改 tar.gz 均被拦截
env BOTGUARD_RELEASE_SIGNING_KEY="$BOTGUARD_RELEASE_SIGNING_KEY" \
  "$W/releasesign" sign -version v1.0.1 -in "$W/site/download/v1.0.1/checksums.txt" -out "$W/site/download/v1.0.1/checksums.txt.sig" >/dev/null
cp "$W/site/download/v1.0.1/checksums.txt" "$W/checksums.orig"
printf '\n' >> "$W/site/download/v1.0.1/checksums.txt"
run 1 env BOTGUARD_RELEASE_PUBKEY="$BOTGUARD_RELEASE_PUBKEY" "$BG" upgrade v1.0.1
said "发布包签名校验未通过"
mv -f "$W/checksums.orig" "$W/site/download/v1.0.1/checksums.txt"

tarpkg="$W/site/download/v1.0.1/botguard_1.0.1_${os}_${arch}.tar.gz"
cp "$tarpkg" "$W/tar.orig"
printf 'tampered' >> "$tarpkg"
run 1 env BOTGUARD_RELEASE_PUBKEY="$BOTGUARD_RELEASE_PUBKEY" "$BG" upgrade v1.0.1
said "校验和不符"
mv -f "$W/tar.orig" "$tarpkg"
[[ "$(version)" == v1.0.0 && "$(pids)" == "$old" && ! -e "$APP/.upgrade-pending" ]] || fail "篡改包后不该改动任何文件"

# 5. 支持公钥文件与多公钥轮换列表，合法签名的 v1.0.1 升级通过
mkdir -p "$APP/configs"
printf '# 发布公钥轮换清单\n%s,%s\n' "$OLD_BOTGUARD_RELEASE_PUBKEY" "$BOTGUARD_RELEASE_PUBKEY" > "$APP/configs/release-pubkey"
run 0 env BOTGUARD_REQUIRE_SIGNATURE=1 "$BG" upgrade v1.0.1
said "已升级到 v1.0.1"
[[ "$(version)" == v1.0.1 && "$(pids)" != "$old" && ! -e "$APP/.upgrade-pending" ]] || fail "签名校验通过后应完成升级"

echo "全部通过（release）"
