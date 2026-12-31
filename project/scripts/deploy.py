#!/usr/bin/env python3
"""Build a private Linux release package, with optional SSH deployment."""

import argparse
import base64
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tarfile
import tempfile
import uuid

from wecom_release_notice import notify_release

ROOT = Path(__file__).resolve().parent.parent
CONFIG = ROOT / "config"
APP_ENV_FILE = "app.env"
NGINX_SITES = ("api.conf", "web.conf")
REQUIRED = ("ssh_host", "ssh_user", "ssh_port", "linux_arch", "deploy_dir", "service_name", "api_port")
SAFE_NAME = re.compile(r"^[A-Za-z_][A-Za-z0-9_-]*$")
SAFE_HOST = re.compile(r"^[A-Za-z0-9.-]+$")
SAFE_PATH = re.compile(r"^/[A-Za-z0-9_./-]+$")
BEIJING = timezone(timedelta(hours=8))
TIMESTAMPED_RELEASE = re.compile(r"r-([0-9]{8}-[0-9]{6})-([0-9a-f]{12})")
LEGACY_RELEASE = re.compile(r"r-[0-9a-f]{32}")
GIT_COMMIT = re.compile(r"[0-9a-f]{40}|[0-9a-f]{64}")
PUBLISH_ACTIONS = {"deploy", "deploy-web", "deploy-api"}
RESOURCE_ORIGIN = "https://static.yuchuangworks.com"


def load_config(path):
    if not path.is_file():
        raise ValueError("缺少 config/deploy.json：请参照 doc/项目文档.md 的发布配置片段填写")
    cfg = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(cfg, dict) or not set(REQUIRED) <= cfg.keys() <= set(REQUIRED) | {"ssh_identity_file", "nginx_site_dir"}:
        raise ValueError("deploy.json 缺少必填字段或包含未知字段，请参照 doc/项目文档.md")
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
    site_dir = cfg.get("nginx_site_dir", "/etc/nginx/vhosts")
    if (not isinstance(site_dir, str) or not SAFE_PATH.fullmatch(site_dir)
            or not site_dir.startswith("/etc/nginx/")
            or any(part in ("", ".", "..") for part in site_dir[1:].split("/"))):
        raise ValueError("nginx_site_dir 必须是 /etc/nginx/ 下的有效目录")
    for key in ("ssh_port", "api_port"):
        if type(cfg[key]) is not int or not 1 <= cfg[key] <= 65535:
            raise ValueError(f"{key} 必须是 1–65535 的整数")
    identity = cfg.get("ssh_identity_file")
    if identity is not None:
        if not isinstance(identity, str) or not identity.startswith(("/", "~/")) or any(ord(c) < 32 for c in identity):
            raise ValueError("ssh_identity_file 必须是绝对路径或以 ~/ 开头的本机私钥路径")
        identity = Path(identity).expanduser()
        if not identity.is_file() or identity.stat().st_mode & 0o077:
            raise ValueError("本机私钥不存在或权限过宽（可用 chmod 600 修复权限）")
        cfg["ssh_identity_file"] = str(identity)
    return cfg


def ssh_command(cfg):
    command = ["ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-p", str(cfg["ssh_port"])]
    if cfg.get("ssh_identity_file"):
        command += ["-o", "IdentitiesOnly=yes", "-i", cfg["ssh_identity_file"]]
    return command


def run(args, **kwargs):
    subprocess.run(args, cwd=ROOT, check=True, **kwargs)


def git_output(*args):
    return subprocess.run(["git", *args], cwd=ROOT, check=True,
                          encoding="utf-8", errors="replace", stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE).stdout


def git_head():
    head = git_output("rev-parse", "--verify", "HEAD^{commit}").strip()
    if not GIT_COMMIT.fullmatch(head):
        raise ValueError("无法读取有效的 Git HEAD")
    return head


def parse_release_version(version):
    match = TIMESTAMPED_RELEASE.fullmatch(version)
    if not match:
        raise ValueError("--version 必须采用北京时间 r-YYYYMMDD-HHMMSS-<HEAD 首 12 位小写十六进制>")
    try:
        datetime.strptime(match[1], "%Y%m%d-%H%M%S")
    except ValueError:
        raise ValueError("--version 中的北京时间日期或时分秒无效") from None
    return match[2]


def package_version():
    try:
        head = git_head()
    except (FileNotFoundError, subprocess.CalledProcessError):
        # Source exports and machines without Git can still build a local package.
        return "r-" + uuid.uuid4().hex
    return f"r-{datetime.now(BEIJING):%Y%m%d-%H%M%S}-{head[:12]}"


def require_clean_head(head):
    if git_head() != head or git_output("status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none"):
        raise ValueError("发布要求 HEAD 不变且 Git 工作区干净（包括暂存区和未忽略文件）")


def verify_publish_source(version):
    prefix = parse_release_version(version)
    head = git_head()
    if prefix != head[:12]:
        raise ValueError("--version 中的短提交必须与当前 HEAD 的首 12 位相同")
    require_clean_head(head)
    tag = f"refs/tags/{version}"
    try:
        local_tag = git_output("rev-parse", "--verify", f"{tag}^{{commit}}").strip()
    except subprocess.CalledProcessError:
        raise ValueError(f"缺少指向 HEAD 的本地 Git tag：{version}") from None
    if local_tag != head:
        raise ValueError(f"本地 Git tag 未指向 HEAD：{version}")

    # Query origin directly; a cached origin/main could be stale. The peeled
    # remote ref handles annotated tags, while lightweight tags point to HEAD directly.
    branch, peeled = "refs/heads/main", f"{tag}^{{}}"
    try:
        remote = git_output("ls-remote", "origin", branch, tag, peeled)
    except subprocess.CalledProcessError:
        raise ValueError("无法查询 origin；发布前必须验证远端 main 和 Git tag") from None
    refs = {}
    for line in remote.splitlines():
        value, sep, ref = line.partition("\t")
        if not sep or not GIT_COMMIT.fullmatch(value) or ref not in {branch, tag, peeled} or ref in refs:
            raise ValueError("origin 返回无效的 Git 引用，停止发布")
        refs[ref] = value
    if refs.get(branch) != head:
        raise ValueError("当前 HEAD 不是远端 origin/main 的最新提交；请先推送或同步 main")
    if tag not in refs or refs.get(peeled, refs[tag]) != head:
        raise ValueError(f"远端 origin 缺少指向 HEAD 的同名 Git tag：{version}")
    return head


def go_tool():
    go = shutil.which("go")
    if not go:
        local_go = ROOT / ".local" / "go1.26.4" / "go" / "bin" / "go"
        if local_go.is_file():
            go = str(local_go)
    if not go:
        raise ValueError("本机缺少 Go 1.26，请先安装并加入 PATH")
    return go


def web_tools():
    pnpm = shutil.which("pnpm")
    if pnpm:
        return [pnpm], os.environ.copy()

    runtime = Path.home() / ".dsh" / "dsh-runtimes" / "dsh-primary-runtime" / "dependencies"
    node = runtime / "node" / "bin" / "node"
    pnpm_script = runtime / "pnpm" / "bin" / "pnpm.mjs"
    if node.is_file() and pnpm_script.is_file():
        env = dict(os.environ, PATH=str(node.parent) + os.pathsep + os.environ.get("PATH", ""))
        return [str(node), str(pnpm_script)], env
    raise ValueError("本机缺少 Node.js 24 和 pnpm 11，请先安装并加入 PATH")


ACTIVE_AICOST_RELEASE_ENV = frozenset({
    "AICOST_API_KEY",
    "APP_ENABLE_AICOST_RUNTIME",
})


def load_release_env(config_dir, api_port):
    envfile = config_dir / APP_ENV_FILE
    if not envfile.is_file():
        raise ValueError(f"缺少 config/{APP_ENV_FILE}")
    if envfile.is_symlink():
        raise ValueError(f"config/{APP_ENV_FILE} 不得是符号链接")
    if envfile.stat().st_mode & 0o077:
        raise ValueError(f"config/{APP_ENV_FILE} 权限过宽，请设为 600")
    expected = f"HTTP_ADDR=127.0.0.1:{api_port}"
    settings, release_lines = {}, []
    for line in envfile.read_text(encoding="utf-8").splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        key, sep, value = line.strip().partition("=")
        if not sep or not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", key) or key in settings:
            raise ValueError(f"{APP_ENV_FILE} 必须每行只有一个不重复的 KEY=VALUE 配置")
        settings[key] = value
        # New hosted links use the resource host. Keep custom origins intact.
        if key == "APP_TEMP_ASSET_ORIGIN" and value == "https://api.yuchuangworks.com":
            line = key + "=" + RESOURCE_ORIGIN
        # Carry only current AICost settings; keep retired names excluded.
        retired_aicost = key.startswith(("AICOST_", "APP_AICOST_")) and key not in ACTIVE_AICOST_RELEASE_ENV
        if key not in {"DB_HOST", "DB_HOST_PRIVATE"} and not retired_aicost:
            release_lines.append(line.strip())
    if settings.get("HTTP_ADDR") != expected.partition("=")[2]:
        raise ValueError(f"{APP_ENV_FILE} 必须含 {expected}")
    if "DATABASE_URL" in settings:
        raise ValueError(f"{APP_ENV_FILE} 请用拆分的 DB_* 配置，不要设置 DATABASE_URL")
    db_host = settings.get("DB_HOST_PRIVATE", "")
    if (not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.-]*", db_host)
            or db_host.lower().rstrip('.') == "localhost" or db_host.startswith("127.") or db_host == "0.0.0.0"):
        raise ValueError(f"{APP_ENV_FILE} 必须填写有效的线上私网 DB_HOST_PRIVATE")
    port = settings.get("DB_PORT", "5432")
    if not re.fullmatch(r"[0-9]{1,5}", port) or not 1 <= int(port) <= 65535:
        raise ValueError(f"{APP_ENV_FILE} 的 DB_PORT 必须是 1–65535 的整数")
    for key in ("DB_NAME", "DB_USER", "DB_PASSWORD"):
        if settings.get(key, "").strip() in {"", "''", '\"\"'}:
            raise ValueError(f"{APP_ENV_FILE} 必须填写 {key}")
    return ("\n".join([f"DB_HOST={db_host}", *release_lines]) + "\n").encode(), db_host, int(port)


def load_nginx(config_dir, cfg, scope="all"):
    sites = {}
    for name in NGINX_SITES if scope == "all" else (f"{scope}.conf",):
        path = config_dir / name
        if not path.is_file() or path.is_symlink() or not path.stat().st_size:
            raise ValueError(f"缺少有效普通文件 config/{name}：请从仓库恢复项目站点配置")
        content = path.read_text(encoding="utf-8")
        sites[name] = (content.replace("__DEPLOY_DIR__", cfg["deploy_dir"])
                       .replace("__API_PORT__", str(cfg["api_port"]))
                       .replace("__SERVICE_NAME__", cfg["service_name"]))
    return sites


def validate_release_secrets(content):
    settings = {}
    fields = ("APP_AUTH_SECRET", "APP_ACTIVATION_CODE_SECRET")
    for line in content.decode("utf-8").splitlines():
        key, sep, value = line.strip().partition("=")
        key = key.strip()
        if sep and key in fields:
            if key in settings:
                raise ValueError(f"{APP_ENV_FILE} 不得重复配置 {key}")
            value = value.strip()
            if len(value) > 1 and value[0] == value[-1] and value[0] in "\"'":
                value = value[1:-1]
            settings[key] = value
    auth = settings.get(fields[0], "")
    if len(auth.encode("utf-8")) < 32 or auth.startswith(("REPLACE_", "YOUR_")):
        raise ValueError(f"{APP_ENV_FILE} 必须填写有效的 {fields[0]}（至少 32 字节）")
    try:
        if len(base64.b64decode(settings.get(fields[1], ""), validate=True)) != 32:
            raise ValueError
    except ValueError:
        raise ValueError(f"{APP_ENV_FILE} 必须填写有效的 {fields[1]}（32 字节的标准 Base64）") from None


def build_package(cfg, release, env_content, nginx_content, scope="all", *, offline=False, go_cache=None):
    output = ROOT / "bin" / "releases"
    output.mkdir(parents=True, exist_ok=True)
    # Build in a private temporary directory; publish only the complete archive.
    with tempfile.TemporaryDirectory(prefix=".build-", dir=output) as temp:
        stage = Path(temp)
        cache_options = {"go_cache": go_cache} if go_cache is not None else {}
        build_release(cfg, stage, scope, offline=offline, **cache_options)
        members = []
        if scope != "web":
            (stage / APP_ENV_FILE).write_bytes(env_content)
            (stage / APP_ENV_FILE).chmod(0o600)
            members.extend(("api", APP_ENV_FILE))
        if scope != "api":
            members.append("web")
        for name in nginx_content:
            (stage / name).write_text(nginx_content[name], encoding="utf-8")
            members.append(name)
        staged_archive = stage / "release.tar.gz"
        with open(staged_archive, "xb", opener=lambda path, flags: os.open(path, flags, 0o600)) as file:
            with tarfile.open(fileobj=file, mode="w:gz") as archive:
                for name in members:
                    archive.add(stage / name, arcname=name)
        result = output / f"{release}.tar.gz"
        staged_archive.replace(result)
    return result


def build_release(cfg, stage, scope="all", *, offline=False, go_cache=None):
    if scope != "web":
        print("编译 Linux API…", flush=True)
        env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH=cfg["linux_arch"])
        if go_cache is not None:
            env["GOCACHE"] = str(go_cache)
        if offline:
            env.update(GOPROXY="off", GOSUMDB="off", GOTOOLCHAIN="local", GOVCS="*:off")
        run([go_tool(), "build", "-trimpath", "-o", str(stage / "api"), "./cmd/api"], env=env)
    if scope != "api":
        print("构建网页…", flush=True)
        pnpm, tools_env = web_tools()
        web_env = dict(tools_env, VITE_API_BASE_URL="")
        install = pnpm + ["--dir", "web", "install", "--frozen-lockfile"]
        if offline:
            install.append("--offline")
            web_env.update(COREPACK_ENABLE_NETWORK="0", npm_config_manage_package_manager_versions="false")
        run(install, env=web_env)
        run(pnpm + ["--dir", "web", "build", "--outDir", str(stage / "web")], env=web_env)


def create_deploy_go_cache():
    parent = ROOT / ".local" / "deploy-go-cache"
    parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    return Path(tempfile.mkdtemp(prefix="build-", dir=parent))


def clean_deploy_go_cache(cache):
    try:
        shutil.rmtree(cache)
        print("本次发布的 Go 编译缓存已清理。", flush=True)
    except OSError as exc:
        print(f"发布已完成，Go 编译缓存清理失败：{exc}", file=sys.stderr)


def run_remote_script(ssh, script, *args):
    run(ssh + [shlex.join(["bash", "-s", "--", *args])],
        input=(ROOT / "scripts" / script).read_bytes())


def release_inventory(ssh, cfg, action):
    run(ssh + [shlex.join(["python3", "-", cfg["deploy_dir"], action])],
        input=(ROOT / "scripts" / "release_inventory.py").read_bytes())


def record_release(ssh, cfg, release, scope, notes, git_commit):
    # Store only operator-supplied release summaries, not environment values.
    entry = json.dumps({"version": release, "scope": scope, "git_commit": git_commit,
                        "published_at": datetime.now(timezone.utc).isoformat(), "notes": notes}, ensure_ascii=False)
    command = 'set -eu; umask 077; cd "$1"; test ! -L release-history.jsonl; flock .activate.lock tee -a release-history.jsonl >/dev/null'
    run(ssh + [shlex.join(["bash", "-c", command, "record-release", cfg["deploy_dir"]])], input=(entry + "\n").encode())


def release_to_server(ssh, cfg, release, archive, scope="all"):
    base, service = cfg["deploy_dir"], cfg["service_name"]
    upload = 'set -eu; umask 077; mkdir -p -- "$1/releases"; test ! -L "$1/releases"; stage=$(mktemp -d "$1/releases/.upload-XXXXXXXX"); touch "$stage/.pending"; tar -xzf - -C "$stage"; test ! -e "$2" && test ! -L "$2"; mv -T -- "$stage" "$2"'
    with archive.open("rb") as stream:
        run(ssh + [shlex.join(["bash", "-c", upload, "upload-release", base, f"{base}/releases/{release}"])],
            stdin=stream)

    print(f"切换 {scope} 版本并验收…", flush=True)
    run_remote_script(ssh, "activate.sh", base, release, service, str(cfg["api_port"]), cfg["ssh_user"], scope)
    print(f"发布成功：{release} ({scope})。")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("package", "deploy", "deploy-web", "deploy-api", "smoke", "versions", "prune-plan", "prune", "rollback"), nargs="?", default="deploy")
    parser.add_argument("version", nargs="?", help="回滚目标完整版本号")
    parser.add_argument("--version", dest="publish_version", help="发布版本：r-YYYYMMDD-HHMMSS-<HEAD 首 12 位>（北京时间；先推送同名 Git tag）")
    parser.add_argument("--confirm", action="store_true", help="确认执行清理或已核对数据库兼容性的回滚")
    parser.add_argument("--notes", help="本次发布的非敏感功能摘要（推荐）")
    args = parser.parse_args()
    if args.action == "rollback":
        target = args.version or ""
        if not args.confirm or not (LEGACY_RELEASE.fullmatch(target) or TIMESTAMPED_RELEASE.fullmatch(target)):
            parser.error("回滚需提供完整版本号，并在确认数据库兼容后加 --confirm")
    elif args.version:
        parser.error("仅 rollback 接受版本号")
    if args.action == "prune" and not args.confirm:
        parser.error("请先运行 prune-plan 核对，再用 prune --confirm")
    if args.notes is not None and (args.action not in PUBLISH_ACTIONS or not args.notes.strip() or len(args.notes) > 1000 or any(ord(c) < 32 for c in args.notes)):
        parser.error("--notes 只用于发布，需提供 1–1000 字单行摘要")
    if args.action in PUBLISH_ACTIONS:
        if args.publish_version is None:
            parser.error("发布必须提供 --version，并先把 HEAD 和同名 Git tag 推送至 origin")
        release = args.publish_version
    elif args.publish_version is not None:
        parser.error("--version 只用于 deploy、deploy-web 或 deploy-api")
    cfg = load_config(CONFIG / "deploy.json")
    if args.action != "package":
        ssh = ssh_command(cfg) + ["--", f"{cfg['ssh_user']}@{cfg['ssh_host']}"]
    if args.action in {"versions", "prune-plan", "prune"}:
        release_inventory(ssh, cfg, args.action)
        return
    if args.action == "rollback":
        run_remote_script(ssh, "activate.sh", cfg["deploy_dir"], args.version, cfg["service_name"], str(cfg["api_port"]), cfg["ssh_user"], "rollback")
        notify_release(args.version, "rollback", rollback=True)
        return
    if args.action == "smoke":
        run_remote_script(ssh, "smoke.sh", str(cfg["api_port"]))
        return
    scope = {"deploy-web": "web", "deploy-api": "api"}.get(args.action, "all")
    env_content = None
    if scope != "web":
        env_content, db_host, db_port = load_release_env(CONFIG, cfg["api_port"])
        validate_release_secrets(env_content)
    nginx_content = load_nginx(CONFIG, cfg, scope)
    if args.action != "package":
        git_commit = verify_publish_source(release)
        print("检查轻量服务器的 Linux 架构、Nginx 接入和部署权限…", flush=True)
        site_dir = cfg.get("nginx_site_dir", "/etc/nginx/vhosts")
        run_remote_script(ssh, "preflight.sh", cfg["deploy_dir"], cfg["linux_arch"], cfg["service_name"], site_dir)
        if scope != "web":
            print("检查轻量服务器到 PostgreSQL 私网端口的连接（不传输凭据）…", flush=True)
            run_remote_script(ssh, "preflight_database.sh", db_host, str(db_port))

    else:
        release = package_version()
    go_cache = create_deploy_go_cache() if args.action in PUBLISH_ACTIONS and scope != "web" else None
    if go_cache is not None:
        print(f"本次发布 Go 编译缓存：{go_cache}", flush=True)
    cache_options = {"go_cache": go_cache} if go_cache is not None else {}
    archive = build_package(cfg, release, env_content, nginx_content, scope, offline=args.action == "package", **cache_options)
    print(f"发布包{'（含线上凭据，请妥善保存）' if scope != 'web' else ''}：{archive}", flush=True)
    if args.action != "package":
        require_clean_head(git_commit)
        try:
            release_to_server(ssh, cfg, release, archive, scope)
        except (OSError, subprocess.CalledProcessError):
            notify_release(release, scope, failed=True)
            raise
        notify_release(release, scope)
        if go_cache is not None:
            clean_deploy_go_cache(go_cache)
        try:
            record_release(ssh, cfg, release, scope, args.notes or "未填写功能摘要，请补录本次上线范围", git_commit)
            release_inventory(ssh, cfg, "prune")
        except (OSError, subprocess.CalledProcessError) as exc:
            print(f"版本 {release} 已上线，但台账或历史清理未完成：{exc}", file=sys.stderr)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        print(f"发布未完成：{exc}", file=sys.stderr)
        sys.exit(1)
