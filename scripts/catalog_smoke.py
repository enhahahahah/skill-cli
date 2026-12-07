"""Compiled gateway CLI smoke, using only a disposable synthetic item in the secret store.

Build bin/skill-cli first. No provider accounts or real credentials are accessed.
"""
import argparse
import json
import os
import pathlib
import secrets
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

from keychain_fixture import add_keychain_argument, keychain_from_argv

ROOT = pathlib.Path(__file__).resolve().parent.parent
CLI = ROOT / 'bin' / ('skill-cli.exe' if os.name == 'nt' else 'skill-cli')
FLAGS = {'creationflags': subprocess.CREATE_NO_WINDOW} if os.name == 'nt' else {}


def main():
    parser = argparse.ArgumentParser(); add_keychain_argument(parser); parser.parse_args()
    token = secrets.token_urlsafe(32)
    alias = 'catalog-smoke-' + secrets.token_hex(10)
    expected = [token]
    state = {'revision': '7', 'revoked': False, 'conflict': False}
    requests = []
    cases = []

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def send(self, status, body=None, **headers):
            self.send_response(status)
            self.send_header('Content-Type', 'application/json')
            for key, value in headers.items():
                self.send_header(key.replace('_', '-'), value)
            self.end_headers()
            if body is not None:
                self.wfile.write(json.dumps(body).encode())

        def do_GET(self):
            path = urlparse(self.path).path
            requests.append(('GET', path, self.headers.get('If-None-Match')))
            if self.headers.get('Authorization') != 'Bearer ' + expected[0]:
                self.send(401, {'ok': False, 'code': 'AUTH_REQUIRED', 'error': 'Authentication required'})
                return
            if state['revoked']:
                self.send(404, {'ok': False, 'code': 'SKILL_NOT_AVAILABLE', 'error': 'Unavailable'})
                return
            if path == '/api/v1/skills':
                self.send(200, {'schema_version': 1, 'visibility_id': 'view-a', 'items': [{'id': 'demo', 'name': 'Demo', 'description': 'Add numbers', 'revision': state['revision']}], 'next_cursor': None})
                return
            if path != '/api/v1/skills/demo':
                self.send(404)
                return
            etag = '"demo-r' + state['revision'] + '"'
            if self.headers.get('If-None-Match') == etag:
                self.send(304, ETag=etag, X_Skill_Visibility_ID='view-a')
                return
            self.send(200, {'schema_version': 1, 'visibility_id': 'view-a', 'id': 'demo', 'revision': state['revision'], 'name': 'Demo', 'description': 'Numbers', 'operations': [{'id': 'add', 'description': 'Add numbers', 'inputSchema': {'type': 'object', 'properties': {'a': {'type': 'number'}, 'b': {'type': 'number'}}, 'required': ['a', 'b'], 'additionalProperties': False}}]}, ETag=etag, X_Skill_Visibility_ID='view-a')

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
            requests.append(('POST', self.path, body))
            if self.path != '/api/v1/skills/demo/invoke':
                self.send(404)
                return
            if state['conflict'] or body['revision'] != state['revision']:
                state['revision'] = '8'
                self.send(409, {'ok': False, 'code': 'REVISION_CHANGED', 'error': 'Revision changed', 'hint': 'Reload and revalidate'})
                return
            if self.headers.get('Authorization') != 'Bearer ' + expected[0]:
                self.send(401, {'ok': False, 'code': 'AUTH_REQUIRED', 'error': 'Authentication required'})
                return
            assert body['operation'] == 'add'
            self.send(200, {'ok': True, 'data': {'revision': state['revision'], 'result': {'sum': body['arguments']['a'] + body['arguments']['b']}}})

    server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    server.daemon_threads = True
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    created = False
    with tempfile.TemporaryDirectory(prefix='skill-cli-catalog-smoke-') as temp:
        env = dict(os.environ, SKILL_CLI_HOME=temp, SKILL_CLI_CACHE_DIR=temp)

        def run(case, args, stdin=None, error=None):
            p = subprocess.run([str(CLI)] + args, input=stdin, capture_output=True, text=True, encoding='utf-8', env=env, cwd=ROOT, timeout=30, **FLAGS)
            assert token not in p.stdout + p.stderr and expected[0] not in p.stdout + p.stderr, 'Secret leaked'
            o = json.loads(p.stdout)
            if error:
                assert p.returncode and not o['ok'] and o.get('code') == error, (case, o)
            else:
                assert p.returncode == 0 and o['ok'], (case, o)
            cases.append(case)
            return o

        base = ['--catalog', f'http://127.0.0.1:{server.server_port}/api/v1/skills', '--catalog-credential', alias]
        count_posts = lambda: sum(r[0] == 'POST' for r in requests)
        try:
            run('store_synthetic_token', ['auth', 'set', alias, '--stdin'], token)
            created = True
            before = len(requests)
            run('save_catalog_without_network', ['catalog', 'use', base[1], '--credential', alias])
            run('catalog_status', ['catalog', 'status'])
            assert len(requests) == before, 'Configuration setup fetched a provider'
            run('search_summaries', base + ['search', 'add', '--limit', '5'])
            assert all(r[1] == '/api/v1/skills' for r in requests), 'Search eagerly loaded config'
            run('saved_catalog_does_not_override_native', ['describe', 'demo.add'], error='PROVIDER_NOT_FOUND')
            run('describe_selected_catalog_first_get', base + ['describe', 'demo.add'])
            run('describe_process_two_304', base + ['describe', 'demo.add'])
            assert requests[-1][2] == '"demo-r7"', 'No persistent ETag revalidation'
            before = count_posts()
            run('invalid_args_no_invoke', base + ['call', 'demo.add', 'a=bad', 'b=3'], error='INVALID_ARGUMENT')
            run('dry_run_no_invoke', base + ['call', 'demo.add', 'a=2', 'b=3', '--dry-run'])
            run('plan_no_invoke', base + ['call','--dry-run', 'demo.add', 'a=2', 'b=3'])
            assert count_posts() == before
            result = run('invoke_add', base + ['call', 'demo.add', 'a=2', 'b=3'])
            assert result['data']['sum'] == 5, result
            state['conflict'] = True
            before = count_posts()
            run('revision_conflict_no_replay', base + ['call', 'demo.add', 'a=2', 'b=3'], error='REVISION_CHANGED')
            assert count_posts() == before + 1, 'Mutation replayed'
            state['conflict'] = False
            state['revoked'] = True
            run('revocation_no_cached_fallback', base + ['describe', 'demo.add'], error='SKILL_NOT_AVAILABLE')
            state['revoked'] = False
            old_identity_plan = run('plan_before_identity_change', base + ['call','--dry-run', 'demo.add', 'a=2', 'b=3'])
            rotated = secrets.token_urlsafe(32)
            run('rotate_synthetic_identity', ['auth', 'set', alias, '--stdin', '--replace'], rotated)
            expected[0] = rotated
            run('identity_partition_no_old_etag', base + ['describe', 'demo.add'])
            assert requests[-1][2] is None, 'Another identity reused an ETag'
            before = count_posts()
            run('cross_identity_contract_rejected', base + ['call', 'demo.add', 'a=2', 'b=3', '--expect-contract', old_identity_plan['data']['contractHash']], error='CONTRACT_CHANGED')
            assert count_posts() == before, 'A contract from another identity invoked the tool'
        finally:
            if created:
                run('delete_synthetic_token', ['auth', 'delete', alias])
            server.shutdown()
            server.server_close()
            thread.join(timeout=2)
    print(json.dumps({'ok': True, 'cases': cases, 'business_mutations': 0, 'disposable_keyring_item_removed': True, 'provider_requests': len(requests)}))


if __name__ == '__main__':
    with keychain_from_argv(sys.argv[1:]):
        main()
