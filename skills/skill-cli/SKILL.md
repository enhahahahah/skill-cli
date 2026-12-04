---
name: skill-cli
description: Discover, inspect, and invoke MCP tools or OpenAPI/HTTP operations through skill-cli without loading every tool schema into model context.
---

# Skill CLI

Use skill-cli on PATH or the supplied executable. Pass supplied SKILL_CLI_BIN/CONFIG values explicitly; the CLI does not read those variables automatically. Preserve the user's source and identity. Normal commands use the selected profile's local installed registry; --config FILE is isolated, never merged or installed implicitly.

Inspect version/help or `capabilities COMMAND` when syntax is unclear. Capabilities loads no provider/credential. Read only the relevant reference, not the entire catalog/manual.

## Find a tool

```sh
skill-cli list
skill-cli search "framework documentation" --providers --limit 3
skill-cli search "routing examples" --provider docs --limit 3
skill-cli describe docs.search
```

Install only an explicitly selected service with import SOURCE; name/type disambiguate, out exports instead of installing. Missing providers return bounded suggestions, not automatic remote installation. See [configuration.md](references/configuration.md) for setup/identity/credentials.

Native discovery reads installed definitions and eligible public Capability records; sensitive/live sources can require a connection. Search ranks lexical evidence with BM25/Chinese fragments, not business authority. A deployment-documentation match cannot deploy. Use discovered exact IDs, inspect a candidate's contract and expand search only as useful. Best-effort output includes completeness/failures; failure is not evidence no tool exists.

## Call once

Prefer `call ID key=value`. JSON values infer types; --string preserves numeric strings/boolean text. Shell quoting alone does not force string type. Duplicate keys or mixing assignments with args fail. For complex input use --args @file.json; OpenAPI JSON body goes under body.

Schema call --dry-run returns the validated full contract/contractHash/invoked:false; later expect-contract rejects drift. Metadata checks may start/connect a server, but do not grant permission or execute the operation. Raw call uses provider /path or an explicit URL, with separate HTTP semantics; see [invocation.md](references/invocation.md) before HTTP/file/task/result work.

Stdout is one JSON envelope, failures exit nonzero, pretty is for humans. Inspect structured content and supplier business status inside text JSON: outer ok:true does not prove business success. Correct inputs within user intent. Timeout/disconnect/output failure may follow execution: inspect state and existing IDs before repeating a mutation. Calls never automatically replay.

Import a Skill Conf URL once to install its providers and OpenAPI snapshots. Use --conf NAME to select one installation. Local files and complete remote configuration URLs use the same --conf or --config selector. Targetless describe summarizes config safely; describe PROVIDER gives a brief without raw sensitive values; describe PROVIDER.OP loads schema. Calls retain the full configuration policy without installation. Protect explicit full exports; do not reconstruct config from summaries. Read [catalog.md](references/catalog.md) only for remote-config/source authentication or published legacy --catalog execution, which is separate. Supply secrets through trusted references, never business args or URLs.
