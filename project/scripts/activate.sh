#!/usr/bin/env bash
set -euo pipefail
base=$1 release=$2 service=$3 port=$4 user=$5
umask 077
cd "$base"
test -f "releases/$release/api" && test -f "releases/$release/web/index.html" && test -f "releases/$release/web/admin/index.html" || { echo '上传内容不完整' >&2; exit 1; }
test -f "releases/$release/app.env" && test ! -L "releases/$release/app.env" || { echo '服务配置缺失或类型不安全' >&2; exit 1; }
chmod 600 "releases/$release/app.env"
chmod 755 "releases/$release/api"
chmod 755 . releases "releases/$release" "releases/$release/web" "releases/$release/web/admin"
find "releases/$release/web" -type d -exec chmod 755 {} +
find "releases/$release/web" -type f -exec chmod 644 {} +

# Install/update the service with absolute paths; no shell evaluates config values.
unit=$(mktemp)
trap 'rm -f "$unit"' EXIT
printf '[Unit]\nDescription=AI Drama Studio API\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nType=simple\nUser=%s\nWorkingDirectory=%s\nEnvironmentFile=%s/current/app.env\nExecStart=%s/current/api\nRestart=on-failure\nRestartSec=3\nNoNewPrivileges=true\nProtectSystem=strict\nProtectHome=true\nPrivateTmp=true\nReadOnlyPaths=%s\n\n[Install]\nWantedBy=multi-user.target\n' "$user" "$base" "$base" "$base" "$base" > "$unit"
sudo -n install -m 0644 "$unit" "/etc/systemd/system/$service.service"
sudo -n systemctl daemon-reload

previous=''
if test -L current; then previous=$(readlink current); fi
rollback() {
if test -n "$previous"; then
    ln -sfn "$previous" current.next
    mv -Tf current.next current
    sudo -n systemctl restart "$service.service" || true
    sudo -n nginx -t && sudo -n systemctl reload nginx || true
    echo '健康检查未通过，已恢复上一版本；请检查 journalctl 日志' >&2
  else
    rm -f current
    sudo -n systemctl stop "$service.service" || true
    echo '首次发布失败，无可回滚版本；已停止服务' >&2
  fi
}
trap rollback ERR
ln -s "releases/$release" current.next
mv -Tf current.next current
sudo -n nginx -t
sudo -n systemctl reload nginx
sudo -n systemctl enable "$service.service" >/dev/null
sudo -n systemctl restart "$service.service"
healthy=0
for attempt in 1 2 3 4 5 6 7 8 9 10; do
  if curl --silent --fail --max-time 2 "http://127.0.0.1:$port/readyz" | grep -qx '{"status":"ready"}'; then healthy=1; break; fi
  sleep 1
done
if test "$healthy" -ne 1; then false; fi
trap - ERR
echo "发布激活：$release"
