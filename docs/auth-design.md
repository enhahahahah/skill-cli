# Authorization for automated calls

An operator selects a service and an identity. An agent calls the service by name. The CLI obtains a current credential before it sends the request. When a person must act, the CLI returns a login instruction or a short-lived authorization link. An agent can stop and continue in a later process.

## Connection options

| Option | Use | Example |
| --- | --- | --- |
| 1. Resumable device authorization | The authorization server issues a user code and link. The CLI saves pending state on the same host. A new process can then check the flow. | Tencent Docs MCP publishes a device endpoint. Lark CLI documents split start and finish commands. DingTalk DWS issued a user code and link in the live probe. |
| 2. Browser authorization with PKCE | A short-lived CLI process receives a loopback callback. The browser must reach this process. | `skill-cli --conf examples/services/oauth.json auth login feishu --browser` |
| 3. Security schemes for OpenAPI operations | The OpenAPI operation declares which credentials it accepts. A local operator binds each selected scheme to a credential. | A list operation accepts an API key. A write operation requires both a user token and a partner key. |
| 4. Authorization through a host UI | The host displays the link, code, or credential form. It can save a pending task and later resume it. | A WorkBuddy CLI connector can show a device code and let the CLI manage the credentials. |
| 5. Static key or access token | Read the current key or token from the environment, the secret store, or a trusted helper. Send it in the header required by the service. | Set an API key with `skill-cli auth set orders-key --from-env ORDERS_API_KEY`. |
| 6. Renew a user session | Refresh an OAuth session before a new request when the access token is near expiry. | An existing remote MCP OAuth session supplies the token for `skill-cli list feishu`. |
| 7. Get a short-lived application token | A standard client credentials flow or a service-specific token endpoint supplies the access token. | A DingTalk application uses its own application ID and secret to request a token. |
| 8. Use a credential helper or request signer | A trusted local command can return a token. A request-signing service can sign a completed request. | The existing command credential source can run `gh auth token --hostname github.com`. AWS SigV4 and Tencent Cloud TC3 require their respective signers. |
| 9. Use a trusted remote host | The host holds the upstream credentials and can receive a public browser callback. The agent uses its own access credential for this host. | An enterprise host can bind each agent request to a user and an approved service. |

Tencent Docs advertised device authorization and returned `invalid_client` during an unauthenticated request to that endpoint. Feishu remote MCP advertised browser authorization and token refresh. The DingTalk DWS device probe stopped before user consent. These observations cover service discovery and the start of authorization. [Tencent Docs metadata](https://docs.qq.com/.well-known/oauth-authorization-server) · [Feishu remote MCP](https://open.larkoffice.com/document/mcp_open_tools/end-user-use-remote-mcp-server) · [Lark CLI device authorization](https://github.com/larksuite/cli/blob/main/skills/lark-shared/references/lark-shared-identity-and-permissions.md) · [DingTalk DWS](https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/blob/main/README_zh.md) · [WorkBuddy connector guide](https://open.workbuddy.cn/docs/connector)

## Device authorization without a remote service

The CLI discovers the device authorization endpoint. That endpoint returns the verification URI, user code, device code, expiry, and polling interval. The CLI gives the host the URI and user code. The secret store holds the device code and the session. The store keeps plaintext files protected by file permissions by default. `config secret-store keyring` or `SKILL_CLI_SECRET_STORE=keyring` selects the OS keyring. A flow ID identifies the pending record within the selected provider and local profile.

```text
Agent   -> CLI process 1 -> authorization server  Start
Host    <- flow ID, verification URI, user code  CLI exits
User    -> browser       -> authorization server  Consent
Host    -> CLI process 2 -> token endpoint        Check or complete
Agent   -> CLI process 3 -> provider              Resume the call
```

Run `auth login PROVIDER --handoff` to start device authorization. Use a pre-registered client with a redirect URL and an issuer that advertises a device endpoint. Starting again reuses a pending flow. Run `auth status PROVIDER --flow FLOW_ID` to check once and exchange the device code if the user gave consent.

The initial CLI process can exit before consent. The new process uses the same host, OS user, provider, and profile. Read `expires_at` and `poll_after_seconds` from the response. The CLI honors the polling interval and any increase from `slow_down`. After completion, denial, expiry, or a terminal failure, the CLI removes the device code and keeps the final status. It stores successful credentials before reporting completion. [OAuth device flow](https://www.rfc-editor.org/rfc/rfc8628.html#section-3.5)

Some providers only offer a loopback browser callback. Their browser command runs until it receives the callback or reaches its deadline. The agent host can run that command as a separate task. [OAuth loopback callback](https://www.rfc-editor.org/rfc/rfc8252.html#section-7.3)

## OpenAPI credential selection

An OpenAPI document can declare several security alternatives. The CLI must satisfy all schemes within the selected alternative. An operation can override the API-level declaration. Treat an empty security declaration as no scheme requirement. Read only public scheme information in `describe`. Keep secret resolution in the call path. Set `auth_bindings` in trusted local configuration. Set an explicit HTTPS service URL and pin the issuer for managed OAuth. A provider can have one managed OAuth binding. [OpenAPI security requirements](https://spec.openapis.org/oas/v3.2.0.html#security-requirement-object)

```yaml
components:
  securitySchemes:
    PartnerKey:
      type: apiKey
      in: header
      name: X-Partner-Key
    UserOAuth:
      type: oauth2
      flows:
        authorizationCode:
          authorizationUrl: https://auth.example.com/authorize
          tokenUrl: https://auth.example.com/token
          scopes:
            orders:write: Create orders
security:
  - PartnerKey: []
# A write operation can override this with both schemes in one object.
# security:
#   - PartnerKey: []
#     UserOAuth: [orders:write]
```

The CLI supports header API keys, bearer tokens, and managed authorization-code OAuth. An operator can select a preferred set of schemes with `auth_preference` when more than one alternative can run. The CLI selects the security requirement before it resolves credentials. An auth failure before sending stops the call. An HTTP 401 does not trigger a login or an application-level retry.

```text
Agent -> CLI describe -> operation security requirements
Agent -> CLI call     -> choose one security alternative
                      -> resolve key and/or user token
                      -> send request to the configured API origin
```

The [user manual](usage.zh-CN.md#6-凭据与-oauth) gives the configuration and commands. Service-specific application tokens use a configured command source. Native `client_credentials`, per-request signing, and a remote credential host require separate integration.

## Keep access tokens current

```text
call -> select credential -> get a valid credential -> send one request
                              |
                              +--> read static value
                              +--> refresh a user session
                              +--> fetch a new application token
                              +--> run the configured credential helper
```

Use a refresh token for user consent sessions when the issuer provides one. Serialize refreshes for the same session across processes. Save a rotated refresh token before returning the new access token. Report `AUTH_REQUIRED` when the user must sign in again and `OAUTH_UNAVAILABLE` when the refresh service is temporarily unavailable. Keep application identity separate. A client credentials flow normally gets a new access token with its own client credentials. A provider helper can own renewal for vendor-specific protocols. Static keys only require secure storage and rotation. [OAuth refresh](https://www.rfc-editor.org/rfc/rfc6749.html#section-6) · [Client credentials](https://www.rfc-editor.org/rfc/rfc6749.html#section-4.4.3)

Get the credential before opening an SSE connection. If the request fails after it was sent, the caller checks the remote result before retrying a write. An interrupted SSE connection can use a new token when the caller opens a separate observation or resume request.
