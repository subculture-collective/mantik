"""Contract checks for scripts/cleanup.sh, on real files in a temporary directory."""

import os
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("cleanup.sh")
DAY = 86400


class CleanupTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.home = Path(directory.name)
        self.journal = self.home / "bluesky-journal"
        self.journal.mkdir()
        self.packs = self.home / "packs"

    def write(self, name, body, days_old):
        path = self.journal / name
        path.write_text(body)
        at = time.time() - days_old * DAY
        os.utime(path, (at, at))

    def run_script(self, path=os.environ["PATH"], **env):
        return subprocess.run(
            ["bash", str(SCRIPT)],
            env={"PATH": path, "CLEANUP_RAW": f"{self.journal}/raw-*",
                 "CLEANUP_PACKS": str(self.packs), **env},
            text=True, capture_output=True, timeout=60)

    def loose(self):
        return sorted(p.name for p in self.journal.iterdir())

    def packed(self):
        out = {}
        for pack in sorted(self.packs.glob("bluesky-journal/*.tar.zst")):
            target = self.home / "restored" / pack.name
            target.mkdir(parents=True, exist_ok=True)
            subprocess.run(["tar", "--zstd", "-xf", pack, "-C", target], check=True)
            out[pack.name] = {p.name: p.read_text() for p in target.iterdir()}
        return out

    def day(self, days_old):
        return time.strftime("%Y-%m-%d", time.gmtime(time.time() - days_old * DAY))

    def test_packs_old_raw_files_by_day_and_leaves_the_rest(self):
        self.write("raw-a.json", "one", 5)
        self.write("raw-b c.json", "two", 5)
        self.write("raw-d.json", "three", 4)
        self.write("raw-new.json", "new", 1)
        self.write("retained-x.json", "marker", 5)
        self.write("journal.json", "manifest", 5)
        result = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.loose(), ["journal.json", "raw-new.json", "retained-x.json"])
        self.assertEqual(self.packed(), {
            f"{self.day(5)}.tar.zst": {"raw-a.json": "one", "raw-b c.json": "two"},
            f"{self.day(4)}.tar.zst": {"raw-d.json": "three"}})

    def test_a_second_pack_of_one_day_keeps_the_first(self):
        self.write("raw-a.json", "one", 5)
        self.assertEqual(self.run_script().returncode, 0)
        self.write("raw-a.json", "late", 5)
        self.assertEqual(self.run_script().returncode, 0)
        self.assertEqual(self.packed(), {
            f"{self.day(5)}.tar.zst": {"raw-a.json": "one"},
            f"{self.day(5)}.2.tar.zst": {"raw-a.json": "late"}})

    def test_drops_archives_past_their_age(self):
        self.write("raw-old.json", "old", 40)
        self.write("raw-a.json", "one", 5)
        result = self.run_script(CLEANUP_KEEP_DAYS="30")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(list(self.packed()), [f"{self.day(5)}.tar.zst"])

    def test_keeps_the_files_when_the_archive_does_not_match(self):
        self.write("raw-a.json", "one", 5)
        fake = self.home / "bin"
        fake.mkdir()
        # A zstd that loses the archive's content on the way back.
        (fake / "zstd").write_text(
            f'#!/bin/sh\ncase "$*" in *-dcq*) printf broken ;; *) PATH="{os.environ["PATH"]}" exec zstd "$@" ;; esac\n')
        (fake / "zstd").chmod(0o755)
        result = self.run_script(path=f"{fake}:{os.environ['PATH']}")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.loose(), ["raw-a.json"])
        self.assertEqual(self.packed(), {})

    def test_refuses_a_missing_directory_and_a_bad_age(self):
        self.write("raw-a.json", "one", 5)
        self.assertNotEqual(self.run_script(CLEANUP_RAW=f"{self.home}/gone/raw-*").returncode, 0)
        self.assertNotEqual(self.run_script(CLEANUP_KEEP_DAYS="0").returncode, 0)
        self.assertEqual(self.loose(), ["raw-a.json"])


if __name__ == "__main__":
    unittest.main()
