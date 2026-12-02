"""Run the actual demo server and task gateway; no external accounts required.

Build bin/skill-cli and bin/demo-server first (.exe on Windows).
All listeners, configuration, gateway credentials and task IDs are disposable.
"""
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time
import urllib.request

ROOT = Path(__file__).resolve().parent.parent
SUFFIX = '.exe' if os.name == 'nt' else ''
CLI = ROOT / 'bin' / ('skill-cli' + SUFFIX)
DEMO = ROOT / 'bin' / ('demo-server' + SUFFIX)
FLAGS = {'creationflags': subprocess.CREATE_NO_WINDOW} if os.name == 'nt' else {}


def port():
    with socket.socket() as listener:
        listener.bind(('127.0.0.1', 0))
        return listener.getsockname()[1]


def ready(url, data=None, headers=None):
    for _ in range(150):
        try:
            with urllib.request.urlopen(urllib.request.Request(url, data=data, headers=headers or {}), timeout=.3):
                return
        except OSError:
            time.sleep(.05)
    raise RuntimeError('Local demo did not become ready')


def main():
    processes = []
    cases = []
    token = secrets.token_urlsafe(32)
    upstream = 'http://127.0.0.1:' + str(port())
    gateway = 'http://127.0.0.1:' + str(port())
    while gateway == upstream:
        gateway = 'http://127.0.0.1:' + str(port())
    with tempfile.TemporaryDirectory(prefix='skill-cli-async-') as home:
        env = dict(os.environ, SKILL_CLI_HOME=home, SKILL_CLI_GATEWAY_TOKEN=token)
        config = Path(home) / 'providers.json'
        config.write_text(json.dumps({'providers': {'demo': {'type': 'mcp', 'transport': 'http', 'url': upstream + '/mcp'}}}), encoding='utf-8')

        def run(case, *args, want=0):
            result = subprocess.run([str(CLI), '--gateway', gateway, *args], env=env, capture_output=True, text=True, encoding='utf-8', timeout=30, **FLAGS)
            assert token not in result.stdout + result.stderr, 'Gateway credential reflected'
            output = json.loads(result.stdout)
            assert result.returncode == want and output['ok'] == (want == 0), (case, result.stdout, result.stderr)
            cases.append(case)
            return output

        try:
            processes.append(subprocess.Popen([str(DEMO), '--listen', upstream.removeprefix('http://')], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, **FLAGS))
            ready(upstream + '/pets/42')
            processes.append(subprocess.Popen([str(CLI), '--config', str(config), 'serve', '--tasks', '--task-workers', '1', '--listen', gateway.removeprefix('http://')], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, **FLAGS))
            ready(gateway + '/v1/invoke', b'{"action":"list"}', {'Authorization': 'Bearer ' + token})

            schema = run('describe_slow_add', 'describe', 'demo.slow_add')['data']['inputSchema']
            assert schema['properties']['seconds']['maximum'] == 60
            task = run('start', 'task', 'start', 'demo.slow_add', 'a=2', 'b=3', 'seconds=1')['data']['id']
            result = run('follow_result', 'task', 'wait', task, '--follow', '--timeout', '20s', '--wait-timeout', '1ms', '--select', '/result/structuredContent')['data']
            assert result == {'sum': 5, 'waited_seconds': 1}
            assert run('succeeded_status', 'task', 'status', task)['data']['state'] == 'succeeded'

            running = run('start_long', 'task', 'start', 'demo.slow_add', 'a=1', 'b=2', 'seconds=60')['data']['id']
            for _ in range(50):
                if run('observe_running', 'task', 'status', running)['data']['state'] == 'running':
                    break
                time.sleep(.05)
            else:
                raise AssertionError('Task did not enter running')
            pending = run('bounded_wait', 'task', 'wait', running, '--wait-timeout', '1ms', want=1)
            assert pending['code'] == 'TASK_PENDING'
            observed = run('follow_timeout', 'task', 'wait', running, '--follow', '--timeout', '100ms', '--wait-timeout', '30s', want=1)
            assert observed['code'] == 'TIMEOUT' and observed['data']['task_id'] == running
            assert run('still_running_after_observation', 'task', 'status', running)['data']['state'] == 'running'
            queued = run('start_queued', 'task', 'start', 'demo.slow_add', 'a=10', 'b=20', 'seconds=60')['data']['id']
            cancelled = run('cancel_queued', 'task', 'cancel', queued)['data']
            assert cancelled['state'] == 'cancelled' and not cancelled['invocation_attempted']
            run('cancel_running', 'task', 'cancel', running)
            stopped = run('wait_cancelled_running', 'task', 'wait', running, '--wait-timeout', '20s', want=1)
            assert stopped['data']['task']['state'] == 'unknown'

            failed = run('start_tool_error', 'task', 'start', 'demo.fail')['data']['id']
            failure = run('follow_original_tool_error', 'task', 'wait', failed, '--follow', '--wait-timeout', '1ms', want=1)
            assert failure['code'] == 'TOOL_ERROR' and failure['data']['task']['state'] == 'failed'
            selected = run('follow_selection_recovery', 'task', 'wait', task, '--follow', '--select', '/missing', want=1)
            assert selected['data']['task_id'] == task
        finally:
            for process in reversed(processes):
                process.terminate()
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
    print(json.dumps({'ok': True, 'cases': cases, 'sum': 5, 'queued_cancel_invoked': False, 'running_cancel_state': 'unknown'}))


if __name__ == '__main__':
    main()
