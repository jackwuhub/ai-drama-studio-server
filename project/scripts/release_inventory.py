#!/usr/bin/env python3
"""List release directories or prune only unneeded rollback artifacts (runs on the server)."""

import fcntl
import os
import re
from pathlib import Path
import shutil
import sys
import time

RELEASE = re.compile(r"r-(?:[0-9]{8}-[0-9]{6}-[0-9a-f]{12}|[0-9a-f]{32})\Z")
ARTIFACTS = ("api", "api.conf", "app.env", "web", "web.conf")
HISTORY = 5


def inspect(base):
    releases = base / "releases"
    current = base / "current"
    if not releases.is_dir() or releases.is_symlink() or not current.is_symlink():
        raise ValueError("缺少有效的 releases 或 current")
    dirs = {p.name: p for p in releases.iterdir() if RELEASE.fullmatch(p.name) and p.is_dir() and not p.is_symlink()}
    link = current.readlink()
    if link.parent != Path("releases") or link.name not in dirs:
        raise ValueError("current 未指向有效版本；停止清理")
    references, complete = {}, set()
    for name, folder in dirs.items():
        refs, valid = set(), True
        for file in ARTIFACTS:
            path = folder / file
            # Protect intermediate owners too (legacy links may have several hops).
            seen = set()
            while path.is_symlink():
                if path in seen:
                    valid = False
                    break
                seen.add(path)
                path = Path(os.path.abspath(path.parent / path.readlink()))
                try:
                    owner, *_ = path.relative_to(releases).parts
                except ValueError:
                    valid = False
                    break
                if owner not in dirs or path.parent != dirs[owner]:
                    valid = False
                    break
                refs.add(owner)
            else:
                if file == "web":
                    valid &= all((path / name).is_file() for name in ("index.html", "admin/index.html"))
                else:
                    valid &= path.is_file() and path.stat().st_size > 0
        references[name] = refs - {name}
        if valid and not (folder / '.pending').exists():
            complete.add(name)
    if link.name not in complete:
        raise ValueError("当前版本文件不完整；停止清理")
    # Successful activations have a marker; for older releases use the directory mtime.
    def timestamp(name):
        folder = dirs[name]
        marker = folder / ".activated"
        return marker.stat().st_mtime if marker.is_file() and not marker.is_symlink() else folder.stat().st_mtime

    ordered = sorted(dirs, key=lambda name: (timestamp(name), name), reverse=True)
    keep = {link.name, *[name for name in ordered if name != link.name and name in complete][:HISTORY]}
    dependencies = set()
    pending = list(keep)
    while pending:
        for dependency in references[pending.pop()] - keep - dependencies:
            dependencies.add(dependency)
            pending.append(dependency)
    # Incomplete/failed directories are not eligible rollback points. Leave them
    # for explicit investigation instead of guessing whether they are disposable.
    return dirs, link.name, ordered, keep, dependencies, complete, timestamp


def main(base, action):
    if not base.is_absolute() or base.is_symlink() or base.resolve() != base or action not in {"versions", "prune-plan", "prune"}:
        raise ValueError("发布目录或操作无效")
    # Read-only inventory takes no locks and never creates files. Pruning and
    # changing current use the same exclusive lock.
    lock = None
    try:
        if action == "prune":
            lock = os.open(base / ".activate.lock", os.O_CREAT | os.O_NOFOLLOW | os.O_WRONLY, 0o600)
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        dirs, current, ordered, keep, dependencies, complete, timestamp = inspect(base)
        for name in ordered:
            state = "current" if name == current else "history" if name in keep else "dependency" if name in dependencies else "incomplete" if name not in complete else "prune"
            print(f"{name}\t{state}\t{time.strftime('%Y-%m-%d %H:%M:%S %z', time.localtime(timestamp(name)))}", flush=True)
            if action == "prune" and state == "prune":
                path = dirs[name]
                if path.is_symlink() or path.resolve() != base / "releases" / name:
                    raise ValueError(f"清理目标不在版本目录内：{name}")
                shutil.rmtree(path)
    finally:
        if lock is not None:
            os.close(lock)


if __name__ == "__main__":
    try:
        main(Path(sys.argv[1]), sys.argv[2])
    except (OSError, ValueError) as exc:
        sys.exit(f"版本管理未完成：{exc}")
