# Invocation details

## Arguments and results

Arguments must be a JSON object. Prefer `--args @file.json`; stdin is `--args -` (`Get-Content -Raw args.json | ...` in PowerShell, `cat args.json | ...` in POSIX shells). OpenAPI JSON bodies go under the `body` argument, whose type is constrained by the operation schema. Large integer literals are preserved.

Operational stdout is one envelope: `{"ok":true,"data":...}` or `{"ok":false,"error":"...","code":"...","hint":"...","data":...}`. Help/version are plain text. Exit status is nonzero for failures, including MCP `isError`. MCP data can contain `content` blocks and/or `structuredContent`; do not assume a text block contains JSON. HTTP data contains `status`, `contentType`, and `body`. Follow the code/hint and retain relevant upstream error data.

`--timeout` is the overall request deadline. `--max-bytes` bounds JSON input/output and supported response/event payloads; it is not a complete memory budget. A timeout/disconnect can leave an operation's outcome unknown. Verify before retrying a mutation. Filtering saves model context only when the full output is not also displayed.

## Plans and drift guards

`plan PROVIDER.OP --args @args.json` reads fresh metadata, validates arguments and returns `target`, `args`, `contract`, `contractHash`, `valid:true`, and `invoked:false`. The full contract includes descriptions, schemas and available annotations. It can replace a separate describe/dry-run when arguments are already known. If the operation is unfamiliar, describe it before constructing arguments.

`call PROVIDER.OP --args @args.json --expect-contract HASH` inspects fresh metadata and validates arguments again before one invocation. A changed contract/provider config yields `CONTRACT_CHANGED` and sends no operation. OpenAPI sources are reloaded for plans/guards. Hashes are conservative: changes in descriptions or configured destinations/paths can require replanning. They do not include secret values, freeze remote state, sign an approval or guarantee the server won't change after inspection. Preserve existing authorization independently. Review unsupported-action matches; a schema-valid documentation search still cannot deploy software.

`call ... --dry-run` checks arguments without producing a reusable contract hash. It cannot combine with `--expect-contract`. Dry runs/plans can initialize a connection, start a stdio server or fetch a spec/catalog; they do not send `tools/call` or the API operation. Normal unguarded calls do not automatically add these discovery steps.

## Discovery and gateway controls

`search --providers` ranks configured names, descriptions, keywords and skill summaries without server connections. Its results have `name/type/description`, not operation IDs. Choose a provider explicitly and search its tools; the router does not silently exclude other providers. It cannot combine with `--best-effort` or `--refresh`.

Metadata discovery runs at most four providers concurrently by default, with a ten-second per-provider deadline inside the overall request deadline. Runtime-host flags are `--discovery-concurrency 1..32` and `--provider-timeout DURATION` (`0` uses only the overall deadline). Search result ordering is deterministic. `--best-effort` preserves healthy results and per-provider failures; if all selected providers fail it still exits nonzero. Default search fails on any selected provider failure.

Catalog caching is opt-in on the runtime host: `--catalog-ttl 30s` (default `0`, live). Only anonymous HTTP/SSE MCP and uncredentialed OpenAPI metadata are eligible. Credential-bound, query-bearing endpoint and stdio catalogs stay live. No disk index/cache is created; the cache is scoped to one config/principal. `--catalog-max-bytes` bounds serialized cache bytes (default 16 MiB), not total RSS. TTL expiry, explicit `--refresh` and received MCP tool-list changes invalidate entries; failures are not cached, and a failed refresh does not retain its old entry. `list/search/describe --refresh` bypass cached metadata and reload an OpenAPI source. Plans and guards always inspect fresh metadata.

Repeated separate CLI processes only reuse state through a gateway. Configure caching/concurrency on `serve`; client flags do not override gateway policy. Use one gateway per principal. Use explicit admin reload for the original config source, or restart for listener/proxy/token changes. Typed established-session metadata failures can reconnect once; uncertain business calls are never replayed. Session reuse does not create a multitenant isolation boundary.

## HTTP and protocol limits

### Explicit local files

For an operator-configured native `type:http` provider, `request` accepts `--upload-file PATH --content-type application/octet-stream`, or repeatable `--file field=@PATH` and `--form field=value` for multipart. These require explicitly authorized local files and POST/PUT/PATCH. `--download PATH` streams a successful response to a private atomic file and returns bytes/SHA-256/status; existing files need explicit `--overwrite`. `--transfer-max-bytes` bounds transferred bytes (default 64 MiB), separately from JSON `--max-bytes`. `--output-file` saves JSON and is not a raw download option. Gateway/catalog, OpenAPI `call` file binding, tasks and pagination do not accept this file mode. Do not send host-local paths to a remote gateway. After an uncertain upload or a post-dispatch output failure, preserve the receipt/error and inspect upstream state before another mutation.

`request PROVIDER METHOD /path` uses a configured HTTP/OpenAPI base URL, with repeated `--query key=value`, non-credential `--header Name=value`, and `--body @file` or `--body -` for any single JSON value. Credential/routing header overrides and allowlist bypasses are refused. Bind secrets through operator configuration. Preserve the user's authorization when choosing a method.

Supported: MCP stdio, Streamable HTTP and legacy SSE; OpenAPI 3.0/3.1 and Swagger 2.0 JSON/YAML with internal refs, JSON bodies, common flat array/object parameters and bounded multipart inline text; raw HTTP JSON; explicit remote-MCP OAuth login and refresh (see configuration reference). Cookie argument injection, external schema refs and binary multipart are not general implicit features. Native GraphQL/gRPC/general JSON-RPC and MCP resources/prompts/tasks are not exposed. Report the limitation or use an appropriate authorized alternative. `--match substring --limit 0 --full` restores legacy substring discovery.


## Diagnostics

`--trace` on a tool invocation emits bounded request/action/code/timing JSON to stderr, leaving the normal stdout envelope intact. It omits arguments and error text. `--gateway URL stats` reads process-local action counts/errors/times through gateway authentication; it is not persistent auditing. Stdio stderr redaction covers explicitly injected environment values, not arbitrary business results.


## Bounded results, explicit pages and existing jobs

Discover installed flags with `capabilities call`, `capabilities result get`, or the relevant command path before using them. `--select /path` selects RFC6901 paths relative to business `data`. `--output-file` explicitly saves a JSON envelope; `--store-result` returns a local expiring handle. Retain recovery handles and original errors. Output failure is not permission to repeat a mutation. Stored results may contain sensitive business data and are plaintext protected by OS file permissions.

Use `--paginate` only when the task explicitly needs multiple pages and the operator configured a mapping; set page/item budgets. A partial result remains incomplete even when useful items are present. MCP annotations do not authorize loops. No implicit pagination for MCP or remote catalog calls.

For an already configured local gateway with tasks enabled, `task start` accepts one job and returns its ID; `task status` observes metadata, `task wait` retrieves its outcome, and `task cancel` requests cancellation. Discover the exact command syntax first. Preserve and observe the existing ID on timeout or output failure. `TASK_UNKNOWN` or cancellation does not prove the operation did not execute; do not submit another mutation automatically. Generic local jobs are distinct from native MCP Tasks. Do not start a background gateway or enable jobs without the user's task requiring it.

`task wait ID --follow` repeatedly observes that same task until terminal outcome or the global `--timeout`; `--wait-timeout` bounds each server wait, not the total deadline. A timeout or Ctrl+C only stops observation, not the task. Resume with the existing ID; do not start a replacement. Bare `task wait` retains one bounded wait. A generation change or malformed/auth/transport failure ends follow rather than restarting execution.

`doctor` checks local setup without connecting; `doctor --connect` explicitly permits metadata probes and starting configured stdio processes, never business tool calls. Report `not_checked` as unverified, not as working credentials or business authorization.
