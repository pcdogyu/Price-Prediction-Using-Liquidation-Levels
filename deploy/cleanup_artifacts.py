"""Prune reproducible deployment artifacts. Preview unless --apply is given."""

import argparse
import hashlib
import os
from pathlib import Path
import re
import stat
import tarfile
import time


DATA = Path("/var/lib/liquidation-predictor")
APP = Path("/opt/Price-Prediction-Using-Liquidation-Levels")
BINARIES = ("liquidation-predictor", "market-collector")
PACKAGE = re.compile(r"liquidation-predictor-([0-9a-f]{40})-linux\.tar\.gz")
WEEK = 7 * 86400


def regular(path):
    info = path.lstat()
    return stat.S_ISREG(info.st_mode) and info.st_nlink == 1


def directory(path):
    return path.is_dir() and path.resolve() == path


def digest(stream):
    return hashlib.file_digest(stream, "sha256").digest()


def installed_pair(folder):
    hashes = []
    for name in BINARIES:
        path = folder / name
        if not regular(path):
            raise ValueError("unsafe binary path")
        with path.open("rb") as stream:
            hashes.append(digest(stream))
    return tuple(hashes)


def package_pair(path):
    # Read only binary members, never extract paths from an archive.
    with tarfile.open(path, "r:gz") as archive:
        hashes = []
        for name in BINARIES:
            member = archive.getmember(name)
            if not member.isfile() or not 0 < member.size <= 256 * 1024**2:
                raise ValueError("invalid binary member")
            with archive.extractfile(member) as stream:
                hashes.append(digest(stream))
        return tuple(hashes)


def obsolete_packages(data, app):
    packages = sorted(
        (p for p in (data / "builds").iterdir() if PACKAGE.fullmatch(p.name) and regular(p)),
        key=lambda p: (p.stat().st_mtime_ns, p.name), reverse=True,
    )
    if len(packages) <= 5:
        return []
    # A backup's suffix names the new release, not the binaries it replaced.
    marker = app / "dashboard-backup-path"
    if not regular(marker):
        raise ValueError("unsafe rollback marker")
    rollback = Path(marker.read_text().strip())
    if (rollback.parent != data / "backups" or not directory(rollback)
            or not re.fullmatch(r"\d{8}T\d{6}Z-[a-f0-9]{12}", rollback.name)):
        raise ValueError("unknown rollback directory")
    wanted = {installed_pair(app), installed_pair(rollback)}
    keep = set(packages[:5])
    for path in packages:
        pair = package_pair(path)
        if pair in wanted:
            keep.add(path)
            print("protected", path.name, flush=True)
            wanted.remove(pair)
        if not wanted:
            return [p for p in packages if p not in keep]
    raise ValueError("no matching current or rollback package")


def old_files(data, cutoff):
    for path in data.glob("aggtrades-*.zip"):
        if re.fullmatch(r"aggtrades-[0-9]+\.zip", path.name) and regular(path) and path.stat().st_mtime < cutoff:
            yield "zip", path
    cache = data / ".cache" / "go-build"
    if directory(cache):
        for bucket in cache.iterdir():
            if re.fullmatch("[a-f0-9]{2}", bucket.name) and directory(bucket):
                for path in bucket.iterdir():
                    if (re.fullmatch(r"[a-f0-9]{64}-[ad]", path.name)
                            and regular(path) and path.stat().st_mtime < cutoff):
                        yield "go", path


def open_files():
    busy = set()
    for proc in Path("/proc").iterdir():
        if not proc.name.isdigit():
            continue
        try:
            for fd in (proc / "fd").iterdir():
                try:
                    busy.add(os.readlink(fd))
                except (FileNotFoundError, ProcessLookupError):
                    pass
        except (FileNotFoundError, ProcessLookupError):
            pass
    return busy


def clean(data, app, apply):
    cutoff = time.time() - WEEK
    candidates = list(old_files(data, cutoff))
    failed = False
    try:
        candidates.extend(("package", path) for path in obsolete_packages(data, app))
    except (OSError, ValueError, KeyError, tarfile.TarError, EOFError) as error:
        print("package pruning blocked:", type(error).__name__, flush=True)
        failed = True
    busy = open_files()
    totals = {kind: [0, 0] for kind in ("package", "go", "zip")}
    for kind, path in candidates:
        if str(path) in busy or not directory(path.parent):
            continue
        try:
            info = path.lstat()
            if not regular(path) or (kind != "package" and info.st_mtime >= cutoff):
                continue
            if apply:
                path.unlink()
            totals[kind][0] += 1
            totals[kind][1] += info.st_blocks * 512 if hasattr(info, "st_blocks") else info.st_size
        except FileNotFoundError:
            continue
    for kind, (count, size) in totals.items():
        print("removed" if apply else "preview", kind, count, "bytes", size)
    return int(failed)


def main():
    import fcntl
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    builds = DATA / "builds"
    if not directory(builds) or not directory(APP):
        raise SystemExit("unexpected deployment paths")
    with (builds / ".publish.lock").open("rb") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("publish or cleanup in progress, skipping")
            return 0
        return clean(DATA, APP, args.apply)


if __name__ == "__main__":
    raise SystemExit(main())
