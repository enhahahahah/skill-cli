# Remote configuration and legacy execution catalogs

Use native --config FILE_OR_URL for a complete Skill configuration. Local/HTTP have one Config object: optional name/revision/description plus providers; plain providers-only files remain valid. Metadata requires a canonical name and positive integer revision. Config and Skill share the same name; their revisions can differ. Future Skill metadata config contains only url.

Current server routes are GET /api/v1/skill-configs/{name} and GET /{name}/providers/{provider}/openapi. Read a known configuration with --config fullURL describe (no target), describe PROVIDER for a safe brief, describe PROVIDER.OP for schema, and call PROVIDER.OP for direct native execution. This never installs or merges with the default registry. Complete allow/headers/OAuth/pagination remain in the parsed configuration; no source-import suggestions or policy-dropping conversion.

Describe summaries do not resolve secrets and intentionally omit raw endpoint/spec paths, header/env/command values and credential references. They report safe metadata/provider identity and presence/count hints, not a complete raw snapshot. Explicit --config URL --out private.json exports normalized full config and can contain sensitive literals/references; protect that file. Do not reconstruct executable config from the brief projection.

Private config/spec downloads use explicit trusted config source-auth origin bindings; the same origin may share a keyring alias. Business credentials are independent. Source tokens never automatically flow to another origin or business API. Remote configs still cannot select host environment/keyring/commands or start stdio; preserve the native trust checks, do not work around rejection by deleting policy.

The current native loader makes a complete config GET per command, without CLI ETag caching. Server detail/spec still support authorization-before304 for explicit conditional requests. Schema inspection/business requests are additional. Knowing the full spec URL permits one-GET import without config lookup; importing one spec is different from directly using all configuration policy.

Future, not implemented: Skill collection, Skill metadata with instructions_url/package_url/config.url, and config collection. Artifact URLs may point to static storage; cursor last Skill name is only future collection behavior.

Published v0.3 --catalog /api/v1/skills is a separate legacy execution protocol, with its own OAuth/visibility/invoke. It conflicts with future real Skill routes and needs migration/versioning before those semantics are enabled. Do not use --catalog for the new configuration URL or assume its token/OAuth session authorizes native --config/import. Correlation IDs are not durable deduplication and retry-after does not authorize replay.
