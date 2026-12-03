# Optional remote collection

Native installation is the default. Use this reference only for an explicitly selected /api/v1/skills service. Catalog use saves authentication for that collection; ordinary list/search/describe/call remain native unless every command explicitly includes --catalog URL. Never switch source or identity to work around denied access.

For source discovery, search returns skill summaries; describe SKILL can return sources and import suggestions. Each source has type mcp/openapi/http and an absolute approved HTTP(S) URL. Inspect it and explicitly import the chosen source before native discovery/call. The CLI does not install or invoke a source-only skill automatically. Downloaded metadata cannot choose local credential references.

The separate advanced operation-execution collection supports search summaries, get one skill and invoke a selected operation. Prefix ordinary commands with --catalog URL. Search/list return a page of summaries, not native arrays; follow returned cursor without fabrication. Describe skill.operation returns a schema. Dry-run/expect-contract protect the selected operation; revision conflict reloads metadata without replay. Metadata cache is identity-partitioned, ETag-revalidated and never fallback authorization. Gateway provider credentials remain server-side; production authorization/approval/audit belongs there.

Setup can use catalog use URL --credential ALIAS, --token-env VARIABLE, or --oauth-config trusted-local.json, mutually exclusive. The OAuth snapshot is strictly validated local data, not downloaded secret instructions. Catalog auth discover reads metadata; explicit auth login --browser or advertised --device starts consent; auth status is offline; auth logout --revoke attempts revocation before local deletion and retains state on failure. Plain logout removes local session; clear removes only selection/binding.

Each operation resolves/refreshes and pins its token once before requests. A401 never causes refresh-and-replay. Sessions are OS-keyring profile/collection/config-bound; a different explicit collection does not inherit credentials. Native/source import identity and gateway execution identity remain distinct.

Invocation IDs correlate gateway calls, not durable deduplication unless explicitly acknowledged. Retry-after is not permission to retry. Approval proof must be externally issued and referenced through an explicit OS-keyring alias after contract validation; the agent must not approve its own work.
