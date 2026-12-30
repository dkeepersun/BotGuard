#!/bin/sh
# deb 的 preinst 和 rpm 的 %pre 共用：替换文件之前记下现在的版本，升级前的备份用它命名。
set -e
if [ -f /opt/botguard/VERSION ]; then
  cp /opt/botguard/VERSION /opt/botguard/.upgrade-from || true
fi
exit 0
