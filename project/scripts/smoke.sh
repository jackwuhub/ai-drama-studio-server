#!/usr/bin/env bash
# Read-only checks from the deployment host; no credentials or paid requests.
set -euo pipefail
port=$1

expect_https() {
  local host=$1 path=$2 expected=$3 code
  code=$(curl --noproxy '*' --silent --show-error --max-time 5 --resolve "$host:443:127.0.0.1" \
    -o /dev/null -w '%{http_code}' "https://$host$path")
  printf '%s%s -> %s (expected %s)\n' "$host" "$path" "$code" "$expected"
  test "$code" = "$expected"
}

curl --noproxy '*' --silent --show-error --fail --max-time 5 "http://127.0.0.1:$port/readyz" |
  grep -qx '{"status":"ready"}'
expect_https console.yuchuangworks.com / 200
expect_https console.yuchuangworks.com /admin/ 404
expect_https console.yuchuangworks.com /v1/models 404
expect_https ops.yuchuangworks.com / 200
expect_https ops.yuchuangworks.com /admin 404
expect_https ops.yuchuangworks.com /admin/ 404
expect_https ops.yuchuangworks.com /admin/index.html 404
expect_https ops.yuchuangworks.com /v1/models 404
expect_https api.yuchuangworks.com / 404
expect_https api.yuchuangworks.com /v1/models 401
expect_https www.yuchuangworks.com / 200
for host in console.yuchuangworks.com ops.yuchuangworks.com api.yuchuangworks.com www.yuchuangworks.com; do
  result=$(curl --noproxy '*' --silent --show-error --max-time 5 --resolve "$host:80:127.0.0.1" \
    -o /dev/null -w '%{http_code} %{redirect_url}' "http://$host/")
  printf '%s HTTP -> %s\n' "$host" "$result"
  test "$result" = "308 https://$host/"
done
