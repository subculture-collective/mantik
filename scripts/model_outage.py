#!/usr/bin/env python3
"""Make Mantik's model routes unavailable without contacting any provider.

The state directory gets two things:

- bin/claude and bin/codex: executables that record each launch and exit 75.
  Put bin/ first on PATH for a Mantik process to make the subscription adapter
  fail. They never start the real CLIs or read their logins.
- converse-model.json: a configuration for `mantik converse` that points at a
  loopback endpoint run by this process. The endpoint answers every chat request
  with HTTP 503. It has no upstream and forwards nothing.

events.jsonl records start, stop and every attempt with hashes and sizes only.
Stopping this process (SIGTERM or Ctrl-C) ends the HTTP outage; removing bin/
from PATH ends the CLI outage.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import signal
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


REQUEST_LIMIT = 128 * 1024
EXIT_UNAVAILABLE = 75
# `mantik converse` accepts only this Switchyard model identity.
CONVERSE_MODEL = "openai/gpt-6.1-sol"

SHIM = """#!{python} -I
# Mantik model-outage shim for {program}. It never starts a provider CLI.
import hashlib, json, os, sys, time
data = sys.stdin.buffer.read({limit})
line = json.dumps({{"at_unix_ns": time.time_ns(), "route": "subscription_cli",
                    "program": "{program}", "argc": len(sys.argv) - 1,
                    "stdin_bytes": len(data),
                    "stdin_sha256": hashlib.sha256(data).hexdigest()}}) + "\\n"
fd = os.open({events!r}, os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
try:
    os.write(fd, line.encode())
    os.fsync(fd)
finally:
    os.close(fd)
sys.stderr.write("mantik model outage: {program} unavailable for this observation\\n")
sys.exit({code})
"""


def append_event(path, lock, **fields):
    data = (json.dumps({"at_unix_ns": time.time_ns(), **fields}) + "\n").encode()
    with lock:
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
        try:
            os.write(fd, data)
            os.fsync(fd)
        finally:
            os.close(fd)


def write_private(path, data, mode=0o600):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, mode)
    with os.fdopen(fd, "w") as output:
        output.write(data)
        output.flush()
        os.fsync(output.fileno())


def create_outage(root):
    """Create a new private state directory, shims and a loopback 503 server."""
    root = Path(root)
    if not root.is_absolute():
        raise ValueError("state directory must be absolute")
    root.mkdir(mode=0o700, parents=True, exist_ok=False)
    os.chmod(root, 0o700)
    events = root / "events.jsonl"
    lock = threading.Lock()
    bin_dir = root / "bin"
    bin_dir.mkdir(mode=0o700)
    for program in ("claude", "codex"):
        write_private(bin_dir / program, SHIM.format(
            python=sys.executable, program=program, limit=1 << 20,
            events=str(events), code=EXIT_UNAVAILABLE), mode=0o700)

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def reply(self, status, body):
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            if self.path == "/health":
                self.reply(200, b'{"outage":true}')
            else:
                self.reply(404, b'{"error":"outage route unavailable"}')

        def do_POST(self):
            if self.path != "/v1/chat/completions":
                self.reply(404, b'{"error":"outage route unavailable"}')
                return
            try:
                size = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                size = 0
            if size < 1 or size > REQUEST_LIMIT or self.headers.get("Transfer-Encoding"):
                self.reply(413, b'{"error":"bounded content length required"}')
                return
            self.connection.settimeout(10)
            body = self.rfile.read(size)
            append_event(events, lock, route="chat_completions", status=503,
                         request_bytes=len(body),
                         request_sha256=hashlib.sha256(body).hexdigest())
            self.reply(503, b'{"error":"mantik model outage"}')

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    endpoint = f"http://127.0.0.1:{server.server_port}"
    config = {"endpoint": endpoint, "model": CONVERSE_MODEL,
              "max_tokens": 1024, "reasoning_effort": "low"}
    write_private(root / "converse-model.json", json.dumps(config) + "\n")
    paths = {"pid": os.getpid(), "endpoint": endpoint, "bin_dir": str(bin_dir),
             "converse_model_config": str(root / "converse-model.json"),
             "events": str(events)}
    return server, paths, lambda **fields: append_event(events, lock, **fields)


def main():
    parser = argparse.ArgumentParser(description=__doc__,
                                     formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--state-dir", type=Path, required=True,
                        help="new absolute private directory")
    args = parser.parse_args()
    server, paths, event = create_outage(args.state_dir)
    event(phase="started", endpoint=paths["endpoint"], pid=paths["pid"])
    # shutdown() blocks until serve_forever returns, so call it from a thread.
    stop = lambda *_: threading.Thread(target=server.shutdown, daemon=True).start()
    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    print(json.dumps(paths), flush=True)
    try:
        server.serve_forever()
    finally:
        server.server_close()
        event(phase="stopped")


if __name__ == "__main__":
    main()
