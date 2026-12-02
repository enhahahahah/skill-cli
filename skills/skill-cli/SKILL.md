---
name: skill-cli
description: Discover, inspect, and invoke MCP tools or OpenAPI/HTTP operations through the skill-cli executable, especially when an agent needs external capabilities from a shell without loading every tool schema.
---

# Skill CLI

Use the configured executable (`skill-cli` on PATH or the supplied path). If `SKILL_CLI_BIN` or `SKILL_CLI_CONFIG` is supplied, pass its value explicitly; these variables are not read automatically. Preserve the user's selected source and identity. Change saved configuration, proxy settings or installations when setup is part of the task.

When support or syntax is unclear, inspect `version` and `--help`. Newer builds provide `capabilities` for a small machine-readable command index and `capabilities COMMAND [SUBCOMMAND]` for that command's flags, without loading providers. Older releases may lack it; use help instead. Read only the relevant command/reference, rather than loading the full catalog or manual.

## Discover and inspect

```sh
skill-cli --config providers.json list
skill-cli --config providers.json search "framework documentation" --providers --limit 3
skill-cli --config providers.json search "routing examples" --provider docs --limit 3
skill-cli --config providers.json describe docs.search
```

There are three modes. Native configuration uses `--config FILE` or the saved source. `--gateway URL` calls an already configured trusted runtime without loading local providers. A saved `catalog use URL --credential NAME` or explicit `--catalog URL --catalog-credential NAME` uses the remote `/api/v1/skills` collection. Avoid adding `--config` to remote-catalog calls: it selects native mode or conflicts with explicit catalog flags. See [catalog.md](references/catalog.md) when using a remote collection.

In native mode, `list` and `search --providers` use summaries without opening servers. Tool search ranks lexical evidence with BM25 and bounded Chinese fragments; a match is not proof an operation performs the requested action. Documentation about deployment is not deployment capability. Use exact discovered IDs and inspect the candidate's contract.

Native search defaults to 10 candidates; start smaller and expand when useful. `list PROVIDER --limit 10` is a fallback; `list --tools --limit 0` connects to all providers and enumerates operations. Search/list omit schemas and shorten descriptions; `--full` restores descriptions/annotations. `--refresh` bypasses a catalog cache. `--best-effort` on search or `list --tools` changes `data` from an array to `{items,complete,failures}`; inspect completeness before concluding no matching tool exists. Narrow with `--provider` to isolate failures.

## Invoke once

Prefer simple `call ID key=value` arguments, for example `call demo.add a=2 b=3`. JSON values infer types; other text is a string. Use repeatable `--string key=value` to preserve numeric strings or literal booleans. Shell quoting alone does not force string type. Duplicates and mixing assignments with `--args` fail. The same shorthand works with `plan` and `--dry-run`; it adds no schema request. For complex input use `--args @args.json` or stdin (`--args -`). OpenAPI JSON bodies go under `body`. A plan validates arguments and returns the full contract plus `contractHash`, with `invoked:false`; review it, then call with the same arguments and `--expect-contract HASH`. Contract changes stop execution. Metadata checks can connect/start a server but do not invoke the operation, prove business correctness or grant permission.

```sh
skill-cli --config providers.json call docs.search --args @args.json
```

Stdout is one JSON envelope with `ok`, `data`, or `error/code/hint`; `--pretty` indents it for humans. Invocation failures exit nonzero, including MCP `isError`. Inspect `data.structuredContent` and `data.content` for field/rule/correction details; preserve user intent when correcting inputs. Some servers return business errors inside text JSON without setting `isError`; check the service's success code as well as the envelope. After a timeout/disconnect, verify the outcome before repeating a mutation; calls are never automatically replayed. Keep large results in files and filter in code before showing relevant records to the model.

For `--gateway`, provider credentials stay on the trusted host; the caller still needs its gateway token. On auth errors, check `auth status [name] --check`, or `auth status [provider] --oauth`, on the appropriate host. Readiness does not prove upstream scope or authorization. Explicit OAuth supports PKCE, advertised device consent and revocation; ordinary calls never initiate login. Supply secrets through existing environment/keyring/manager bindings, not tool arguments.

Read [invocation.md](references/invocation.md) for guarded plans, HTTP requests, output shapes, cache/concurrency controls and protocol limits. Read [configuration.md](references/configuration.md) for provider setup, credential storage/rotation or gateway setup. Load only the reference needed for the task.
