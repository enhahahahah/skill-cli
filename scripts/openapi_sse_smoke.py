"""Verify live SSE output and deadline behavior using the compiled binaries."""

import json
import os
from pathlib import Path
from queue import Queue
import socket
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import urllib.request


ROOT = Path(__file__).resolve().parents[1]
EXAMPLES = ROOT / "examples" / "openapi-sse"
SUFFIX = ".exe" if os.name == "nt" else ""
CLI = ROOT / "bin" / ("skill-cli" + SUFFIX)
DEMO = ROOT / "bin" / ("demo-server" + SUFFIX)
FLAGS = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}

FIRST = b'id: 1\nevent: progress\ndata: {"percent":20}\n\n'
LAST = b'id: 2\nevent: completed\ndata: {"resultId":"r1"}\n\n'


class StreamServer(ThreadingHTTPServer):
    def __init__(self):
        super().__init__(("127.0.0.1", 0), StreamHandler)
        self.release = threading.Event()
        self.requests = Queue()
        self.stop = threading.Event()


class StreamHandler(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def send_body(self, content_type="text/event-stream; charset=utf-8", status=200):
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.end_headers()

    def flush(self, data):
        self.wfile.write(data)
        self.wfile.flush()

    def do_GET(self):
        self.handle_probe()

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        self.handle_probe()

    def handle_probe(self):
        self.server.requests.put((self.command, self.path, self.headers.get("Accept")))
        try:
            if self.path == "/wrong-type":
                self.send_body("application/json")
                self.flush(b'{"message":"different media"}')
                return
            if self.path == "/http-error":
                self.send_body("application/json", 403)
                self.flush(b'{"message":"test forbidden"}')
                return
            if self.path == "/disconnect":
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Content-Length", "1024")
                self.end_headers()
                self.flush(FIRST)
                return
            if self.path == "/text":
                self.send_body("text/plain")
            else:
                self.send_body()
            if self.path == "/raw-gated":
                self.flush(b"data: immediately")
                if self.server.release.wait(10):
                    self.flush(b"\n\n")
            elif self.path == "/events-gated":
                self.flush(b"\xef\xbb\xbfid: 1\revent: progress\rdata: line 1\rdata: line 2\r\r")
                if self.server.release.wait(10):
                    self.flush(b": heartbeat\r\ndata: continued\r\n\r\ndata: incomplete")
            elif self.path in {"/heartbeat", "/partial-frame"}:
                self.flush(FIRST)
                wire = b": heartbeat\n\n" if self.path == "/heartbeat" else b"data: partial\n"
                while not self.server.stop.wait(0.05):
                    self.flush(wire)
            elif self.path in {"/continuous", "/long", "/text"}:
                tick = b"next chunk\n" if self.path == "/text" else FIRST
                duration = 31.5 if self.path == "/long" else 3
                until = time.monotonic() + duration
                self.flush(tick)
                while time.monotonic() < until and not self.server.stop.wait(0.15):
                    self.flush(tick)
                self.flush(b"done\n" if self.path == "/text" else LAST)
            elif self.path == "/oversize":
                self.flush(b"data: " + b"x" * 4096 + b"\n\n")
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            # Timeouts intentionally close the client's connection.
            pass


def wait_for_demo(url, process):
    for _ in range(150):
        if process.poll() is not None:
            break
        try:
            with urllib.request.urlopen(url + "/pets/42", timeout=1):
                return
        except OSError:
            time.sleep(0.05)
    raise RuntimeError("SSE example server did not start")


def run_demo_checks(temp, run, env):
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{listener.getsockname()[1]}"
    url = "http://" + address
    config = json.loads((EXAMPLES / "providers.json").read_text(encoding="utf-8"))
    config["providers"]["jobs"].update(url=url, spec=str(EXAMPLES / "jobs.yaml"))
    path = temp / "providers.json"
    path.write_text(json.dumps(config), encoding="utf-8")
    with (temp / "demo.log").open("wb") as log, subprocess.Popen(
        [str(DEMO), "--listen", address], env=env, stdout=log, stderr=log, **FLAGS,
    ) as process:
        try:
            wait_for_demo(url, process)
            conf = ["--conf", str(path)]
            description = run("describe_sse", *conf, "describe", "jobs.watchProgress")
            streams = json.loads(description)["data"]["responseStreams"]
            assert any(
                str(media["status"]) == "200"
                and media["contentType"] == "text/event-stream"
                and media.get("itemSchema") for media in streams
            ), streams
            listing = run("compact_list", *conf, "list", "jobs")
            assert b"jobs.watchProgress" in listing and b"responseStreams" not in listing, listing
            expected = [
                {"id": "41", "event": "progress", "data": '{"percent":20}'},
                {"id": "42", "event": "progress", "data": '{"percent":60}'},
                {"id": "43", "event": "completed", "data": '{"resultId":"r123"}'},
            ]
            streamed = run(
                "named_get", *conf, "call", "jobs.watchProgress", "jobId=42",
                "-N", "--stream-format", "ndjson",
            )
            assert [json.loads(line) for line in streamed.splitlines()] == expected, streamed
            streamed = run(
                "named_post", *conf, "call", "jobs.startJob", "--args",
                "@" + str(EXAMPLES / "start-job.json"), "--no-buffer", "--stream-format", "ndjson",
            )
            assert [json.loads(line) for line in streamed.splitlines()] == expected, streamed
            streamed = run(
                "raw_demo", "call", url + "/jobs/42/events",
                "-N", "-H", "Accept: text/event-stream",
            )
            assert b'id: 41\nevent: progress\ndata: {"percent":20}\n\n' in streamed
            assert streamed.endswith(b'id: 43\nevent: completed\ndata: {"resultId":"r123"}\n\n')
            normal = run("buffered_http", "call", url + "/pets/42")
            assert json.loads(normal)["data"]["body"]["id"] == "42"
        finally:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()


def run_stream_checks(server, run, command, env, cases):
    base = "http://%s:%d" % server.server_address
    event_format = ["--stream-format", "ndjson"]
    with subprocess.Popen(
        command("call", base + "/long", "-N", "--idle-timeout", "2s", *event_format),
        env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, **FLAGS,
    ) as long_call:
        try:
            for endpoint, as_events in (("/raw-gated", False), ("/events-gated", True)):
                server.release.clear()
                formatting = event_format if as_events else []
                with subprocess.Popen(
                    command("call", base + endpoint, "-N", *formatting),
                    env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, **FLAGS,
                ) as process:
                    prefix = Queue()

                    def read_first_output():
                        if as_events:
                            prefix.put(process.stdout.readline())
                        else:
                            prefix.put(process.stdout.read(len(b"data: immediately")))

                    reader = threading.Thread(target=read_first_output, daemon=True)
                    reader.start()
                    try:
                        first = prefix.get(timeout=6)
                        assert first and process.poll() is None, (endpoint, first, process.poll())
                        if as_events:
                            assert json.loads(first) == {"id": "1", "event": "progress", "data": "line 1\nline 2"}, first
                        else:
                            assert first == b"data: immediately", first
                    finally:
                        server.release.set()
                        reader.join(timeout=5)
                        if reader.is_alive():
                            process.terminate()
                            raise AssertionError("could not read or terminate the gated response")
                    output, err = process.communicate(timeout=8)
                    assert process.returncode == 0 and not err, (endpoint, output, err)
                    if as_events:
                        assert [json.loads(line) for line in output.splitlines()] == [
                            {"id": "1", "event": "message", "data": "continued"},
                        ], output
                    else:
                        assert output == b"\n\n", output
                    cases.append(endpoint[1:])

            for endpoint in ("/heartbeat", "/partial-frame"):
                streamed = run(
                    endpoint[1:], "call", base + endpoint, "-N", "--idle-timeout", "700ms",
                    *event_format, fault="STREAM_IDLE_TIMEOUT",
                )
                assert [json.loads(line) for line in streamed.splitlines()] == [
                    {"id": "1", "event": "progress", "data": '{"percent":20}'},
                ], streamed
            streamed = run(
                "event_resets_idle", "call", base + "/continuous", "-N",
                "--idle-timeout", "800ms", *event_format,
            )
            assert len(streamed.splitlines()) > 8 and json.loads(streamed.splitlines()[-1])["event"] == "completed"
            streamed = run(
                "explicit_total_timeout", "--timeout", "1s", "call", base + "/continuous",
                "-N", "--idle-timeout", "2s", *event_format, fault="TIMEOUT",
            )
            assert len(streamed.splitlines()) > 0 and b"completed" not in streamed, streamed
            raw = run("non_sse_raw", "call", base + "/text", "-N", "--idle-timeout", "800ms")
            assert raw.startswith(b"next chunk\n") and raw.endswith(b"done\n"), raw
            assert not run(
                "wrong_media", "call", base + "/wrong-type", "-N", *event_format,
                fault="STREAM_CONTENT_TYPE_MISMATCH",
            )
            assert not run(
                "non_success_status", "call", base + "/http-error", "-N",
                fault="PERMISSION_DENIED",
            )
            assert not run(
                "oversize_event", "--max-bytes", "1024", "call", base + "/oversize",
                "-N", *event_format, fault="STREAM_EVENT_TOO_LARGE",
            )
            interrupted = run(
                "post_disconnect", "call", base + "/disconnect", "-X", "POST",
                "-N", *event_format, abnormal=True,
            )
            assert len(interrupted.splitlines()) == 1, interrupted
            seen = []
            while not server.requests.empty():
                seen.append(server.requests.get_nowait())
            assert len([r for r in seen if r[:2] == ("POST", "/disconnect")]) == 1, seen
            streamed, err = long_call.communicate(timeout=38)
            assert long_call.returncode == 0 and not err, (long_call.returncode, err)
            assert json.loads(streamed.splitlines()[-1])["event"] == "completed"
            cases.append("stream_outlives_default_30s")
        finally:
            server.stop.set()
            server.release.set()
            if long_call.poll() is None:
                long_call.terminate()


def main():
    cases = []
    with tempfile.TemporaryDirectory(prefix="skill-cli-sse-") as name:
        temp = Path(name)
        env = dict(os.environ, SKILL_CLI_HOME=str(temp / "profile"))

        def command(*args):
            return [str(CLI), *args]

        def run(case, *args, fault=None, abnormal=False):
            result = subprocess.run(
                command(*args), env=env, capture_output=True, timeout=15, **FLAGS,
            )
            outcome = result.returncode, result.stdout, result.stderr
            if fault or abnormal:
                assert result.returncode != 0, (case, outcome)
                assert result.stderr and (fault is None or fault.encode() in result.stderr), (case, outcome)
            else:
                assert result.returncode == 0 and not result.stderr, (case, outcome)
            cases.append(case)
            return result.stdout

        run_demo_checks(temp, run, env)
        with StreamServer() as server:
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                run_stream_checks(server, run, command, env, cases)
            finally:
                server.shutdown()
                thread.join(timeout=5)
    print(json.dumps({"ok": True, "cases": cases}))


if __name__ == "__main__":
    main()
