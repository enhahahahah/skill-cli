# Public MCP services: one example at a time

Verified **2026-12-01** from this development machine. These are examples for developers using Chinese services/frameworks, not a measured China popularity ranking or proof of reachability from every mainland network. DeepWiki and Context7 are international services. No login, secret, model-provider request or user account data was used in the public examples.

## 1. DeepWiki: understand Vue's repository

[Cognition documents](https://cognition.com/blog/deepwiki-mcp-server) the hosted DeepWiki server as free without authentication. Using [public-walkthrough.json](../examples/services/public-walkthrough.json):

```powershell
$cli = ".\bin\skill-cli.exe"
$cfg = "examples/services/public-walkthrough.json"
& $cli --pretty --config $cfg list deepwiki
& $cli --pretty --config $cfg describe deepwiki.read_wiki_structure
'{"repoName":"vuejs/core"}' | & $cli --pretty --config $cfg call deepwiki.read_wiki_structure --args -
```

Observed: three tools; the call returned Vue documentation sections covering architecture, reactivity, components, compilation, rendering and SSR. This retrieves DeepWiki's repository documentation, not a source-code audit.

## 2. Context7: retrieve Vue coding examples

[Context7's documentation](https://context7.com/docs/api-guide) describes its lookup tools and lower limits without an API key. The following anonymous calls succeeded:

```powershell
& $cli --pretty --config $cfg list context7
& $cli --pretty --config $cfg describe context7.resolve-library-id
'{"libraryName":"Vue","query":"How do I use ref and computed in Vue 3 Composition API?"}' |
  & $cli --pretty --config $cfg call context7.resolve-library-id --args -

# Use the library ID actually returned by resolution.
& $cli --pretty --config $cfg describe context7.query-docs
'{"libraryId":"/websites/vuejs","query":"How to derive a computed value from ref in Vue 3 Composition API?","language":"TypeScript"}' |
  & $cli --pretty --config $cfg call context7.query-docs --args -
```

Observed: two tools; resolution returned `/websites/vuejs`, and querying returned code examples with Vue documentation links. Anonymous quotas and library identifiers can change.

## 3. Tencent EdgeOne: validate a page-preview request

The [official Tencent EdgeOne repository](https://github.com/TencentEdgeOne/edgeone-makers-mcp) publishes a remote quick-preview endpoint separately from its authenticated full-project deployment flow.

```powershell
& $cli --pretty --config $cfg list edgeone
& $cli --pretty --config $cfg describe edgeone.deploy-html
'{"value":"<!doctype html><title>skill-cli example</title><h1>Hello from skill-cli</h1>"}' |
  & $cli --pretty --config $cfg call edgeone.deploy-html --args - --dry-run
```

Observed: one `deploy-html` tool; validation returned `valid:true, invoked:false`. **No page was published.** Removing `--dry-run` calls the deployment tool and publishes the supplied content; only do that for content intended to be public. The preview's anonymous accessibility does not establish anonymous access to Tencent's full project deployment APIs.

## China-service authentication choices

| Service | Documented authentication | Example use | State here |
| --- | --- | --- | --- |
| [Feishu remote MCP](https://open.larkoffice.com/document/mcp_open_tools/end-user-use-remote-mcp-server) | MCP OAuth consent | Search/fetch shared documents | Live metadata passed; user consent still required |
| [Tencent Docs MCP](https://developer.cloud.tencent.cn/mcp/server/11803) | Personal token in `Authorization` | Read documents/spreadsheets | Researched; no account/token used |
| [AMap MCP](https://lbs.amap.com/api/mcp-server/summary) | Developer key | Routes, POIs, weather | Researched; no key used |
| [ModelScope MCP marketplace](https://modelscope.cn/mcp/servers/%40modelscope/modelscope-mcp-server) | Depends on chosen service/deployment; ModelScope service uses account/token setup | Find models/datasets or provision MCP services | Researched; no private deployment URL used |
| Tencent EdgeOne quick preview | No credential in the documented public endpoint configuration | Validate/publish HTML preview | Discovery and dry-run passed |

Do not classify every authenticated service as OAuth. Use existing named credentials for header tokens, and [OAuth login](oauth.md) only when the server publishes the corresponding authorization protocol. AMap's query-key setup is not an OAuth flow; this walkthrough does not place a real key in a URL/config.

For all configured tools rather than provider summaries:

```powershell
& $cli --pretty --config $cfg list --tools --limit 0
# Keep healthy results if a public provider is unavailable:
& $cli --pretty --config $cfg list --tools --best-effort
```

These commands connect to every selected provider. Results omit schemas; inspect one operation with `describe` before constructing arguments.
