"""Disposable macOS keychain for the compiled-CLI keyring tests.

On macOS the keyring backend talks to the user's default keychain through /usr/bin/security.
A locked login keychain, or one whose password differs from the account password, rejects
writes without an interactive prompt (errSecAuthFailed). That is common on CI runners and in
agent sessions. Redirecting HOME is not a workaround, because the security tool then loses the
login session. The portable approach is a temporary unlocked keychain that is the default while
the test runs. The default keychain and search list are restored afterwards.
"""
import contextlib
import os
import pathlib
import secrets
import shutil
import subprocess
import sys
import tempfile


def _security(*argv, check=True):
    result = subprocess.run(['/usr/bin/security', *argv], capture_output=True, text=True, timeout=30)
    if check and result.returncode:
        raise RuntimeError(f'security {argv[0]} failed: {result.stderr.strip()}')
    return result


def _quoted_list(output):
    return [line.strip().strip('"') for line in output.splitlines() if line.strip()]


def _settings():
    return (_quoted_list(_security('default-keychain', '-d', 'user', check=False).stdout),
            _quoted_list(_security('list-keychains', '-d', 'user', check=False).stdout))


@contextlib.contextmanager
def isolated_keychain():
    """macOS only: make a throwaway unlocked keychain the default, then restore the user's settings."""
    if sys.platform != 'darwin':
        raise RuntimeError('an isolated keychain is only available on macOS')
    original = _settings()
    directory = tempfile.mkdtemp(prefix='skill-cli-keychain-')
    keychain = str(pathlib.Path(directory) / 'skill-cli-test.keychain-db')
    password = secrets.token_urlsafe(24)
    _security('create-keychain', '-p', password, keychain)

    def restore():
        # An absent default is reported as the conventional login keychain path.
        for default in original[0] or ['login.keychain-db']:
            _security('default-keychain', '-d', 'user', '-s', default, check=False)
        _security('list-keychains', '-d', 'user', '-s', *original[1], check=False)
        _security('delete-keychain', keychain, check=False)
        shutil.rmtree(directory, ignore_errors=True)
        return _settings() == original and not os.path.exists(keychain)

    try:
        # Never lock automatically: no test can answer a keychain password dialog.
        _security('set-keychain-settings', keychain)
        _security('unlock-keychain', '-p', password, keychain)
        _security('list-keychains', '-d', 'user', '-s', keychain, *original[1])
        _security('default-keychain', '-d', 'user', '-s', keychain)
        yield keychain
    except BaseException:
        if not restore():
            print('WARNING: could not restore the original default keychain and search list', file=sys.stderr)
        raise
    if not restore():
        raise RuntimeError('could not restore the original default keychain and search list')


@contextlib.contextmanager
def keychain_from_argv(argv):
    """Enter an isolated keychain when argv contains --isolated-keychain; otherwise do nothing."""
    if '--isolated-keychain' not in argv:
        yield None
        return
    if sys.platform != 'darwin':
        sys.exit('--isolated-keychain is only available on macOS')
    with isolated_keychain() as keychain:
        yield keychain


def add_keychain_argument(parser):
    parser.add_argument('--isolated-keychain', action='store_true',
                        help='macOS only: run against a disposable unlocked keychain instead of the login keychain')
