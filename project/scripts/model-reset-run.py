#!/usr/bin/env python3
"""Run the reviewed model-reset transaction from a private, frozen manifest."""
import argparse
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import stat
import socket
import subprocess
import sys
import tempfile


def checked_private(path):
    if path.is_symlink() or not stat.S_ISREG(path.stat().st_mode) or path.stat().st_mode & 0o077:
        raise ValueError("a required file is not private")
    return path


def app_connection(path, private_deployed_network=False):
    accepted = {"DB_HOST": "PGHOST", "DB_PORT": "PGPORT", "DB_NAME": "PGDATABASE",
                "DB_USER": "PGUSER", "DB_PASSWORD": "PGPASSWORD", "DB_TLS_MODE": "PGSSLMODE",
                "DB_TLS_CA_FILE": "PGSSLROOTCERT"}
    env = {k: os.environ[k] for k in ("PATH", "HOME") if k in os.environ}
    lines = checked_private(path).read_text().splitlines()
    for line in lines:
        m = re.fullmatch(r"\s*(?:export\s+)?(DB_[A-Z_]+)\s*=\s*(.*)", line)
        if not m or m[1] not in accepted:
            continue
        key, value = accepted[m[1]], m[2]
        if key in env:
            raise ValueError("duplicate connection setting")
        env[key] = value[1:-1] if len(value) > 1 and value[0] == value[-1] and value[0] in "\"'" else value
    if not all(env.get(k) for k in ("PGHOST", "PGDATABASE", "PGUSER", "PGPASSWORD")):
        raise ValueError("connection settings missing")
    env.setdefault("PGSSLMODE", "verify-full")
    if env["PGSSLMODE"] != "verify-full":
        networks = tuple(ipaddress.ip_network(n) for n in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"))
        if not private_deployed_network or env["PGSSLMODE"] != "disable":
            raise ValueError("production reset requires verified TLS or the existing private deployment path")
        addresses = {ipaddress.ip_address(x[4][0]) for x in socket.getaddrinfo(env["PGHOST"], env.get("PGPORT", "5432"), type=socket.SOCK_STREAM)}
        if len(addresses) != 1 or not all(any(a in n for n in networks) for a in addresses):
            raise ValueError("deployment database address is not a single RFC1918 address")
        env["PGHOSTADDR"] = str(next(iter(addresses)))
    env.update(PGCONNECT_TIMEOUT="6", PGAPPNAME="approved-model-reset")
    return env


def run():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--psql", required=True, type=Path)
    p.add_argument("--config", required=True, type=Path)
    p.add_argument("--manifest", required=True, type=Path)
    p.add_argument("--backup", required=True, type=Path)
    p.add_argument("--private-deployment-network", action="store_true")
    p.add_argument("--ssh-deployment-config", type=Path, help="execute psql through the existing deployment SSH connection")
    p.add_argument("--commit-plan", help="exact fingerprint from a verified rollback rehearsal")
    p.add_argument("--locked-supplement", action="store_true", help="archive all deletion rows under lock, then commit without restarting services")
    args = p.parse_args()
    manifest = json.loads(checked_private(args.manifest).read_text())
    with checked_private(args.backup).open("rb") as source:
        h = hashlib.sha256()
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            h.update(chunk)
    if h.hexdigest() != manifest["backup_sha256"]:
        raise ValueError("backup does not match the manifest")
    quote = lambda s: "'" + str(s).replace("'", "''") + "'"
    settings = {
        "expected_database": manifest["database"], "expected_role": manifest["role"],
        "offering_ids": json.dumps(manifest["offering_ids"]), "job_ids": json.dumps(manifest["job_ids"]),
        "expected_adjustments": manifest["adjustments"],
        "expected_unknown_matched": manifest["unknown_matched"],
        "expected_unknown_pending": manifest["unknown_pending"],
    }
    if args.commit_plan:
        if not re.fullmatch(r"[a-f0-9]{32,64}", args.commit_plan):
            raise ValueError("invalid rehearsal fingerprint")
        settings["expected_plan"] = args.commit_plan
        settings["mode"] = "apply"
    sql = "\n".join(f"SET model_reset.{key} = {quote(value)};" for key, value in settings.items())
    body = Path(__file__).with_name("model-reset-v111.sql").read_text()
    if args.locked_supplement and (args.commit_plan or not args.ssh_deployment_config):
        raise ValueError("locked backup requires only the approved deployment path")
    sql += "\n" + body
    sql += "\nCOMMIT;\n" if args.commit_plan else "\nROLLBACK;\n"
    if args.ssh_deployment_config:
        import deploy
        import inspect
        import shlex
        cfg = deploy.load_config(args.ssh_deployment_config)
        if str(args.config) != cfg["deploy_dir"] + "/current/app.env" or args.psql != Path("/usr/bin/psql"):
            raise ValueError("unexpected remote deployment settings")
        remote = "import os,re,stat,socket,ipaddress\nfrom pathlib import Path\n" + inspect.getsource(checked_private) + inspect.getsource(app_connection)
        remote += f"\nenv=app_connection(Path({str(args.config)!r}),True)\n"
        remote += "os.execve('/usr/bin/psql',['psql','-X','-w','-qAt','-v','ON_ERROR_STOP=1'],env)\n"
        command = deploy.ssh_command(cfg) + ["-o", "ConnectTimeout=8", "--", f"{cfg['ssh_user']}@{cfg['ssh_host']}", shlex.join(["python3", "-c", remote])]
        env = None
    else:
        env = app_connection(args.config, args.private_deployment_network)
        if manifest["database"] != env["PGDATABASE"] or manifest["role"] != env["PGUSER"]:
            raise ValueError("connection differs from approved manifest")
        command = [str(args.psql), "-X", "-w", "-qAt", "-v", "ON_ERROR_STOP=1"]
    if args.locked_supplement:
        return locked_reset(command, env, body, settings, quote, args.backup.parent)
    result = subprocess.run(command, env=env, input=sql, text=True, capture_output=True, timeout=90)
    if result.returncode:
        # The manifest, credentials, and SQL context must not go into output.
        error = next((line for line in result.stderr.splitlines() if line.startswith("ERROR:")), "transaction failed")
        print(error if not re.search(r"[A-Za-z0-9+/=_-]{32,}", error) else "transaction failed", file=sys.stderr)
        return result.returncode
    print(result.stdout, end="")
    print("Committed" if args.commit_plan else "Rolled back")
    return 0


def locked_reset(command, env, body, settings, quote, directory):
    """Save and verify the exact locked deletion rows before issuing deletes."""
    lock, phase = body.split("SET CONSTRAINTS ALL IMMEDIATE;", 1)
    plan, deletes = phase.split("DO $apply$", 1)
    with subprocess.Popen(command, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, text=True, bufsize=1) as p:
        def send(text):
            p.stdin.write(text + "\n")
            p.stdin.flush()

        def line():
            value = p.stdout.readline()
            if not value:
                raise ValueError("database session ended")
            return value.rstrip("\n")

        try:
            send("\n".join(f"SET model_reset.{k} = {quote(v)};" for k, v in settings.items()) + "\n" + lock)
            send("""SELECT set_config('model_reset.expected_adjustments',count(*)::text,true)
                  FROM public.aicost_settlement_adjustments WHERE job_id IN
                  (SELECT value::uuid FROM jsonb_array_elements_text(current_setting('model_reset.job_ids')::jsonb));""")
            actual = int(line())
            if actual < settings["expected_adjustments"]:
                raise ValueError("historical confirmations unexpectedly disappeared")
            send("SET CONSTRAINTS ALL IMMEDIATE;" + plan)
            send("SELECT json_build_object('plan',json_object_agg(name,affected), 'fingerprint', md5(string_agg(format('%s:%s:%s',name,affected,fingerprint), ',' ORDER BY name))) FROM reset_plan;")
            summary = json.loads(line())
            expected = summary["plan"]
            if expected["model_offerings"] != len(json.loads(settings["offering_ids"])) or expected["generation_jobs"] != len(json.loads(settings["job_ids"])) or expected["aicost_settlement_adjustments"] != actual:
                raise ValueError("unexpected deletion scope")
            fd, name = tempfile.mkstemp(prefix="locked-reset-", suffix=".jsonl", dir=directory)
            counts = {key: 0 for key in expected}
            with os.fdopen(fd, "wb") as saved:
                saved.write((json.dumps(summary) + "\n").encode())
                send("""SELECT format('SELECT json_build_array(%L,to_jsonb(r)) FROM ONLY public.%I r JOIN reset_row f ON f.name=%L AND f.target AND f.loc=r.ctid;', name,name,name)
                        FROM reset_plan WHERE affected>0 ORDER BY name
                        \\gexec
                        SELECT 'archive-complete';""")
                while (record := line()) != "archive-complete":
                    key, row = json.loads(record)
                    if not isinstance(row, dict) or key not in counts:
                        raise ValueError("unexpected archive row")
                    counts[key] += 1
                    saved.write((record + "\n").encode())
                if counts != expected:
                    raise ValueError("incomplete locked archive")
                saved.flush()
                os.fsync(saved.fileno())
            with Path(name).open("rb") as archive:
                digest = hashlib.sha256(archive.read()).hexdigest()
            Path(name + ".sha256").write_text(digest + "\n")
            send("DO $apply$" + deletes)
            for _ in expected:
                line()
            if line() != summary["fingerprint"]:
                raise ValueError("postconditions were not verified")
            send("COMMIT; SELECT 'commit-verified';")
            if line() != "commit-verified":
                raise ValueError("commit status unknown; verify independently")
            print("Committed; protected supplement:", Path(name).name)
            print(json.dumps(expected, sort_keys=True))
            return 0
        finally:
            if p.poll() is None:
                try:
                    send("\\q")
                except BrokenPipeError:
                    pass


if __name__ == "__main__":
    try:
        sys.exit(run())
    except (OSError, ValueError, KeyError, subprocess.TimeoutExpired):
        print("Reset prerequisites could not be verified; no success assumed.", file=sys.stderr)
        sys.exit(1)
