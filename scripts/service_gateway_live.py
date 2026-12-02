"""Opt-in read-only upstream checks through the standalone three-API gateway.

Run from the repo root after installing the pinned official Node MCP packages
and setting the named keyring credentials. Never prints credentials or records.
Default CI must not run this network-dependent script.
"""
import argparse
import json
import os
import pathlib
import secrets
import socket
import subprocess
import tempfile
import time
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[1]
SUFFIX = '.exe' if os.name == 'nt' else ''
CASES = [
    ('github.get_me', {}),
    ('github.search_repositories', {'query': 'repo:wolvever/skill-cli', 'perPage': 1}),
    ('feishu_app.tenant_v2_tenant_query', {}),
    ('dingtalk.getDepartmentDetail', {'dept_id': 1}),
    ('deepwiki.read_wiki_structure', {'repoName': 'facebook/react'}),
    ('mslearn.microsoft_docs_search', {'query': 'Azure Functions timeout limits'}),
    ('cloudflare.search_cloudflare_documentation', {'query': 'Workers KV get text value'}),
    ('apisguru.getMetrics', {}),
]


def port():
    with socket.socket() as s:
        s.bind(('127.0.0.1', 0))
        return s.getsockname()[1]


def gateway_ports():
    backend = port()
    for _ in range(16):
        front = port()
        if front != backend:
            return backend, front
    raise RuntimeError('could not allocate distinct gateway ports')


def check(tool, value):
    """Basic contract checks, deliberately not semantic answer grading."""
    if tool.startswith('apisguru.'):
        return isinstance(value, dict) and value.get('status') == 200 and isinstance(value.get('body'), dict) and 'numAPIs' in value['body']
    if not isinstance(value, dict) or value.get('isError', False) is not False:
        return False
    content = value.get('content')
    if not isinstance(content, list) or any(not isinstance(c, dict) for c in content):
        return False
    texts = [c.get('text') for c in content if c.get('type') == 'text']
    if any(not isinstance(text, str) for text in texts):
        return False
    parsed = []
    for text in texts:
        try: parsed.append(json.loads(text))
        except ValueError: pass
    for obj in parsed:
        if isinstance(obj, dict):
            for field in ('errcode', 'code'):
                if field in obj and obj[field] not in (0, '0', None):
                    return False
    if tool.startswith('feishu_app.'):
        return any(isinstance(o, dict) and bool(o.get('tenant')) for o in parsed)
    if tool == 'dingtalk.getDepartmentDetail':
        return any(isinstance(o, dict) and o.get('errcode') == 0 and isinstance(o.get('result'), dict) for o in parsed)
    if tool == 'github.get_me':
        return any(isinstance(o, dict) and bool(o.get('login')) for o in parsed)
    if tool == 'github.search_repositories':
        return any(isinstance(o, dict) and isinstance(o.get('items'), list) and any(isinstance(item, dict) and item.get('full_name') == 'wolvever/skill-cli' for item in o['items']) for o in parsed)
    expected = {'mslearn.': 'learn.microsoft.com', 'cloudflare.': 'developers.cloudflare.com'}
    for prefix, domain in expected.items():
        if tool.startswith(prefix): return any(domain in text for text in texts)
    return bool(texts and any(t.strip() for t in texts))


# The report is a fixed diagnostic summary, never a passthrough of upstream text.
REPORT_CODES = frozenset({
    'TOOL_ERROR', 'AUTH_FAILED', 'PERMISSION_DENIED', 'TIMEOUT', 'CANCELLED',
    'CATALOG_INVALID_RESPONSE', 'CATALOG_UNAVAILABLE', 'REVISION_CHANGED',
    'CONFIG_ERROR', 'INVALID_ARGUMENT', 'SCHEMA_ERROR', 'CONTRACT_CHANGED',
    'CREDENTIAL_MISSING', 'CREDENTIAL_UNAVAILABLE', 'CONNECTION_LOST',
    'PROVIDER_UNAVAILABLE', 'UPSTREAM_ERROR', 'RESPONSE_TOO_LARGE',
})

def observation(tool, wire, elapsed_ms):
    wire = wire if isinstance(wire, dict) else {}
    transport_ok = wire.get('ok') is True
    code = wire.get('code')
    code = code if isinstance(code, str) and code in REPORT_CODES else (None if code is None else 'UNCLASSIFIED_ERROR')
    return dict(tool=tool, transport_ok=transport_ok,
                contract_check=bool(transport_ok and check(tool, wire.get('data'))),
                cli_code=code, elapsed_ms=round(elapsed_ms, 2))


def main():
    p = argparse.ArgumentParser()
    p.add_argument('--runtime-config', type=pathlib.Path, default=ROOT / 'examples/service-gateway/runtime.json')
    p.add_argument('--cli', type=pathlib.Path, default=ROOT / ('bin/skill-cli' + SUFFIX))
    p.add_argument('--gateway-bin', type=pathlib.Path, default=ROOT / ('bin/service-gateway' + SUFFIX))
    p.add_argument('--only', help='Comma-separated exact tool IDs from the fixed read-only cases')
    p.add_argument('--output', type=pathlib.Path)
    a = p.parse_args()
    cases = [c for c in CASES if not a.only or c[0] in a.only.split(',')]
    if not cases: p.error('no matching read-only cases')
    env = os.environ.copy()
    env['SKILL_CLI_GATEWAY_TOKEN'] = secrets.token_urlsafe(32)
    env['PLUGIN_GATEWAY_TOKEN'] = secrets.token_urlsafe(32)
    backend, front = gateway_ports()
    rows = []
    children = []
    with tempfile.TemporaryDirectory(prefix='skill-cli-live-') as directory:
        temp = pathlib.Path(directory)
        cfg = json.loads((ROOT / 'examples/service-gateway/gateway.json').read_text(encoding='utf-8'))
        cfg['backend_url'] = f'http://127.0.0.1:{backend}'
        (temp / 'gateway.json').write_text(json.dumps(cfg), encoding='utf-8')
        # Child stderr may include vendor diagnostics; keep it private and do not
        # copy it into the report or expose unfiltered failure bodies.
        with tempfile.TemporaryFile() as log:
            try:
                for command in [
                    [str(a.cli.resolve()), '--config', str(a.runtime_config.resolve()), '--timeout', '90s', '--provider-timeout', '30s', 'serve', '--listen', f'127.0.0.1:{backend}'],
                    [str(a.gateway_bin.resolve()), '--config', str(temp / 'gateway.json'), '--listen', f'127.0.0.1:{front}'],
                ]:
                    children.append(subprocess.Popen(command, env=env, cwd=ROOT, stdout=log, stderr=log))
                base = f'http://127.0.0.1:{front}/api/v1/skills'
                opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
                for _ in range(100):
                    if any(c.poll() is not None for c in children): raise RuntimeError('gateway process exited; inspect local configuration')
                    try:
                        req = urllib.request.Request(base + '?q=github', headers={'Authorization': 'Bearer ' + env['PLUGIN_GATEWAY_TOKEN']})
                        with opener.open(req, timeout=1) as response:
                            if response.status == 200: break
                    except OSError: time.sleep(.1)
                else: raise RuntimeError('gateway did not become ready')
                for tool, arguments in cases:
                    start = time.perf_counter()
                    completed = subprocess.run([str(a.cli.resolve()), '--catalog', base, '--catalog-token-env', 'PLUGIN_GATEWAY_TOKEN', '--timeout', '90s', 'call', tool, '--args', '-'], input=json.dumps(arguments), env=env, cwd=ROOT, capture_output=True, text=True, encoding='utf-8', timeout=100)
                    wire = json.loads(completed.stdout)
                    # The CLI removes the gateway revision wrapper, returning
                    # the provider result in data.
                    row = observation(tool, wire, (time.perf_counter() - start) * 1000)
                    rows.append(row)
                    print(json.dumps(row), flush=True)
            finally:
                for child in reversed(children):
                    if child.poll() is None: child.terminate()
                for child in children:
                    try: child.wait(timeout=10)
                    except subprocess.TimeoutExpired: child.kill(); child.wait()
    report = dict(measurement='live_read_only_gateway_contract_checks_not_answer_accuracy', cases=rows, passed=sum(r['contract_check'] for r in rows), total=len(rows))
    if a.output:
        a.output.parent.mkdir(parents=True, exist_ok=True)
        a.output.write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
    print(json.dumps({'passed': report['passed'], 'total': len(rows)}))
    return 0 if report['passed'] == len(rows) else 1


if __name__ == '__main__':
    raise SystemExit(main())
