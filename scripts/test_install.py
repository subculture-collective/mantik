"""Contract checks for scripts/install.sh (no Docker execution)."""

import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("install.sh").read_text()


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
