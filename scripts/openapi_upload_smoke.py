"""Exercise the documented OpenAPI upload commands against the real demo-server.

Build bin/skill-cli and bin/demo-server first (include .exe on Windows).
This script uses disposable files and a loopback listener.
"""

import base64
import hashlib
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import urllib.request


ROOT = Path(__file__).resolve().parents[1]
EXAMPLES = ROOT / "examples" / "openapi-uploads"
SUFFIX = ".exe" if os.name == "nt" else ""
CLI = ROOT / "bin" / ("skill-cli" + SUFFIX)
DEMO = ROOT / "bin" / ("demo-server" + SUFFIX)
FLAGS = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}


def digest(value):
    return {"bytes": len(value), "sha256": hashlib.sha256(value).hexdigest()}


def upload_request_count(url):
    with urllib.request.urlopen(url + "/uploads/count", timeout=1) as response:
        return json.load(response)["requests"]


def wait_for_server(url, process):
    for _ in range(150):
        if process.poll() is not None:
            break
        try:
            return upload_request_count(url)
        except OSError:
            time.sleep(0.05)
    raise RuntimeError("OpenAPI upload example server did not start")


def main():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{listener.getsockname()[1]}"
    endpoint = "http://" + address

    with tempfile.TemporaryDirectory(prefix="skill-cli-upload-") as name:
        temp = Path(name)
        env = dict(os.environ, SKILL_CLI_HOME=str(temp / "profile"))
        config = json.loads((EXAMPLES / "providers.json").read_text(encoding="utf-8"))
        # The walkthrough uses port 8080. Parallel test runs use a private port.
        for provider in config["providers"].values():
            provider["url"] = endpoint
            provider["spec"] = str(EXAMPLES / provider["spec"])
        config_path = temp / "providers.json"
        config_path.write_text(json.dumps(config), encoding="utf-8")
        first, second = temp / "report 文档.pdf", temp / "attachment.pdf"
        raw, other = b"\xfb\xff\x00A\n", b"\x00\x80other-part\x00"
        first.write_bytes(raw)
        second.write_bytes(other)
        # Its encoded value fits in 8 KiB by itself, while the full URL does not.
        address_payload = temp / "address-payload.bin"
        address_payload.write_bytes(b"x" * 6144)
        report = digest(raw)
        small = digest(other)
        metadata = "@" + str(EXAMPLES / "metadata.json")
        ordered_metadata = "@" + str(EXAMPLES / "ordered-metadata.json")
        cases = []

        def run(case, *args, want=0, config_hint=False):
            command = [str(CLI), "--conf", str(config_path), *args]
            result = subprocess.run(command, env=env, capture_output=True, text=True, encoding="utf-8", timeout=20, **FLAGS)
            output = json.loads(result.stdout)
            assert result.returncode == want and output["ok"] == (want == 0), (case, result.stdout, result.stderr)
            rendered = result.stdout + result.stderr
            if config_hint:
                rendered = rendered.replace(json.dumps(str(config_path), ensure_ascii=False), '"<config>"')
            assert temp.name not in rendered, case
            cases.append(case)
            return output

        def call(case, operation, *args, media, method="POST"):
            result = run(case, "call", operation, *args)["data"]
            assert result["status"] == 200, (case, result)
            receipt = result["body"]
            assert receipt["contentType"] == media and receipt["method"] == method, (case, receipt)
            return receipt

        with (temp / "server.log").open("w+b") as server_log:
            process = subprocess.Popen([str(DEMO), "--listen", address], env=env, stdout=server_log, stderr=server_log, **FLAGS)
            try:
                assert wait_for_server(endpoint, process) == 0
                info = run("describe_file_binding", "describe", "uploads.uploadPdf")["data"]
                plan_metadata = info.get("requestBodyOptions", info.get("annotations", {}).get("requestBodyOptions"))
                assert isinstance(plan_metadata, list) and any(
                    option.get("contentType") == "application/pdf"
                    and any(binding.get("pointer") == "/body" for binding in option.get("fileBindings", []))
                    for option in plan_metadata
                ), info
                dry = run("dry_run", "call", "uploads.uploadPdf", "--dry-run", "--file", f"/body={first}")["data"]
                assert dry["invoked"] is False, dry
                assert dry["upload"]["contentType"] == "application/pdf" and dry["upload"]["wireBytes"] == len(raw), dry
                json_args = ("uploads.ingest", "--content-type", "application/json", "--file", f"/body/file={first}")
                dry_json = run("json_dry_run", "call", *json_args, "--dry-run")["data"]
                json_wire = b'{"file":"' + base64.b64encode(raw) + b'"}'
                assert dry_json["upload"]["contentType"] == "application/json" and dry_json["upload"]["wireBytes"] == len(json_wire), dry_json
                mismatch = run(
                    "changed_upload_contract", "call", "uploads.ingest", "--content-type", "application/x-www-form-urlencoded",
                    "--file", f"/body/file={first}", "--expect-contract", dry_json["contractHash"], want=1,
                )
                assert mismatch["code"] == "CONTRACT_CHANGED", mismatch
                for case, args in (
                    ("invalid_pointer", ("uploads.uploadPdf", "--file", f"/body/file={first}")),
                    ("duplicate_binding", ("uploads.uploadPdf", "--file", f"/body={first}", "--file", f"/body={second}")),
                    ("encoded_body_too_large", ("uploads.uploadText", "--transfer-max-bytes", str(len(raw)), "--file", f"/body={first}")),
                    ("unsupported_media_type", ("uploads.uploadPdf", "--content-type", "application/json", "--file", f"/body={first}")),
                    ("media_ambiguity", ("uploads.ingest", "--file", f"/body/file={first}")),
                    ("array_index_gap", ("uploads.attach", "--args", metadata, "--file", f"/body/attachments/1={second}")),
                    ("encoded_address_too_large", ("uploads.importSmall", "--file", f"/file={address_payload}", "--file", f"/pathFile={second}", "--file", f"/X-Upload-File={first}")),
                ):
                    run(case, "call", *args, want=1)
                assert upload_request_count(endpoint) == 0
                for case, target, wanted in (
                    ("provider_typo", "uplods.uploadPdf", "uploads"),
                    ("operation_typo", "uploads.uplodPdf", "uploads.uploadPdf"),
                ):
                    hint = run(case, "call", target, "--file", f"/body={first}", want=1, config_hint=True)["data"]
                    assert hint["invoked"] is False and any(c["target"] == wanted for c in hint["candidates"]), hint
                assert upload_request_count(endpoint) == 0

                receipt = call("raw_pdf", "uploads.uploadPdf", "--file", f"/body={first}", media="application/pdf", method="PUT")
                assert receipt["file"] == report, receipt
                receipt = call("pre_serialized_container", "uploads.uploadContainer", "--file", f"/body={second}", media="application/vnd.skill-cli.bundle")
                assert receipt["file"] == small, receipt

                receipt = call(
                    "named_multipart", "uploads.attach", "--args", metadata,
                    "--file", f"/body/attachments/0={first}", "--file", f"/body/attachments/1={second}", media="multipart/form-data",
                )
                attachments = [part for part in receipt["parts"] if part["field"] == "attachments"]
                assert [(part["filename"], part["contentType"], part["file"]) for part in attachments] == [
                    (first.name, "application/pdf", report), (second.name, "application/pdf", small),
                ], receipt
                meta = [p for p in receipt["parts"] if p["field"] == "metadata"]
                assert len(meta) == 1 and meta[0]["contentType"] == "application/json", receipt
                assert meta[0]["file"] == digest(b'{"category":"finance"}'), receipt

                receipt = call("json_base64_guarded", *json_args, "--expect-contract", dry_json["contractHash"], media="application/json")
                assert receipt["file"] == report, receipt
                receipt = call("form_base64_escaped", "uploads.uploadForm", "--file", f"/body/file={first}", media="application/x-www-form-urlencoded")
                encoded = b"file=" + base64.b64encode(raw).replace(b"+", b"%2B").replace(b"/", b"%2F").replace(b"=", b"%3D")
                assert receipt["file"] == report and receipt["wire"] == digest(encoded) and receipt["escapedPlus"], receipt
                receipt = call("base64_text", "uploads.uploadText", "--file", f"/body={first}", media="text/plain")
                assert receipt["file"] == report, receipt
                receipt = call(
                    "xml_base64", "uploads.uploadXml", "--args", "@" + str(EXAMPLES / "xml-metadata.json"),
                    "--file", f"/body/file={first}", media="application/xml",
                )
                assert receipt["file"] == report and receipt["title"] == digest(b"R&D <Q1>"), receipt

                receipt = call(
                    "base64url_parameters", "uploads.importSmall", "--file", f"/file={first}",
                    "--file", f"/pathFile={second}", "--file", f"/X-Upload-File={first}", media="",
                )
                assert receipt["files"] == {"query": report, "path": small, "header": report}, receipt

                receipt = call(
                    "ordered_mixed", "ordered.uploadMixed", "--args", ordered_metadata, "--file", f"/body/1={first}",
                    "--file", f"/body/2={second}", media="multipart/mixed",
                )
                json_part = digest(b'{"title":"Quarterly report"}')
                assert [(p["contentType"], p["file"]) for p in receipt["parts"]] == [
                    ("application/json", json_part), ("application/pdf", report), ("application/octet-stream", small),
                ], receipt
                receipt = call(
                    "ordered_related", "ordered.uploadRelated", "--args", ordered_metadata,
                    "--file", f"/body/1={first}", media="multipart/related",
                )
                assert [(p["contentID"], p["file"]) for p in receipt["parts"]] == [
                    ("<metadata>", json_part), ("<attachment>", report),
                ], receipt

                receipt = call("swagger_file", "legacyUpload.uploadFile", "--file", f"/body/file={first}", media="multipart/form-data")
                assert receipt["parts"][0]["field"] == "file" and receipt["parts"][0]["file"] == report, receipt
                assert upload_request_count(endpoint) == 11
            finally:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
    print(json.dumps({"ok": True, "cases": cases}))


if __name__ == "__main__":
    main()
