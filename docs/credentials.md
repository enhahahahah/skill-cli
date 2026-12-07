# Credential management

`skill-cli` supports named secrets from its secret store, environment variables, and an existing secret-manager command. The secret store keeps secrets in owner-only files by default. `config secret-store keyring` switches to the OS keyring. Config files contain references rather than values. MCP HTTP/SSE, OpenAPI calls, raw HTTP requests and MCP stdio environment bindings can use these sources. Use `headers` for HTTP requests and `env` for stdio child processes. Values accept literal text, `${ENV_NAME}`, `${ENV_NAME:-default}`, and `${keyring:name}`. Templates never execute shell commands.

## Store and use a token

On the trusted host, with `GITHUB_TOKEN` already supplied by your normal environment or secret manager:

```sh
skill-cli auth set github-work --from-env GITHUB_TOKEN
```

Or pipe a token directly from an existing password manager to `skill-cli auth set github-work --stdin`. Input is a single-line token, not JSON. There is no token-value argument, export command or implicit interactive prompt. Don't type a literal token into a shell command: shell history is outside the CLI's control.

Create `providers.json`:

```json
{
  "credentials": {
    "github-work": {"source":"keyring"}
  },
  "providers": {
    "github": {
      "type":"http",
      "url":"https://api.github.com",
      "bearer_credential":"github-work"
    }
  }
}
```

Then:

```sh
skill-cli --config providers.json auth status github-work --check
skill-cli --config providers.json call github /user -X GET
```

`auth status` reports local source readiness, not whether the upstream accepts the token, its permissions, or its expiry. The second command actually contacts GitHub. A source being ready does not grant permission to perform arbitrary provider operations. MCP HTTP status 401, 403 and 429 are surfaced as `AUTH_FAILED`, `PERMISSION_DENIED` and `RATE_LIMITED`, without exposing those response bodies or automatically retrying the operation.

## Direct keyring references

`keyring` in a configuration names the secret store. By default the store keeps each secret in an owner-only file. Run `skill-cli config secret-store keyring` to use the OS keyring instead: macOS Keychain, Windows Credential Manager, or Linux/BSD Secret Service over D-Bus. The OS keyring needs an available, unlocked Secret Service session on a headless Linux host. The two stores do not share items.

After `skill-cli auth set github-work --from-env GITHUB_TOKEN`, use this provider without a top-level credential declaration:

```json
{
  "providers": {
    "github": {
      "type": "http",
      "url": "https://api.github.com",
      "headers": {"Authorization": "Bearer ${keyring:github-work}"}
    }
  }
}
```

`github-work` names one item in the secret store for the current OS user. `auth status github-work --check`, `auth set ... --replace` and `auth delete github-work` inspect readiness, rotate and remove that item without displaying its value. Keyring header references use the resolved business HTTP(S) origin. An explicit provider URL pins that recipient; omitting it for OpenAPI follows the selected spec servers. Remote catalogs cannot reference host environment variables or keyring items, including after configuration snapshot export.

## Sources and destination bindings

```json
{
  "credentials": {
    "work": {"source":"keyring"},
    "ci": {"source":"env","env":"SERVICE_TOKEN"},
    "vault": {"source":"command","command":["op","read","op://Engineering/Service/token"]}
  },
  "providers": {
    "mcp": {
      "type":"mcp","transport":"http","url":"https://mcp.example.com/mcp",
      "bearer_credential":"work"
    },
    "api": {
      "type":"http","url":"https://api.example.com",
      "header_credentials":{"X-API-Key":"ci"}
    },
    "local": {
      "type":"mcp","transport":"stdio","command":["node","/absolute/server.js"],
      "env_credentials":{"API_KEY":"vault"}
    }
  }
}
```

An OpenAPI provider uses the same credential bindings plus `spec`; `url` is an optional business-address override. Without it, the selected spec servers determine the recipient when the provider is loaded. Keep an explicit URL to pin the recipient. HTTP and HTTPS are accepted when explicitly selected; HTTP does not encrypt credentials. Redirects and cross-origin forwarding are refused. Duplicate/conflicting header bindings, routing-header bindings, unknown aliases and unsupported source fields fail configuration validation. Credentials cannot be supplied or rebound through a gateway invocation request.

Secret-manager commands are **trusted operator configuration**, just like stdio server executables. They run directly with an argument array and no implicit shell, inherit the host environment, receive no stdin, and must print only the token. Their output is bounded to 64 KiB plus an optional final line ending; runtime is limited to ten seconds or the remaining request deadline, plus up to one second of pipe cleanup. Stdout on failure and stderr are discarded from diagnostics. The CLI does not install or authenticate `op`, `vault`, a cloud CLI or any other external manager. The example uses [1Password's `op read`](https://www.1password.dev/cli/reference/commands/read); adapt it to your existing noninteractive setup and do not put token values in command arguments.

`auth status` with no name checks the aliases declared in the selected config; it does not enumerate unrelated OS entries. Command sources return `unchecked` unless `--check` is supplied. With `--check`, the configured command is executed. An unavailable checked source produces a nonzero exit and per-source codes in `data`. A named undeclared alias is checked in the application's keyring namespace; checking it before a default config exists is supported. An explicitly supplied invalid/missing config is an error.

## Rotation and removal

```sh
skill-cli auth set github-work --from-env NEW_GITHUB_TOKEN --replace
skill-cli auth delete github-work
```

Without `--replace`, an existing keyring item is preserved. Aliases live in one namespace for the current OS user (`skill-cli` in the OS keyring); use names such as `github-work` and `github-personal` to keep accounts distinct across projects. Alias names are non-secret identifiers, 1-128 characters, starting with a letter/digit and then letters, digits, dots, underscores or hyphens. Avoid multiple simultaneous writers when rotating an alias; the existence check and the write are not a cross-process transaction.

New outbound HTTP requests resolve the current source, including gateway requests. An already-open authenticated stream is not reauthenticated automatically. Stdio credentials are fixed when the server process starts, so restart the gateway/server to rotate those. No failed call is automatically replayed after rotation. Deleting a stored item removes the local copy; it does **not** revoke a token at the provider or cancel in-flight calls.

## Platform and isolation limits

The optional OS keyring uses the pinned [go-keyring v0.2.8](https://github.com/zalando/go-keyring/releases/tag/v0.2.8) adapter: Windows Credential Manager, macOS Keychain via the system `security` command, and Linux/BSD Secret Service via D-Bus. A headless Linux image may not have a usable Secret Service. Keep the default file store there, or use an environment or command source. The OS keyring can require unlocking or show an OS permission dialog. Its native calls are not cancellable through the CLI request context. On macOS, writes go through the system `security` tool to the default keychain. When that keychain is locked and cannot be unlocked with the login password, writes fail with `CREDENTIAL_STORE_UNAVAILABLE`. See the [adapter documentation](https://github.com/zalando/go-keyring).

Stored items are limited to **2,560 bytes** for predictable cross-platform behavior; env/command values can be up to **64 KiB**. Empty values, non-UTF-8 values and embedded controls are rejected. One trailing LF/CRLF from a token pipe is removed. Store backend details and secret-command output never appear in errors. Upstream providers and stdio servers receive their bound tokens and may echo/log their inputs; the CLI does not redact arbitrary provider response bodies or a server's own stderr.

Neither store is an isolation boundary from another process running with the same user privileges. For untrusted agent code, keep the provider config and sources on a trusted gateway host; give the agent only the gateway token. `auth` commands are local-only and are rejected with `--gateway`; the gateway exposes no credential management/export operation. The gateway token itself still uses its existing environment binding and grants the configured capability set. The gateway remains single-principal, not a multitenant credential vault.

## Secret store

`skill-cli` keeps every `keyring` reference, `auth set` item and OAuth session in one secret store. The choice applies to every profile.

| Store | How to select it | Where secrets are kept |
|---|---|---|
| `file` (default) | `skill-cli config secret-store file` | Owner-only plain-text files in `secrets/` beside `settings.json` |
| `keyring` | `skill-cli config secret-store keyring` | The OS keyring: macOS Keychain, Windows Credential Manager or Linux/BSD Secret Service |

- **Show the store in use:** `skill-cli config secret-store` prints the store and where the choice comes from: `default`, `setting` or `environment`.
- **Location of the file store:** `%APPDATA%\skill-cli\secrets` on Windows, `~/Library/Application Support/skill-cli/secrets` on macOS, `~/.config/skill-cli/secrets` on Linux, or `SKILL_CLI_HOME/secrets` when that variable is set.
- **Format of the file store:** one plain-text file per secret, named by a hash of its name. Writes are atomic. The directory is `0700` and files are `0600`; Windows uses a current-user-only ACL.
- **Limits:** the same 2,560-byte item limit in both stores.
- **Environment variable:** `SKILL_CLI_SECRET_STORE=file` or `keyring` overrides the saved choice for one process. Set it for every process that stores or reads a secret, including a running `serve` gateway. Any other value fails with `CONFIG_ERROR` at first use.
- **Existing secrets are not moved.** A secret in one store is not visible in the other. Run `auth set` or `auth login` again after a switch.

The file store relies on the file permission only. Any process running as the same user can read the secrets, and backups or sync tools may copy them.

## OAuth scope

An already-provisioned OAuth access token can still use named credentials. Remote MCP providers can now opt into explicit [OAuth login](oauth.md) with `oauth` configuration, protected-resource/authorization-server discovery, PKCE S256, registration, a loopback callback and session storage in the secret store (owner-only files by default). Expired tokens refresh before a new HTTP request and persist rotation. Ordinary commands never initiate consent or replay a rejected request. See that guide for supported registration methods, limits and validation; this initial implementation does not establish full MCP OAuth compliance.
