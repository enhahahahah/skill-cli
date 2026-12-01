# Discovery, caching and guarded call plans

This update adds bounded parallel metadata discovery, optional public catalog caching, provider routing without connections and validated plans with contract drift checks. It does not add semantic action classification or automatic mutation retries. A subsequent [OAuth implementation](oauth.md) adds explicit login and refresh; OAuth catalogs remain excluded from caching.

## Find a provider before loading its catalog

```sh
skill-cli --config benchmarks/public.json search "framework documentation" --providers --limit 3
skill-cli --config benchmarks/public.json search "routing examples" --provider astro --limit 3
skill-cli --config benchmarks/public.json describe astro.search_astro_docs
```

Provider routing reads the configured name, description, keywords and skill summaries. It opens no servers and does not resolve credentials. Results have `name`, `type` and `description`, rather than operation IDs. It suggests providers; it does not silently eliminate other providers from future searches. Use a meaningful query, inspect the candidates and expand the search when necessary. A keyword match does not prove that an operation performs the requested action.

`--providers` cannot combine with `--best-effort` or `--refresh`, which apply to remote tool discovery. Normal `list` remains a connection-free provider inventory. Tool search still defaults to ten candidates; `--limit 3` is a useful starting point, not a new universal accuracy threshold.

## Bound discovery work

The CLI discovers at most **four providers concurrently** by default. The bound applies across metadata requests sharing a runtime; connections to different providers are initialized independently, without holding one global network lock. Results and failure selection stay deterministic despite completion order. A normal call without a contract guard still invokes once and does not acquire an extra catalog for validation.

```sh
skill-cli --config providers.json --discovery-concurrency 4 --provider-timeout 5s search "documentation" --best-effort
```

`--discovery-concurrency` accepts 1-32. `--provider-timeout` bounds each provider's metadata work, including queueing and connection/catalog acquisition, inside the overall `--timeout`. It defaults to ten seconds; `0` uses only the overall deadline. Set concurrency to `1` and provider timeout to `0` for the earlier sequential/overall-deadline behavior. The library's default per-provider timeout is zero unless supplied in `RuntimeOptions`; the CLI supplies its ten-second default. Native keyring dialogs cannot be cancelled by a request deadline; unattended hosts need the noninteractive setup described in the credential guide.

`--best-effort` returns `data.items`, `data.complete`, and `data.failures`. A slow or inaccessible provider can be reported separately while healthy results remain available. If every selected provider fails, the command still exits nonzero. Default search returns an array and fails on any selected provider error. An incomplete catalog cannot establish that no suitable capability exists.

## Reuse public catalogs in a gateway

With a gateway token already configured as described in the README:

```sh
skill-cli --config providers.json --catalog-ttl 30s --catalog-max-bytes 16777216 --discovery-concurrency 4 serve
skill-cli --gateway http://127.0.0.1:7331 search "documentation" --limit 3
skill-cli --gateway http://127.0.0.1:7331 search "documentation" --limit 3 --refresh
```

Caching is **off by default** (`--catalog-ttl 0`). A gateway retains eligible metadata between separate CLI processes; one-shot processes do not share a disk cache. Runtime-host flags configure gateway policy; client copies of those flags do not override it.

Eligible catalogs are anonymous MCP over HTTP/SSE and uncredentialed OpenAPI. Explicit credential bindings, stdio providers and query-bearing provider endpoints are excluded. This deliberately trades private-catalog speed for avoiding reuse across dynamically changed credential values. Each runtime still belongs to one immutable config and one principal; change accounts/configs by starting a new runtime. A live upstream session can retain an authentication context independently of this cache policy.

Cache entries expire by TTL and are removed on received MCP tool-list change notifications. Concurrent misses for a provider are serialized and reuse a newly filled entry. Failed fetches are not cached; explicit refresh invalidates the previous entry before fetching, so a failed refresh does not silently retain its old data. Notifications arriving during a fetch prevent that response from being published as a fresh cache entry. Notifications cannot make metadata inspection atomic with remote server changes; use a guarded plan when drift checks matter.

`--catalog-max-bytes` bounds total serialized cached JSON, default 16 MiB. Earliest-expiring entries are evicted when needed; an oversized entry is not stored. This is not a peak RSS limit: decoding, indexing, SDK state and simultaneous responses consume additional memory. Entries hold metadata, never credential values or invocation results, and are not written to disk. Returned maps cannot mutate a stored entry.

`list PROVIDER --refresh`, `search ... --refresh`, and `describe ID --refresh` bypass the cache. OpenAPI source documents are reloaded on refresh and on enabled-cache expiry; the loaded operation mapper is replaced with an immutable new instance. Already-running operations retain their original mapper. Public metadata can remain visible until TTL expiry or notification; an ordinary cached result is not a connectivity/readiness check.

## Plan, inspect and guard an invocation

```sh
skill-cli --config examples/demo.json plan demo.add --args @args.json
skill-cli --config examples/demo.json call demo.add --args @args.json --expect-contract sha256:DIGEST_FROM_PLAN
```

Use the complete digest from the plan; `DIGEST_FROM_PLAN` is a placeholder. A PowerShell example, with the local demo server running:

```powershell
$cli = ".\bin\skill-cli.exe"
$json = '{"a":2,"b":3}'
$plan = $json | & $cli --config examples/demo.json plan demo.add --args - | ConvertFrom-Json
if (-not $plan.ok) { throw $plan.error }
$json | & $cli --config examples/demo.json call $plan.data.target --args - --expect-contract $plan.data.contractHash
```

`plan` always reads fresh metadata, validates the supplied arguments and returns:

```json
{
  "ok": true,
  "data": {
    "target": "demo.add",
    "args": {"a":2,"b":3},
    "contractHash": "sha256:...",
    "contract": {"id":"demo.add","protocol":"mcp","description":"...","inputSchema":{}},
    "valid": true,
    "invoked": false
  }
}
```

The contract is returned in full, including available descriptions, input/output schemas and annotations. OpenAPI describe now includes both its summary and full description. Review whether the tool performs the user's requested action; valid arguments for a documentation search do not turn it into a deployment operation. Read `describe` first when arguments are unfamiliar; a plan is useful when arguments are already known and a reusable drift check is needed.

`call --expect-contract HASH` fetches fresh metadata again, compares the contract/provider-config digest, validates arguments and then invokes **once**. On mismatch it returns `CONTRACT_CHANGED` without sending the operation. Plans and guarded calls reload OpenAPI sources and use the matching mapper. Ordinary unguarded calls keep their existing invocation behavior. `--dry-run` remains available for argument checking without a reusable digest, and cannot combine with `--expect-contract`.

The SHA-256 digest includes the operation contract and configured provider identity/bindings, not resolved secret values. Key ordering and optional nil metadata do not create a cache-dependent digest; meaningful schema null values are preserved. It is deliberately conservative: description edits, destination changes, and resolved configuration path changes can require replanning. It is **not** a signed approval, an account/scope assertion, an argument-set authorization or a transaction lock on the remote server. The server can change after inspection. Existing allowlists and user authorization remain independently required; callers can always create a new plan, so this is drift detection rather than an approval gate.

Dry runs, describes and plans may initialize connections, start a configured stdio process or fetch a spec/catalog. They do not send the tool/API operation. New SSE connections now live for the runtime rather than the first discovery request, so cancelling a completed discovery request does not destroy the retained session. Shutdown cancels connections and in-progress discovery; no automatic reconnect or mutation replay is added.

## Validation and remaining work

Tests cover bounded concurrency across simultaneous requests, parallel initialization, per-provider timeouts, coalesced misses, TTL/refresh/notification invalidation, failed refresh, cache ownership/byte limits, private credential changes, persistent HTTP/SSE session lifetime, source reloads, full contract hashes, malformed plans/guards and pre-connection allowlist enforcement. Compiled CLI checks cover the same plan/guard/routing commands through a gateway.

See the [controlled discovery measurements](../benchmarks/DISCOVERY-RESULTS.md). These changes do not establish improved final agent precision, automatic rejection of unsupported actions or lower billed LLM cost. Semantic verification, output projection and independent model evaluation remain separate work. See [OAuth login](oauth.md) for the subsequent authentication work.

## Session recovery and local configuration reload

An established MCP session that fails a metadata read with a typed connection/session loss is retired and recreated once within the original deadline. Initial connection failures, authentication, rate limits, tool errors and cancellation are not retried by Runtime. Business calls are never replayed; CONNECTION_LOST means the outcome may be unknown. Inspect/plan detects session generation changes and requires reinspection rather than pairing old schemas with a new connection. Retired provider leases allow concurrent calls to finish before the old session closes.

The loopback gateway enables `POST /v1/admin/reload` only when `SKILL_CLI_GATEWAY_ADMIN_TOKEN` is set to a distinct random token of at least 24 characters. Keep it outside the agent environment. An administrator runs `skill-cli --gateway http://127.0.0.1:7331 gateway reload` after editing the SAME configuration source selected at server startup. Requests cannot select a source or submit configuration. Parsing failure retains the previous runtime. Success atomically selects a new lazy runtime for new requests; existing requests drain on the old generation before its sessions close. The invocation token cannot authorize reload. Listener, proxy, timeouts and tokens require restarting the gateway. This endpoint is independent of the remote plugin catalog APIs.
