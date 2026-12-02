# Remote skill collection

Use this reference for a configured `/api/v1/skills` gateway, not a JSON provider configuration URL or the local `--gateway` runtime.

```sh
skill-cli catalog status
skill-cli search "search repository issues" --limit 5
skill-cli list github
skill-cli search "search issues" --provider github --limit 3
skill-cli describe github.search_issues
skill-cli call github.search_issues query=login
```

These examples assume catalog mode was already selected. Explicit selection is `--catalog https://gateway.example.com/api/v1/skills --catalog-credential ALIAS`. Setup uses `catalog use URL --credential ALIAS`, with a named OS-keyring token provisioned by the trusted operator. `catalog clear` removes the saved selection; it does not revoke a token. `config use` selects native mode instead. Do not switch modes to work around authentication failures.

Global search/list returns `{items,next_cursor,...}` containing skill summaries, normally five per page (maximum fifty). Follow the returned opaque cursor with `--cursor`; do not fabricate or combine cursors from different searches/identities. An expired cursor requires a fresh search. Selecting a skill loads only its JSON definition; local search within it returns operation candidates. `describe skill.operation` prints the chosen schema, not all schemas. Native-only `list --tools`, `--refresh` and `--providers` are not catalog shortcuts.

`plan`, `call --dry-run` and `--expect-contract` retain their no-invocation/contract checks. Calls include the selected revision. A revision conflict reloads metadata but does not replay the operation; inspect and validate the new definition before deciding on another call. Cache files are metadata, never an authorization grant. They are partitioned by collection/token digest and revalidated with conditional GET; denied or failed requests do not use stale data.

The collection token authorizes the caller at the production gateway; provider credentials remain server-side. The local CLI's schema checks and operator skill instructions are not substitutes for gateway tenant/resource authorization or approvals. Three gateway operations are sufficient: search summaries, get one skill, invoke one selected operation.


Gateway identity may be an OS credential alias or a trusted broker's environment reference (`catalog use URL --token-env NAME`), never a literal token argument. A generated invocation ID appears in `meta.gateway`; `not_confirmed` is not a deduplication guarantee. Reuse an ID only for an explicitly authorized identical retry under the gateway's documented policy. Approval proof is externally issued and passed through an explicit OS credential alias after contract validation; never approve requests yourself. A retry-after hint does not authorize automatic replay. Production gateway authorization and audit are server responsibilities.

## Catalog OAuth

If installed command contracts expose it, setup can use `catalog use URL --oauth-config ./catalog-oauth.json`, exclusive with `--credential` and `--token-env`. This imports a strictly validated trusted local snapshot, not a remotely supplied credential instruction. Inspect `catalog auth discover`; explicit `catalog auth login --browser` or advertised `--device` starts consent. `catalog auth status` is local/offline. `catalog auth logout --revoke` requests upstream revocation before local deletion; failures retain the local session for recovery. Plain logout removes local state only, while `catalog clear` only removes the selected source.

Each new catalog operation resolves/refreshes its token once before requests and pins that identity throughout metadata and invocation. A 401 does not trigger refresh and replay. Sessions are profile/collection/config-bound in the OS keyring; a different explicit catalog does not inherit saved OAuth. Source/account changes need explicit setup; do not switch to unauthenticated native mode to work around a denied request.
