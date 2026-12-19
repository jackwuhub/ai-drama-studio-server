#!/usr/bin/env python3
"""One-command SSH release; intentionally requires initial server provisioning."""

import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import uuid

ROOT = Path(__file__).resolve().parent.parent
CONFIG = ROOT / "config"
REQUIRED = ("ssh_host", "ssh_user", "ssh_port", "linux_arch", "deploy_dir", "service_name", "api_port")
SAFE_NAME = re.compile(r"^[A-Za-z_][A-Za-z0-9_-]*$")
SAFE_HOST = re.compile(r"^[A-Za-z0-9.-]+$")
SAFE_PATH = re.compile(r"^/[A-Za-z0-9_./-]+$")


def load_config(path):
    if not path.is_file():
        raise ValueError("缺少 config/deploy.json：请复制 config/deploy.example.json 并填写服务器信息")
    cfg = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(cfg, dict) or set(cfg) != set(REQUIRED):
        raise ValueError("deploy.json 字段必须与 deploy.example.json 完全一致")
    if not isinstance(cfg["ssh_host"], str) or not SAFE_HOST.fullmatch(cfg["ssh_host"]) or cfg["ssh_host"].startswith(("-", ".")) or cfg["ssh_host"].startswith("YOUR_"):
        raise ValueError("ssh_host 无效或尚未填写")
    if not isinstance(cfg["ssh_user"], str) or not SAFE_NAME.fullmatch(cfg["ssh_user"]) or cfg["ssh_user"].startswith("YOUR_"):
        raise ValueError("ssh_user 无效或尚未填写")
    if not isinstance(cfg["service_name"], str) or not SAFE_NAME.fullmatch(cfg["service_name"]):
        raise ValueError("service_name 只能包含字母、数字、下划线和连字符")
    if not isinstance(cfg["linux_arch"], str) or cfg["linux_arch"] not in ("amd64", "arm64"):
        raise ValueError("linux_arch 仅支持 amd64 或 arm64")
    base = cfg["deploy_dir"]
    if not isinstance(base, str) or not SAFE_PATH.fullmatch(base) or not base.startswith(("/opt/", "/srv/")) or any(part in ("", ".", "..") for part in base[1:].split("/")):
        raise ValueError("deploy_dir 必须在 /opt/ 或 /srv/ 下，不含空格、空目录段或 ..")
    for key in ("ssh_port", "api_port"):
        if type(cfg[key]) is not int or not 1 <= cfg[key] <= 65535:
            raise ValueError(f"{key} 必须是 1–65535 的整数")
    return cfg


def run(args, **kwargs):
    subprocess.run(args, cwd=ROOT, check=True, **kwargs)


def build_tools():
    """Use normal PATH, or the explicitly installed local development runtimes."""
    go = shutil.which("go")
    if not go:
        local_go = ROOT / ".local" / "go1.26.4" / "go" / "bin" / "go"
        if local_go.is_file():
            go = str(local_go)
    if not go:
        raise ValueError("本机缺少 Go 1.26，请先安装并加入 PATH")

    pnpm = shutil.which("pnpm")
    if pnpm:
        return go, [pnpm], os.environ.copy()

    runtime = Path.home() / ".dsh" / "dsh-runtimes" / "dsh-primary-runtime" / "dependencies"
    node = runtime / "node" / "bin" / "node"
    pnpm_script = runtime / "pnpm" / "bin" / "pnpm.mjs"
    if node.is_file() and pnpm_script.is_file():
        env = dict(os.environ, PATH=str(node.parent) + os.pathsep + os.environ.get("PATH", ""))
        return go, [str(node), str(pnpm_script)], env
    raise ValueError("本机缺少 Node.js 24 和 pnpm 11，请先安装并加入 PATH")


def main():
    cfg = load_config(CONFIG / "deploy.json")
    envfile = CONFIG / "app.env"
    if not envfile.is_file():
        raise ValueError("缺少 config/app.env：请复制 config/app.env.example 并填写 HTTP_ADDR")
    if envfile.is_symlink():
        raise ValueError("config/app.env 不得是符号链接")
    if envfile.stat().st_mode & 0o077:
        raise ValueError("config/app.env 权限过宽，请先执行 chmod 600 project/config/app.env")
    expected = f"HTTP_ADDR=127.0.0.1:{cfg['api_port']}"
    lines = [line for line in envfile.read_text(encoding="utf-8").splitlines() if line.strip() and not line.lstrip().startswith("#")]
    if [line for line in lines if line.startswith("HTTP_ADDR=")] != [expected]:
        raise ValueError(f"app.env 必须含 {expected}，且不能有其他 HTTP_ADDR")

    # Preflight before building/uploading. No remote writes or sudo at this stage.
    ssh = ["ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-p", str(cfg["ssh_port"]),
           "--", f"{cfg['ssh_user']}@{cfg['ssh_host']}"]
    base, service = cfg["deploy_dir"], cfg["service_name"]
    print("检查服务器 Linux 架构、目录权限和 sudo 权限…", flush=True)
    run(ssh + ["bash", "-s", "--", base, cfg["linux_arch"], service],
        input=(ROOT / "scripts" / "preflight.sh").read_bytes())

    print("测试、编译并构建网页…", flush=True)
    go, pnpm, tools_env = build_tools()
    run([go, "test", "./..."])
    run([go, "vet", "./..."])
    build = ROOT / "bin" / "deploy"
    build.mkdir(parents=True, exist_ok=True)
    env = dict(tools_env, CGO_ENABLED="0", GOOS="linux", GOARCH=cfg["linux_arch"])
    run([go, "build", "-trimpath", "-o", str(build / "api"), "./cmd/api"], env=env)
    run(pnpm + ["--dir", "web", "install", "--frozen-lockfile"], env=tools_env)
    run(pnpm + ["--dir", "web", "build"], env=tools_env)

    release = "r-" + uuid.uuid4().hex
    dest = f"{base}/releases/{release}"
    # The staging directory has a unique name; previous releases are never overwritten.
    run(ssh + ["mkdir", "-p", "--", dest])
    rsync = ["rsync", "-az", "-e", f"ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -p {cfg['ssh_port']}"]
    remote = f"{cfg['ssh_user']}@{cfg['ssh_host']}"
    run(rsync + [str(build / "api"), f"{remote}:{dest}/api"])
    run(rsync + ["--", str(ROOT / "web" / "dist") + "/", f"{remote}:{dest}/web/"])
    # Bind config to its release: rollback restores both binary and configuration.
    run(rsync + ["--", str(envfile), f"{remote}:{dest}/app.env"])
    run(ssh + ["test", "-f", f"{base}/nginx.conf"])

    print("切换发布版本、启动服务并检查健康状态…", flush=True)
    run(ssh + ["bash", "-s", "--", base, release, service, str(cfg["api_port"]), cfg["ssh_user"]],
        input=(ROOT / "scripts" / "activate.sh").read_bytes())
    print(f"发布成功：{release}。API 本机监听 127.0.0.1:{cfg['api_port']}，网页需由已配置的 HTTPS/Nginx 提供。")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        print(f"发布未完成：{exc}", file=sys.stderr)
        sys.exit(1)
