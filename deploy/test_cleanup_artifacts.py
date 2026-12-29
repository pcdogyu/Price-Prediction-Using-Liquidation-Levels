import io
import os
from pathlib import Path
import tarfile
import tempfile
import time
import unittest
from unittest.mock import patch

import cleanup_artifacts as cleanup


class CleanupTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.data = Path(temp.name).resolve()
        self.app = self.data / "app"
        self.backup = self.data / "backups" / "20261229T010000Z-0123456789ab"
        self.builds = self.data / "builds"
        for folder in (self.app, self.backup, self.builds):
            folder.mkdir(parents=True)
        (self.app / "dashboard-backup-path").write_text(str(self.backup))
        self.busy = set()
        mock = patch.object(cleanup, "open_files", return_value=self.busy)
        mock.start()
        self.addCleanup(mock.stop)

    def package(self, number, installed=None):
        path = self.builds / f"liquidation-predictor-{number:040x}-linux.tar.gz"
        with tarfile.open(path, "w:gz") as archive:
            for name in cleanup.BINARIES:
                content = f"{name}-{number}".encode()
                member = tarfile.TarInfo(name)
                member.size = len(content)
                archive.addfile(member, io.BytesIO(content))
                if installed:
                    (installed / name).write_bytes(content)
        stamp = 1700000000 + number
        os.utime(path, (stamp, stamp))
        return path

    def test_keep_five_plus_old_live_and_rollback_and_open_package(self):
        live = self.package(1, self.app)
        previous = self.package(2, self.backup)
        extra = self.package(3)
        busy = self.package(4)
        self.busy.add(str(busy))
        recent = [self.package(n) for n in range(5, 10)]
        self.assertEqual(cleanup.clean(self.data, self.app, False), 0)
        self.assertTrue(extra.exists())
        self.assertEqual(cleanup.clean(self.data, self.app, True), 0)
        self.assertEqual(set(self.builds.iterdir()), {live, previous, busy, *recent})

    def test_unmatched_rollback_blocks_package_deletion(self):
        self.package(1, self.app)
        self.package(2, self.backup)
        for n in range(3, 7):
            self.package(n)
        (self.backup / cleanup.BINARIES[1]).write_bytes(b"unmatched")
        self.assertEqual(cleanup.clean(self.data, self.app, True), 1)
        self.assertEqual(len(list(self.builds.iterdir())), 6)

    def test_only_stale_inactive_files_and_idempotent(self):
        bucket = self.data / ".cache" / "go-build" / "ab"
        bucket.mkdir(parents=True)
        eligible = [self.data / "aggtrades-12.zip", bucket / ("ab" * 32 + "-d")]
        busy = self.data / "aggtrades-13.zip"
        self.busy.add(str(busy))
        keep = [busy, self.data / "market.db", self.data / "aggtrades-manual.zip",
                self.backup / "aggtrades-14.zip", bucket / "notes", self.builds / "manual.tar.gz"]
        old = time.time() - cleanup.WEEK - 100
        for path in eligible + keep:
            path.write_bytes(b"x")
            os.utime(path, (old, old))
        fresh = self.data / "aggtrades-15.zip"
        fresh.touch()
        for _ in range(2):
            self.assertEqual(cleanup.clean(self.data, self.app, True), 0)
            self.assertFalse(any(p.exists() for p in eligible))
            self.assertTrue(all(p.exists() for p in keep + [fresh]))


if __name__ == "__main__":
    unittest.main()
