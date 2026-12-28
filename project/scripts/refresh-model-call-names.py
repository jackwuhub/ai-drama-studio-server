#!/usr/bin/env python3
"""Preview or apply migration 147 and the call-name refresh over deployment SSH."""
import argparse
import hashlib
import inspect
from pathlib import Path
import runpy
import shlex
import subprocess

import deploy


def main():
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--apply", action="store_true")
    mode.add_argument("--verify", action="store_true")
    parser.add_argument("--deployment-config", type=Path, required=True)
    args = parser.parse_args()
    cfg = deploy.load_config(args.deployment_config)
    root = Path(__file__).resolve().parents[1]
    migration = root / "migrations/000147_model_call_name_letter_suffixes.sql"
    sql = migration.read_text()
    checksum = hashlib.sha256(migration.read_bytes()).hexdigest()
    refresh = Path(__file__).with_suffix(".sql").read_text()
    # Reuse the private deployment connection validation used by model-reset-run.
    connection = runpy.run_path(str(Path(__file__).with_name("model-reset-run.py")))
    remote = ("import os,re,stat,socket,ipaddress\nfrom pathlib import Path\n"
              + inspect.getsource(connection["checked_private"])
              + inspect.getsource(connection["app_connection"]))
    env_path = cfg["deploy_dir"] + "/current/app.env"
    remote += f"\nenv=app_connection(Path({env_path!r}),True)\n"
    remote += "os.execve('/usr/bin/psql',['psql','-X','-w','-qAt','-v','ON_ERROR_STOP=1'],env)\n"
    command = deploy.ssh_command(cfg) + ["-o", "ConnectTimeout=8", "--",
        f"{cfg['ssh_user']}@{cfg['ssh_host']}", shlex.join(["python3", "-c", remote])]
    # Install only the reviewed migration. A checksum mismatch aborts the transaction.
    header = f"""BEGIN;
SELECT pg_advisory_xact_lock(726183640215001) AS locked \\gset
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=146) THEN
   RAISE EXCEPTION 'Migration 146 required';
 END IF;
 IF EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=147 AND checksum<>'{checksum}') THEN
   RAISE EXCEPTION 'Migration 147 checksum mismatch';
 END IF;
END $$;
SELECT NOT EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=147) AS install \\gset
\\if :install
{sql}
INSERT INTO public.schema_migrations(version,name,checksum)
VALUES(147,'model_call_name_letter_suffixes','{checksum}');
\\endif
"""
    if args.verify:
        payload = f"""BEGIN READ ONLY;
SELECT json_build_object('migration_147', EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=147 AND checksum='{checksum}'));
SELECT json_build_object('primary', p.call_name, 'legacy_alias', a.call_name, 'same_offering', p.offering_id=a.offering_id)
FROM public.model_public_call_names p JOIN public.model_public_call_names a ON a.offering_id=p.offering_id
WHERE p.is_primary AND a.call_name='gpt-image-2-backup-01';
ROLLBACK;
"""
    else:
        payload = header + refresh + ("\nCOMMIT;\n" if args.apply else "\nROLLBACK;\n")
    subprocess.run(command, input=payload, text=True, check=True)


if __name__ == "__main__":
    main()
