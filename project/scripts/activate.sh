#!/usr/bin/env bash
set -euo pipefail
base=$1 release=$2 service=$3 port=$4 user=$5 scope=${6:-all}
case "$scope" in all|api|web|user|admin|rollback) ;; *) exit 2;; esac
if ! [[ "$release" =~ ^r-[0-9]{8}-[0-9]{6}-[0-9a-f]{12}$ ]]; then
  [[ "$scope" = rollback && "$release" =~ ^r-[0-9a-f]{32}$ ]] || exit 2
fi
[[ "$service" =~ ^[A-Za-z_][A-Za-z0-9_-]*$ && "$user" =~ ^[A-Za-z_][A-Za-z0-9_-]*$ ]] || exit 2
umask 077
cd "$base"
base=$(pwd -P)
exec 9>.activate.lock
flock -n 9 || { echo '已有另一个发布正在切换版本' >&2; exit 1; }
next="releases/$release"
previous=''
if test -L current; then previous=$(readlink current); fi
test -d "$next" && test ! -L "$next" || { echo '找不到目标版本目录' >&2; exit 1; }
if test "$scope" = user || test "$scope" = admin; then
  test -n "$previous" && test -s "$next/web/$(test "$scope" = user && echo index.html || echo admin/index.html)" || { echo '缺少单端构建或现有版本' >&2; exit 1; }
  mv -- "$next/web" "$next/partial-web"
  cp -aL -- "$previous/web" "$next/web"
  cp -L -- "$previous/web.conf" "$next/web.conf"
  python3 - "$next" "$scope" <<'PY'
import filecmp, shutil, sys
from pathlib import Path
root, scope = Path(sys.argv[1]), sys.argv[2]
source, dest = root / 'partial-web', root / 'web'
entry = 'index.html' if scope == 'user' else 'admin/index.html'
for path in source.rglob('*'):
    if path.is_symlink(): raise SystemExit('构建产物包含符号链接')
    if not path.is_file(): continue
    rel = path.relative_to(source)
    target = dest / rel
    if target.exists() and str(rel) != entry and not filecmp.cmp(path, target, shallow=False):
        raise SystemExit('共享静态文件发生冲突，请整套发布 Web：' + str(rel))
    target.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(path, target)
shutil.rmtree(source)
PY
  scope=web
fi
if test "$scope" = rollback && test "$previous" = "$next"; then
  echo "目标版本已在线：$release"
  exit 0
fi
require_file() {
  test -s "$next/$1" && test ! -L "$next/$1" || { echo "发布缺少有效文件：$1" >&2; exit 1; }
}
# Resolve the other component under the activation lock. Keep direct links to
# immutable artifacts, not to `current` or through a chain of partial releases.
retain() {
  local source artifact=$1
  source=$(readlink -e -- "$previous/$1") || { echo "单端发布需要先整套发布：缺少 $1" >&2; exit 1; }
  # Older releases shipped app.env as a symlink to app.production.env.
  if test "$1" = app.env && test "${source##*/}" = app.production.env; then artifact=app.production.env; fi
  case "$source" in "$base"/releases/r-*/"$artifact") ;; *) echo "无效的已发布路径：$1" >&2; exit 1;; esac
  ln -s "../${source#"$base/releases/"}" "$next/$1"
}
if test "$scope" = rollback; then
  test ! -e "$next/.pending" || { echo '目标不是已可用的历史版本' >&2; exit 1; }
  for name in api api.conf app.env web web.conf; do
    resolved=$(readlink -e -- "$next/$name") || { echo "目标版本缺少 $name" >&2; exit 1; }
    case "$resolved" in
      "$base"/releases/r-*/"$name") ;;
      "$base"/releases/r-*/app.production.env) test "$name" = app.env || exit 1 ;;
      *) exit 1;;
    esac
  done
  for name in api api.conf app.env web.conf web/index.html web/admin/index.html; do test -s "$next/$name" || exit 1; done
elif test "$scope" = web; then
  test -n "$previous" || { echo '首次请整套发布'; exit 1; }
  for name in api api.conf app.env; do retain "$name"; done
else
  for name in api api.conf app.env; do require_file "$name"; done
  chmod 600 "$next/app.env"
  chmod 644 "$next/api.conf"
  chmod 755 "$next/api"
fi
if test "$scope" = rollback; then
  :
elif test "$scope" = api; then
  test -n "$previous" || { echo '首次请整套发布'; exit 1; }
  for name in web web.conf; do retain "$name"; done
else
  for name in web.conf web/index.html web/admin/index.html; do require_file "$name"; done
  chmod 644 "$next/web.conf"
  find "$next/web" -type d -exec chmod 755 {} +
  find "$next/web" -type f -exec chmod 644 {} +
fi
chmod 755 . releases "$next"

# No uploaded content is exposed by nginx. Keep the existing diagnostic path
# for older binaries and reserve a private root for other runtime media.
if test "$scope" != rollback; then
  sudo -n install -d -m 0755 "/var/log/$service"
  sudo -n install -d -m 0750 "/var/log/$service/nginx"
fi

api_touched=0 nginx_touched=0 unit_touched=0 had_unit=0
unit_path="/etc/systemd/system/$service.service"
rollback() {
  local failed=0
  trap - ERR
  if test "$unit_touched" = 1; then
    if test "$had_unit" = 1; then
      sudo -n install -m 0644 "$unit_backup" "$unit_path" || failed=1
    else
      sudo -n unlink "$unit_path" || failed=1
    fi
    sudo -n systemctl daemon-reload || failed=1
  fi
  if test -n "$previous"; then
    { ln -sfn "$previous" current.next && mv -Tf current.next current; } || failed=1
    if test "$api_touched" = 1; then sudo -n systemctl restart "$service.service" || failed=1; fi
  else
    rm -f current || failed=1
    if test "$api_touched" = 1; then sudo -n systemctl stop "$service.service" || failed=1; fi
  fi
  if test "$nginx_touched" = 1; then
    { sudo -n nginx -t && sudo -n systemctl reload nginx; } || failed=1
  fi
  if test "$failed" -ne 0; then
    echo '发布失败，自动恢复未完全成功；请立即检查 Nginx 和 systemd' >&2
  elif test -n "$previous"; then
    echo '发布失败，已切回上一版本；请检查日志' >&2
  else
    echo '首次发布失败，已停止服务并撤下本项目站点' >&2
  fi
  exit 1
}
trap rollback ERR
# systemd opens StandardOutput before setting up the service environment.
# Create the real parent explicitly; do not depend on LogsDirectory ordering.
if test "$scope" = all; then
  log_dir="/var/log/$service/api"
  test ! -L "$log_dir"
  sudo -n install -d -o "$user" -m 0700 -- "$log_dir"
  unit=$(mktemp)
  unit_backup=$(mktemp)
  trap 'rm -f -- "$unit" "$unit_backup"' EXIT
  if sudo -n test -f "$unit_path"; then
    sudo -n cat -- "$unit_path" > "$unit_backup"
    had_unit=1
  fi
  printf '[Unit]\nDescription=AI Drama Studio API\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nType=simple\nUser=%s\nWorkingDirectory=%s\nStateDirectory=%s %s/assets/uploads %s/assets/static %s/assets/images\nStateDirectoryMode=0700\nLogsDirectory=%s/api\nLogsDirectoryMode=0700\nStandardOutput=append:/var/log/%s/api/server.log\nStandardError=inherit\nEnvironment=APP_OPERATOR_TEST_DIR=/var/lib/%s/operator-tests\nEnvironment=APP_CLIENT_RELEASE_DIR=/var/lib/%s/client-releases\nEnvironmentFile=%s/current/app.env\nExecStart=%s/current/api\nRestart=on-failure\nRestartSec=3\nNoNewPrivileges=true\nProtectSystem=strict\nProtectHome=true\nPrivateTmp=true\nReadOnlyPaths=%s\n\n[Install]\nWantedBy=multi-user.target\n' "$user" "$base" "$service" "$service" "$service" "$service" "$service" "$service" "$service" "$service" "$base" "$base" "$base" > "$unit"
  unit_touched=1
  sudo -n install -m 0644 "$unit" "$unit_path"
  sudo -n systemctl daemon-reload
elif test "$scope" = api; then
  sudo -n systemctl is-active --quiet "$service.service"
fi
ln -s "$next" current.next
mv -Tf current.next current
sudo -n nginx -t
if test "$scope" != web; then
  api_touched=1
  sudo -n systemctl restart "$service.service"
  healthy=0
  for attempt in {1..10}; do
    if curl --noproxy '*' --silent --fail --max-time 2 "http://127.0.0.1:$port/readyz" | grep -qx '{"status":"ready"}'; then healthy=1; break; fi
    sleep 1
  done
  test "$healthy" = 1
fi
nginx_touched=1
sudo -n systemctl reload nginx
expect_status() {
  local host=$1 path=$2 expected=$3 site=$4 code attempt url
  local -a route
  # Older rollback targets have only HTTP; never fall back if an HTTPS check fails.
  if test "$scope" != rollback || grep -Eq '^[[:space:]]*listen 443 ssl;' "$base/current/$site.conf"; then
    route=(--resolve "$host:443:127.0.0.1")
    url="https://$host$path"
  else
    route=(-H "Host: $host")
    url="http://127.0.0.1$path"
  fi
  for attempt in {1..6}; do
    if code=$(curl --noproxy '*' -sS --max-time 3 "${route[@]}" -o /dev/null -w '%{http_code}' "$url") && test "$code" = "$expected"; then
      printf '%s%s -> %s\n' "$host" "$path" "$code"
      return 0
    fi
    sleep 1
  done
  printf '%s%s expected %s, got %s\n' "$host" "$path" "$expected" "${code:-000}" >&2
  return 1
}
if test "$scope" != api; then
  expect_status console.yuchuangworks.com / 200 web
  expect_status ops.yuchuangworks.com / 200 web
fi
if test "$scope" != web; then
  expect_status api.yuchuangworks.com /v1/models 401 api
fi
if test "$scope" = all; then sudo -n systemctl enable "$service.service" >/dev/null; fi
trap - ERR
if test "$scope" != rollback; then
  touch "$next/.activated"
  if test -e "$next/.pending"; then unlink "$next/.pending"; fi
  rotation=$(mktemp)
  printf '/var/log/%s/api/server.log /var/log/%s/nginx/*.log {\n    daily\n    maxsize 50M\n    rotate 7\n    compress\n    missingok\n    notifempty\n    copytruncate\n}\n' "$service" "$service" > "$rotation"
  if ! sudo -n install -m 0644 "$rotation" "/etc/logrotate.d/$service"; then
    echo '发布已通过验收，但日志轮转配置安装失败' >&2
  fi
  unlink "$rotation"
fi
echo "发布激活：$release"
