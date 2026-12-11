"""Contract checks for scripts/install.sh (no Docker execution)."""

import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

PATH = Path(__file__).with_name("install.sh")
SCRIPT = PATH.read_text()

# Stand-ins for the commands that would touch the host. PATH holds only these
# and a few file utilities, so a run cannot reach the real Docker daemon.
FAKES = {
    "docker": 'case "$1 $2" in "create "*) echo cid ;; "cp "*) : > "$3" ;; esac',
    "curl": 'echo "$@" >> "$HOME/curl.log"',
    "openssl": "echo 0123abcd",
}


def install(home, without=(), env_file=None):
    bin_dir = home / "fakebin"
    bin_dir.mkdir()
    for tool in ("cat", "chmod", "dirname", "head", "install", "mkdir", "mktemp", "rm", "seq", "sleep"):
        (bin_dir / tool).symlink_to(shutil.which(tool))
    for name, body in FAKES.items():
        if name not in without:
            (bin_dir / name).write_text("#!/bin/sh\n" + body + "\n")
            (bin_dir / name).chmod(0o755)
    state = home / "state"
    if env_file:
        state.mkdir()
        (state / ".env").write_text(env_file)
    env = {"PATH": str(bin_dir), "HOME": str(home), "TMPDIR": str(home),
           "MANTIK_STATE_DIR": str(state), "PREFIX": str(home / "prefix"),
           "COMPOSE_PROJECT_NAME": "mantik-contract", "MANTIK_IMAGE": "example.invalid/mantik:test"}
    return subprocess.run([shutil.which("bash"), str(PATH)], env=env, text=True,
                          capture_output=True, timeout=60)


class InstallRunTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.home = Path(directory.name)

    def test_healthy_install_reaches_done(self):
        result = install(self.home)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Done.", result.stdout)
        self.assertIn("mantik-contract_postgres-data volume", result.stdout)

    def test_health_check_uses_port_from_existing_env(self):
        result = install(self.home, env_file="MANTIK_PORT=41999\n")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("http://127.0.0.1:41999/healthz", (self.home / "curl.log").read_text())

    def test_missing_openssl_writes_no_env(self):
        result = install(self.home, without=("openssl",))
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.home / "state/.env").exists())


class InstallScriptTest(unittest.TestCase):
    def test_fails_closed(self):
        self.assertIn("set -euo pipefail", SCRIPT)
        self.assertIn("umask 077", SCRIPT)

    def test_secrets_generated_once_and_never_printed(self):
        self.assertIn("if [ ! -f .env ]", SCRIPT)
        self.assertIn("chmod 600 .env", SCRIPT)
        self.assertIn("openssl rand -hex 32", SCRIPT)
        self.assertNotIn("cat .env", SCRIPT)
        self.assertNotIn("echo \"$MANTIK_API_TOKEN\"", SCRIPT)
        self.assertNotIn('echo "${MANTIK_API_TOKEN}"', SCRIPT)

    def test_project_name_overridable(self):
        # Regression guard: a second install/test with the default project
        # name adopted the live mantik-dev containers and volume.
        self.assertIn('PROJECT_NAME="${COMPOSE_PROJECT_NAME:-mantik-dev}"', SCRIPT)
        self.assertIn("name: $PROJECT_NAME", SCRIPT)

    def test_long_running_and_loopback_only(self):
        self.assertGreaterEqual(SCRIPT.count("restart: unless-stopped"), 2)
        self.assertIn('"127.0.0.1:', SCRIPT)
        self.assertNotIn('"0.0.0.0:${MANTIK_PORT', SCRIPT)

    def test_cli_extracted_from_service_image(self):
        self.assertIn("docker cp", SCRIPT)
        self.assertIn("/app/mantik", SCRIPT)
        self.assertIn('install -m 0755', SCRIPT)

    def test_health_gate_before_success(self):
        self.assertIn("/healthz", SCRIPT)
        self.assertIn("did not become healthy", SCRIPT)


if __name__ == "__main__":
    unittest.main()
