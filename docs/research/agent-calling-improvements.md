# Improving agent calls to skill-cli

Research and implementation review: **2026-11-30**. This report separates shipped changes, proposed work, and evidence needed to judge them. No new model inference or paid API benchmark was run.

**2026-12-01 follow-up:** [discovery and plans](../discovery-and-plans.md) now implements bounded parallel discovery, opt-in public catalog caching, provider routing, validated plans/contract guards, and a shorter skill entrypoint. The original priority table below records the November 30 assessment; the [new measurements](../../benchmarks/DISCOVERY-RESULTS.md) describe the follow-up without claiming new LLM accuracy results.

## What the existing measurements say

The [80-task pilot](../../benchmarks/RESULTS-10.md) has 46 operations from ten MCP servers and two OpenAPI sources. Full-request top-three retrieval found 71/73 required tool occurrences; top five found 72/73. Both top five and top ten reached 98.63% recall, but their mean response sizes were 224.7 and 444.4 tokens. The first result had 71.25% candidate precision across all 80 requests. All 11 unsupported-action prompts still returned candidates.

These observations suggest spending effort on candidate verification and correct execution, rather than just increasing recall or loading more candidates. Start with three candidates and expand to five or ten when needed; this is an agent strategy, not a tuned new global default. The CLI default remains ten. Short listings and local lexical search remain useful; they do not establish that a tool can perform an action merely because its description mentions the topic.

The pilot counts 1,064 tokens for the previous skill entrypoint, with a 1,542-token CLI bootstrap. A local replay search took about 256 ms P50 including startup and 12 provider connections. These are baseline observations, not measured performance of the new commands. Native MCP with the same ranker matched CLI order for 160 query pairs: the interface alone does not explain retrieval quality.

## Prioritized improvements

Priorities are implementation recommendations derived from this repository and the sources below, not benchmarked estimates of accuracy gains.

| Priority | Improvement | Why it helps an agent | State / acceptance criterion |
| --- | --- | --- | --- |
| P0 | Named credential references and readiness checks | Separates credential setup from operation arguments; lets the agent diagnose missing access without seeing tokens | **Implemented:** OS keyring, env, command sources; redacted status; rotation and local deletion |
| P0 | Validate arguments before invoking | Finds schema errors before a mutation or a wasted remote call | **Implemented:** `call --dry-run`, for MCP and OpenAPI, including large integer inputs; zero tool/API operations in tests |
| P0 | Explicit partial discovery | A private or unavailable service should not hide healthy public tools | **Implemented, opt-in:** `search --best-effort`; completeness and per-provider failure codes; all-failed search exits nonzero |
| P0 | Better unsupported-action rejection | The current 0/11 negative abstention result is the largest observed quality gap | **Next:** inspect full contracts for top candidates; distinguish operation effects from documentation topics; independently label unsupported actions and measure final selection |
| P1 | Schema-bound plans and trusted examples | Exact operation IDs, realistic argument examples and schema hashes reduce guessing and stale long-lived scripts | **Proposed:** return a plan that can be reviewed and validated; schema mismatch must fail before invocation; examples must not invent required values |
| P1 | Catalog cache and bounded parallel discovery | Avoid repeatedly paying discovery and connection costs across every provider | **Proposed:** per-principal/provider/config catalog cache, TTL plus list-change invalidation, bounded concurrency, individual time budgets; benchmark fault recovery and P95 |
| P1 | Provider routing before tool enumeration | Provider descriptions already exist without connections | **Proposed:** an explicit provider-search mode; select likely providers before fetching tool catalogs; never silently exclude others as a correctness guarantee |
| P1 | Output projection and file/result references | Large intermediate results otherwise re-enter model context | **Proposed:** deterministic JSON selection and file output with count/truncation metadata; measure model-visible tokens, not just bytes written to disk |
| P1 | A shorter skill bootstrap with focused references | The old 1,064-token entrypoint is significant next to a 225-token search response | **Proposed:** keep the essential loop in the entrypoint, load protocol/auth details only as needed; rerun complete token accounting before claiming savings |
| P1 | Operation-specific local diagnostics | Distinguishes missing credentials, malformed config, no match, denied operation and upstream failure | **Partly shipped:** stable error codes, recovery hints, `auth status`; **next:** a bounded `doctor` command for commands/specs/connectivity without invoking tools |
| P2 | Native OAuth onboarding and refresh | Many private MCP endpoints require delegated authorization rather than a pre-existing token | **Proposed:** current-spec discovery, PKCE, registration, issuer/resource checks, refresh locking and token rotation; do not treat access-token storage as OAuth compliance |
| P2 | Bounded batch/code workflows | Avoid many model round trips for loops, conditionals and filtering | **Proposed:** JSONL or a typed client through the trusted gateway, with per-call outcomes and cancellation; maintain authorization on every call |
| P2 | Execution IDs and provider-supported idempotency | A timeout after a mutation can cause accidental duplicate work | **Proposed:** track started/completed/unknown outcomes and pass idempotency keys only where actually supported; no automatic mutation replay |
| P2 | Independent execution-and-answer evaluation | Retrieval relevance is different from choosing, calling and interpreting the correct tool | **Proposed:** independently labeled holdout, alternative valid tool sets, typed argument checks, grounded output facts, expired credentials, partial availability and provider-reported token usage |

## Why these directions

[Anthropic's advanced tool-use work](https://www.anthropic.com/research/advanced-tool-use) motivates on-demand discovery, programmatic composition and realistic usage examples. These are complementary: smaller catalogs alone do not eliminate wrong-tool or wrong-argument errors. We use this as architectural evidence, not as a transferable benchmark result for skill-cli.

[Cloudflare Code Mode](https://blog.cloudflare.com/code-mode-mcp/) illustrates search plus execution over a large API catalog. The useful implication for skill-cli is to keep discovery separate from code-side composition and filtering. A CLI that prints a full unfiltered result into the conversation still consumes those tokens; output-file support would help only when the full output is not also shown to the model.

The [MCP tools specification](https://modelcontextprotocol.io/specification/2025-11-25/server/tools) defines discoverable input/output schemas and list-change notifications, while warning that annotations must be treated as untrusted unless their source is trusted. A future “read-only” filter must therefore use trusted operator policy for enforcement. A schema-valid argument object proves neither business correctness nor permission to execute.

[mcpc](https://github.com/apify/mcpc) is a useful reference for persistent sessions, comprehensive OAuth and authenticated proxies. [UXC](https://github.com/holon-run/uxc) is a useful reference for multi-protocol invocation. Their features do not make skill-cli automatically conformant; future protocol/auth work still needs independent fixtures and negative tests.

## Credential design shipped in this change

The [credential guide](../credentials.md) gives complete examples. This change intentionally supports already-provisioned tokens and integration with an existing secret manager, rather than implementing a partial browser OAuth flow and claiming broad private-server support.

| Concern | Implemented behavior |
| --- | --- |
| Storage | OS keyring under service `skill-cli`; no automatic plaintext file fallback |
| Headless runtime | Explicit env or secret-manager command source; no service/model download added |
| Operator configuration | Named aliases; bearer, custom-header and stdio-env destination bindings; strict source validation |
| CLI input/output | `auth set --stdin` or `--from-env`; status and deletion; no token-value argument or export command |
| Rotation | `--replace` required for an existing item; each new HTTP request re-resolves its source; no automatic call replay |
| Destination | Explicit HTTPS URL for managed HTTP bindings, with loopback HTTP fixture exception; redirects/cross-origin forwarding refused |
| External command | No implicit shell, inherited trusted-host environment, no stdin, 64 KiB result bound, ten-second execution deadline and discarded diagnostic output |
| Errors | Backend details and token values omitted; missing, unavailable, duplicate and invalid sources have machine-readable codes |
| Isolation | Gateway hosts provider credentials; credential-management commands are not remotely exposed; same-OS-user access is not an isolation boundary |
| Limits | OS store must be provisioned/unlocked; native store calls may prompt and cannot be cancelled; open streams/stdio processes retain their original authentication context |

The pinned [go-keyring adapter](https://github.com/zalando/go-keyring/releases/tag/v0.2.8) provides the platform backend. Its [documentation](https://github.com/zalando/go-keyring) describes macOS's system command and Linux Secret Service requirements. The portable store-item cap is 2,560 bytes; larger tokens can use env/command sources. We do not claim a headless Linux host has a usable OS keyring by default.

The [current MCP authorization specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization) applies OAuth to HTTP transports and uses environment credentials for stdio. Native OAuth onboarding must follow its linked authorization-server discovery, client registration and token handling requirements. A named bearer secret does not implement those flows. Future refresh support must retain target-resource and issuer validation and avoid token forwarding to unintended services.

## First-use agent workflow

1. Read `list` to choose a provider from its summary.
2. Search that provider with a meaningful request and `--limit 3`; expand if candidates are unclear.
3. Use `--best-effort` for cross-provider search when partial results are useful, and inspect `data.complete` and `data.failures` before concluding that no capability exists.
4. Read `describe` for the exact candidate, including its full instructions and schema. Reject a documentation search when the user needs an actual deployment or mutation.
5. Construct arguments in a JSON file. Use `call ID --args @file --dry-run` when argument correctness needs checking. This can start/connect to an MCP server or fetch a spec, but does not invoke the requested operation.
6. Fix missing credential sources on the trusted host with `auth status [name] --check`; readiness is not upstream scope/expiry validation.
7. Invoke once when authorized. Filter useful output in code, preserving unknown-outcome failures rather than blindly retrying a mutation.

## Validation and next measurements

New unit/integration checks cover secret-source selection, redacted backend errors, no accidental overwrite, rotation, command failure/output bounds/cancellation, ambiguous or unpinned binding rejection, HTTP and MCP HTTP/SSE/stdio authentication, partial/all-failed discovery, and dry-run non-invocation. A compiled smoke test creates and removes a random synthetic Windows credential item and authenticates only against a local fixture. It does not read real account tokens or contact a provider.

The compiled numeric dry-run test exposed that the first validator treated CLI `json.Number` inputs as strings. The implementation now uses the existing number-aware JSON Schema validator and keeps regression coverage for numeric strings, fractional values and integers above 2^53. External schema loaders are disabled to prevent hidden network/file reads during validation. MCP local validation supports draft-07 and 2020-12 schemas; OpenAPI uses its existing 3.0 mapper. No claim is made that local schema validation substitutes for provider-side checks.

The old 80-task results are preserved. Ranking behavior is unchanged; do not apply the historical skill-token count to the expanded skill instructions. Next evaluate real model-selected calls on an independently labeled corpus and report total conversation usage, availability failures, validation corrections and unknown outcomes. Candidate rejection is the first accuracy experiment to run; cache/concurrency is the first latency experiment. Neither has been declared successful merely because its design is plausible.
