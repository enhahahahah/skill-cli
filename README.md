# skill-cli

A Go CLI that gives agents one way to discover, inspect, and invoke MCP tools and HTTP APIs. Import a service once, search its local capability catalog, inspect one operation, then call it. Tool schemas stay out of the model context until needed.

[中文使用手册](docs/usage.zh-CN.md) · [离线 HTML 手册](docs/expert-guide.html) · [技术设计](docs/technical-design.zh-CN.md) · [Skill 配置目录 API](docs/skill-config-directory.zh-CN.md) · [架构与交互图](docs/architecture.html)

## Start with a service

```bash
go build -o bin/skill-cli ./cmd/skill-cli
# Add bin to PATH, or invoke ./bin/skill-cli directly.
skill-cli import https://mcp.deepwiki.com/mcp --name deepwiki
skill-cli search "repository documentation" --limit 3
skill-cli describe deepwiki
skill-cli describe deepwiki.read_wiki_structure
skill-cli call deepwiki.read_wiki_structure repoName=wolvever/skill-cli
```

Import installs into the selected profile's local registry by default. A local JSON/YAML OpenAPI or Swagger document works the same way:

```bash
skill-cli import ./examples/petstore.yaml --name pets
skill-cli list
skill-cli search "get pet" --provider pets --limit 3
skill-cli describe pets.getPet
skill-cli call pets.getPet --string id=42
```

`import SOURCE` infers the format and provider name; `--name` and `--type` make them explicit. `--out FILE` exports an isolated configuration instead of changing the installed registry. `--config FILE` selects an isolated configuration for that command; it does not merge or silently install providers. The normal workflow needs neither a default configuration-source URL nor a service that resolves missing providers remotely.

Imported specs and eligible public capability metadata persist locally; header/credential/query/private-source catalogs can require live discovery. Native search and describe use eligible local metadata without opening every server. Explicit refresh inspects current service metadata; execution still checks its input and permission boundaries. Local metadata is discovery material, not an authorization grant.

## One call interface

```bash
# MCP or OpenAPI operation: schema-aware arguments
skill-cli call demo.add a=2 b=3
skill-cli call demo.add --args @args.json
skill-cli call demo.add a=2 b=3 --dry-run
# Raw HTTP: configured provider + path, or an explicit URL
skill-cli call rest /pets/42
skill-cli call https://httpbin.org/anything --json '{"message":"hello"}'
```

Common HTTP flags follow curl spelling: `-X`, `-H`, `--json`, `-d`, `--data-binary`, `-G`, `--data-urlencode`, `-F`, `-T`, and `-o`. Inspect `skill-cli capabilities call` for the installed command contract. Raw HTTP bypasses an operation schema, not destination or credential checks. An operation allowlist disables raw calls to that provider.

Ordinary calls write one JSON envelope to stdout. HTTP streaming with `-N` writes the response stream to stdout and diagnostics to stderr. Failures exit nonzero. An MCP wrapper reporting success can still carry a service-specific business failure inside its result. Calls never automatically replay after a timeout, disconnect, or rejected authorization.

## What is included

- MCP stdio, Streamable HTTP and legacy SSE; OpenAPI 3.0/3.1/3.2 and normalized Swagger 2.0 JSON/YAML; raw HTTP.
- OpenAPI file bindings use `call provider.operation --file '/body/file=./report.pdf'`. Inspect the declared media and file fields with `describe`. See the [upload walkthrough](docs/usage.zh-CN.md#按-openapi-操作上传).
- Use `call provider.operation -N --stream-format ndjson` to read SSE one event per line. Set `--idle-timeout` to bound the gap between events. See the [SSE walkthrough](docs/usage.zh-CN.md#sse-实时响应).
- Progressive discovery with local BM25, bounded Chinese tokenization and explicit terminology aliases; no model download, database or search service.
- Local provider/spec/capability installation, isolated explicit configurations and named profiles.
- Environment/keyring/secret-manager credential references; explicit MCP and optional catalog OAuth, PKCE, device consent, refresh and revocation.
- Guarded `call --dry-run` contracts, structured errors, bounded result projection, private JSON exports and expiring result handles.
- Explicit bounded raw/multipart upload and streaming download with private atomic publication, no overwrite by default and SHA-256 receipts.
- Optional authenticated local `serve` for session reuse and explicit memory-backed tasks; observe an existing task with `task wait ID --follow`.
- Import a complete Skill Conf and its OpenAPI snapshots with `import URL --name NAME`. Installed configs enter the active profile immediately, and `--conf NAME` scopes a command to one config. The reference gateway publishes `/api/v1/skills/{name}/skillconf` and `/api/v1/providers/{name}/openapi`. Use `update` to refresh installed definitions and `upgrade` to update the binary.
- Proxy configuration, version inspection, verified executable upgrade, local diagnostics and bounded traces.

## Credentials

Store a token once without putting it into CLI arguments:

```bash
skill-cli auth set github --from-env GITHUB_TOKEN
```

Trusted provider configuration can reference it as `"headers":{"Authorization":"Bearer ${keyring:github}"}`; `${VARIABLE}` references an environment variable. Secrets are kept in owner-only files under the settings directory. Run `skill-cli config secret-store keyring` to use Windows Credential Manager, macOS Keychain or Linux Secret Service instead. Neither store isolates secrets from another process running as the same OS user. Remote documents cannot choose local secret sources.

## Local demo and agent skill

The [OpenAPI and MCP service catalog](docs/service-catalog.md) lists public services, test commands, and verification results.

Start the local demo in another terminal:

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

Then use an isolated example configuration:

```bash
skill-cli --config examples/demo.json list
skill-cli --config examples/demo.json call demo.add a=2 b=3
skill-cli --config examples/demo.json call rest /files/download -o ./download.bin
```

The packaged [agent skill](skills/skill-cli/SKILL.md) routes agents to only the reference they need. The [standalone service gateway](examples/service-gateway/README.md) connects the optional collection protocol to a trusted Runtime. It is a single-identity reference, not a production authorization service.

## Build and verify

```bash
go test ./...
go vet ./...
# On a platform with the race detector toolchain:
go test -race ./...
# macOS integration points and the Keychain smokes, each on a disposable keychain:
export SKILL_CLI_SECRET_STORE=keyring
python3 scripts/macos_smoke.py --isolated-keychain
python3 scripts/credential_smoke.py --keyring --isolated-keychain
python3 scripts/catalog_smoke.py --isolated-keychain
python3 scripts/catalog_oauth_smoke.py bin/skill-cli --isolated-keychain
unset SKILL_CLI_SECRET_STORE
```

This is an early-stage interface. The executable's `capabilities` and help output describe the installed version. GraphQL, gRPC, generic JSON-RPC, generated SDKs and native MCP resources/prompts/tasks/subscriptions are outside the exposed interface. Generic local jobs are not native MCP Tasks. See the manual for exact protocol and serialization limits.
