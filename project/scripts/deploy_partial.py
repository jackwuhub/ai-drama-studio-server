#!/usr/bin/env python3
"""Publish an independently built user, admin, or website release."""
import argparse
import importlib.util
import os
from pathlib import Path
import shlex
import tarfile
import tempfile

spec = importlib.util.spec_from_file_location("release_deploy", Path(__file__).with_name("deploy.py"))
d = importlib.util.module_from_spec(spec)
spec.loader.exec_module(d)
parser = argparse.ArgumentParser()
parser.add_argument("scope", choices=("user", "admin", "website"))
parser.add_argument("--version", required=True)
parser.add_argument("--notes", help="本次发布的非敏感功能摘要")
args = parser.parse_args()
if args.notes is not None and (not args.notes.strip() or len(args.notes) > 1000 or any(ord(c) < 32 for c in args.notes)):
    parser.error("--notes 需提供 1–1000 字单行摘要")
head = d.verify_publish_source(args.version)
cfg = d.load_config(d.CONFIG / "deploy.json")
ssh = d.ssh_command(cfg) + ["--", f'{cfg["ssh_user"]}@{cfg["ssh_host"]}']
site_dir = cfg.get("nginx_site_dir", "/etc/nginx/vhosts")
d.run_remote_script(ssh, "preflight.sh", cfg["deploy_dir"], cfg["linux_arch"], cfg["service_name"], site_dir)
output = d.ROOT / "bin" / "releases"
output.mkdir(parents=True, exist_ok=True)
with tempfile.TemporaryDirectory(prefix=".partial-", dir=output) as temp:
    stage = Path(temp)
    if args.scope == "website":
        d.run(["python3", str(d.ROOT / "scripts/build_website.py"), "--output", str(stage / "website")])
        (stage / "website.conf").write_text(d.load_nginx(d.CONFIG, cfg, "website")["website.conf"])
        members = ("website", "website.conf")
    else:
        pnpm, env = d.web_tools()
        env.update(VITE_API_BASE_URL="", VITE_BUILD_TARGET=args.scope)
        d.run(pnpm + ["--dir", "web", "install", "--frozen-lockfile"], env=env)
        d.run(pnpm + ["--dir", "web", "build", "--outDir", str(stage / "web")], env=env)
        members = ("web",)
    archive = output / (args.version + "-" + args.scope + ".tar.gz")
    with open(archive, "wb", opener=lambda p, flags: os.open(p, flags, 0o600)) as f:
        with tarfile.open(fileobj=f, mode="w:gz") as tar:
            for name in members: tar.add(stage / name, arcname=name)
d.require_clean_head(head)
if args.scope == "website":
    base = cfg["deploy_dir"]
    upload = 'set -eu; umask 077; mkdir -p "$1/website-releases"; test ! -e "$1/website-releases/$2"; mkdir "$1/website-releases/$2"; tar -xzf - -C "$1/website-releases/$2"'
    with archive.open("rb") as stream:
        d.run(ssh + [shlex.join(["bash", "-c", upload, "upload", base, args.version])], stdin=stream)
    d.run_remote_script(ssh, "activate_website.sh", base, args.version, site_dir)
else:
    d.release_to_server(ssh, cfg, args.version, archive, args.scope)
d.record_release(ssh, cfg, args.version, args.scope, args.notes or "独立发布 " + args.scope, head)
print("独立发布完成", args.scope, args.version)
