# Discovery runtime: parallelism, catalog reuse and plans

Measured **2026-12-01**, Windows amd64, Go 1.25.0. [Raw observations and source hashes](artifacts/discovery-runtime.json), [runner](discovery_runtime.py), [usage and limits](../docs/discovery-and-plans.md).

These measurements describe the implementation merged in `9801772`. Subsequent OAuth, output-format and skill updates have not been rebenchmarked here; the skill token counts below are historical snapshots, not counts of the current entrypoint.

This is a **controlled local metadata benchmark**, not Internet latency, native-MCP transport speed, final agent accuracy or billed LLM cost. No external tool operation or model request was executed.

## Fixture and comparison

All modes use the same frozen 46-operation catalog from ten MCP servers plus two OpenAPI sources. The replay exposes all 12 source catalogs as local MCP endpoints; it does not measure live REST invocation or OpenAPI spec download performance. The fixture injects **40 ms per `tools/list`** to make discovery work visible and counts actual catalog requests/concurrency. Every query asks for `documentation`, returning the same ordered top three tools. A native official-SDK peer returned the same IDs as a correctness control, not a speed comparison.

Each mode has one first request and **eight repeats**. Every request launches a real CLI process. Direct repeats create fresh runtimes and connections; gateway repeats reuse sessions. A provider-only query is measured separately. Token counts use canonical JSON and `o200k_base`, not API-reported usage.

| Mode | First request | Repeat P50 | Repeat P95 | `tools/list` per repeat | Observed peak list concurrency |
| --- | ---: | ---: | ---: | ---: | ---: |
| Direct CLI, sequential/live | 878.1 ms | 669.6 ms | 683.7 ms | 12 | 1 |
| Direct CLI, four providers/live | 267.1 ms | 263.5 ms | 273.6 ms | 12 | 4 |
| Gateway, sequential/live | 704.3 ms | 611.4 ms | 622.7 ms | 12 | 1 |
| Gateway, four providers/live | 283.1 ms | 232.6 ms | 238.4 ms | 12 | 4 |
| Gateway, four providers/60s cache | 288.6 ms | 100.2 ms | 103.2 ms | **0** | 4 during warm-up |

The cached gateway's repeat P50 was **6.1× faster / 83.6% lower** than the sequential live gateway in this fixture. Parallel discovery alone reduced live gateway P50 from 611.4 to 232.6 ms. These ratios depend on the injected delay, machine and corpus. They are not a prediction for production providers. The first cached request still performed 12 catalog fetches. Eight warm repeats performed zero additional lists; explicit `--refresh` performed **12** again. No cache speedup is expected from separate one-shot processes without a shared runtime.

The output was **187 tokens in every mode**, with identical IDs/order. Caching removes provider network work, not model-visible output. The local search index is still rebuilt from the selected catalogs; this benchmark does not establish index scalability for 10,000 real tools.

Provider-only search for `framework` returned Astro and Nuxt summaries with **zero provider RPCs**, using **56 response tokens**. It is a different query/result shape, not a same-task token-savings comparison. Adding a routing step can increase model-visible tokens; its value is avoiding unnecessary connections/catalogs and helping choose a provider explicitly.

## Skill bootstrap

The reusable skill entrypoint was reduced from **1,311 to 723 tokens**, a **44.9% reduction** with `o200k_base`. The parent entrypoint is the version in commit `fa53975`; counts include frontmatter. Detailed credential setup and invocation/cache/HTTP guidance live in supporting references, loaded only when needed. If an agent reads those references, their tokens must also enter workflow accounting. This is a fixed instruction-component reduction, not a measured reduction in billed conversation cost.

The older 80-task [retrieval results](RESULTS-10.md) remain a separate historical experiment. No new model-selection precision/recall or dollar cost is claimed here. In particular, the earlier unsupported-action problem is not declared solved by faster discovery or a schema-valid plan.

## Correctness and isolation checks

Unit/integration coverage verifies:

- A runtime-wide discovery bound across simultaneous requests, and independent provider initialization without one global network lock.
- TTL expiry, manual refresh, MCP list-change notifications, invalidation during fetch, and no retained cache entry after a failed refresh.
- Coalescing of concurrent public-catalog misses; defensive ownership of returned maps; serialized cache byte limits and eviction.
- No catalog caching for explicit credentials, query-bearing endpoints or stdio; actual private MCP metadata changes when the configured credential value changes.
- Persistent HTTP/SSE sessions survive cancellation of the original completed discovery request; runtime shutdown cancels ongoing discovery.
- Plans and dry runs send no operation, malformed/denied requests fail before connection, and guarded calls stop changed MCP descriptions, OpenAPI schemas and configured destinations.
- OpenAPI expiry/refresh reloads describe data; a failed source reload retires the old mapper instead of silently falling back to it.

The compiled smoke suite now has **51 cases**, including provider routing, plans, guarded calls, cache refresh and gateway behavior. The Python benchmark harness has **13 tests**. Go tests and Linux race checks also passed locally; CI exercises Linux, macOS and Windows. Synthetic environment/keyring credential checks remain separate and use no real provider account.

Caching is opt-in, memory-only and scoped to one immutable config/principal. Private catalogs deliberately stay live; do not rebind a persistent session to another account and expect isolation. Restart on account/config changes. The serialized byte budget does not bound total RSS, and cache invalidation cannot make a remote contract check atomic with execution. Guards are drift checks, not approvals or a guarantee that a tool fulfills the user's intent.

## Reproduce

Build `bin/skill-cli`, `bin/mcp-peer` and `bin/demo-server` (`.exe` on Windows), and install the benchmark requirements. The optional tokenizer can require its encoding asset on first use; it is not a dependency of the Go CLI.

```sh
python benchmarks/discovery_runtime.py --delay-ms 40 --repeats 8
python -m unittest discover -s benchmarks -p 'test_*.py' -v
python scripts/smoke.py
go test ./...
go test -race ./...
```

The runner uses frozen provider data, with no live provider/model calls. Mode order is fixed and the sample is small; P95 is the recorded order statistic, not a confidence interval. Windows process startup and OS cache effects are included. Use randomized longer trials, representative catalog sizes, real provider timing, faults and independent agent tasks before extrapolating these results.
