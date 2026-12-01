---
name: skill-cli
description: Discover, inspect, and invoke MCP tools or OpenAPI/HTTP operations through the skill-cli executable, especially when an agent needs external capabilities from a shell without loading every tool schema.
---

# Skill CLI

Use the user's configured executable and providers. Respect existing authorization; a configured tool, search match or valid plan does not authorize an action. Use `skill-cli` on PATH or a supplied path (`bin/skill-cli.exe` in a Windows checkout). If `SKILL_CLI_BIN` or `SKILL_CLI_CONFIG` is supplied, pass its value explicitly: the CLI does not read those variables automatically. Configuration precedence is explicit `--config`, saved `config_source`, then `skill-cli.json`. Sources can be local files or trusted HTTPS catalogs. Operator setup uses `config use`; do not change saved sources, proxies or upgrade the executable unless the task calls for it.

## Discover and inspect

```sh
skill-cli --config providers.json list
skill-cli --config providers.json search "framework documentation" --providers --limit 3
skill-cli --config providers.json search "routing examples" --provider docs --limit 3
skill-cli --config providers.json describe docs.search
```

`list` and `search --providers` use provider/skill summaries without opening servers. Tool search ranks lexical evidence with BM25; it cannot establish that an action is supported. Reject documentation about deployment when the user needs a deployment operation. Use exact IDs from discovery and inspect full contracts; do not invent parameter names.

Search defaults to 10 candidates; start smaller and expand when useful. `list PROVIDER --limit 10` is a fallback; `list --tools --limit 0` connects to all providers and enumerates operations. Search/list omit schemas and shorten descriptions; `--full` restores descriptions/annotations. `--refresh` bypasses a catalog cache. `--best-effort` on search or `list --tools` changes `data` from an array to `{items,complete,failures}`; inspect completeness before concluding no matching tool exists. Narrow with `--provider` to isolate failures.

## Invoke once

Prefer simple `call ID key=value` arguments, for example `call demo.add a=2 b=3`. JSON values infer types; other text is a string. Use repeatable `--string key=value` to preserve numeric strings or literal booleans. Shell quoting alone does not force string type. Duplicates and mixing assignments with `--args` fail. The same shorthand works with `plan` and `--dry-run`; it adds no schema request. For complex input use `--args @args.json` or stdin (`--args -`). OpenAPI JSON bodies go under `body`. A plan validates arguments and returns the full contract plus `contractHash`, with `invoked:false`; review it, then call with the same arguments and `--expect-contract HASH`. Contract changes stop execution. Metadata checks can connect/start a server but do not invoke the operation, prove business correctness or grant permission.

```sh
skill-cli --config providers.json call docs.search --args @args.json
```

Stdout is one JSON envelope with `ok`, `data`, or `error/code/hint`; `--pretty` indents it for humans. Invocation failures exit nonzero, including MCP `isError`. Inspect `data.structuredContent` and `data.content` for field/rule/correction details; preserve user intent when correcting inputs. After a timeout/disconnect, verify the outcome before repeating a mutation; calls are never automatically replayed. Keep large results in files and filter in code before showing relevant records to the model.

For an existing `--gateway URL`, credentials stay on the trusted host and no local provider config is read. On auth errors, check `auth status [name] --check`, or `auth status [provider] --oauth` for OAuth, on that host; local readiness is not upstream authorization validation. Explicit OAuth setup uses `auth discover` then `auth login`; ordinary calls never start consent. Never put secrets in args/config or ask for them in chat.

Read [invocation.md](references/invocation.md) for guarded plans, HTTP requests, output shapes, cache/concurrency controls and protocol limits. Read [configuration.md](references/configuration.md) for provider setup, credential storage/rotation or gateway setup. Load only the reference needed for the task.
