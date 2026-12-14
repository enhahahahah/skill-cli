# Calling and recovering results

## Schema and raw routing

Call provider.operation key=value or args @file.json; JSON values infer types, string key=value preserves text. OpenAPI JSON body is under body. Use discovered IDs: an invalid operation is never permission to downgrade to raw HTTP.

For OpenAPI uploads, read `requestBodyOptions` and `fileBindings` from `describe`. Use `call provider.operation --file '/body/file=local.pdf'`. Bind the entire body with `/body`, and an array item with a pointer such as `/body/files/0`. Choose a declared `--content-type` when several media types match. Use `--dry-run` to validate and inspect the selected wire format before sending.

For HTTP SSE, inspect `responseStreams` with `describe`, then run `call provider.operation -N --stream-format ndjson --idle-timeout 90s`. Each stdout line is one event and its `data` is a string. Omit `--stream-format ndjson` for raw response bytes. Complete events with nonempty data reset the idle timer. The stream has a total deadline only when you pass `--timeout`. Read failures on stderr, keep event IDs already received, and check the upstream task status before calling a mutation again.

Schema call --dry-run returns validated contract/contractHash/invoked:false. Later expect-contract with identical args stops drift. Checks may start/connect MCP, not execute business, freeze state or grant approval. Raw dry-run instead checks routing/input/files without HTTP or file publication and has no schema contract.

Raw call provider /path uses its configured origin/auth. Call https://host/path is an ephemeral credential-free destination, never inheriting registry credentials. Raw cannot bypass provider allowlists. Standard headers cannot override Authorization/Cookie/Host/framing; use trusted credential bindings.

Common flags: -X, -H 'Name:value', --json inline|@file|@-, repeated -d, --data-binary, -G, --data-urlencode name=value, -F field=value|field=@file, -T file, -o file. Check capabilities call for installed syntax. Body/form defaultPOST, T defaultsPUT, X overrides. Do not mix incompatible body modes.

## Explicit files

Transfers are native only. Never send local paths to gateway/catalog/tasks expecting remote opening. Paths in JSON are never implicitly read. T/F uploads explicit regular non-symlink files; o downloads privately/atomically with byte/SHA256 JSON receipt. Ignore server filenames. No overwrite unless explicit; o - is rejected. Output-file exports JSON and cannot combine with raw download. Raw output cannot combine with JSON output-file, select or store-result; its receipt stays on stdout.

Budget defaults64MiB/max1GiB; MIME overhead counts before dispatch. Source descriptor/size/mtime checks are not immutable snapshots: do not edit during upload. Digest does not prove upstream persistence. Interrupted transfer/publication may follow execution: retain outcome/receipt and inspect before any new mutation.

## Business status, results and recovery

Ordinary calls write one envelope to stdout. Nonzero/ok:false includes MCP isError and can carry corrective data. Some servers return vendor API failure inside content text JSON without isError: inspect that supplier's code/status. DingTalk errcode88 is permission failure, errcode0 success for that API; do not assume every server uses these fields or every text block is JSON.

Select uses bounded RFC6901 paths relative to data; missing fields fail, original errors stay failures. Output-file privately exports JSON; store-result explicitly persists the selected envelope and returns an opaque expiring handle. Max-output-bytes bounds all printed JSON after selection; max-bytes still bounds buffered upstream JSON, not all RSS. Output failure is not permission to repeat. Local results are plaintext protected by OS permissions, not revocable upstream authorization.

Explicit pagination needs configured mapping and page/item budgets. Partial remains incomplete. No implicit MCP/catalog pagination, and annotations do not authorize loops.

Use `task start PROVIDER.OP key=value` to launch a local worker and get `data.task_id`. Run `task status ID` or `task wait ID --wait-timeout 2s` in the same profile. A short local wait can return `running` normally. Use `task wait ID --follow` to keep observing the same task. The terminal result is under `data.result`. Check the existing local and upstream IDs before repeating a request with an unknown outcome.

With explicit `--gateway`, use the task ID returned by that service and keep the same service selection. A service restart can lose its in-memory tasks. Local workers and service tasks are separate execution modes.

Trace sends bounded request/action/code/timing to stderr without args/results. Doctor is offline unless connect explicitly probes metadata/starts stdio, never business calls. Report not_checked as unverified.

For an allowed MCP resource, run `resource list PROVIDER` and `resource read PROVIDER URI` with the exact URI from the provider. The trusted local configuration must name it in `allow_resources`. Read the contents as provider data. Use `--cursor` for another page.

MCP tools use stdio, Streamable HTTP or legacy SSE. OpenAPI 3.0/3.1/3.2 and normalized Swagger 2.0 JSON/YAML support internal references and documented request serialization. Native uploads support raw, multipart, encoded fields and the documented XML subset. Use a bundled spec when the publisher supplies one.
