"""Independent checks for release-bundle publication and native probe boundaries."""
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import test_verify_release as fixtures
from verify_release import verify_release


class ReleaseReviewTests(unittest.TestCase):
    def prepare(self, root):
        fixtures.ReleaseVerificationTests().prepare(root)

    def metadata(self):
        return {"ok": True, "data": {"version": "v0.1.0", "os": "linux", "arch": "amd64",
                 "installation_method": "standalone", "distribution": "standalone",
                 "repository": "wolvever/skill-cli"}}

    def run_probe(self, root, value):
        def fake_run(command, **kwargs):
            self.assertEqual(command[-1], "version")
            self.assertEqual(kwargs["timeout"], 15)
            self.assertNotEqual(Path(kwargs["cwd"]), root)
            self.assertEqual(kwargs["env"]["SKILL_CLI_HOME"], kwargs["cwd"])
            kwargs["stdout"].write(json.dumps(value).encode())
            return subprocess.CompletedProcess(command, 0)
        with patch("verify_release.platform.system", return_value="Linux"), \
             patch("verify_release.platform.machine", return_value="x86_64"), \
             patch("verify_release.subprocess.run", side_effect=fake_run):
            return verify_release(root, "v0.1.0")

    def test_unmanifested_asset_cannot_be_published_as_verified(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.prepare(root)
            (root / "payload.zip").write_bytes(b"unverified extra upload")
            with self.assertRaises(ValueError):
                verify_release(root, "v0.1.0", probe=False)

    def test_manifest_cannot_follow_symlink_outside_bundle(self):
        with tempfile.TemporaryDirectory() as directory, tempfile.TemporaryDirectory() as other:
            root = Path(directory)
            self.prepare(root)
            manifest = root / "checksums.txt"
            external = Path(other) / "manifest.txt"
            external.write_bytes(manifest.read_bytes())
            manifest.unlink()
            try:
                manifest.symlink_to(external)
            except OSError as error:
                self.skipTest(f"symlink unavailable: {type(error).__name__}")
            with self.assertRaises(ValueError):
                verify_release(root, "v0.1.0", probe=False)

    def test_native_metadata_requires_boolean_success_and_exact_provenance(self):
        for field in ("ok", "version", "os", "arch", "installation_method", "distribution", "repository"):
            with self.subTest(field=field), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                self.prepare(root)
                value = self.metadata()
                if field == "ok":
                    value["ok"] = "false"
                else:
                    value["data"][field] = "wrong"
                with self.assertRaises(ValueError):
                    self.run_probe(root, value)

    def test_native_probe_only_after_all_assets_pass(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.prepare(root)
            # Last non-native asset is invalid. A valid native executable must
            # still not start before the complete bundle has passed.
            (root / "skill-cli_windows_arm64.exe").write_bytes(b"bad")
            with patch("verify_release.subprocess.run") as probe:
                with self.assertRaises(ValueError):
                    verify_release(root, "v0.1.0")
                probe.assert_not_called()

    def test_native_probe_accepts_expected_response_in_isolated_home(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.prepare(root)
            result = self.run_probe(root, self.metadata())
            self.assertEqual(result["native_probe"], self.metadata()["data"])


if __name__ == "__main__":
    unittest.main()
