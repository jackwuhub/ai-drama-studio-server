#!/usr/bin/env python3
"""Inventory or remove the dedicated Skill files on a deployment server."""

import argparse
import re
import shutil
import stat
from pathlib import Path


def inventory(base: Path, state: Path) -> list[tuple[Path, int, int]]:
    if not base.is_absolute() or not state.is_absolute():
        raise ValueError("Both roots must be absolute")
    if base.resolve() != base or state.resolve() != state:
        raise ValueError("Roots must not contain symlinks or relative segments")
    if not str(base).startswith(("/opt/", "/srv/")) or state.parent != Path("/var/lib"):
        raise ValueError("Unexpected deployment or state root")
    if not base.is_dir() or not state.is_dir():
        raise ValueError("Both roots must exist")
    targets = [base / "skill-backups", state / "skill-previews"]
    targets.extend(p for p in state.iterdir() if re.fullmatch(r"\.skill-previews\.[A-Za-z0-9]{8}", p.name))
    result = []
    for target in targets:
        if target.is_symlink():
            raise ValueError(f"Refusing symlink {target}")
        if not target.exists():
            continue
        if not target.is_dir():
            raise ValueError(f"Expected directory {target}")
        count = size = 0
        for entry in target.rglob("*"):
            info = entry.lstat()
            if stat.S_ISDIR(info.st_mode):
                continue
            if not stat.S_ISREG(info.st_mode):
                raise ValueError(f"Refusing non-regular entry {entry}")
            count += 1
            size += info.st_size
        result.append((target, count, size))
    return result


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--base", type=Path, required=True)
    parser.add_argument("--state", type=Path, required=True)
    parser.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    try:
        targets = inventory(args.base, args.state)
        for path, count, size in targets:
            print(f"{path} files={count} bytes={size}")
        if not args.apply:
            print("Inventory only. Use --apply to permanently remove these directories.")
            return
        for path, _, _ in targets:
            shutil.rmtree(path)
            print(f"Removed {path}")
    except (OSError, ValueError) as exc:
        parser.exit(1, f"Cleanup stopped: {exc}\n")


if __name__ == "__main__":
    main()
