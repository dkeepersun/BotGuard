#!/bin/sh
# deb 的 postinst（参数 configure [旧版本]）和 rpm 的 %post（参数 1 安装、2 升级）共用。
# 首次安装：生成 /etc/botguard 配置和密钥、创建 botguard 用户、注册并启动 systemd 服务。
# 升级：备份，迁移库结构，重新渲染单元文件并重启，确认服务可用。配置和数据不动。
# 环境变量（scripts/install.sh 会传入）：BOTGUARD_LISTEN、BOTGUARD_PUBLIC_ENDPOINT、BOTGUARD_NO_START=1。
set -e

BG=/opt/botguard/scripts/botguard.sh
MARK=/opt/botguard/.upgrade-pending
UNIT=/etc/systemd/system/botguard-gateway.service

case "${1:-}" in
  configure) if [ -n "${2:-}" ]; then action=upgrade; else action=install; fi ;;
  1) action=install ;;
  2) action=upgrade ;;
  *) exit 0 ;;
esac

has_systemd() { [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; }

if [ "$action" = install ]; then
  set -- init -y
  if [ -n "${BOTGUARD_LISTEN:-}" ]; then set -- "$@" --listen "$BOTGUARD_LISTEN"; fi
  if [ -n "${BOTGUARD_PUBLIC_ENDPOINT:-}" ]; then set -- "$@" --public-endpoint "$BOTGUARD_PUBLIC_ENDPOINT"; fi
  "$BG" "$@"
  if has_systemd; then
    if [ "${BOTGUARD_NO_START:-0}" = 1 ]; then
      "$BG" install-systemd --user botguard --no-start
    else
      # 启动失败（例如 Redis 还没装好）不让整个包安装失败，修好后 botguard restart 即可。
      "$BG" install-systemd --user botguard || echo "BotGuard 服务没有启动成功，查看日志: botguard logs gateway -n 50" >&2
    fi
  else
    echo "没有检测到运行中的 systemd，跳过服务注册；之后可执行: botguard install-systemd --user botguard"
  fi
  cat <<'EOF'

BotGuard 已安装。
  创建第一个管理员: sudo botguard ctl admin create -username admin
  查看状态:         botguard status
  配置文件:         /etc/botguard/（修改后 sudo botguard restart）
EOF
  exit 0
fi

# 失败时不让包管理器报错：dpkg 会把包留在“未配置”状态，影响这台机器上其他软件的安装。
# 没做完的升级由 .upgrade-pending 标记，botguard status 会提示，管理后台一键升级也据此判断成败。
if has_systemd && [ -f "$UNIT" ]; then
  # .upgrade-from 由 preinstall.sh 写入。
  printf 'from=%s\n' "$(cat /opt/botguard/.upgrade-from 2>/dev/null || true)" > "$MARK"
  rm -f /opt/botguard/.upgrade-from
  "$BG" finish-upgrade || echo "BotGuard 升级没有完成，处理上面的问题后执行: sudo botguard finish-upgrade" >&2
fi
exit 0
