#!/usr/bin/env bash
set -euo pipefail
base=$1 release=$2 site_dir=$3
[[ "$release" =~ ^r-[0-9]{8}-[0-9]{6}-[0-9a-f]{12}$ ]] || exit 2
[[ "$site_dir" =~ ^/etc/nginx/[A-Za-z0-9_/-]+$ && "$site_dir" != *..* ]] || exit 2
cd "$base"
exec 9>.website-activate.lock
flock -n 9 || { echo '官网正在发布' >&2; exit 1; }
next="website-releases/$release"
test -s "$next/website/index.html" && test -s "$next/website.conf"
target="$site_dir/website.conf"
# A separately managed www site must be migrated explicitly before first activation.
sudo -n nginx -T 2>&1 | python3 -c '
import sys,re
target=sys.argv[1]; name=""
for line in sys.stdin:
 m=re.match(r"# configuration file (.*):$",line.strip())
 if m: name=m.group(1)
 if re.search(r"\bserver_name\s+[^;]*(?<![\w.-])(?:www\.)?yuchuangworks\.com(?=[\s;])",line) and name != target:
  print("现有官网域名配置需要先迁移：" + name,file=sys.stderr);sys.exit(1)
' "$target"
previous=''
if test -L current-website; then previous=$(readlink current-website); fi
backup=$(mktemp)
had=0
if sudo -n test -f "$target"; then sudo -n cat "$target" > "$backup"; had=1; fi
restore() {
  trap - ERR
  if test -n "$previous"; then ln -sfn "$previous" current-website.next; mv -Tf current-website.next current-website; else unlink current-website 2>/dev/null || true; fi
  if test "$had" = 1; then sudo -n install -m 0644 "$backup" "$target"; else sudo -n unlink "$target" 2>/dev/null || true; fi
  sudo -n nginx -t && sudo -n systemctl reload nginx || true
  rm -f "$backup"
  echo '官网发布失败，已尝试恢复原配置' >&2
  exit 1
}
trap restore ERR
chmod 755 website-releases "$next" "$next/website"
find "$next/website" -type d -exec chmod 755 {} +
find "$next/website" -type f -exec chmod 644 {} +
sudo -n install -m 0644 "$next/website.conf" "$target"
ln -sfn "$next" current-website.next
mv -Tf current-website.next current-website
sudo -n nginx -t
sudo -n systemctl reload nginx
# Reload signals the master before new workers necessarily accept connections.
ready=0
for attempt in {1..10}; do
  if curl -fsS --noproxy '*' --max-time 3 --resolve www.yuchuangworks.com:443:127.0.0.1 https://www.yuchuangworks.com/ >/dev/null &&
     redirect=$(curl -sS --noproxy '*' --max-time 3 --resolve yuchuangworks.com:443:127.0.0.1 -o /dev/null -w '%{http_code} %{redirect_url}' 'https://yuchuangworks.com/docs.html?check=1') &&
     test "$redirect" = '308 https://www.yuchuangworks.com/docs.html?check=1'; then
    ready=1
    break
  fi
  if test "$attempt" -lt 10; then sleep 1; fi
done
if test "$ready" != 1; then
  printf '官网验收失败：裸域名最后一次响应 %s\n' "${redirect:-未取得}" >&2
  false
fi
trap - ERR
rm -f "$backup"
echo "官网已激活：$release"
