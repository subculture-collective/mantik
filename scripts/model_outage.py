#!/usr/bin/env python3
"""Make Mantik's model routes unavailable without contacting any provider.

The state directory gets two things:

- bin/claude and bin/codex: executables that record each launch and exit 75.
  Put bin/ first on PATH for a Mantik process to make the subscription adapter
  fail. They never start the real CLIs or read their logins.
- converse-model.json: a configuration for `mantik converse`. It names the
  approved conversation model, so with bin/ on PATH a conversation reaches the
  claude shim.

events.jsonl records start, stop and every attempt with hashes and sizes only.
The process runs until SIGTERM or Ctrl-C, so its start and stop events mark the
outage window. Removing bin/ from PATH ends the outage.
"""

import argparse
import json
import os
from pathlib import Path
import signal
import sys
import threading
import time


EXIT_UNAVAILABLE = 75
# The owner-approved conversation model (2026-12-06). Six calls cover the
# runbook's two conversation attempts in each of three rounds.
CONVERSE_MODEL = {"provider": "claude", "model": "claude-opus-5-5",
                  "daily_budget": 6, "timeout_seconds": 30}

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
    """Create a new private state directory, the shims and the conversation config."""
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
    write_private(root / "converse-model.json", json.dumps(CONVERSE_MODEL) + "\n")
    paths = {"pid": os.getpid(), "bin_dir": str(bin_dir),
             "converse_model_config": str(root / "converse-model.json"),
             "events": str(events)}
    return paths, lambda **fields: append_event(events, lock, **fields)


def main():
    parser = argparse.ArgumentParser(description=__doc__,
                                     formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--state-dir", type=Path, required=True,
                        help="new absolute private directory")
    args = parser.parse_args()
    paths, event = create_outage(args.state_dir)
    stopping = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: stopping.set())
    signal.signal(signal.SIGINT, lambda *_: stopping.set())
    event(phase="started", pid=paths["pid"])
    print(json.dumps(paths), flush=True)
    try:
        while not stopping.wait(1):
            pass
    finally:
        event(phase="stopped")


if __name__ == "__main__":
    main()
