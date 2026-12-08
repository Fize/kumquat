#!/usr/bin/env python3
"""Run the CLI in real pseudo-terminals and pipes on Linux/macOS."""

import argparse
import errno
import http.server
import json
import os
from pathlib import Path
import pty
import select
import subprocess
import tempfile
import threading
import time


DATA = {"items": [{"id": "application_full_identifier_123456789", "name": "测试应用",
                   "syncState": "synced", "observed": {"application": {
                       "schedulingPhase": "Scheduled", "healthPhase": "Progressing",
                       "globalReplicas": 2, "globalReadyReplicas": 1}}}]}


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/api/v1/applications":
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps({"code": 0, "data": DATA}).encode())

    def log_message(self, *_args):
        pass


def terminal_run(command, env):
    master, slave = pty.openpty()
    try:
        with tempfile.TemporaryFile() as errors:
            process = subprocess.Popen(command, stdout=slave, stderr=errors, env=env)
            os.close(slave)
            slave = None
            chunks = []
            deadline = time.monotonic() + 15
            try:
                while True:
                    remaining = deadline - time.monotonic()
                    if remaining <= 0:
                        raise TimeoutError("CLI did not close terminal output")
                    readable, _, _ = select.select([master], [], [], remaining)
                    if not readable:
                        raise TimeoutError("CLI terminal output timed out")
                    try:
                        data = os.read(master, 65536)
                    except OSError as error:
                        if error.errno == errno.EIO:
                            break
                        raise
                    if not data:
                        break
                    chunks.append(data)
                process.wait(timeout=5)
                errors.seek(0)
                assert process.returncode == 0, errors.read().decode()
                return b"".join(chunks)
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait()
    finally:
        os.close(master)
        if slave is not None:
            os.close(slave)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, help="Test an already built kumctl")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="kumctl-terminal-") as directory:
        root = Path(directory)
        env = dict(os.environ, KUMQUAT_CONFIG=str(root / "config.json"), TERM="xterm-256color")
        for key in ("NO_COLOR", "KUMQUAT_TOKEN", "KUMQUAT_API_URL"):
            env.pop(key, None)
        binary = args.binary.resolve() if args.binary else root / "kumctl"
        if not args.binary:
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/kumctl"],
                           cwd=Path(__file__).resolve().parents[1],
                           env=dict(env, GOWORK="off"), check=True)
        server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            command = [str(binary), "--server", f"http://127.0.0.1:{server.server_port}",
                       "get", "applications"]
            cases = [("capable terminal", {}, [], True),
                     ("NO_COLOR", {"NO_COLOR": "1"}, [], False),
                     ("dumb terminal", {"TERM": "dumb"}, [], False),
                     ("unset TERM", {"TERM": None}, [], False),
                     ("explicit JSON", {}, ["-o", "json"], False)]
            for name, changes, flags, colored in cases:
                case_env = dict(env)
                for key, value in changes.items():
                    if value is None:
                        case_env.pop(key, None)
                    else:
                        case_env[key] = value
                data = terminal_run(command + flags, case_env)
                if colored:
                    assert b"\x1b[32msynced\x1b[0m" in data, (name, data)
                    assert b"\x1b[33mProgressing\x1b[0m" in data, (name, data)
                else:
                    assert b"\x1b" not in data, (name, data)
                assert DATA["items"][0]["id"].encode() in data
                if flags:
                    assert json.loads(data) == DATA
                else:
                    assert "Kumquat · Applications".encode() in data
                    assert "╭".encode() in data and "测试应用".encode() in data
                print(f"PASS {name}", flush=True)
            for flags in ([], ["-o", "table"], ["-o", "json"]):
                data = subprocess.check_output(command + flags, env=env, timeout=15)
                assert b"\x1b" not in data
                if flags == ["-o", "table"]:
                    assert "╭".encode() in data
                else:
                    assert json.loads(data) == DATA
                print(f"PASS piped output {flags}", flush=True)
            with (root / "redirected.json").open("wb") as output:
                subprocess.run(command, env=env, stdout=output, check=True, timeout=15)
            assert json.loads((root / "redirected.json").read_bytes()) == DATA
            print("PASS file output", flush=True)
        finally:
            server.shutdown()
            server.server_close()
            worker.join()

        # Use a non-writable directory. Root runners execute this subprocess
        # without root privileges so the same failure is exercised in CI.
        root.chmod(0o755)
        options = {"user": 65534, "group": 65534, "extra_groups": []} if os.geteuid() == 0 else {}
        fixture = {"currentContext": "a", "contexts": {
            "a": {"server": "https://a.test"}, "b": {"server": "https://b.test"}}}
        for action in ("use-context", "delete-context"):
            config_dir = root / action
            config_dir.mkdir()
            config_path = config_dir / "config.json"
            config_path.write_text(json.dumps(fixture))
            config_path.chmod(0o644)
            config_dir.chmod(0o555)
            try:
                result = subprocess.run([str(binary), "config", action, "b"],
                                        env=dict(env, KUMQUAT_CONFIG=str(config_path)),
                                        capture_output=True, timeout=15, **options)
                assert result.returncode != 0, (action, result.stdout)
                assert b"failed to create config file" in result.stderr, result.stderr
                assert not result.stdout, result.stdout
                assert json.loads(config_path.read_text()) == fixture
                assert sorted(path.name for path in config_dir.iterdir()) == ["config.json"]
                print(f"PASS {action} save failure preserves config", flush=True)
            finally:
                config_dir.chmod(0o755)



if __name__ == "__main__":
    main()
