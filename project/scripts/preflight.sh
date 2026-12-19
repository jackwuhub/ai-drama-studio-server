#!/usr/bin/env bash
set -euo pipefail
base=$1 arch=$2 service=$3
test "$(uname -s)" = Linux || { echo '服务器不是 Linux' >&2; exit 1; }
test "$(uname -m)" = "$(case "$arch" in amd64) echo x86_64;; arm64) echo aarch64;; esac)" || { echo '服务器 CPU 架构与配置不符' >&2; exit 1; }
test -d "$base" && test -w "$base" || { echo '部署目录不存在或 SSH 用户无写权限；请先由管理员创建目录并授权' >&2; exit 1; }
test ! -L "$base" && test ! -L "$base/releases" || { echo '部署目录不可为符号链接' >&2; exit 1; }
if test -e "$base/current" || test -L "$base/current"; then
  test -L "$base/current" || { echo 'current 必须是版本链接' >&2; exit 1; }
  case "$(readlink "$base/current")" in releases/r-*) ;; *) echo 'current 未指向本项目的版本目录' >&2; exit 1;; esac
fi
command -v curl >/dev/null && command -v systemctl >/dev/null && command -v sudo >/dev/null && command -v nginx >/dev/null || { echo '服务器需安装 curl、systemd、sudo 和 Nginx' >&2; exit 1; }
test -f "$base/nginx.conf" || { echo '请先按 config/nginx.example.conf 配置并验证 Nginx，然后将启用的站点配置复制为部署目录下的 nginx.conf' >&2; exit 1; }
if ! sudo -n nginx -t; then echo 'Nginx 当前配置验证失败' >&2; exit 1; fi
sudo -n true || { echo 'SSH 用户需配置免交互 sudo 用于安装和重启 systemd 服务' >&2; exit 1; }
printf '服务器预检查通过：%s (%s)\n' "$service" "$arch"
