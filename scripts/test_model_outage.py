import http.client
import json
import os
from pathlib import Path
import signal
import stat
import subprocess
import sys
import tempfile
import threading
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

    def serve(self):
        server, paths, event = model_outage.create_outage(self.root)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(lambda: (server.shutdown(), server.server_close()))
        return server, paths

    def request(self, server, method, path, body=None, headers=None):
        connection = http.client.HTTPConnection("127.0.0.1", server.server_port, timeout=5)
        try:
            connection.request(method, path, body=body, headers=headers or {})
            response = connection.getresponse()
            return response.status, response.read()
        finally:
            connection.close()

    def test_state_directory_must_be_new_absolute_and_private(self):
        with self.assertRaises(ValueError):
            model_outage.create_outage("relative/outage")
        server, paths = self.serve()
        self.assertEqual(stat.S_IMODE(self.root.stat().st_mode), 0o700)
        with self.assertRaises(FileExistsError):
            model_outage.create_outage(self.root)
        config = Path(paths["converse_model_config"])
        self.assertEqual(stat.S_IMODE(config.stat().st_mode), 0o600)
        self.assertEqual(json.loads(config.read_text()), {
            "endpoint": f"http://127.0.0.1:{server.server_port}",
            "model": "openai/gpt-6.1-sol", "max_tokens": 1024,
            "reasoning_effort": "low"})

    def test_chat_route_always_refuses_and_records_only_hashes(self):
        server, paths = self.serve()
        self.assertEqual(self.request(server, "GET", "/health"), (200, b'{"outage":true}'))
        body = b'{"model":"openai/gpt-6.1-sol","messages":[]}'
        status, reply = self.request(server, "POST", "/v1/chat/completions", body,
                                     {"Content-Type": "application/json",
                                      "Authorization": "Bearer not-recorded"})
        self.assertEqual((status, reply), (503, b'{"error":"mantik model outage"}'))
        self.assertEqual(self.request(server, "POST", "/v1/other", b"{}")[0], 404)
        self.assertEqual(self.request(server, "POST", "/v1/chat/completions", b"")[0], 413)
        recorded = events(paths["events"])
        self.assertEqual(len(recorded), 1)
        self.assertEqual(recorded[0]["route"], "chat_completions")
        self.assertEqual(recorded[0]["request_bytes"], len(body))
        self.assertEqual(len(recorded[0]["request_sha256"]), 64)
        self.assertNotIn("not-recorded", Path(paths["events"]).read_text())
        self.assertNotIn("messages", Path(paths["events"]).read_text())

    def test_cli_shims_fail_without_rate_limit_and_record_the_prompt_hash(self):
        server, paths = self.serve()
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
            port = int(paths["endpoint"].rsplit(":", 1)[1])
            connection = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            connection.request("GET", "/health")
            self.assertEqual(connection.getresponse().status, 200)
            connection.close()
        finally:
            process.send_signal(signal.SIGTERM)
            process.wait(timeout=10)
            process.stdout.close()
            process.stderr.close()
        self.assertEqual(process.returncode, 0)
        self.assertEqual([e.get("phase") for e in events(paths["events"])], ["started", "stopped"])


if __name__ == "__main__":
    unittest.main()
