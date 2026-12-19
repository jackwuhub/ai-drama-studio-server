#!/usr/bin/env python3
"""Rebuild the Go API on saved source changes; keep serving on build failure."""

import os
from pathlib import Path
import signal
import shutil
import subprocess
import sys
import time


ROOT = Path(__file__).resolve().parent.parent
OUTPUT = ROOT / '.local' / 'dev-api'
STOP = False


def stop(_signum, _frame):
    global STOP
    STOP = True


def source_version():
    files = [ROOT / 'go.mod', ROOT / 'go.sum']
    for directory in ('cmd', 'internal'):
        for path in (ROOT / directory).rglob('*'):
            if path.is_file():
                files.append(path)
    return tuple(sorted((str(path), st.st_mtime_ns, st.st_size)
                        for path in files if (st := stat_if_present(path)) is not None))


def stat_if_present(path):
    try:
        return path.stat()
    except FileNotFoundError:
        return None  # Common while an editor atomically replaces a file.


def terminate(proc, timeout=12):
    if proc is not None and proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


def main():
    signal.signal(signal.SIGINT, stop)
    signal.signal(signal.SIGTERM, stop)
    OUTPUT.mkdir(parents=True, exist_ok=True)
    old = None
    compiler = None
    observed = None
    serial = 0
    env = os.environ.copy()
    env['APP_DEV_DRAIN_GENERATIONS'] = '1'
    secret_path = ROOT / '.local' / 'dev-activation-secret'
    if not env.get('APP_ACTIVATION_CODE_SECRET') and secret_path.is_file():
        env['APP_ACTIVATION_CODE_SECRET'] = secret_path.read_text().strip()
    # Explicit runtime settings win. Only use the already staged, reviewed
    # preview set, never the original Skill library or a guessed asset path.
    staged_previews = ROOT / '.local' / 'qa' / 'skill-preview-candidates-20261219'
    if 'APP_SKILL_PREVIEW_DIR' not in env and staged_previews.is_dir():
        env['APP_SKILL_PREVIEW_DIR'] = str(staged_previews)
    bundled_go = ROOT / '.local' / 'go1.26.4' / 'go' / 'bin' / 'go'
    go = shutil.which('go') or (str(bundled_go) if bundled_go.is_file() else None)
    if not go:
        sys.exit('[dev-api] Go 1.26+ is required on PATH')
    if sys.platform == 'darwin':
        env.setdefault('CGO_ENABLED', '1')
    try:
        while not STOP:
            current = source_version()
            if current != observed:
                time.sleep(.25)
                if STOP or current != source_version():
                    continue
                observed = current
                serial += 1
                # Alternate output files. Never overwrite a serving executable.
                binary = OUTPUT / f'api-{os.getpid()}-{serial}'
                print('[dev-api] building…', flush=True)
                compiler = subprocess.Popen([go, 'build', '-o', str(binary), './cmd/api'], cwd=ROOT, env=env)
                while not STOP and compiler.poll() is None:
                    time.sleep(.1)
                if STOP:
                    break
                if compiler.returncode == 0:
                    previous = old
                    if previous is not None and previous.poll() is None:
                        print('[dev-api] waiting for in-flight requests before restart…', flush=True)
                    terminate(previous, timeout=205)
                    if previous is not None:
                        Path(previous.args[0]).unlink(missing_ok=True)
                    if STOP:
                        break
                    old = subprocess.Popen([str(binary)], cwd=ROOT, env=env)
                    print(f'[dev-api] started API pid={old.pid}', flush=True)
                else:
                    print('[dev-api] build failed; waiting for changes', flush=True)
            elif old is not None and old.poll() is not None:
                print(f'[dev-api] API exited ({old.returncode}); waiting for changes', flush=True)
                old = None
            time.sleep(.5)
    finally:
        terminate(compiler)
        terminate(old, timeout=205)


if __name__ == '__main__':
    main()
