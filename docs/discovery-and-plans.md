# Local discovery and guarded calls

Install a service with `import SOURCE [--name NAME]`. Normal commands read the selected profile's registry. Explicit `--config FILE` is isolated, never merged or an implicit installation. There is no missing-provider remote fallback.

```sh
skill-cli search "framework documentation" --providers --limit 3
skill-cli search "routing examples" --provider docs --limit 3
skill-cli describe docs
skill-cli describe docs.search
```

Installed provider records contain definitions/source and eligible public Capability metadata. OpenAPI snapshots persist locally; credential/header/query/private-source catalogs require live discovery and are not guaranteed offline. Provider search needs no server; tool search/describe uses persistable metadata when available. Explicit refresh checks current metadata; reimport explicitly to update a spec. A failed refresh does not become success via stale fallback.

BM25 is implemented in Go with identifier splitting, bounded Chinese fragments and configured one-pass terminology aliases. No SQLite/model/search service is needed. Candidates are lexical evidence, not business authority. Missing names yield bounded suggestions, not automatic execution. Best-effort retains items/completeness/failures; a failed provider is not a negative search result.

```sh
skill-cli --config examples/demo.json call demo.add a=2 b=3 --dry-run
skill-cli --config examples/demo.json call demo.add a=2 b=3 --expect-contract sha256:REPLACE_WITH_RETURNED_HASH
```

Schema dry-run returns full contract/contractHash/valid/invoked:false after checking arguments. It may initialize MCP but sends no business operation. Guarded calls inspect the contract again and reject drift before one invocation. Description, destination and binding changes may invalidate the hash. It does not sign approval, authorize arguments, freeze upstream state or include secret values.

Raw HTTP uses `call provider /path` or `call URL`. It has no schema contract; raw dry-run only checks routing/input/files, without HTTP or file publication. Incorrect schema IDs do not downgrade to raw HTTP.

An established MCP metadata session may be recreated once after typed connection loss, within the existing deadline. Business calls are never replayed. Runtime-host discovery concurrency/timeouts and optional memory caches remain bounded. A trusted optional serve retains sessions; explicit admin reload swaps Runtime generation while old requests drain. Thin-client settings do not mutate a running gateway. See the [manual](usage.zh-CN.md) for source/identity, refresh, OAuth and task boundaries.
