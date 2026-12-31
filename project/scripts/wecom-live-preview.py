#!/usr/bin/env python3
"""Send one real WeCom preview through a read-only SSH-tunneled DB connection.

Run from project with: python3 scripts/wecom-live-preview.py --send
Requires the existing deployment SSH configuration and local Webhook secret.
No files are written on the server and database transactions are read-only.
"""
import json
import os
from pathlib import Path
import shutil
import shlex
import socket
import subprocess
import sys
import tempfile
import time

import deploy

ROOT = Path(__file__).resolve().parent.parent
HOST_SAMPLE = r'''
import json, os, time
def cpu():
    with open("/proc/stat") as f:
        a = list(map(int, f.readline().split()[1:9]))
    return sum(a), a[3]+a[4]
a,b=cpu()
time.sleep(.2)
c,d=cpu()
with open("/proc/meminfo") as f:
    m={line.split(":")[0]:int(line.split()[1]) for line in f if line.startswith(("MemTotal:","MemAvailable:"))}
s=os.statvfs("/")
print(json.dumps({"node":os.uname().nodename,"cpu":100*(1-(d-b)/(c-a)),
 "memory":100*(1-m["MemAvailable"]/m["MemTotal"]),
 "disk":100*(1-s.f_bfree/s.f_blocks)}))
'''


def settings(path):
    values = dict(line.strip().split("=", 1) for line in path.read_text().splitlines()
                  if "=" in line and not line.lstrip().startswith("#"))
    for key, value in values.items():
        if len(value) >= 2 and value[0] in ("'", '"') and value[-1] == value[0]:
            values[key] = shlex.split(value)[0]
    return values


def main():
    if sys.argv[1:] != ["--send"]:
        sys.exit("Pass --send to send the preview once.")
    cfg = deploy.load_config(ROOT / "config/deploy.json")
    db = settings(ROOT / "config/app.env")
    hook = settings(ROOT / ".local/wecom.env")["APP_WECOM_WEBHOOK_URL"]
    ssh = deploy.ssh_command(cfg)
    target = cfg["ssh_user"] + "@" + cfg["ssh_host"]
    sample = subprocess.run(ssh + ["--", target, "python3", "-"], input=HOST_SAMPLE,
                            text=True, capture_output=True, timeout=15)
    if sample.returncode:
        sys.exit("Production node sample unavailable; no messages sent.")
    host = json.loads(sample.stdout)
    go = os.environ.get("GO_BINARY") or shutil.which("go") or "/Users/jackwu/sdk/go1.26.2/bin/go"
    with tempfile.TemporaryDirectory(prefix="wecom-preview-") as tmp:
        binary = str(Path(tmp) / "preview")
        subprocess.run([go, "build", "-o", binary, "./cmd/wecom-live-preview"], cwd=ROOT, check=True)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        forward = f"127.0.0.1:{port}:{db['DB_HOST_PRIVATE']}:{int(db.get('DB_PORT','5432'))}"
        tunnel = subprocess.Popen(ssh + ["-o", "ExitOnForwardFailure=yes", "-N", "-L", forward, "--", target],
                                  stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            for _ in range(50):
                if tunnel.poll() is not None:
                    sys.exit("SSH tunnel unavailable; no messages sent.")
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=.2):
                        break
                except OSError:
                    time.sleep(.1)
            else:
                sys.exit("SSH tunnel did not start; no messages sent.")
            env = os.environ.copy()
            env.pop("DATABASE_URL", None)
            env.update(DB_HOST="127.0.0.1", DB_PORT=str(port), DB_NAME=db["DB_NAME"],
                       DB_USER=db["DB_USER"], DB_PASSWORD=db["DB_PASSWORD"], DB_TLS_MODE="disable",
                       APP_WECOM_WEBHOOK_URL=hook, WECOM_PREVIEW_HOST_JSON=json.dumps(host))
            result = subprocess.run([binary, "--send"], env=env, cwd=ROOT)
            if result.returncode:
                sys.exit("Preview failed. Check the reported stage before any retry.")
            print("Sent real overview, catalog and system messages, plus one chart.")
        finally:
            tunnel.terminate()
            try:
                tunnel.wait(timeout=5)
            except subprocess.TimeoutExpired:
                tunnel.kill()
                tunnel.wait()


if __name__ == "__main__":
    main()
