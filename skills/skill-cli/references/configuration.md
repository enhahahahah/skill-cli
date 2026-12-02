# Provider configuration

```json
{
  "providers": {
    "docs": {"type":"mcp","transport":"http","url":"https://example.com/mcp","headers":{"Authorization":"Bearer ${DOCS_TOKEN}"},"allow":["search"]},
    "legacy": {"type":"mcp","transport":"sse","url":"https://example.com/sse"},
    "local": {"type":"mcp","transport":"stdio","command":["python","/absolute/server.py"],"env":{"API_KEY":"${LOCAL_API_KEY}"}},
    "api": {"type":"openapi","spec":"api.yaml","url":"https://api.example.com","headers":{"X-API-Key":"${API_KEY}"}},
    "rest": {"type":"http","url":"https://api.example.com","headers":{"Authorization":"Bearer ${API_TOKEN}"}}
  }
}
```

`spec` resolves relative to the config file. Stdio `command` is an executable/argument array without an implicit shell; use `node` plus a script path on Windows instead of assuming a `.cmd` wrapper can run directly. Other environment variables are inherited by stdio servers, so provider executables must be trusted. `headers` and `env` values are literal strings or templates: `${VARIABLE}`, `${VARIABLE:-default}`, and `${keyring:name}`. Missing/empty required variables stop before sending a request or starting a child. Templates do not execute a shell or recursively expand values. Provider URL overrides pin the destination instead of trusting a spec's servers entry. Spec downloads are unauthenticated; redirects and cross-origin credential forwarding are refused.

A nonempty `allow` list both hides and denies unlisted operations. An omitted or empty list permits all operations. Raw HTTP `request` is disabled when a provider has an allowlist. The operator configuration defines the available authority; provider descriptions and annotations do not grant authorization.

Optional provider fields improve local discovery: `description` (a concise service summary), `keywords` (strings), `skill_descriptions` (strings), and `skill_files` (paths to skill folders or SKILL.md files, relative to this config). Only YAML frontmatter `name` and `description` are read from these explicitly configured skills, bounded to 64 KiB. Bodies and scripts are not indexed or executed; no filesystem crawl occurs. Provider metadata applies to all its allowed tools, so broad skill descriptions can produce irrelevant candidates. Prefer tool descriptions for operation-specific detail. No model, database, or search service is required.

Gateway setup, when requested: set a random `SKILL_CLI_GATEWAY_TOKEN` of at least 24 characters in the trusted host and caller environment, and start `skill-cli --config providers.json serve --listen 127.0.0.1:7331`. Call `skill-cli --gateway http://127.0.0.1:7331 list`. `--gateway-token-env NAME` selects a different variable. The foreground gateway binds only to loopback, validates Host and browser Origin, and retains one session per provider until shutdown. It is single-principal; it does not create container networking, TLS termination, or a multitenant security boundary. Established broken MCP sessions may reconnect once for metadata; business calls are never replayed. An explicitly configured separate administrator token enables `skill-cli --gateway URL gateway reload` to reload the original config source atomically while existing calls drain. It does not change listener/proxy/token settings. Restart for those settings or to retire open authenticated streams; account changes require the intended login and a fresh runtime context.

## OS keyring

Store a token using `skill-cli auth set github --from-env GITHUB_TOKEN`, then use `"headers":{"Authorization":"Bearer ${keyring:github}"}`. No `credentials` declaration is needed. The OS backend is Windows Credential Manager, macOS Keychain, or Linux/BSD Secret Service. `auth status github --check` checks readiness without revealing the value; `auth set ... --replace` rotates it and `auth delete github` removes the local copy. Keyring headers require a pinned HTTPS provider URL (loopback HTTP is permitted for local tests). Remote catalogs cannot bind local environment variables or keyring entries, even after synchronization.

## Secret-manager bindings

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

Managed HTTP bindings require a pinned HTTPS provider URL (HTTP loopback-IP fixtures allowed), including OpenAPI providers. Ambiguous env/managed bindings, duplicate/routing header names and unknown aliases fail config validation. Credentials are re-resolved for new HTTP requests; stdio environment and open authenticated streams need a restart to pick up rotation. Config/spec/commands remain trusted input. Same-user OS access is not a credential isolation boundary; use the trusted gateway for untrusted agent code.

## Explicit MCP OAuth

Remote MCP HTTP/SSE providers can use `"oauth":{"scopes":["read"]}` instead of other credential bindings. Scope names are provider-specific. On the trusted host, run `auth discover PROVIDER`, then `auth login PROVIDER [--browser]` for explicit consent. `auth status PROVIDER --oauth` reads local session state; `auth logout PROVIDER` deletes that login without upstream revocation. No tokens are returned by these commands. Login URLs go to stderr.

Login uses protected-resource metadata, issuer validation, PKCE S256 and a loopback callback. Default client setup uses DCR; alternatives are `client_id` plus a fixed `redirect_url`, or `client_id_metadata_url` for a server supporting it. Optional `issuer` pins the authorization server. Requested scopes follow config, with `offline_access` added if advertised. Sessions are scoped to absolute config path/provider/endpoint/options and stored in the OS keyring; moving config requires login again. Refresh rotation is persisted before a new HTTP request, and a host-local lock serializes concurrent refreshes. Ordinary calls never open a browser, escalate scopes or replay a rejected request.

OAuth requires an available/unlocked OS store, with no plaintext fallback. Pre-registered confidential clients use `client_secret_credential` (a named keyring item) and `token_endpoint_auth_method` (`client_secret_basic` or `client_secret_post`), never a literal secret in configuration. `auth login PROVIDER --device` uses an advertised device endpoint with a pre-registered client; it is not automatic fallback. `auth logout PROVIDER --revoke` requests refresh/access token revocation before deleting the local session, retaining local state on failure. Current public-endpoint networking limits are documented in the installed executable/manual; do not bypass destination checks to force enterprise connectivity. Open streams need restart to retire old authentication after logout/account changes. Use published provider metadata and actual consent results to establish interoperability; metadata discovery alone is not a completed login.

## Optional discovery policy

Configure these on the runtime/gateway host, not the thin client: `--discovery-concurrency 4` (range 1-32), `--provider-timeout 10s` (0 uses only the overall deadline), `--catalog-ttl 30s` (default 0/live), and `--catalog-max-bytes 16777216` (serialized cache budget, not total RSS). Public HTTP/SSE MCP and uncredentialed OpenAPI metadata can be cached; explicit credential bindings, query-bearing endpoints and stdio are excluded. Scope each gateway to one config/principal. Operator-authorized reload creates a new runtime; changing a thin client setting does not reconfigure a running gateway. Native metadata caches are in memory; authenticated remote skill collections separately use on-disk ETag metadata caches. Received MCP list-change notifications and expiry invalidate catalogs; `list/search/describe --refresh` forces reinspection and OpenAPI source reload. See [invocation.md](invocation.md) for plan/guard semantics and partial-result handling.


## Configuration distribution and CLI maintenance

Use `config use FILE_OR_HTTP_S_URL` to validate and persist the default source, `config validate [SOURCE]` to parse without business calls, and `config sync SOURCE --out FILE` to save a normalized snapshot. `--sha256` pins the normalized snapshot, not original source bytes. Explicit `--config` overrides the saved source. Remote catalogs are fetched per one-shot command; a running gateway uses explicit administrative reload or restart to load changes. Remote catalogs cannot launch stdio, define credential commands, or read local skills. Explicit source URLs accept HTTP(S), domains/IPs and ports. Trusted local source-auth origin bindings authenticate downloads separately from business requests; source queries and redirects remain refused. Snapshot exports freeze expanded skill summaries.

`import NAME -type=mcp --url URL --out FILE` inspects a remote MCP catalog before saving. `import NAME --type=openapi --spec SOURCE --out FILE` validates a spec and snapshots it by default. `--reference` preserves its live source instead. `--url URL` independently sets a business override without `--replace`; omission preserves the old override, `--clear-url` deletes it and follows servers. Providing a replacement spec requires `--replace`, preserving credential bindings. Spec and URL validate before one atomic config publication. Invalid imports preserve the working configuration.

`proxy set/show/clear` manages an HTTP(S) proxy without URL credentials; `config set no_proxy HOSTS` configures bypasses. `--proxy` overrides a saved proxy, and normal environment proxies apply if none is selected. Explicit proxy settings cover config/spec/API/upgrade requests, not the direct OAuth safety path or child-program/browser proxy settings. `version` emits JSON. `upgrade --check` reads stable release metadata; `upgrade` verifies the fixed project's platform asset and SHA-256 checksum before replacing the executable. Official standalone release files include an installation marker; `version` reports `installation_method`. Versioned Go installs and recognized package-manager paths use their original upgrade channel. Checksums do not authenticate a compromised publisher. No background/mandatory updates or temporary-credential broker protocol are implemented.


Named profiles select configuration/catalog/proxy settings and OAuth identity with an immutable profile ID. Use the selected `--profile` consistently; explicit keyring aliases intentionally still name the same OS credential. Profile partitioning is not a security boundary against the same OS user. Source-origin bindings contain only trusted keyring/environment references; downloaded documents cannot choose another origin's credentials. `serve` captures its binding table at startup: mapping changes require a restart, while values under an unchanged reference resolve per fetch. Standard short-lived catalog OAuth is described in [catalog.md](catalog.md); private credential-issuer protocols remain external.
