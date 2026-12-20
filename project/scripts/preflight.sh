#!/usr/bin/env bash
set -euo pipefail
base=$1 arch=$2 service=$3 site_dir=$4
test "$(uname -s)" = Linux || { echo '服务器不是 Linux' >&2; exit 1; }
test "$(uname -m)" = "$(case "$arch" in amd64) echo x86_64;; arm64) echo aarch64;; esac)" || { echo '服务器 CPU 架构与配置不符' >&2; exit 1; }
test -d "$base" && test -w "$base" || { echo '部署目录不存在或 SSH 用户无写权限；请先由管理员创建目录并授权' >&2; exit 1; }
test ! -L "$base" && test ! -L "$base/releases" || { echo '部署目录不可为符号链接' >&2; exit 1; }
if test -e "$base/current" || test -L "$base/current"; then
  test -L "$base/current" || { echo 'current 必须是版本链接' >&2; exit 1; }
  case "$(readlink "$base/current")" in releases/r-*) ;; *) echo 'current 未指向本项目的版本目录' >&2; exit 1;; esac
fi
for cmd in curl systemctl sudo tar flock cmp getent timeout; do
  command -v "$cmd" >/dev/null || { echo "服务器缺少 $cmd" >&2; exit 1; }
done
loader="$site_dir/ai-drama-studio.conf"
if ! printf 'include %s/current/api.con[f];\ninclude %s/current/web.con[f];\n' "$base" "$base" | cmp -s - "$loader"; then
  echo '请先按部署文档安装本项目专用的 Nginx 加载文件' >&2
  exit 1
fi
# Confirm the configured directory is actually included by nginx. Do not print the config dump.
if ! sudo -n nginx -T | awk -v marker="# configuration file $loader:" '$0 == marker { loaded = 1 } END { exit !loaded }'; then
  echo 'Nginx 当前配置验证失败，或尚未加载本项目站点' >&2
  exit 1
fi
printf '服务器预检查通过：%s (%s)\n' "$service" "$arch"
