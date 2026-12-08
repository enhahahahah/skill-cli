# MCP OAuth login

`skill-cli auth login PROVIDER` performs an explicit authorization-code flow with PKCE S256 and a local HTTP callback. Ordinary discovery/invocation never opens a browser, registers a client, requests additional scopes or automatically replays a rejected operation. MCP HTTP and legacy SSE are supported; this is an initial implementation, not a claim of complete MCP authorization conformance.

## Feishu: discover, consent, then read

The [official Feishu guide](https://open.larkoffice.com/document/mcp_open_tools/end-user-use-remote-mcp-server) documents OAuth-required remote MCP. The included [configuration](../examples/services/oauth.json) selects document search/fetch scopes; it does not request document writes or messaging scopes.

From the checkout in PowerShell:

```powershell
$cli = ".\bin\skill-cli.exe"
$cfg = "examples/services/oauth.json"

# Public metadata only: no registration, token or account data.
& $cli --pretty --config $cfg auth discover feishu

# Explicit consent: prints a URL on stderr and waits up to five minutes.
# --browser additionally opens the system browser.
& $cli --pretty --config $cfg auth login feishu --browser

# Local session state only; does not contact Feishu or refresh a token.
& $cli --pretty --config $cfg auth status feishu --oauth

# Now discover actual tool IDs and schemas using your granted access.
& $cli --pretty --config $cfg list feishu --limit 10
& $cli --pretty --config $cfg search "search document" --provider feishu --limit 3
# Use the discovered ID with describe, then call and JSON arguments.

# Delete this local login. This does not revoke the provider's grant.
& $cli --pretty --config $cfg auth logout feishu
```

Live metadata discovery on **2026-12-01** succeeded: resource `https://mcp.feishu.cn/mcp`, issuer `https://accounts.feishu.cn/mcp`, registration endpoint `https://open.feishu.cn/open-apis/app/v1/dcr`. The server advertised search/fetch scopes and PKCE S256. No user account consent or authenticated Feishu tool call was performed during this implementation. User sign-in/organization policy can still block authorization.

[Linear](https://linear.app/docs/mcp) is a second documented OAuth example in the config, with the `/mcp/readonly` endpoint and `read` scope. Its live metadata discovery also succeeded. It is an international service, not a China-specific provider. Tencent Docs personal tokens and AMap keys are distinct from MCP OAuth; see the [public walkthrough](public-mcp-walkthrough.md).

## Client identification and scopes

Add `"oauth": {}` only to an MCP HTTP/SSE provider with a pinned URL. OAuth cannot combine with other credential/environment bindings. The resource URL must have no query or fragment. For user-requested scopes, configure:

```json
{
  "providers": {
    "service": {
      "type": "mcp",
      "transport": "http",
      "url": "https://mcp.example.com/mcp",
      "oauth": {
        "client_id": "YOUR_REGISTERED_PUBLIC_CLIENT_ID",
        "redirect_url": "http://127.0.0.1:7332/oauth/callback",
        "issuer": "https://auth.example.com",
        "scopes": ["read"]
      }
    }
  }
}
```

Choose one identification method:

- `client_id`: a pre-registered public or confidential client; configure the exact, fixed loopback redirect URL registered with the provider. Confidential clients set `client_secret_credential` to a secret store name and explicitly select `token_endpoint_auth_method` as `client_secret_basic` or `client_secret_post`. No literal secret is stored in config, and remote catalogs cannot bind local secrets.
- `client_id_metadata_url`: your HTTPS client metadata document, when advertised by the authorization server. Its redirect rules must match the callback. This project does not host a shared metadata document.
- Neither: dynamic client registration (DCR) using a native client and loopback callback, with an ephemeral port by default. Each explicit login registers a new client. DCR-issued secrets, if required by a server, remain in the secure session. Supported token authentication methods are `none`, `client_secret_post` and `client_secret_basic`.

An optional `issuer` pins one advertised authorization server. Configured scopes are requested rather than all advertised scopes. If `offline_access` is advertised by the authorization server, it is added to request refresh capability. No automatic scope escalation occurs; consent and upstream policy determine granted access. Use a provider-enforced read-only endpoint where available.

Discovery follows `WWW-Authenticate` protected-resource metadata or path/root well-known metadata, then OAuth/OIDC authorization-server metadata. Resource and issuer are validated; browser login requires PKCE S256. `auth login PROVIDER --device` explicitly uses an advertised RFC8628 device endpoint with a pre-registered client. It displays verification URI/user code, observes pending/slow_down/expiry/cancellation and stores only successful tokens. Device-only issuers need no browser endpoint/PKCE metadata. Current pre-registered config still requires redirect_url, unused by device flow. Legacy guessed endpoints and enterprise extensions are not implemented.

## Storage, refresh and operational limits

Access/refresh tokens, DCR credentials and the token endpoint are stored in the secret store: owner-only files under the settings directory by default, or the OS keyring after `config secret-store keyring`, in bounded chunks under the `skill-cli` service (see [Credentials](credentials.md#secret-store)). A manifest is published after its chunks, preserving the previous session on ordinary write failures. There is no plaintext fallback. Lock files contain no tokens. An OS file lock serializes reads/refresh/logout across processes on the same host; this is not a distributed lock for a keyring shared across machines. Process termination during a write can leave unused keyring chunks.

Session identity includes the absolute config filename, provider name, endpoint and OAuth options. Moving the config or changing its OAuth options requires login again. The store is available to the same OS user; use a trusted gateway host to keep provider credentials outside agent execution environments. Native keyring calls can prompt and are not context-cancellable; provision an unlocked keyring before unattended use.

Before a new upstream request, the session is read and an expired token is refreshed if possible. Refresh-token rotation is persisted before returning an access token. Refresh failure stops before the operation. Server-rejected tokens return an error without silent reauthorization or request replay. Open SSE streams retain their original authentication until reconnect; restart the gateway after account/config changes or logout. Ordinary logout does not undo operations already in progress or revoke an upstream grant. `auth logout PROVIDER --revoke` uses advertised RFC7009 revocation for refresh/access tokens before local deletion; failures retain local state and return an error. Partial upstream revocation can occur and is not rolled back. Pre-registered secrets are re-resolved for refresh/revocation and are not duplicated in the token session.

By default OAuth HTTP requests use bounded responses, HTTPS, no redirects, and direct DNS-checked connections that reject private/reserved addresses. HTTP loopback-IP resource configurations allow loopback endpoints for local tests. Trusted local `oauth.network` can opt into exact HTTPS origins, explicit private CIDRs, bounded local CA trust, and credential-free HTTP(S) CONNECT proxies. Default proxy mode connects to client-verified IPs with original inner TLS SNI/Host. `proxy_dns:true` explicitly delegates DNS/IP enforcement to the trusted proxy and requires its own metadata-denial ACL; the client does not claim IP pinning in this mode. Remote configuration cannot declare network exceptions or CA files. Proxy authentication, mTLS and vendor-specific authorization extensions remain unsupported. See the Chinese manual for the complete configuration. Browser destination addresses are checked before presenting the URL; a client cannot control a browser's later DNS resolution.

The final result is one JSON envelope on stdout; the login URL is on stderr. `--login-timeout 5m` controls consent waiting. Provider error bodies, token values, codes and verifiers are not included in errors or status. The printed authorization URL contains a client ID, scopes, state and a PKCE challenge, not tokens or the verifier.

## Validation

Local fake authorization/resource servers test PKCE proof, state/issuer checks, resource binding on code exchange and refresh, registration, persisted rotation, concurrent refresh coalescing, large tokens, partial storage failures, logout, callback denial/cancellation and private destinations. Runtime integration tests cover both MCP HTTP and SSE, missing-login failure before HTTP, authenticated invocation and no replay after a rejected mutation. These fixtures do not establish live Feishu/Linear account interoperability.

Reference: [MCP authorization specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization).

See the [Chinese manual](usage.zh-CN.md) for complete confidential-client configuration and Bash/PowerShell commands. Device/revocation follow [RFC8628](https://www.rfc-editor.org/rfc/rfc8628) and [RFC7009](https://www.rfc-editor.org/rfc/rfc7009).


## Catalog gateway OAuth

`catalog use URL --oauth-config ./catalog-oauth.json` imports a strict local OAuth configuration snapshot (maximum 1 MiB) into the selected profile. Use `catalog auth discover`, `login --browser` or explicit `login --device`, `status`, and `logout [--revoke]`. The collection URL is the protected resource; the server must publish RFC 9728 resource metadata and a standard authorization server. Production identity, authorization and token issuance remain external.

Catalog OAuth reuses PKCE, device authorization, refresh, revocation, the local secret store and checked network policies. Sessions have a dedicated catalog/profile namespace. Each new catalog client resolves or refreshes one token and freezes it for its whole metadata+invocation operation. Rotated tokens produce new cache and contract identities. A 401 never causes an automatic mutation retry. Explicit bootstrap keyring/environment flags override saved OAuth only for that command; other collection URLs do not inherit the saved binding. `catalog clear` removes settings without revoking tokens; logout first when needed. Full Bash/PowerShell examples and limitations are in the Chinese manual.
