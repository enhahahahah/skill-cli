"""macOS integration smoke for the compiled CLI. Build bin/skill-cli and bin/demo-server first.

Covers what the Windows-oriented CI steps cannot: the default directories under a path that
contains a space, Windows-authored CRLF files, Unix private file modes, symlinked and package-managed executables, shell
completion, Gatekeeper's quarantine of browser downloads, Ctrl+C during a stream, the default
launchd file-descriptor limit, SIGINT shutdown, the file secret store, and with --isolated-keychain the Keychain
round-trip of non-ASCII and maximum-size secrets. Every run uses throwaway HOME, SKILL_CLI_HOME, SKILL_CLI_CACHE_DIR and
TMPDIR directories, and never writes to the real user configuration or cache.
"""
import argparse
import hashlib
import json
import os
import pathlib
import secrets
import shutil
import signal
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from keychain_fixture import add_keychain_argument, isolated_keychain

ROOT = pathlib.Path(__file__).resolve().parent.parent
CLI = ROOT / 'bin' / 'skill-cli'
DEMO = ROOT / 'bin' / 'demo-server'
CASES = []


def free_port():
    with socket.socket() as listener:
        listener.bind(('127.0.0.1', 0))
        return listener.getsockname()[1]


def mode(path):
    return oct(stat.S_IMODE(os.lstat(path).st_mode))


def cli(case, env, cwd, *args, stdin=None, want=0):
    """Run the compiled CLI, require one JSON envelope and the expected exit status."""
    result = subprocess.run([str(CLI), *args], input=stdin, capture_output=True, text=True, encoding='utf-8', env=env, cwd=cwd, timeout=60)
    try:
        envelope = json.loads(result.stdout)
    except ValueError:
        raise AssertionError(f'{case}: no JSON envelope: {result.stdout[:200]!r} {result.stderr[:200]!r}')
    assert result.returncode == want and envelope['ok'] == (want == 0), (case, result.returncode, envelope)
    CASES.append(case)
    return envelope


def start(case, command, ready, env):
    """Start a local server; retry with another port if something else took the chosen one."""
    for _ in range(10):
        port = free_port()
        process = subprocess.Popen(command(port), env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        for _ in range(200):
            if process.poll() is not None:
                break
            if ready(port):
                return process, port
            time.sleep(.05)
        process.kill()
        process.wait()
    raise RuntimeError(case + ': local server did not start')


def reachable(url, data=None, headers=None):
    try:
        with urllib.request.urlopen(urllib.request.Request(url, data=data, headers=headers or {}), timeout=.3):
            return True
    except OSError:
        return False


def alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except ProcessLookupError:
        return False


def stop(process):
    if process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()


def default_directories(work, base):
    """With no overrides, state lives under the macOS user directories, whose paths contain a space."""
    home = work / 'user home'
    env = {k: v for k, v in os.environ.items() if not k.startswith('SKILL_CLI_')}
    env.update(HOME=str(home), TMPDIR=str(work / 'tmp'))
    config = home / 'Library' / 'Application Support' / 'skill-cli'
    cli('default_profiles_create', env, work, 'config', 'profiles', 'create', 'work')
    cli('default_profiles_use', env, work, 'config', 'profiles', 'use', 'work')
    settings = config / 'settings.json'
    assert mode(config) == '0o700' and mode(settings) == '0o600', (mode(config), mode(settings))
    CASES.append('default_settings_are_private')
    cli('default_import', env, work, 'import', str(ROOT / 'examples/petstore.yaml'), '--name', 'pets', '--url', base)
    profile = next(p for p in (config / 'profiles').iterdir() if p.name != 'default')
    record = profile / 'providers' / 'pets.json'
    assert mode(profile) == '0o700' and mode(record) == '0o600', (mode(profile), mode(record))
    CASES.append('default_registry_is_private')
    call = cli('default_registry_call', env, work, 'call', 'pets.getPet', '--string', 'id=42')
    assert call['data']['body']['id'] == '42'
    stored = cli('default_result_store', env, work, 'call', 'pets.getPet', '--string', 'id=42', '--store-result')['data']
    results = home / 'Library' / 'Caches' / 'skill-cli' / 'results'
    partition = results / hashlib.sha256(profile.name.encode()).hexdigest()
    files = sorted(p for p in results.rglob('*') if p.is_file())
    names = sorted(p.name for p in files)
    assert mode(results) == '0o700' and mode(partition) == '0o700' and len(names) == 2 and names[0] == '.lock' and names[1].startswith('result_'), (mode(results), names)
    assert all(mode(p) == '0o600' for p in files), [mode(p) for p in files]
    # The stored file is a metadata record followed by the saved envelope.
    assert json.JSONDecoder().raw_decode(files[1].read_text(encoding='utf-8'))[0]['ref'] == stored['ref']
    assert cli('default_result_list', env, work, 'result', 'list')['data']['items'][0]['ref'] == stored['ref']
    CASES.append('default_results_are_private')


def private_outputs(work, base):
    """Explicit outputs are owner-only files, even below paths with spaces and non-ASCII names."""
    folder = work / '工作 目录'
    folder.mkdir()
    env = dict(os.environ, SKILL_CLI_HOME=str(work / 'home'), SKILL_CLI_CACHE_DIR=str(work / 'cache'), TMPDIR=str(work / 'tmp'))
    config = folder / 'providers.json'
    config.write_text(json.dumps({'providers': {'demo': {'type': 'mcp', 'transport': 'http', 'url': base + '/mcp'}, 'rest': {'type': 'http', 'url': base}}}), encoding='utf-8')
    common = ['--config', str(config)]
    exported = folder / '导出 config.json'
    cli('export_config', env, folder, *common, '--out', str(exported))
    assert mode(exported) == '0o600' and cli('export_config_reload', env, folder, '--config', str(exported), 'list')['ok']
    sample = folder / '附件 file.txt'
    sample.write_text('hello skill-cli\n', encoding='utf-8')
    upload = cli('upload_path_with_spaces', env, folder, *common, 'call', 'rest', '/files/raw', '-X', 'POST', '-T', str(sample), '-H', 'Content-Type:text/plain')
    download = folder / '下载 file.bin'
    receipt = cli('download_path_with_spaces', env, folder, *common, 'call', 'rest', '/files/download', '-o', str(download))['data']
    assert receipt['saved'] and receipt['download']['bytes'] > 0
    assert mode(download) == '0o600' and hashlib.sha256(download.read_bytes()).hexdigest() == receipt['download']['sha256']
    before = download.read_bytes()
    cli('download_never_overwrites', env, folder, *common, 'call', 'rest', '/files/download', '-o', str(download), want=1)
    assert download.read_bytes() == before
    selected = folder / 'sum file.json'
    cli('output_file_path_with_spaces', env, folder, *common, 'call', 'demo.add', 'a=2', 'b=3', '--select', '/structuredContent/sum', '--output-file', str(selected))
    assert mode(selected) == '0o600' and json.loads(selected.read_text(encoding='utf-8'))['data'] == 5
    CASES.append('explicit_outputs_are_private')
    return upload


def windows_line_endings(work, base):
    """Configuration, argument and OpenAPI files written on Windows (CRLF) load unchanged."""
    folder = work / 'crlf'
    folder.mkdir()
    env = dict(os.environ, SKILL_CLI_HOME=str(work / 'home'), SKILL_CLI_CACHE_DIR=str(work / 'cache'))
    providers = {'demo': {'type': 'mcp', 'transport': 'http', 'url': base + '/mcp'}, 'pets': {'type': 'openapi', 'spec': 'pets.yaml', 'url': base}, 'rest': {'type': 'http', 'url': base}}
    arguments = {'message': '你好', 'payload': {'items': [1, True, None]}}
    files = {'providers.json': json.dumps({'providers': providers}, indent=2), 'args.json': json.dumps(arguments, indent=2), 'pets.yaml': (ROOT / 'examples/petstore.yaml').read_text(encoding='utf-8')}
    for name, content in files.items():
        (folder / name).write_bytes(content.replace('\n', '\r\n').encode('utf-8'))
    common = ['--config', str(folder / 'providers.json')]
    cli('crlf_config_and_arguments', env, folder, *common, 'call', 'demo.echo', '--args', '@' + str(folder / 'args.json'))
    assert cli('crlf_openapi_spec', env, folder, *common, 'call', 'pets.getPet', '--string', 'id=42', '--select', '/body/id')['data'] == '42'
    cli('crlf_json_body', env, folder, *common, 'call', 'rest', '/echo', '-X', 'POST', '--json', '@' + str(folder / 'args.json'))


def executable_locations(work):
    """The CLI runs through a ~/.local/bin-style symlink; a Homebrew-style path stays manager-owned."""
    links = work / '.local' / 'bin'
    links.mkdir(parents=True)
    os.symlink(CLI, links / 'skill-cli')
    version = subprocess.run([str(links / 'skill-cli'), 'version'], capture_output=True, text=True, timeout=30)
    assert json.loads(version.stdout)['data']['installation_method'] == 'standalone'
    CASES.append('symlinked_executable')
    cellar = work / 'homebrew' / 'Cellar' / 'skill-cli' / '1.0.0' / 'bin'
    cellar.mkdir(parents=True)
    shutil.copy2(CLI, cellar / 'skill-cli')
    env = {k: v for k, v in os.environ.items() if not k.startswith('SKILL_CLI_')}
    version = subprocess.run([str(cellar / 'skill-cli'), 'version'], capture_output=True, text=True, env=env, timeout=30)
    assert json.loads(version.stdout)['data']['installation_method'] == 'homebrew'
    upgrade = subprocess.run([str(cellar / 'skill-cli'), 'upgrade'], capture_output=True, text=True, env=env, timeout=60)
    assert upgrade.returncode == 1 and json.loads(upgrade.stdout)['code'] == 'UPDATE_MANAGED_INSTALL', upgrade.stdout
    CASES.append('package_managed_executable_is_not_replaced')


def shell_completion(work):
    """Completion for the shells a Mac user actually has, not only PowerShell."""
    for shell in ['zsh', 'bash', 'fish', 'powershell']:
        script = subprocess.run([str(CLI), 'completion', shell], capture_output=True, text=True, timeout=30)
        assert script.returncode == 0 and len(script.stdout) > 500, shell
        CASES.append('completion_' + shell)
    zsh = work / 'completion.zsh'
    zsh.write_text(subprocess.run([str(CLI), 'completion', 'zsh'], capture_output=True, text=True, timeout=30).stdout, encoding='utf-8')
    # Keep compinit's dump out of the real home directory.
    loaded = subprocess.run(['zsh', '-f', '-c', f'autoload -Uz compinit; compinit -u -d "{work / "zcompdump"}"; source "{zsh}"; [[ -n "${{_comps[skill-cli]}}" ]]'], capture_output=True, timeout=60)
    assert loaded.returncode == 0, loaded.stderr
    CASES.append('completion_zsh_loads')
    bash = work / 'completion.bash'
    bash.write_text(subprocess.run([str(CLI), 'completion', 'bash'], capture_output=True, text=True, timeout=30).stdout, encoding='utf-8')
    loaded = subprocess.run(['bash', '-c', f'source "{bash}" && complete -p skill-cli'], capture_output=True, text=True, timeout=60)
    assert loaded.returncode == 0 and 'skill-cli' in loaded.stdout, loaded.stderr
    CASES.append('completion_bash_loads')


def quarantine(work):
    """A browser download carries the quarantine attribute; the documented remedy must work.

    A quarantined binary is never launched here: Gatekeeper holds the process until someone
    answers its dialog.
    """
    download = work / 'browser download' / 'skill-cli_darwin_arm64'
    download.parent.mkdir()
    shutil.copy2(CLI, download)
    subprocess.run(['/usr/bin/xattr', '-w', 'com.apple.quarantine', '0083;6a1b2c3d;Safari;ABCDEF01-1234-5678-9ABC-DEF012345678', str(download)], check=True)
    installed = work / 'browser download' / 'installed' / 'skill-cli'
    installed.parent.mkdir()
    subprocess.run(['/usr/bin/install', '-m', '755', str(download), str(installed)], check=True)
    carries = 'com.apple.quarantine' in subprocess.run(['/usr/bin/xattr', str(installed)], capture_output=True, text=True).stdout.split()
    assert 'xattr -d com.apple.quarantine' in (ROOT / 'docs/install.zh-CN.md').read_text(encoding='utf-8'), 'install manual lost the remedy'
    CASES.append('install_manual_documents_quarantine_remedy')
    subprocess.run(['/usr/bin/xattr', '-d', 'com.apple.quarantine', str(installed)], check=True)
    version = subprocess.run([str(installed), '--version'], capture_output=True, text=True, timeout=30)
    assert version.returncode == 0 and version.stdout.startswith('skill-cli version'), version
    CASES.append('dequarantined_copy_runs')
    return carries


def keychain(work):
    """Real Keychain round-trips for secrets the ASCII-only smoke does not cover."""
    secret = '令牌 with "quotes", \'apostrophes\', \\backslash, $dollar and 中文字符 end'
    expected = [secret]
    authorized = []

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            # http.server decodes header bytes as latin-1; compare the bytes actually sent on the wire.
            sent = (self.headers.get('Authorization') or '').encode('latin-1')
            authorized.append(sent == ('Bearer ' + expected[0]).encode('utf-8'))
            self.send_response(200)
            self.send_header('Content-Length', '2')
            self.end_headers()
            self.wfile.write(b'{}')

    server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        with isolated_keychain():
            # The file store is the default; select the OS keyring so this case tests the Keychain.
            env = dict(os.environ, SKILL_CLI_HOME=str(work / 'home'), SKILL_CLI_CACHE_DIR=str(work / 'cache'), SKILL_CLI_SECRET_STORE='keyring')
            alias = 'mac-smoke-' + secrets.token_hex(8)
            config = work / 'keychain.json'
            config.write_text(json.dumps({'providers': {'fixture': {'type': 'http', 'url': f'http://127.0.0.1:{server.server_port}', 'headers': {'Authorization': 'Bearer ${keyring:' + alias + '}'}}}}), encoding='utf-8')
            common = ['--config', str(config)]
            cli('keychain_store_non_ascii', env, work, 'auth', 'set', alias, '--stdin', stdin=secret + '\n')
            cli('keychain_status_non_ascii', env, work, 'auth', 'status', alias, '--check')
            cli('keychain_header_non_ascii', env, work, *common, 'call', 'fixture', '/check')
            largest = '密' * 853 + 'a'
            assert len(largest.encode()) == 2560
            expected[0] = largest
            cli('keychain_rotate_to_2560_bytes', env, work, 'auth', 'set', alias, '--stdin', '--replace', stdin=largest)
            cli('keychain_header_2560_bytes', env, work, *common, 'call', 'fixture', '/check')
            cli('keychain_rejects_2561_bytes', env, work, 'auth', 'set', alias, '--stdin', '--replace', stdin=largest + 'b', want=1)
            assert authorized == [True, True], authorized
            cli('keychain_delete', env, work, 'auth', 'delete', alias)
            cli('keychain_deleted_is_not_found', env, work, *common, 'call', 'fixture', '/check', want=1)
    finally:
        server.shutdown()
        server.server_close()


def secret_file_store(work):
    """SKILL_CLI_SECRET_STORE=file keeps secrets in owner-only files; no Keychain is involved."""
    home = work / 'file store home'
    env = dict(os.environ, SKILL_CLI_HOME=str(home), SKILL_CLI_CACHE_DIR=str(work / 'cache'), SKILL_CLI_SECRET_STORE='file')
    alias = 'mac-smoke-' + secrets.token_hex(8)
    secret = '文件 令牌 with "quotes" and spaces'
    cli('file_store_set', env, work, 'auth', 'set', alias, '--stdin', stdin=secret + '\n')
    cli('file_store_status', env, work, 'auth', 'status', alias, '--check')
    secrets_dir = home / 'secrets'
    stored = list(secrets_dir.iterdir())
    assert len(stored) == 1 and mode(secrets_dir) == '0o700' and mode(stored[0]) == '0o600', (mode(secrets_dir), [mode(p) for p in stored])
    assert stored[0].read_text(encoding='utf-8') == secret
    cli('file_store_delete', env, work, 'auth', 'delete', alias)
    assert not list(secrets_dir.iterdir())
    CASES.append('secret_file_store_is_owner_only')


def interrupt_stream(work, base):
    """Ctrl+C during -N keeps the events already written and reports CANCELLED on stderr.

    Built with Go 1.26 or newer, the signal used to surface as INVALID_ARGUMENT.
    """
    env = dict(os.environ, SKILL_CLI_HOME=str(work / 'home'), SKILL_CLI_CACHE_DIR=str(work / 'cache'))
    errors = work / 'stream.err'
    with errors.open('wb') as report, open(os.devnull, 'wb') as out:
        stream = subprocess.Popen([str(CLI), 'call', base + '/jobs/42/events', '-N', '-H', 'Accept: text/event-stream'], stdout=out, stderr=report, env=env)
        time.sleep(1)
        stream.send_signal(signal.SIGINT)
        assert stream.wait(timeout=10) == 1
    outcome = json.loads(errors.read_text(encoding='utf-8').strip().splitlines()[-1])
    assert outcome['code'] == 'CANCELLED' and outcome['data']['events'] >= 1 and outcome['data']['lastEventId'], outcome
    CASES.append('ctrl_c_during_stream_reports_cancelled')


def gateway_limits(work, base):
    """Forty concurrent gateway calls with launchd's default 256 file descriptors, then Ctrl+C."""
    token = secrets.token_urlsafe(32)
    env = dict(os.environ, SKILL_CLI_HOME=str(work / 'home'), SKILL_CLI_CACHE_DIR=str(work / 'cache'), SKILL_CLI_GATEWAY_TOKEN=token)
    config = work / 'gateway.json'
    config.write_text(json.dumps({'providers': {'demo': {'type': 'mcp', 'transport': 'http', 'url': base + '/mcp'}, 'stdio': {'type': 'mcp', 'transport': 'stdio', 'command': [str(DEMO)]}}}), encoding='utf-8')
    def command(port):
        # launchd starts user processes with 256 file descriptors; shell profiles usually raise it.
        return ['/bin/sh', '-c', 'ulimit -n 256 && exec "$0" "$@"', str(CLI), '--config', str(config), 'serve', '--listen', f'127.0.0.1:{port}']
    headers = {'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'}
    gateway, port = start('gateway', command, lambda p: reachable(f'http://127.0.0.1:{p}/v1/invoke', b'{"action":"list"}', headers), env)

    def invoke(provider, results, index):
        request = urllib.request.Request(f'http://127.0.0.1:{port}/v1/invoke', data=json.dumps({'action': 'call', 'target': provider + '.add', 'args': {'a': index, 'b': 1}}).encode(), headers={'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'})
        try:
            with urllib.request.urlopen(request, timeout=30) as response:
                results[index] = json.loads(response.read())['data']['structuredContent']['sum'] == index + 1
        except OSError as error:
            results[index] = repr(error)

    try:
        for provider in ['demo', 'stdio']:
            results = {}
            threads = [threading.Thread(target=invoke, args=(provider, results, i)) for i in range(40)]
            for thread in threads:
                thread.start()
            for thread in threads:
                thread.join()
            assert all(value is True for value in results.values()), results
            CASES.append('forty_concurrent_calls_with_256_descriptors_' + provider)
        children = [int(pid) for pid in subprocess.run(['pgrep', '-P', str(gateway.pid)], capture_output=True, text=True).stdout.split()]
        assert children, 'stdio server was not started'
        gateway.send_signal(signal.SIGINT)
        assert gateway.wait(timeout=10) == 0, 'gateway did not exit cleanly on SIGINT'
        time.sleep(.5)
        assert not any(alive(pid) for pid in children), 'stdio server was left running after SIGINT'
        CASES.append('sigint_stops_gateway_and_stdio_server')
    finally:
        stop(gateway)


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    add_keychain_argument(parser)
    args = parser.parse_args()
    if sys.platform != 'darwin':
        sys.exit('this smoke covers macOS integration points only')
    for binary in [CLI, DEMO]:
        if not binary.exists():
            sys.exit(f'build {binary.relative_to(ROOT)} first')
    temporary = pathlib.Path(tempfile.mkdtemp(prefix='skill-cli-macos-'))
    # A space and non-ASCII characters in every path: the macOS defaults contain "Application Support".
    work = temporary / 'Mac 空格 directory'
    (work / 'tmp').mkdir(parents=True)
    demo = None
    carries = None
    try:
        demo, port = start('demo', lambda p: [str(DEMO), '--listen', f'127.0.0.1:{p}'], lambda p: reachable(f'http://127.0.0.1:{p}/pets/42'), dict(os.environ, TMPDIR=str(work / 'tmp')))
        base = f'http://127.0.0.1:{port}'
        default_directories(work, base)
        upload = private_outputs(work, base)
        windows_line_endings(work, base)
        executable_locations(work)
        shell_completion(work)
        carries = quarantine(work)
        secret_file_store(work)
        if args.isolated_keychain:
            keychain(work)
        interrupt_stream(work, base)
        gateway_limits(work, base)
    finally:
        if demo is not None:
            stop(demo)
        shutil.rmtree(temporary, ignore_errors=True)
    print(json.dumps({'ok': True, 'cases': CASES, 'uploaded_bytes': upload['data']['body'].get('bytes'), 'install_keeps_quarantine': carries,
                      'user_directories_touched': False, 'temporary_directories_removed': not temporary.exists()}))


if __name__ == '__main__':
    main()
