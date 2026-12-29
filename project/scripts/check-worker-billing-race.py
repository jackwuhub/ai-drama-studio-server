"""Run billing lock tests in a newly initialized, private PostgreSQL cluster."""
import os
from pathlib import Path
import secrets
import subprocess
import tempfile


def main():
    root = Path(__file__).resolve().parents[1]
    binary_dir = os.environ.get("POSTGRES_BIN", "")

    def binary(name):
        return str(Path(binary_dir) / name) if binary_dir else name

    with tempfile.TemporaryDirectory(prefix="worker-race-") as directory:
        socket = Path(directory).resolve()
        data = socket / "data"
        nonce = secrets.token_hex(16)
        subprocess.run([binary("initdb"), "-D", str(data), "-U", "postgres",
                        "--auth=trust", "--no-locale"], check=True, stdout=subprocess.DEVNULL)
        with (data / "postgresql.conf").open("a") as config:
            config.write(f"\nlisten_addresses = ''\nport = 5432\n"
                         f"unix_socket_directories = '{socket}'\ncluster_name = 'worker-race-{nonce}'\n")
        subprocess.run([binary("pg_ctl"), "-D", str(data), "-l", str(socket / "postgres.log"),
                        "-w", "start"], check=True, stdout=subprocess.DEVNULL)
        try:
            env = {k: v for k, v in os.environ.items() if not k.startswith("PG") and k != "DATABASE_URL"}
            env.update(WORKER_RACE_SOCKET=str(socket), WORKER_RACE_NONCE=nonce)
            race = ["-race"] if os.environ.get("WORKER_RACE_GO_RACE") == "1" else []
            subprocess.run([os.environ.get("GO_BINARY", "go"), "test", *race, "./internal/generation",
                            "-run", "^TestWorkerBillingRacePostgres$", "-count=1", "-timeout=90s", "-v"],
                           cwd=root, env=env, check=True)
        finally:
            subprocess.run([binary("pg_ctl"), "-D", str(data), "-m", "fast", "-w", "stop"],
                           check=True, stdout=subprocess.DEVNULL)


if __name__ == "__main__":
    main()
