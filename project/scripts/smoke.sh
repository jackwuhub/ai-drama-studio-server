#!/usr/bin/env bash
# Read-only checks from the deployment host; no credentials or paid requests.
set -euo pipefail
port=$1

expect_http() {
  local host=$1 path=$2 expected=$3 code
  code=$(curl --noproxy '*' --silent --show-error --max-time 5 -H "Host: $host" \
    -o /dev/null -w '%{http_code}' "http://127.0.0.1$path")
  printf '%s%s -> %s (expected %s)\n' "$host" "$path" "$code" "$expected"
  test "$code" = "$expected"
}

curl --noproxy '*' --silent --show-error --fail --max-time 5 "http://127.0.0.1:$port/readyz" |
  grep -qx '{"status":"ready"}'
expect_http console.yuchuangworks.com / 200
expect_http console.yuchuangworks.com /admin/ 404
expect_http console.yuchuangworks.com /v1/models 404
expect_http ops.yuchuangworks.com / 200
expect_http ops.yuchuangworks.com /admin 404
expect_http ops.yuchuangworks.com /admin/ 404
expect_http ops.yuchuangworks.com /admin/index.html 404
expect_http ops.yuchuangworks.com /v1/models 404
expect_http api.yuchuangworks.com / 404
expect_http api.yuchuangworks.com /v1/models 401
expect_http www.yuchuangworks.com / 200
