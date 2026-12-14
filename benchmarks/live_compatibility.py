"""Compare two skill-cli binaries using public specs and read-only MCP calls."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import subprocess
import time
from urllib.request import Request, urlopen


RAW = "https://raw.githubusercontent.com/"
SPECS = {
    "weather": RAW + "open-meteo/open-meteo/main/openapi/forecast.yml",
    "twilio": RAW + "twilio/twilio-oai/main/spec/json/twilio_api_v2010.json",
    "datadog": RAW + "DataDog/datadog-api-client-go/master/.generator/schemas/v2/openapi.yaml",
    "hubspot": RAW + "HubSpot/HubSpot-public-api-spec-collection/main/PublicApiSpecs/CRM/Contacts/Rollouts/321895/2026-09/contacts.json",
    "grafana": RAW + "grafana/grafana/main/public/openapi3.json",
}
HUBSPOT = "hubspot.get-/crm/objects/2026-09/contacts/{contactId}_/crm/objects/2026-09-beta/{objectType}/{objectId}"
NUXT_URL = "https://nuxt.com/mcp"
NUXT_URI = "resource://nuxt-com/blog-posts"
DEEPWIKI_PROVIDER = {"type": "mcp", "transport": "http", "url": "https://mcp.deepwiki.com/mcp"}
DEEPWIKI_ID = "deepwiki.read_wiki_structure"


def download(workspace, name, url):
    with urlopen(Request(url, headers={"User-Agent": "skill-cli-live-compatibility"}), timeout=30) as response:
        blob = response.read((16 << 20) + 1)
    if len(blob) > 16 << 20:
        raise ValueError(f"{name} exceeds source size limit")
    path = workspace / f"{name}{Path(url).suffix}"
    path.write_bytes(blob)
    return name, path, {"url": url, "bytes": len(blob), "sha256": hashlib.sha256(blob).hexdigest()}


class CLI:
    def __init__(self, binary, workspace, tokenizer):
        self.binary = str(binary.resolve())
        self.workspace = workspace
        self.tokenizer = tokenizer
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("SKILL_CLI_")}
        self.env.update(SKILL_CLI_HOME=str(workspace / "home"), SKILL_CLI_CACHE_DIR=str(workspace / "cache"))

    def run(self, name, args):
        started = time.monotonic()
        try:
            proc = subprocess.run([self.binary, "--timeout", "45s", *args], cwd=self.workspace,
                                  env=self.env, capture_output=True, encoding="utf-8", timeout=60)
        except subprocess.TimeoutExpired:
            return {"name": name, "ok": False, "code": "PROCESS_TIMEOUT"}, None
        try:
            line = next(line for line in proc.stdout.splitlines() if line.startswith("{"))
            result = json.loads(line)
        except (StopIteration, ValueError):
            result = {"ok": False, "code": "NO_ENVELOPE", "error": proc.stderr.splitlines()[0][:400] if proc.stderr else ""}
            line = ""
        return {"name": name, "ok": proc.returncode == 0 and result.get("ok") is True,
                "code": result.get("code"), "error": result.get("error"), "bytes": len(line.encode("utf-8")),
                "tokens": len(self.tokenizer.encode_ordinary(line)), "ms": round(1000 * (time.monotonic() - started))}, result.get("data")


def evaluate(binary, workspace, sources, tokenizer):
    workspace.mkdir()
    cli = CLI(binary, workspace, tokenizer)
    checks = []
    successes = {}
    for name, path in sources.items():
        config = workspace / f"{name}.json"
        args = ["import", str(path), "--type", "openapi", "--name", name, "--out", str(config)]
        if name == "grafana":
            args.extend(["--url", "https://grafana.example.invalid"])
        row, _ = cli.run(f"import {name}", args)
        checks.append(row)
        if row["ok"]:
            successes[name] = config

    for name, target in [("twilio", "twilio.ListMessage"), ("hubspot", HUBSPOT)]:
        if name not in successes:
            continue
        flags = ["--conf", str(successes[name]), "describe", target]
        row, data = cli.run(f"describe {name}", flags)
        row["id_matches"] = isinstance(data, dict) and data.get("id") == target
        checks.append(row)
        if name == "hubspot":
            row["auth_alternatives"] = len((data or {}).get("security", {}).get("requirements", []))
            row, data = cli.run("describe hubspot compact", [*flags, "--compact"])
            row["id_matches"] = isinstance(data, dict) and data.get("id") == target
            checks.append(row)

    if "weather" in successes:
        config = str(successes["weather"])
        row, data = cli.run("list weather", ["--conf", config, "list", "weather", "--limit", "0"])
        checks.append(row)
        found = next((x["id"] for x in data or [] if "forecast" in x["id"].lower()), None)
        if found:
            row, data = cli.run("call weather", ["--conf", config, "call", found,
                                                 "--string", "latitude=31.23", "--string", "longitude=121.47",
                                                 'current=["temperature_2m"]'])
            row["valid_forecast"] = isinstance(data, dict) and data.get("status") == 200 and isinstance(
                data.get("body", {}).get("current", {}).get("temperature_2m"), (int, float)
            )
            checks.append(row)

    if "datadog" in successes:
        config = successes["datadog"]
        provider = json.loads(config.read_text(encoding="utf-8"))
        provider["providers"]["datadog"]["read_only"] = ["GetMonitorConfigPolicy"]
        for query, gold in [
            ("show the monitor configuration policy", "GetMonitorConfigPolicy"),
            ("get monitor configuration policy", "GetMonitorConfigPolicy"),
            ("查看 monitor configuration policy", "GetMonitorConfigPolicy"),
            ("create monitor configuration policy", "CreateMonitorConfigPolicy"),
            ("delete monitor configuration policy", "DeleteMonitorConfigPolicy"),
        ]:
            row, data = cli.run(query, ["--conf", str(config), "search", query, "--provider", "datadog", "--limit", "5"])
            row["top"] = [x["id"].split(".", 1)[1] for x in data or []] if row["ok"] else []
            row["gold"] = gold
            checks.append(row)
        config.write_text(json.dumps(provider), encoding="utf-8")
        row, data = cli.run("datadog strict read", ["--conf", str(config), "search", "monitor configuration policy", "--provider", "datadog", "--read-only", "--limit", "5"])
        row["top"] = [x["id"] for x in data or []] if row["ok"] else []
        checks.append(row)

    if "grafana" in successes:
        query = "show the dashboard snapshot by key"
        row, data = cli.run(query, ["--conf", str(successes["grafana"]), "search", query,
                                    "--provider", "grafana", "--limit", "5"])
        row["gold"] = "getDashboardSnapshot"
        row["top"] = [x["id"].split(".", 1)[1] for x in data or []] if row["ok"] else []
        checks.append(row)

    mcp_file = workspace / "mcp.json"
    mcp_file.write_text(json.dumps({"mcpServers": {"nuxt": {"type": "http", "url": NUXT_URL}}}), encoding="utf-8")
    nuxt_config = workspace / "nuxt.json"
    row, data = cli.run("import Nuxt MCP config", ["import", str(mcp_file), "--entry", "nuxt"])
    row["verified"] = data.get("verified") if isinstance(data, dict) else None
    checks.append(row)
    if row["ok"]:
        row, data = cli.run("list installed Nuxt", ["list", "nuxt", "--limit", "0"])
        row["entries"] = len(data or []) if row["ok"] else 0
        checks.append(row)
    nuxt_config.write_text(json.dumps({"providers": {"nuxt": {"type": "mcp", "transport": "http", "url": NUXT_URL, "allow_resources": [NUXT_URI]}}}), encoding="utf-8")
    for action, uri in [("list", []), ("read", [NUXT_URI])]:
        row, data = cli.run(f"Nuxt resource {action}", ["--conf", str(nuxt_config), "resource", action, "nuxt", *uri])
        row["entries"] = len((data or {}).get("resources" if action == "list" else "contents", []))
        checks.append(row)
    config = workspace / "deepwiki.json"
    config.write_text(json.dumps({"providers": {"deepwiki": DEEPWIKI_PROVIDER}}), encoding="utf-8")
    for action, args in [("list", ["deepwiki", "--limit", "0"]), ("describe", [DEEPWIKI_ID]),
                         ("call", [DEEPWIKI_ID, "repoName=vuejs/core"])]:
        row, data = cli.run(f"DeepWiki {action}", ["--conf", str(config), action, *args])
        row.update(deepwiki_observation(action, data))
        checks.append(row)
    return checks


def deepwiki_observation(action, data):
    if action == "list":
        return {"ids": [item["id"] for item in data or []]}
    if action == "describe":
        return {"id_matches": (data or {}).get("id") == DEEPWIKI_ID}
    return {"nonempty_content": bool((data or {}).get("content"))}


def evaluate_native(peer, workspace, tokenizer):
    config = workspace / "native.json"
    config.write_text(json.dumps({"providers": {"deepwiki": DEEPWIKI_PROVIDER}}), encoding="utf-8")
    requests = [{"action": "list", "provider": "deepwiki"}, {"action": "describe", "tool": DEEPWIKI_ID},
                {"action": "call", "tool": DEEPWIKI_ID, "args": {"repoName": "vuejs/core"}}]
    proc = subprocess.run([str(peer.resolve()), "-config", str(config), "-timeout", "45s"], cwd=workspace,
                          input="".join(json.dumps(where) + "\n" for where in requests),
                          capture_output=True, encoding="utf-8", timeout=150, check=True)
    rows = []
    for request, line in zip(requests, proc.stdout.splitlines(), strict=True):
        reply = json.loads(line)
        action = request["action"]
        rows.append({"name": f"DeepWiki {action}", "ok": reply["ok"], "code": reply.get("code"),
                     "bytes": len(line.encode("utf-8")), "tokens": len(tokenizer.encode_ordinary(line)),
                     **deepwiki_observation(action, reply.get("data"))})
    return rows


def main():
    import tiktoken

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline", type=Path, required=True)
    parser.add_argument("--candidate", type=Path, required=True)
    parser.add_argument("--workspace", type=Path, required=True)
    parser.add_argument("--native", type=Path, help="Optional benchmark MCP peer built with the official Go SDK")
    options = parser.parse_args()
    workspace = options.workspace.resolve()
    workspace.mkdir()
    os.environ.setdefault("TIKTOKEN_CACHE_DIR", str(workspace / "token-cache"))
    tokenizer = tiktoken.get_encoding("o200k_base")
    with ThreadPoolExecutor(max_workers=5) as pool:
        downloaded = list(pool.map(lambda item: download(workspace, *item), SPECS.items()))
    paths = {name: path for name, path, _ in downloaded}
    with ThreadPoolExecutor(max_workers=3) as pool:
        baseline = pool.submit(evaluate, options.baseline, workspace / "baseline", paths, tokenizer)
        candidate = pool.submit(evaluate, options.candidate, workspace / "candidate", paths, tokenizer)
        native = pool.submit(evaluate_native, options.native, workspace, tokenizer) if options.native else None
        print(json.dumps({"encoding": "o200k_base", "sources": {n: data for n, _, data in downloaded},
                          "baseline": baseline.result(), "candidate": candidate.result(),
                          "native_sdk": native.result() if native else None}, indent=2))


if __name__ == "__main__":
    main()
