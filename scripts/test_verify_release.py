import hashlib
from pathlib import Path
import struct
import tempfile
import unittest

from verify_release import PLATFORMS, asset_name, validate_format, verify_release


def fixture(system, arch):
    data = bytearray(128)
    if system == "linux":
        data[:6] = b"\x7fELF\x02\x01"
        struct.pack_into("<H", data, 18, {"amd64": 62, "arm64": 183}[arch])
    elif system == "darwin":
        data[:4] = b"\xcf\xfa\xed\xfe"
        struct.pack_into("<I", data, 4, {"amd64": 0x1000007, "arm64": 0x100000C}[arch])
    else:
        data[:2] = b"MZ"
        struct.pack_into("<I", data, 60, 64)
        data[64:68] = b"PE\0\0"
        struct.pack_into("<H", data, 68, {"amd64": 0x8664, "arm64": 0xAA64}[arch])
        struct.pack_into("<H", data, 88, 0x20B)
    return bytes(data)


class ReleaseVerificationTests(unittest.TestCase):
    def prepare(self, root):
        lines = []
        for system, arch in PLATFORMS:
            name = asset_name(system, arch)
            data = fixture(system, arch)
            (root / name).write_bytes(data)
            lines.append(f"{hashlib.sha256(data).hexdigest()}  {name}")
        (root / "checksums.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")

    def test_all_platform_headers_reject_wrong_arch_and_truncation(self):
        for system, arch in PLATFORMS:
            data = fixture(system, arch)
            validate_format(data, system, arch)
            with self.assertRaises(ValueError):
                validate_format(data, system, "arm64" if arch == "amd64" else "amd64")
            with self.assertRaises(ValueError):
                validate_format(data[:10], system, arch)

    def test_complete_bundle_and_corrupt_asset(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.prepare(root)
            self.assertEqual(len(verify_release(root, "v0.1.0", probe=False)["files"]), 6)
            (root / "skill-cli_linux_amd64").write_bytes(b"corrupt")
            with self.assertRaisesRegex(ValueError, "checksum mismatch"):
                verify_release(root, "v0.1.0", probe=False)

    def test_missing_duplicate_and_external_manifest_names(self):
        for mutation in ("missing", "duplicate", "external"):
            with self.subTest(mutation=mutation), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                self.prepare(root)
                path = root / "checksums.txt"
                lines = path.read_text(encoding="utf-8").splitlines()
                if mutation == "missing":
                    lines.pop()
                elif mutation == "duplicate":
                    lines.append(lines[0])
                else:
                    lines[0] = "0" * 64 + "  ../other.exe"
                path.write_text("\n".join(lines) + "\n", encoding="utf-8")
                with self.assertRaises(ValueError):
                    verify_release(root, "v0.1.0", probe=False)

    def test_nonstable_version_rejected(self):
        for version in ("v0.1.0-rc.1", "v01.0.0", "latest"):
            with self.assertRaises(ValueError):
                verify_release(".", version, probe=False)


if __name__ == "__main__":
    unittest.main()
