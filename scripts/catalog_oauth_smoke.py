"""Compiled CLI OAuth catalog fixture. Uses a unique temporary profile/home and, by default,
the OS keyring; --secret-store file keeps the session in owner-only files instead.
No real provider credentials, external network, browser, or production identity server.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs

from keychain_fixture import add_keychain_argument, keychain_from_argv


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("binary")
    parser.add_argument("--secret-store", choices=["keyring", "file"], default="keyring", help="where the OAuth session is kept")
    add_keychain_argument(parser)
    args = parser.parse_args()
    binary = str(Path(args.binary).resolve())
    state = {"refreshes": 0, "posts": 0, "revokes": 0, "reject": False}
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass
        def reply(self, body, status=200, headers=None):
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            for k, v in (headers or {}).items():
                self.send_header(k, v)
            self.end_headers()
            self.wfile.write(json.dumps(body).encode())
        def do_GET(self):
            path = self.path.split("?", 1)[0]
            if path == "/api/v1/skills":
                if not self.headers.get("Authorization"):
                    return self.reply({}, 401, {"WWW-Authenticate": 'Bearer resource_metadata="'+base+'/resource"'})
                return self.reply({"schema_version": 1, "visibility_id": "fixture", "items": [{"id": "demo", "name": "Demo", "description": "math", "revision": "1"}], "next_cursor": None})
            if path == "/resource":
                return self.reply({"resource": resource, "authorization_servers": [base]})
            if path == "/.well-known/oauth-authorization-server":
                return self.reply({"issuer": base, "authorization_endpoint": base+"/authorize", "token_endpoint": base+"/token", "device_authorization_endpoint": base+"/device", "revocation_endpoint": base+"/revoke", "response_types_supported": ["code"], "code_challenge_methods_supported": ["S256"], "token_endpoint_auth_methods_supported": ["none"], "revocation_endpoint_auth_methods_supported": ["none"]})
            if path == "/api/v1/skills/demo":
                headers = {"ETag": '"revision-1"', "X-Skill-Visibility-ID": "fixture"}
                if self.headers.get("If-None-Match"):
                    return self.reply({}, 304, headers)
                return self.reply({"schema_version": 1, "visibility_id": "fixture", "id": "demo", "name": "Demo", "description": "math", "revision": "1", "operations": [{"id": "add", "inputSchema": {"type": "object"}}]}, headers=headers)
            self.reply({}, 404)
        def do_POST(self):
            raw = self.rfile.read(int(self.headers.get("Content-Length", "0")))
            form = parse_qs(raw.decode()) if self.headers.get("Content-Type", "").startswith("application/x-www-form-urlencoded") else {}
            if self.path == "/device":
                return self.reply({"device_code": "synthetic-hidden-device", "user_code": "TEST-CODE", "verification_uri": base+"/verify", "expires_in": 60, "interval": 1})
            if self.path == "/token":
                assert form.get("resource") == [resource]
                refresh = form.get("grant_type") == ["refresh_token"]
                state["refreshes"] += int(refresh)
                return self.reply({"access_token": "synthetic-catalog-B" if refresh else "synthetic-catalog-A", "refresh_token": "synthetic-catalog-refresh", "token_type": "Bearer", "expires_in": 3600 if refresh else 1})
            if self.path == "/revoke":
                state["revokes"] += 1
                return self.reply({})
            if self.path == "/api/v1/skills/demo/invoke":
                state["posts"] += 1
                if state["reject"]:
                    return self.reply({}, 401)
                assert self.headers.get("Authorization") == "Bearer synthetic-catalog-B"
                return self.reply({"ok": True, "data": {"revision": "1", "result": {"sum": 5}}})
            self.reply({}, 404)
    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    base = "http://127.0.0.1:"+str(server.server_port)
    resource = base+"/api/v1/skills"
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    calls = 0
    with tempfile.TemporaryDirectory(prefix="skill-cli-catalog-oauth-") as home:
        env = os.environ.copy()
        env.update(SKILL_CLI_HOME=home, SKILL_CLI_CACHE_DIR=home)
        if args.secret_store == "file":
            env["SKILL_CLI_SECRET_STORE"] = "file"
        secrets = Path(home)/"secrets"
        def run(*argv, ok=True):
            nonlocal calls
            calls += 1
            result = subprocess.run([binary, *argv], env=env, capture_output=True, timeout=15)
            response = json.loads(result.stdout)
            assert bool(response.get("ok")) == ok and (result.returncode == 0) == ok, (argv, result.stdout, result.stderr)
            combined = result.stdout + result.stderr
            for secret in (b"synthetic-catalog-A", b"synthetic-catalog-B", b"synthetic-catalog-refresh", b"synthetic-hidden-device"):
                assert secret not in combined, "secret leaked in process output"
            return response
        cfg = Path(home)/"oauth.json"
        cfg.write_text(json.dumps({"client_id": "synthetic-native-"+uuid.uuid4().hex, "redirect_url": "http://127.0.0.1:9876/callback", "issuer": base}), encoding="utf-8")
        try:
            run("catalog", "use", resource, "--oauth-config", str(cfg))
            run("catalog", "auth", "discover")
            run("catalog", "auth", "status")
            run("catalog", "auth", "login", "--device", "--login-timeout", "10s")
            if args.secret_store == "file":
                stored = [path for path in secrets.iterdir()]
                assert stored, "login did not save the session in the file store"
                if os.name != "nt":  # Windows protects the files with an ACL instead of a mode.
                    assert all(path.stat().st_mode & 0o777 == 0o600 for path in stored), "session files are not owner-only"
            run("--catalog", resource, "search", "math", "--limit", "1")
            run("--catalog", resource, "describe", "demo.add")
            run("--catalog", resource, "call", "demo.add")
            assert state["refreshes"] == 1 and state["posts"] == 1
            state["reject"] = True
            run("--catalog", resource, "call", "demo.add", ok=False)
            assert state["refreshes"] == 1 and state["posts"] == 2, "401 replayed/refreshed mutation"
            run("catalog", "auth", "logout", "--revoke")
            assert state["revokes"] == 2
            assert run("catalog", "auth", "status")["data"]["state"] == "logged_out"
            if args.secret_store == "file":
                assert not list(secrets.iterdir()), "logout left session files behind"
            else:
                for path in Path(home).rglob("*"):
                    if path.is_file():
                        body = path.read_bytes()
                        for secret in (b"synthetic-catalog-A", b"synthetic-catalog-B", b"synthetic-catalog-refresh", b"synthetic-hidden-device"):
                            assert secret not in body, "secret persisted outside OS keyring"
        finally:
            subprocess.run([binary, "catalog", "auth", "logout"], env=env, capture_output=True, timeout=15)
            server.shutdown()
            server.server_close()
            thread.join(timeout=5)
    print(f"PASS: {calls} compiled catalog OAuth calls; device consent, {args.secret_store} secret store, refresh, three APIs, 401 no replay, revoke, "
          + ("session removed on logout" if args.secret_store == "file" else "no plaintext"))

if __name__ == "__main__":
    with keychain_from_argv(sys.argv[1:]):
        main()
