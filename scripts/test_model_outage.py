import json
import os
from pathlib import Path
import signal
import stat
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import model_outage  # noqa: E402

SCRIPT = Path(__file__).resolve().parent / "model_outage.py"
# Mirrors internal/model rateLimited: an outage must be a failure, not a backoff.
RATE_LIMIT_MARKERS = ("rate limit", "too many requests", "429", "weekly limit",
                      "usage limit", "you've hit your")


def events(path):
    return [json.loads(line) for line in Path(path).read_text().splitlines()]


class ModelOutageTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name) / "outage"

    def tearDown(self):
        self.temp.cleanup()

    def create(self):
        paths, _ = model_outage.create_outage(self.root)
        return paths

    def test_state_directory_must_be_new_absolute_and_private(self):
        with self.assertRaises(ValueError):
            model_outage.create_outage("relative/outage")
        paths = self.create()
        self.assertEqual(stat.S_IMODE(self.root.stat().st_mode), 0o700)
        with self.assertRaises(FileExistsError):
            model_outage.create_outage(self.root)
        config = Path(paths["converse_model_config"])
        self.assertEqual(stat.S_IMODE(config.stat().st_mode), 0o600)
        # The conversation reaches the claude shim with the approved model.
        self.assertEqual(json.loads(config.read_text()), {
            "provider": "claude", "model": "claude-opus-5-5",
            "daily_budget": 6, "timeout_seconds": 30})

    def test_cli_shims_fail_without_rate_limit_and_record_the_prompt_hash(self):
        paths = self.create()
        for program in ("claude", "codex"):
            shim = Path(paths["bin_dir"]) / program
            self.assertEqual(stat.S_IMODE(shim.stat().st_mode), 0o700)
            # Mantik's adapter passes only its flags and the prompt on stdin.
            result = subprocess.run([str(shim), "-p", "--tools", ""], input=b"private prompt",
                                    capture_output=True, env={"PATH": ""}, timeout=10)
            self.assertEqual(result.returncode, model_outage.EXIT_UNAVAILABLE)
            self.assertEqual(result.stdout, b"")
            diagnostic = result.stderr.decode().lower()
            self.assertIn("unavailable", diagnostic)
            for marker in RATE_LIMIT_MARKERS:
                self.assertNotIn(marker, diagnostic)
        recorded = events(paths["events"])
        self.assertEqual([e["program"] for e in recorded], ["claude", "codex"])
        for e in recorded:
            self.assertEqual(e["route"], "subscription_cli")
            self.assertEqual(e["argc"], 3)
            self.assertEqual(e["stdin_bytes"], len(b"private prompt"))
        self.assertNotIn("private prompt", Path(paths["events"]).read_text())

    def test_process_reports_paths_and_stops_on_sigterm(self):
        process = subprocess.Popen([sys.executable, "-I", str(SCRIPT), "--state-dir", str(self.root)],
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            paths = json.loads(process.stdout.readline())
            self.assertEqual(paths["pid"], process.pid)
            self.assertTrue((Path(paths["bin_dir"]) / "claude").exists())
            self.assertIsNone(process.poll())
        finally:
            process.send_signal(signal.SIGTERM)
            process.wait(timeout=10)
            process.stdout.close()
            process.stderr.close()
        self.assertEqual(process.returncode, 0)
        self.assertEqual([e.get("phase") for e in events(paths["events"])], ["started", "stopped"])


if __name__ == "__main__":
    unittest.main()
