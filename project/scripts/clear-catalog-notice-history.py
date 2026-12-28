#!/usr/bin/env python3
"""Preview or clear catalog notification history. Never deletes catalog baselines."""
import argparse
import importlib.util
import inspect
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
TABLES = (
    "xiaoxiao_upstream_change_notices",
    "xiaoxiao_catalog_change_notices",
    "aicost_catalog_changes",
    "aicost_catalog_sync_notices",
)
LOCAL_RUNNER = r'''
package main
import ("context"; "fmt"; "io"; "os"; "net"; "github.com/jackc/pgx/v5")
func main() {
 ctx := context.Background()
 c, err := pgx.Connect(ctx, "")
 if err != nil { fmt.Fprintln(os.Stderr,"connection failed"); os.Exit(1) }
 defer c.Close(ctx)
 var db, host string
 err = c.QueryRow(ctx,"SELECT current_database(),host(inet_server_addr())").Scan(&db,&host)
 ip := net.ParseIP(host)
 if err != nil || db != "studio_dev" || ip == nil || !ip.IsLoopback() {
  fmt.Fprintln(os.Stderr,"unexpected local database identity"); os.Exit(1)
 }
 sql, err := io.ReadAll(os.Stdin)
 if err != nil { os.Exit(1) }
 results, err := c.PgConn().Exec(ctx,string(sql)).ReadAll()
 if err != nil { fmt.Fprintln(os.Stderr,"database operation failed"); os.Exit(1) }
 for _, result := range results {
  if result.Err != nil { fmt.Fprintln(os.Stderr,"database operation failed"); os.Exit(1) }
  for _, row := range result.Rows { if len(row)>0 { fmt.Println(string(row[0])) } }
 }
}
'''


def settings(path):
    values = {}
    for line in path.read_text().splitlines():
        if line.startswith("DB_") and "=" in line:
            key, value = line.split("=", 1)
            values[key] = value.strip().strip('"').strip("'")
    return values


def sql_for(environment, apply):
    expected = "studio_dev" if environment == "local" else "manju"
    guard = f"DO $$ BEGIN IF current_database() <> '{expected}' THEN RAISE EXCEPTION 'unexpected database'; END IF; END $$;"
    counts = ",".join(f"'{t}',(SELECT count(*) FROM public.{t})" for t in TABLES)
    preview = f"SELECT json_build_object('history',json_build_object({counts}),'baseline_rows',(SELECT count(*) FROM public.xiaoxiao_upstream_catalog_observations));"
    if not apply:
        return "BEGIN READ ONLY; SET LOCAL statement_timeout='15s'; " + preview + " COMMIT;"
    tables = ",".join("public." + t for t in TABLES)
    deletes = ",".join(f"d{i} AS (DELETE FROM public.{t} RETURNING 1)" for i,t in enumerate(TABLES))
    deleted = ",".join(f"'{t}',(SELECT count(*) FROM d{i})" for i,t in enumerate(TABLES))
    return (f"BEGIN; SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='20s'; {guard} "
            f"LOCK TABLE {tables} IN SHARE ROW EXCLUSIVE MODE; "
            f"WITH {deletes} SELECT json_build_object('deleted',json_build_object({deleted})); "
            + preview + " COMMIT;")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--environment", choices=("local", "production"), required=True)
    parser.add_argument("--apply", action="store_true", help="delete the listed history tables")
    args = parser.parse_args()
    sql = sql_for(args.environment, args.apply)
    if args.environment == "local":
        config = settings(ROOT / "config/app.local.env")
        if config.get("DB_HOST") not in ("localhost", "127.0.0.1", "::1") or config.get("DB_NAME") != "studio_dev":
            sys.exit("Unexpected local configuration")
        env = os.environ.copy()
        for key, pg in {"DB_HOST":"PGHOST","DB_PORT":"PGPORT","DB_NAME":"PGDATABASE",
                        "DB_USER":"PGUSER","DB_PASSWORD":"PGPASSWORD","DB_TLS_MODE":"PGSSLMODE"}.items():
            if key in config: env[pg] = config[key]
        env.setdefault("PGSSLMODE", "disable")
        env["PGAPPNAME"] = "catalog-notice-history-cleanup"
        go = os.environ.get("GO_BIN", "go")
        with tempfile.TemporaryDirectory(dir=ROOT, prefix=".notice-cleanup-") as folder:
            runner = Path(folder) / "main.go"
            runner.write_text(LOCAL_RUNNER)
            result = subprocess.run([go, "run", str(runner)], cwd=ROOT, env=env, input=sql,
                                    text=True, capture_output=True, timeout=90)
    else:
        sys.path.insert(0, str(ROOT / "scripts"))
        import deploy
        spec = importlib.util.spec_from_file_location("connection_helpers", ROOT / "scripts/model-reset-run.py")
        helpers = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(helpers)
        cfg = deploy.load_config(ROOT / "config/deploy.json")
        remote = ("import os,re,stat,socket,ipaddress\nfrom pathlib import Path\n"
                  + inspect.getsource(helpers.checked_private) + inspect.getsource(helpers.app_connection)
                  + f"\nenv=app_connection(Path({(cfg['deploy_dir'] + '/current/app.env')!r}),True)\n"
                  + "os.execve('/usr/bin/psql',['psql','-X','-w','-qAt','-v','ON_ERROR_STOP=1'],env)")
        command = deploy.ssh_command(cfg) + ["-o", "ConnectTimeout=8", "--",
            cfg["ssh_user"] + "@" + cfg["ssh_host"], shlex.join(["python3","-c",remote])]
        result = subprocess.run(command, input=sql, text=True, capture_output=True, timeout=45)
    if result.returncode:
        sys.exit("Database operation failed; inspect connection and transaction status before retrying.")
    print(result.stdout, end="")


if __name__ == "__main__":
    main()
