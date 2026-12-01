"""Verify the six release files and start only this host's verified executable."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import struct
import subprocess
import tempfile


PLATFORMS = [(system, arch) for system in ("linux", "darwin", "windows")
             for arch in ("amd64", "arm64")]


def asset_name(system, arch):
    return f"skill-cli_{system}_{arch}" + (".exe" if system == "windows" else "")


def validate_format(data, system, arch):
    if system == "linux":
        valid = (len(data) >= 64 and data[:6] == b"\x7fELF\x02\x01"
                 and struct.unpack_from("<H", data, 18)[0] == {"amd64": 62, "arm64": 183}[arch])
    elif system == "darwin":
        valid = (len(data) >= 32 and data[:4] == b"\xcf\xfa\xed\xfe"
                 and struct.unpack_from("<I", data, 4)[0] == {"amd64": 0x1000007, "arm64": 0x100000C}[arch])
    else:
        offset = struct.unpack_from("<I", data, 60)[0] if len(data) >= 64 else len(data)
        valid = (data[:2] == b"MZ" and offset >= 64 and offset + 26 <= len(data)
                 and data[offset:offset + 4] == b"PE\0\0"
                 and struct.unpack_from("<H", data, offset + 4)[0] == {"amd64": 0x8664, "arm64": 0xAA64}[arch]
                 and struct.unpack_from("<H", data, offset + 24)[0] == 0x20B)
    if not valid:
        raise ValueError(f"invalid {system}/{arch} executable")


def verify_release(directory, version, probe=True):
    if not re.fullmatch(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", version):
        raise ValueError("a stable vMAJOR.MINOR.PATCH version is required")
    root = Path(directory).resolve()
    expected = {asset_name(*target) for target in PLATFORMS}
    manifest = root / "checksums.txt"
    if {path.name for path in root.iterdir()} != expected | {"checksums.txt"}:
        raise ValueError("release directory must contain exactly the six binaries and checksums.txt")
    if manifest.is_symlink() or not manifest.is_file():
        raise ValueError("invalid checksum manifest file")
    if manifest.stat().st_size > 1 << 20:
        raise ValueError("oversized checksum manifest")
    checksums = {}
    for line in manifest.read_text(encoding="utf-8").splitlines():
        fields = line.split()
        if len(fields) != 2 or not re.fullmatch(r"[a-fA-F0-9]{64}", fields[0]):
            raise ValueError("invalid checksum entry")
        name = fields[1]
        if name not in expected or name in checksums:
            raise ValueError("unknown or duplicate checksum filename")
        checksums[name] = fields[0].lower()
    if set(checksums) != expected:
        raise ValueError("release must contain all six platform checksums")
    files = []
    for system, arch in PLATFORMS:
        name = asset_name(system, arch)
        path = root / name
        if path.is_symlink() or not path.is_file() or not 0 < path.stat().st_size <= 64 << 20:
            raise ValueError(f"invalid release file: {name}")
        data = path.read_bytes()
        if hashlib.sha256(data).hexdigest() != checksums[name]:
            raise ValueError(f"checksum mismatch: {name}")
        validate_format(data, system, arch)
        files.append({"name": name, "sha256": checksums[name], "format_validated": True})
    result = {"ok": True, "version": version, "files": files, "native_probe": None}
    if probe:
        system = {"Windows": "windows", "Linux": "linux", "Darwin": "darwin"}.get(platform.system())
        arch = {"amd64": "amd64", "x86_64": "amd64", "arm64": "arm64", "aarch64": "arm64"}.get(platform.machine().lower())
        if (system, arch) not in PLATFORMS:
            raise ValueError("unsupported verification host")
        path = root / asset_name(system, arch)
        if system != "windows":
            path.chmod(0o755)
        with tempfile.TemporaryDirectory(prefix="skill-cli-release-") as home:
            env = dict(os.environ, SKILL_CLI_HOME=home)
            # Keep unexpected candidate output on disk, not unbounded in memory.
            with tempfile.TemporaryFile() as output, tempfile.TemporaryFile() as errors:
                completed = subprocess.run([str(path), "--proxy=", "--no-proxy=", "version"],
                                           cwd=home, env=env, stdout=output, stderr=errors, timeout=15)
                if completed.returncode or output.tell() > 16384 or errors.tell() > 16384:
                    raise ValueError("native release startup failed")
                output.seek(0)
                value = json.loads(output.read())
        metadata = value.get("data") if isinstance(value, dict) else None
        if not isinstance(metadata, dict):
            raise ValueError("invalid native release version response")
        if (value.get("ok") is not True or metadata.get("version") != version
                or metadata.get("os") != system or metadata.get("arch") != arch
                or metadata.get("installation_method") != "standalone"
                or metadata.get("distribution") != "standalone"
                or metadata.get("repository") != "wolvever/skill-cli"):
            raise ValueError("native release version, platform or installation provenance mismatch")
        result["native_probe"] = metadata
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dir", required=True)
    parser.add_argument("--version", required=True)
    args = parser.parse_args()
    try:
        print(json.dumps(verify_release(args.dir, args.version), ensure_ascii=False))
    except (ValueError, OSError, subprocess.SubprocessError) as error:
        parser.exit(1, f"release verification failed: {error}\n")
