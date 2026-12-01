# Provider configuration

```json
{
  "providers": {
    "docs": {"type":"mcp","transport":"http","url":"https://example.com/mcp","bearer_env":"DOCS_TOKEN","allow":["search"]},
    "legacy": {"type":"mcp","transport":"sse","url":"https://example.com/sse"},
    "local": {"type":"mcp","transport":"stdio","command":["python","/absolute/server.py"],"env":{"API_KEY":"LOCAL_API_KEY"}},
    "api": {"type":"openapi","spec":"api.yaml","url":"https://api.example.com","headers_env":{"X-API-Key":"API_KEY"}},
    "rest": {"type":"http","url":"https://api.example.com","bearer_env":"API_TOKEN"}
  }
}
```

`spec` resolves relative to the config file. Stdio `command` is an executable/argument array without an implicit shell; use `node` plus a script path on Windows instead of assuming a `.cmd` wrapper can run directly. Other environment variables are inherited by stdio servers, so provider executables must be trusted. Environment binding values above are **variable names**, not secret values. Provider URL overrides pin the destination instead of trusting a spec's servers entry. Spec downloads are unauthenticated; redirects and cross-origin credential forwarding are refused.

A nonempty `allow` list both hides and denies unlisted operations. An omitted or empty list permits all operations. Raw HTTP `request` is disabled when a provider has an allowlist. The operator configuration defines the available authority; provider descriptions and annotations do not grant authorization.

Optional provider fields improve local discovery: `description` (a concise service summary), `keywords` (strings), `skill_descriptions` (strings), and `skill_files` (paths to skill folders or SKILL.md files, relative to this config). Only YAML frontmatter `name` and `description` are read from these explicitly configured skills, bounded to 64 KiB. Bodies and scripts are not indexed or executed; no filesystem crawl occurs. Provider metadata applies to all its allowed tools, so broad skill descriptions can produce irrelevant candidates. Prefer tool descriptions for operation-specific detail. No model, database, or search service is required.

Gateway setup, when requested: set a random `SKILL_CLI_GATEWAY_TOKEN` of at least 24 characters in the trusted host and caller environment, and start `skill-cli --config providers.json serve --listen 127.0.0.1:7331`. Call `skill-cli --gateway http://127.0.0.1:7331 list`. `--gateway-token-env NAME` selects a different variable. The foreground gateway binds only to loopback, validates Host and browser Origin, and retains one session per provider until shutdown. It is single-principal; it does not create container networking, TLS termination, or a multitenant security boundary. Restart to reload config/spec changes or recover a broken session. It does not implement OAuth refresh or automatic session recovery.

## Named credentials

```json
{
  "credentials": {
    "work": {"source":"keyring"},
    "ci": {"source":"env","env":"SERVICE_TOKEN"},
    "vault": {"source":"command","command":["op","read","op://Engineering/Service/token"]}
  },
  "providers": {
    "docs": {"type":"mcp","transport":"http","url":"https://mcp.example.com/mcp","bearer_credential":"work"},
    "api": {"type":"http","url":"https://api.example.com","header_credentials":{"X-API-Key":"ci"}},
    "local": {"type":"mcp","transport":"stdio","command":["node","/absolute/server.js"],"env_credentials":{"API_KEY":"vault"}}
  }
}
```

Store an existing environment token with `skill-cli auth set work --from-env VARIABLE_NAME`, or pipe a token from an existing manager with `--stdin`. Auth management never prints token values. Keyring aliases are scoped to OS service `skill-cli` for the current user, shared across projects; use account-specific names. `--replace` is needed for a stored item's intentional rotation. A missing/locked/unavailable OS keyring fails explicitly, with no plaintext fallback; use env/command sources on headless hosts. Native store calls can prompt and are not context-cancellable, so unattended agents need a provisioned unlocked store or noninteractive source. Stored values are limited to 2560 bytes; env/command values to 64 KiB.

Commands are trusted operator configuration: executable/args, no implicit shell, inherited host environment, no stdin, bounded stdout and a ten-second deadline plus pipe cleanup. Their output must be only a token. `auth status` marks command sources `unchecked` until `--check` explicitly runs them; other checked states are `ready` or `unavailable`. This checks local source readiness, not upstream scope/expiry. Existing secret managers must already be installed/authenticated.

Managed HTTP bindings require a pinned HTTPS provider URL (HTTP loopback-IP fixtures allowed), including OpenAPI providers. Ambiguous env/managed bindings, duplicate/routing header names and unknown aliases fail config validation. Credentials are re-resolved for new HTTP requests; stdio environment and open authenticated streams need a restart to pick up rotation. Config/spec/commands remain trusted input. Same-user OS access is not a credential isolation boundary; use the trusted gateway for untrusted agent code. No browser OAuth login or native refresh is implemented, even though an already-provisioned access token can be stored.

## Optional discovery policy

Configure these on the runtime/gateway host, not the thin client: `--discovery-concurrency 4` (range 1-32), `--provider-timeout 10s` (0 uses only the overall deadline), `--catalog-ttl 30s` (default 0/live), and `--catalog-max-bytes 16777216` (serialized cache budget, not total RSS). Public HTTP/SSE MCP and uncredentialed OpenAPI metadata can be cached; explicit credential bindings, query-bearing endpoints and stdio are excluded. Scope each gateway to one config/principal and restart on account/config changes. No shared disk cache exists. Received MCP list-change notifications and expiry invalidate catalogs; `list/search/describe --refresh` forces reinspection and OpenAPI source reload. See [invocation.md](invocation.md) for plan/guard semantics and partial-result handling.
