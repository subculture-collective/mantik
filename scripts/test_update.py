"""Contract checks for scripts/update.sh (no git, Docker or systemd)."""

import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("update.sh")

# Each fake appends its call to calls.log, so a test sees the order. The
# systemctl fake reports a unit installed when $INSTALLED names it.
FAKES = {
    "git": 'echo "git $*" >> "$HOME/calls.log"; exit "${GIT_RC:-0}"',
    "systemctl": (
        'if [ "$2" = cat ]; then case " $INSTALLED " in *" $3 "*) exit 0 ;; esac; exit 1; fi\n'
        'echo "systemctl $*" >> "$HOME/calls.log"\n'
        'if [ "$2" = start ]; then exit "${START_RC:-0}"; fi'
    ),
}


def update(home, installed="", without=(), **env):
    """Run a copy of update.sh beside a fake install.sh; return the run and its calls."""
    scripts = home / "repo" / "scripts"
    scripts.mkdir(parents=True)
    shutil.copy(SCRIPT, scripts / "update.sh")
    (scripts / "install.sh").write_text('#!/bin/sh\necho install >> "$HOME/calls.log"\n')
    (scripts / "install.sh").chmod(0o755)
    bin_dir = home / "fakebin"
    bin_dir.mkdir()
    (bin_dir / "dirname").symlink_to(shutil.which("dirname"))
    for name, body in FAKES.items():
        if name not in without:
            (bin_dir / name).write_text("#!/bin/sh\n" + body + "\n")
            (bin_dir / name).chmod(0o755)
    result = subprocess.run(
        [shutil.which("bash"), str(scripts / "update.sh")],
        env={"PATH": str(bin_dir), "HOME": str(home), "INSTALLED": installed, **env},
        text=True, capture_output=True, timeout=60)
    log = home / "calls.log"
    return result, log.read_text().splitlines() if log.exists() else []


class UpdateRunTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.home = Path(directory.name)

    def test_backs_up_before_installing_then_restarts_installed_units(self):
        result, calls = update(
            self.home, installed="mantik-backup.service mantik-web.service mantik-supervisor.service")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, [
            "git pull --ff-only",
            "systemctl --user start mantik-backup.service",
            "install",
            "systemctl --user try-restart mantik-web.service mantik-supervisor.service",
        ])

    def test_failed_backup_stops_before_install(self):
        result, calls = update(self.home, installed="mantik-backup.service mantik-web.service", START_RC="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(calls, ["git pull --ff-only", "systemctl --user start mantik-backup.service"])

    def test_failed_pull_changes_nothing(self):
        result, calls = update(self.home, installed="mantik-backup.service", GIT_RC="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(calls, ["git pull --ff-only"])

    def test_host_without_the_units_only_pulls_and_installs(self):
        result, calls = update(self.home)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, ["git pull --ff-only", "install"])

    def test_host_without_systemd_only_pulls_and_installs(self):
        result, calls = update(self.home, without=("systemctl",))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, ["git pull --ff-only", "install"])


if __name__ == "__main__":
    unittest.main()
