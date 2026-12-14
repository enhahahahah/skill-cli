# Install definitions and retain identity

Use import SOURCE for the service the task selected. It infers Skill Conf, OpenAPI and MCP sources. Use type http for a plain HTTP base URL. Name fixes the local installation name, and a direct spec or endpoint also uses it for its provider ID. Default installation is the selected profile's local registry. Out FILE exports an isolated config, without installation. Replacement requires replace; failed imports retain the old record. Stdio programs are trusted operator configuration.

For a local file with `mcpServers`, use `import FILE --entry NAME` to copy one supported HTTPS entry. `--name ALIAS` sets the local name. The receipt says whether it was verified. Use `list ALIAS` to check tools when you are ready to connect.

Ordinary list/search/describe/call read installed providers. Use --conf NAME to scope commands to an installed config. Explicit --conf FILE_OR_URL uses one complete native Config. --config is equivalent. Optional name/revision/description metadata is preserved; providers-only configurations remain valid. No automatic remote provider fallback exists. Suggestions correct names, not authority to install/execute a different service.

Provider records under settings-root/profiles/immutable-ID-or-default/providers contain definition/source/persistable Capability. OpenAPI specs are content-addressed snapshots in that profile's specs directory. Use update NAME or update to check remote installs, and update --force to redownload definitions. Upgrade is reserved for the executable. Refresh checks the installed catalog. Eligible public metadata can be reused offline; header/credential/query/private-source metadata can require live discovery and must not be claimed offline. No SQLite, model or search service is needed.

Profiles separate registry/catalog/proxy settings and OAuth identity. Explicit keyring aliases still share the same OS credential name. Keep the intended profile; local caches and profile partitions are not authorization or same-user OS isolation.

## Credential references

Trusted HTTP/MCP network providers use headers; stdio uses env. Values support ${VARIABLE} and ${keyring:alias}. Store a supplied token via auth set alias --from-env VARIABLE, inspect auth status alias --check, rotate with replace, remove via auth delete alias. Never put token values in CLI args, URLs or business parameters. Local readiness does not prove upstream scope.

`keyring` names the secret store. It keeps secrets in owner-only plain-text files beside the settings. `config secret-store keyring` switches to Windows Credential Manager, macOS Keychain or Linux Secret Service. The two stores do not share items. Named command sources can invoke installed/authenticated secret managers without an implicit shell and with bounded output; they are trusted local configuration. Remote definitions cannot select local secrets even after export.

Source downloads and business credentials are distinct origin-pinned bindings. Do not broaden one to work around redirects. New HTTP requests resolve current secrets; existing streams/stdio require restart for rotation. Local deletion does not revoke provider tokens.

A platform that fronts skill-cli with a catalog sets two environment variables for each process: SKILL_CLI_CATALOG_URL, for example https://skill.miaoda.cn/api/v1/skills, and SKILL_CLI_CATALOG_TOKEN, the token for that service. Without SKILL_CLI_CATALOG_URL there is no default service address and no token is attached. With both set, the token is sent as a Bearer credential to the origin of SKILL_CLI_CATALOG_URL only: for --catalog with that address, for --config/--conf and specification downloads from that origin, and for providers at that origin that carry an X-Skill-Target header. The origin comes from SKILL_CLI_CATALOG_URL only. A source-auth binding in settings.json, --catalog-token-env and --catalog-credential have priority. An empty or invalid SKILL_CLI_CATALOG_TOKEN stops the request before it is sent. The catalog is never implicit: commands without --catalog use the installed registry or the selected --config.

Upgrade reads a platform release manifest instead of GitHub. The address is chosen in this order, blank values counting as unset: SKILL_CLI_UPDATE_URL as given; otherwise /api/v1/skill-cli/latest on the origin of SKILL_CLI_CATALOG_URL (its path is dropped); otherwise the production manifest https://skill.miaoda.cn/api/v1/skill-cli/latest. An invalid value of the chosen variable is an error, not a fallback. The catalog token is not sent to the manifest, and the archive must be on skill-cli.bj.bcebos.com whichever address is used. It returns the latest version and archive address, so no version argument is accepted; the executable for the current platform is taken from the archive, checked and installed as for a GitHub release.

## Explicit OAuth and optional Runtime

For a configured MCP OAuth provider: auth discover PROVIDER, explicit auth login PROVIDER --browser or advertised --device, auth status PROVIDER --oauth, auth logout PROVIDER --revoke. Secret-store persistence, issuer/PKCE checks and request-time refresh apply. Calls do not log in, escalate scopes or replay after401. Confidential secrets come from keyring; device mode needs client_id. Revocation failure retains recovery state.

Start serve only when session reuse/tasks are relevant. It is a loopback single-identity Runtime authenticated with a random gateway token, not multi-tenant authorization. Runtime-host caching/concurrency cannot be reconfigured from a thin caller. Use explicit admin reload/restart. Tasks require tasks enablement; read invocation reference before submission.

Proxy has set/show/clear; version/upgrade are dedicated commands. OAuth private-network policy remains explicit. Checksums validate release integrity, not publisher trust.
