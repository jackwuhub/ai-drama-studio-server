#!/usr/bin/env bash
set -euo pipefail
host=$1 port=$2
# Check the addresses the deployment server resolves, without a PostgreSQL login.
addresses=$(getent ahosts "$host" | awk '$2 == "STREAM" { print $1 }' | sort -u)
if [[ -z "$addresses" ]]; then
  echo '轻量服务器无法解析 RDS 地址' >&2
  exit 1
fi
while IFS= read -r address; do
  case "$address" in
    10.*|172.1[6-9].*|172.2[0-9].*|172.3[01].*|192.168.*) ;;
    *) echo 'RDS 解析到非 RFC1918 IPv4 地址，停止私网部署' >&2; exit 1 ;;
  esac
  if ! timeout 5 bash -c ': >/dev/tcp/$1/$2' _ "$address" "$port"; then
    echo '轻量服务器无法连接 RDS 私网端口，请检查网络、路由及白名单' >&2
    exit 1
  fi
done <<< "$addresses"
