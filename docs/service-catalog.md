# skill-cli使用说明

Run the commands from the repository root with `skill-cli` on PATH. They work in Bash and PowerShell. Service configs and bundled specs live in [`examples/services/`](../examples/services/README.md). Import commands write their configs and snapshots to that directory. Choose unused output names when repeating an import.

- **OpenAPI endpoint count** means listed operations. Two HTTP methods on one path count as two operations.
- **MCP endpoint count** means tools returned by `list`. The URL column gives the server endpoint or setup page for a local server.
- **—** means no complete count was verified. A successful import, tool list, or OAuth metadata check does not establish that an authenticated business call works.

Counts come from the December 8, 2026 Windows build at `51e8a04`, the December 12, 2026 OpenAPI checks at `6de9f24`, and the linked earlier evidence. Vendor specs, tool lists, and account permissions can change. Check `ok` and the exit code when running the commands.

## OpenAPI 服务

| 产品 | 命令 | Endpoint 数量 | 定义 URL |
| --- | --- | ---: | --- |
| GitHub | [命令一览](#openapi-github) | 1,288 | <https://raw.githubusercontent.com/github/rest-api-description/main/descriptions/api.github.com/api.github.com.json> |
| Figma | [命令一览](#openapi-figma) | 59 | <https://raw.githubusercontent.com/figma/rest-api-spec/main/openapi/openapi.yaml> |
| Stripe | [命令一览](#openapi-stripe) | 612 | <https://raw.githubusercontent.com/stripe/openapi/master/openapi/spec3.json> |
| Notion | [命令一览](#openapi-notion) | 24 | <https://raw.githubusercontent.com/makenotion/notion-mcp-server/main/scripts/notion-openapi.json> |
| Jira Cloud | [命令一览](#openapi-jira) | 630 | <https://dac-static.atlassian.com/cloud/jira/platform/swagger-v3.v3.json> |
| Vercel | [命令一览](#openapi-vercel) | 495 | <https://openapi.vercel.sh/> |
| OpenAI API | [命令一览](#openapi-openai-api) | 421 | <https://raw.githubusercontent.com/openai/openai-openapi/master/openapi.yaml> |
| Adyen Checkout v72 | [命令一览](#openapi-adyen) | 31 | <https://raw.githubusercontent.com/Adyen/adyen-openapi/main/json/CheckoutService-v72.json> |
| Discord | [命令一览](#openapi-discord) | 250 | <https://raw.githubusercontent.com/discord/discord-api-spec/main/specs/openapi.json> |
| GitLab | [命令一览](#openapi-gitlab) | 1,973 | <https://gitlab.com/gitlab-org/gitlab/-/raw/master/doc/api/openapi/openapi_v3.yaml> |
| APIs.guru | [命令一览](#openapi-apisguru) | 4 | <https://api.apis.guru/v2/openapi.yaml> |
| Swagger Petstore | [命令一览](#openapi-petstore) | 5 | <https://petstore3.swagger.io/api/v3/openapi.json> |
| DingTalk | [命令一览](#openapi-dingtalk) | 1 | [dingtalk.yaml](../examples/services/auth/dingtalk.yaml) |
| DigitalOcean | [命令一览](#openapi-digitalocean) | — | <https://raw.githubusercontent.com/digitalocean/openapi/main/specification/DigitalOcean-public.v2.yaml> |
| Kubernetes | [命令一览](#openapi-kubernetes) | — | <https://raw.githubusercontent.com/kubernetes/kubernetes/master/api/openapi-spec/swagger.json> |
| Cloudflare | [命令一览](#openapi-cloudflare) | — | <https://raw.githubusercontent.com/cloudflare/api-schemas/main/openapi.json> |
| Elasticsearch | [命令一览](#openapi-elasticsearch) | — | [Spec repository](https://github.com/elastic/elasticsearch-specification) |
| Microsoft Graph | [命令一览](#openapi-microsoft-graph) | — | [Spec repository](https://github.com/microsoftgraph/msgraph-metadata) |
| Asana | [命令一览](#openapi-asana) | 311 | [REST spec](https://raw.githubusercontent.com/Asana/openapi/master/defs/asana_oas.yaml) |
| Confluence Cloud v2 | [命令一览](#openapi-confluence) | 260 | [REST v2 spec](https://dac-static.atlassian.com/cloud/confluence/openapi-v2.v3.json) |
| Supabase Management | [命令一览](#openapi-supabase-management) | 174 | [Management spec](https://api.supabase.com/api/v1-json) |
| HubSpot Contacts | [命令一览](#openapi-hubspot-contacts) | 17 | [Contacts 2026-09 spec](https://raw.githubusercontent.com/HubSpot/HubSpot-public-api-spec-collection/main/PublicApiSpecs/CRM/Contacts/Rollouts/321895/2026-09/contacts.json) |
| Sentry | [命令一览](#openapi-sentry) | 295 | [Bundled REST spec](https://raw.githubusercontent.com/getsentry/sentry-api-schema/main/openapi-derefed.json) |
| Grafana | [命令一览](#openapi-grafana) | 318 | [HTTP API v3 spec](https://raw.githubusercontent.com/grafana/grafana/main/public/openapi3.json) |
| Datadog v2 | [命令一览](#openapi-datadog-v2) | 1,930 | [API v2 spec](https://raw.githubusercontent.com/DataDog/datadog-api-client-go/master/.generator/schemas/v2/openapi.yaml) |
| Twilio Core | [命令一览](#openapi-twilio) | 197 | [Core API spec](https://raw.githubusercontent.com/twilio/twilio-oai/main/spec/json/twilio_api_v2010.json) |
| Azure Key Vault | [验证结果](#openapi-azure-key-vault) | — | [ARM 2025-05-01 spec](https://raw.githubusercontent.com/Azure/azure-rest-api-specs/main/specification/keyvault/resource-manager/Microsoft.KeyVault/KeyVault/stable/2025-05-01/openapi.json) |
| Open-Meteo | [命令一览](#openapi-open-meteo) | 1 | [Forecast spec](https://raw.githubusercontent.com/open-meteo/open-meteo/main/openapi/forecast.yml) |
| Slack Web API archive | [验证结果](#openapi-slack-archive) | — | [Archived Swagger spec](https://github.com/slackapi/slack-api-specs/blob/master/web-api/slack_web_openapi_v2.json) |

## MCP 服务

| 产品 | 命令 | Endpoint 数量 | 定义 URL |
| --- | --- | ---: | --- |
| OpenAI Docs | [命令一览](#mcp-openai-docs) | 5 | <https://developers.openai.com/mcp> |
| DeepWiki | [命令一览](#mcp-deepwiki) | 3 | <https://mcp.deepwiki.com/mcp> |
| Microsoft Learn | [命令一览](#mcp-mslearn) | 3 | <https://learn.microsoft.com/api/mcp> |
| Cloudflare Docs | [命令一览](#mcp-cloudflare-docs) | 2 | <https://docs.mcp.cloudflare.com/mcp> |
| Context7 | [命令一览](#mcp-context7) | 2 | <https://mcp.context7.com/mcp> |
| grep.app | [命令一览](#mcp-grep) | 1 | <https://mcp.grep.app> |
| Svelte | [命令一览](#mcp-svelte) | 4 | <https://mcp.svelte.dev/mcp> |
| Nuxt | [命令一览](#mcp-nuxt) | 15 | <https://nuxt.com/mcp> |
| Astro | [命令一览](#mcp-astro) | 1 | <https://mcp.docs.astro.build/mcp> |
| Hugging Face | [命令一览](#mcp-hugging-face) | 3 | <https://huggingface.co/mcp> |
| Cloudflare Blog | [命令一览](#mcp-cloudflare-blog) | 4 | <https://blog.mcp.cloudflare.com/mcp> |
| Tencent EdgeOne | [命令一览](#mcp-edgeone) | 1 | <https://mcp-on-edge.edgeone.site/mcp-server> |
| GitHub | [命令一览](#mcp-github) | 2 | <https://api.githubcopilot.com/mcp/readonly> |
| Feishu App | [命令一览](#mcp-feishu-app) | 1 | [feishu_app.json](../examples/services/feishu_app.json) |
| DingTalk | [命令一览](#mcp-dingtalk) | 2 | [dingtalk.json](../examples/services/dingtalk.json) |
| Linear | [命令一览](#mcp-linear) | — | <https://mcp.linear.app/mcp/readonly> |
| Feishu Remote | [命令一览](#mcp-feishu) | — | <https://mcp.feishu.cn/mcp> |
| Tencent Docs | [命令一览](#mcp-tencent-docs) | — | <https://docs.qq.com/openapi/mcp> |
| Figma | [命令一览](#mcp-figma) | — | <https://mcp.figma.com/mcp> |
| Notion | [命令一览](#mcp-notion) | — | <https://mcp.notion.com/mcp> |
| Slack | [命令一览](#mcp-slack) | — | <https://mcp.slack.com/mcp> |
| Stripe | [命令一览](#mcp-stripe) | — | <https://mcp.stripe.com> |
| Supabase | [命令一览](#mcp-supabase) | — | <https://mcp.supabase.com/mcp> |
| Vercel | [命令一览](#mcp-vercel) | — | <https://mcp.vercel.com> |
| Atlassian Rovo | [命令一览](#mcp-atlassian) | — | <https://mcp.atlassian.com/v2/mcp> |
| GitLab | [命令一览](#mcp-gitlab) | — | <https://gitlab.com/api/v4/mcp> |
| Sentry | [命令一览](#mcp-sentry) | — | <https://mcp.sentry.dev/mcp> |
| Terraform | [命令一览](#mcp-terraform) | — | <https://mcp.terraform.io/mcp> |
| Tencent Meeting | [命令一览](#mcp-tencent-meeting) | — | [Vendor setup](https://developer.cloud.tencent.com/mcp/server/11834) |
| Playwright | [命令一览](#mcp-playwright) | — | [Vendor setup](https://playwright.dev/docs/getting-started-mcp) |
| AMap | [命令一览](#mcp-amap) | — | [Vendor setup](https://lbs.amap.com/api/mcp-server/summary) |

## 服务命令一览

The sections below record what each check verified. For private data, use your own test account and the vendor's required scopes. Use [credential setup](credentials.md) and [OAuth setup](oauth.md) for account tests.

### OpenAPI github

Import and live call passed. The public repository lookup returned HTTP 200.

```bash
skill-cli import https://raw.githubusercontent.com/github/rest-api-description/main/descriptions/api.github.com/api.github.com.json --type openapi --name github --out examples/services/github-openapi.json
skill-cli --conf examples/services/github-openapi.json list github --limit 0
skill-cli --conf examples/services/github-openapi.json describe github.repos/get
skill-cli --conf examples/services/github-openapi.json call github.repos/get owner=wolvever repo=skill-cli
```

### OpenAPI figma

Import passed.

```bash
skill-cli import https://raw.githubusercontent.com/figma/rest-api-spec/main/openapi/openapi.yaml --type openapi --name figma --out examples/services/figma-openapi.json
skill-cli --conf examples/services/figma-openapi.json list figma --limit 0
```

### OpenAPI stripe

Import passed.

```bash
skill-cli import https://raw.githubusercontent.com/stripe/openapi/master/openapi/spec3.json --type openapi --name stripe --out examples/services/stripe-openapi.json
skill-cli --conf examples/services/stripe-openapi.json list stripe --limit 0
```

### OpenAPI notion

Import passed for this older self-hosted MCP snapshot. Check current API docs before sending a business request.

```bash
skill-cli import https://raw.githubusercontent.com/makenotion/notion-mcp-server/main/scripts/notion-openapi.json --type openapi --name notion --out examples/services/notion-openapi.json
skill-cli --conf examples/services/notion-openapi.json list notion --limit 0
```

### OpenAPI jira

Import passed with the query-free URL. Use your own Jira site for a business request.

```bash
skill-cli import https://dac-static.atlassian.com/cloud/jira/platform/swagger-v3.v3.json --type openapi --name jira --url https://example.atlassian.net --out examples/services/jira-openapi.json
skill-cli --conf examples/services/jira-openapi.json list jira --limit 0
```

### OpenAPI vercel

Import passed.

```bash
skill-cli import https://openapi.vercel.sh/ --type openapi --name vercel --out examples/services/vercel-openapi.json
skill-cli --conf examples/services/vercel-openapi.json list vercel --limit 0
```

### OpenAPI openai-api

Import passed.

```bash
skill-cli import https://raw.githubusercontent.com/openai/openai-openapi/master/openapi.yaml --type openapi --name openai-api --out examples/services/openai-api-openapi.json
skill-cli --conf examples/services/openai-api-openapi.json list openai-api --limit 0
```

### OpenAPI adyen

Import passed with the test host.

```bash
skill-cli import https://raw.githubusercontent.com/Adyen/adyen-openapi/main/json/CheckoutService-v72.json --type openapi --name adyen --url https://checkout-test.adyen.com/v72 --out examples/services/adyen-openapi.json
skill-cli --conf examples/services/adyen-openapi.json list adyen --limit 0
```

### OpenAPI discord

Import passed.

```bash
skill-cli import https://raw.githubusercontent.com/discord/discord-api-spec/main/specs/openapi.json --type openapi --name discord --url https://discord.com/api/v10 --out examples/services/discord-openapi.json
skill-cli --conf examples/services/discord-openapi.json list discord --limit 0
```

### OpenAPI gitlab

Import passed.

```bash
skill-cli import https://gitlab.com/gitlab-org/gitlab/-/raw/master/doc/api/openapi/openapi_v3.yaml --type openapi --name gitlab --url https://gitlab.com --out examples/services/gitlab-openapi.json
skill-cli --conf examples/services/gitlab-openapi.json list gitlab --limit 0
```

### OpenAPI apisguru

The example exposes four allowed operations. The live metrics call returned HTTP 200.

```bash
skill-cli --conf examples/services/public.json describe apisguru.getMetrics
skill-cli --conf examples/services/public.json call apisguru.getMetrics
```

### OpenAPI petstore

The example exposes five allowed operations. The public inventory check returned HTTP 500. Use the local demo for a repeatable check.

```bash
skill-cli --conf examples/services/public.json list petstore --limit 0
skill-cli --conf examples/services/public.json call petstore.getInventory
```

### OpenAPI dingtalk

Describe passed for the bundled department search definition. The token helper used mock responses. A real call needs approved app credentials. [Setup](usage.zh-CN.md#bind-openapi-security-schemes)

```bash
skill-cli --conf examples/services/auth/dingtalk.json describe dingtalk.searchDepartments
# Optional read-only call after configuring the app credentials.
skill-cli --conf examples/services/auth/dingtalk.json call dingtalk.searchDepartments --args '@examples/services/auth/search.json'
```

### OpenAPI digitalocean

Import failed because the parser found mappings in tag descriptions that require strings. This file also has external references.

```bash
skill-cli import https://raw.githubusercontent.com/digitalocean/openapi/main/specification/DigitalOcean-public.v2.yaml --type openapi --name digitalocean --url https://api.digitalocean.com --out examples/services/digitalocean-openapi.json
```

### OpenAPI kubernetes

Import failed on an ambiguous `path` argument in a node-proxy operation. A smaller spec may avoid this operation.

```bash
skill-cli import https://raw.githubusercontent.com/kubernetes/kubernetes/master/api/openapi-spec/swagger.json --type openapi --name kubernetes --url https://127.0.0.1:6443 --out examples/services/kubernetes-openapi.json
```

### OpenAPI cloudflare

The default limit rejected the document. With a 64 MiB limit, import failed on path-level server overrides.

```bash
skill-cli --max-bytes 67108864 import https://raw.githubusercontent.com/cloudflare/api-schemas/main/openapi.json --type openapi --name cloudflare --url https://api.cloudflare.com/client/v4 --out examples/services/cloudflare-openapi.json
```

### OpenAPI elasticsearch

Documented. Download a versioned OpenAPI file as `elasticsearch.yaml` and set the URL to your own instance.

```bash
skill-cli import ./elasticsearch.yaml --type openapi --name elasticsearch --url https://localhost:9200 --out examples/services/elasticsearch-openapi.json
skill-cli --conf examples/services/elasticsearch-openapi.json list elasticsearch --limit 0
```

### OpenAPI microsoft-graph

Documented. Download an OpenAPI artifact for your workload as `microsoft-graph.yaml`. Tenant consent and API permissions are separate.

```bash
skill-cli import ./microsoft-graph.yaml --type openapi --name microsoft-graph --url https://graph.microsoft.com/v1.0 --out examples/services/microsoft-graph-openapi.json
skill-cli --conf examples/services/microsoft-graph-openapi.json list microsoft-graph --limit 0
```

### OpenAPI asana

```bash
skill-cli import https://raw.githubusercontent.com/Asana/openapi/master/defs/asana_oas.yaml --type openapi --name asana --out examples/services/asana-openapi.json
skill-cli --conf examples/services/asana-openapi.json list asana --limit 5
skill-cli --conf examples/services/asana-openapi.json describe asana.getTasks
```

### OpenAPI confluence

```bash
skill-cli import https://dac-static.atlassian.com/cloud/confluence/openapi-v2.v3.json --type openapi --name confluence --out examples/services/confluence-openapi.json
skill-cli --conf examples/services/confluence-openapi.json list confluence --limit 5
skill-cli --conf examples/services/confluence-openapi.json describe confluence.getPages
```

### OpenAPI supabase-management

```bash
skill-cli import https://api.supabase.com/api/v1-json --type openapi --name supabase-management --out examples/services/supabase-management-openapi.json
skill-cli --conf examples/services/supabase-management-openapi.json list supabase-management --limit 5
skill-cli --conf examples/services/supabase-management-openapi.json describe supabase-management.v1-list-all-projects
```

### OpenAPI hubspot-contacts

```bash
skill-cli import https://raw.githubusercontent.com/HubSpot/HubSpot-public-api-spec-collection/main/PublicApiSpecs/CRM/Contacts/Rollouts/321895/2026-09/contacts.json --type openapi --name hubspot-contacts --out examples/services/hubspot-contacts-openapi.json
skill-cli --conf examples/services/hubspot-contacts-openapi.json list hubspot-contacts --limit 5
skill-cli --conf examples/services/hubspot-contacts-openapi.json describe 'hubspot-contacts.get-/crm/objects/2026-09/contacts/{contactId}_/crm/objects/2026-09-beta/{objectType}/{objectId}'
```

### OpenAPI sentry

Use the bundled spec. The [Sentry source spec](https://github.com/getsentry/sentry/blob/master/api-docs/openapi.json) uses external references and fails direct import.

```bash
skill-cli import https://raw.githubusercontent.com/getsentry/sentry-api-schema/main/openapi-derefed.json --type openapi --name sentry-bundled --out examples/services/sentry-openapi.json
skill-cli --conf examples/services/sentry-openapi.json list sentry-bundled --limit 5
skill-cli --conf examples/services/sentry-openapi.json describe "sentry-bundled.List a Project's Issues"
```

### OpenAPI grafana

Set `--url` to the base address of your Grafana instance. The example address is for metadata checks.

```bash
skill-cli import https://raw.githubusercontent.com/grafana/grafana/main/public/openapi3.json --type openapi --name grafana --url https://grafana.example.invalid --out examples/services/grafana-openapi.json
skill-cli --conf examples/services/grafana-openapi.json list grafana --limit 5
skill-cli --conf examples/services/grafana-openapi.json describe grafana.getDashboardByUID
```

### OpenAPI datadog-v2

The live spec lists 1,930 operations. At the time of the check, 10 select another origin. They display an unavailable code in `list` and `describe`, and search skips them. Choose a separate trusted provider configuration for that origin.

```bash
skill-cli import https://raw.githubusercontent.com/DataDog/datadog-api-client-go/master/.generator/schemas/v2/openapi.yaml --type openapi --name datadog-v2 --out examples/services/datadog-v2-openapi.json
skill-cli --conf examples/services/datadog-v2-openapi.json list datadog-v2 --limit 5
skill-cli --conf examples/services/datadog-v2-openapi.json describe datadog-v2.GetMonitorConfigPolicy
```

### OpenAPI twilio

Import uses the original JSON document. The 197 operations and the schema for `ListMessage` were verified.

```bash
skill-cli import https://raw.githubusercontent.com/twilio/twilio-oai/main/spec/json/twilio_api_v2010.json --type openapi --name twilio-core --out examples/services/twilio-core-openapi.json
skill-cli --conf examples/services/twilio-core-openapi.json list twilio-core --limit 5
skill-cli --conf examples/services/twilio-core-openapi.json describe twilio-core.ListMessage --compact
```

### OpenAPI azure-key-vault

Direct import rejected the external reference to the ARM common types file. A bundled spec can be tested separately.

```bash
skill-cli import https://raw.githubusercontent.com/Azure/azure-rest-api-specs/main/specification/keyvault/resource-manager/Microsoft.KeyVault/KeyVault/stable/2025-05-01/openapi.json --type openapi --name azure-key-vault --out examples/services/azure-key-vault-openapi.json
```

### OpenAPI open-meteo

The original forecast spec declares servers at path level. The named forecast call was verified without an explicit business URL.

```bash
skill-cli import https://raw.githubusercontent.com/open-meteo/open-meteo/main/openapi/forecast.yml --type openapi --name open-meteo --out examples/services/open-meteo-openapi.json
skill-cli --conf examples/services/open-meteo-openapi.json describe open-meteo.get:/v1/forecast --compact
skill-cli --conf examples/services/open-meteo-openapi.json call open-meteo.get:/v1/forecast --string latitude=31.23 --string longitude=121.47 'current=["temperature_2m"]' --select /body/current
```

### OpenAPI slack-archive

The archived Web API spec failed Swagger 2.0 schema parsing. Use the [current Slack MCP entry](#mcp-slack) for a supported source to evaluate.

```bash
skill-cli import https://raw.githubusercontent.com/slackapi/slack-api-specs/master/web-api/slack_web_openapi_v2.json --type openapi --name slack-archive --out examples/services/slack-archive-openapi.json
```

### MCP openai-docs

Search returned documentation.

```bash
skill-cli --conf examples/services/public.json list openai-docs --limit 0
skill-cli --conf examples/services/public.json call openai-docs.search_openai_docs 'query=Responses API'
```

### MCP deepwiki

Live read of a public repository wiki passed.

```bash
skill-cli --conf examples/services/public.json list deepwiki --limit 0
skill-cli --conf examples/services/public.json call deepwiki.read_wiki_structure repoName=facebook/react
```

### MCP mslearn

Live documentation search passed.

```bash
skill-cli --conf examples/services/public.json list mslearn --limit 0
skill-cli --conf examples/services/public.json call mslearn.microsoft_docs_search 'query=Azure Functions timeout limits'
```

### MCP cloudflare-docs

Live Workers documentation search passed.

```bash
skill-cli --conf examples/services/public.json list cloudflare --limit 0
skill-cli --conf examples/services/public.json call cloudflare.search_cloudflare_documentation 'query=Workers KV get text value'
```

### MCP context7

Live Vue library resolution and documentation retrieval passed. If resolution returns a different ID, use that ID in the second call.

```bash
skill-cli --conf examples/services/public.json list context7 --limit 0
skill-cli --conf examples/services/public.json call context7.resolve-library-id libraryName=Vue 'query=Vue 3 Composition API'
skill-cli --conf examples/services/public.json call context7.query-docs libraryId=/websites/vuejs 'query=Vue computed values'
```

### MCP grep

Tool listing passed.

```bash
skill-cli --conf examples/services/public.json list grep --limit 0
```

### MCP svelte

Live documentation section listing passed.

```bash
skill-cli --conf examples/services/public.json list svelte --limit 0
skill-cli --conf examples/services/public.json call svelte.list-sections
```

### MCP nuxt

Live public module listing passed.

```bash
skill-cli --conf examples/services/public.json list nuxt --limit 0
skill-cli --conf examples/services/public.json call nuxt.list-modules
```

### MCP astro

Tool listing passed.

```bash
skill-cli --conf examples/services/public.json list astro --limit 0
```

### MCP hugging-face

Anonymous listing returned three tools on December 8. The earlier result had four.

```bash
skill-cli --conf examples/services/public.json list huggingface --limit 0
```

### MCP cloudflare-blog

Tool listing passed.

```bash
skill-cli --conf examples/services/public.json list cloudflare_blog --limit 0
```

### MCP edgeone

Listing and dry run passed. Keep the dry-run flag so the test does not publish a preview.

```bash
skill-cli --conf examples/services/public.json list edgeone --limit 0
skill-cli --conf examples/services/public.json call edgeone.deploy-html --string 'value=<h1>Test</h1>' --dry-run
```

### MCP github

Live account calls passed with a PAT. The example restricts the tool list to these two operations. [Setup](../examples/services/README.md)

```bash
skill-cli auth set github --from-env GITHUB_TOKEN
skill-cli --conf examples/services/github.json list github
skill-cli --conf examples/services/github.json call github.get_me
skill-cli --conf examples/services/github.json call github.search_repositories query=repo:wolvever/skill-cli perPage=1
```

### MCP feishu-app

Live tenant lookup passed with an app identity and `tenant:tenant:readonly`. Install the documented dependencies and set credentials first. [Setup](../examples/services/README.md)

```bash
skill-cli --conf examples/services/feishu_app.json --timeout 90s list feishu_app
skill-cli --conf examples/services/feishu_app.json --timeout 90s call feishu_app.tenant_v2_tenant_query
```

### MCP dingtalk

Live department detail passed with an app identity. The example restricts discovery to two department tools. Install dependencies and set the approved credentials first. [Setup](../examples/services/README.md)

```bash
skill-cli --conf examples/services/dingtalk.json --timeout 90s list dingtalk
skill-cli --conf examples/services/dingtalk.json --timeout 90s call dingtalk.getDepartmentDetail dept_id=1
```

### MCP linear

Auth discovery passed. Account consent was outside the check.

```bash
skill-cli --conf examples/services/oauth.json auth discover linear
```

### MCP feishu

Auth discovery passed in the earlier check. User consent is separate. [Setup](https://open.larkoffice.com/document/mcp_open_tools/end-user-use-remote-mcp-server)

```bash
skill-cli --conf examples/services/oauth.json auth discover feishu
```

### MCP tencent-docs

Documented personal token in `Authorization`. [Setup](https://developer.cloud.tencent.cn/mcp/server/11803)

```bash
skill-cli auth set tencent-docs --from-env TENCENT_DOCS_TOKEN
skill-cli --conf examples/services/personal-mcp.json list tencent_docs
```

### MCP figma

Auth discovery passed. Issuer: `https://api.figma.com`.

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover figma
# Optional account check after reviewing the required access.
skill-cli --conf examples/services/mcp-metadata.json auth login figma --browser
skill-cli --conf examples/services/mcp-metadata.json list figma --limit 10
```

### MCP notion

Auth discovery passed. Issuer: `https://mcp.notion.com`.

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover notion
```

### MCP slack

Auth discovery failed because the resource identifier did not match. Slack also requires an eligible registered app. [Setup](https://docs.slack.dev/ai/slack-mcp-server)

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover slack
```

### MCP stripe

Auth discovery passed. Issuer: `https://access.stripe.com/mcp`. Stripe also supports agent API keys. [Setup](https://docs.stripe.com/mcp)

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover stripe
```

### MCP supabase

Auth discovery passed. Issuer: `https://api.supabase.com`. Use a development project and read-only settings for account tests. [Setup](https://supabase.com/docs/guides/ai-tools/mcp)

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover supabase
```

### MCP vercel

Auth discovery failed because the resource identifier did not match. [Setup](https://vercel.com/docs/agent-resources/vercel-mcp)

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover vercel
```

### MCP atlassian

Documented. Account and tool tests are unverified. [Setup](https://atlassian.github.io/atlassian-mcp-server/)

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover atlassian
```

### MCP gitlab

Documented. Use an eligible GitLab Duo account and your instance URL. [Setup](https://docs.gitlab.com/user/model_context_protocol/mcp_server/)

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover gitlab
```

### MCP sentry

Documented. Use an authorized test project. [Setup](https://github.com/getsentry/toolkit)

```bash
skill-cli --conf examples/services/mcp-metadata.json auth discover sentry
```

### MCP terraform

Documented. Set `TERRAFORM_MCP_TOKEN` to an authorized HCP Terraform token before listing. [Setup](https://developer.hashicorp.com/terraform/mcp-server/deploy/remote-mcp)

```bash
skill-cli --conf examples/services/mcp-metadata.json list terraform
```

### MCP tencent-meeting

Documented stdio server. Save the vendor's launcher and token settings as provider `tencent-meeting` in the indicated file. [Setup](https://developer.cloud.tencent.com/mcp/server/11834)

```bash
skill-cli --conf examples/services/tencent-meeting.json list tencent-meeting
```

### MCP playwright

Documented stdio server. Configure provider `playwright` with the vendor's launcher in the indicated local file. Use an isolated browser profile. [Setup](https://playwright.dev/docs/getting-started-mcp)

```bash
skill-cli --conf examples/services/playwright.json list playwright
```

### MCP amap

Documented. Save the vendor's applicable transport settings under provider `amap` in the indicated file. Configure its key as the vendor requires. [Setup](https://lbs.amap.com/api/mcp-server/summary)

```bash
skill-cli --conf examples/services/amap.json list amap
```

## 其他协议与本地 Demo

SkillHub exposes a raw HTTP ranking API. The office and programming category queries returned HTTP 200. Google Workspace's Discovery JSON and Lark API metadata use vendor-specific formats. Linear also exposes a separate GraphQL API. [SkillHub HTTP API](https://github.com/Tencent/skillhub/blob/main/skills/find-skill-skillhub/references/api.md) · [Google Workspace CLI](https://github.com/googleworkspace/cli) · [Lark CLI](https://github.com/larksuite/cli) · [Linear GraphQL](https://linear.app/developers/graphql)

```bash
skill-cli --conf examples/services/public.json call skillhub '/api/skills?category=office-efficiency&sortBy=downloads&order=desc&pageSize=3'
```

The [local demo](../examples/README.md) runs separately. Start it in one terminal and run the checks in a second.

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

```bash
skill-cli --conf examples/demo.json call demo.add a=2 b=3
skill-cli --conf examples/demo.json call legacy.add a=2 b=3
skill-cli --conf examples/demo.json describe pets.getPet
```

Both addition calls should return 5. The [upload](../examples/openapi-uploads/providers.json) and [streaming](../examples/openapi-sse/providers.json) fixtures cover additional OpenAPI behavior.

## 验证记录

- December 12, 2026, Windows at `6de9f24`. Twelve public documents from eleven products were checked. Seven passed import, full operation listing, and one read-only operation description, for 3,305 listed operations in total. The Open-Meteo forecast passed as direct HTTP. The seven imported providers were checked without customer credentials.
- The follow-up live comparison checked five public specs against the `6de9f24` baseline. Twilio and Open-Meteo passed after the changes. Nuxt listed 15 tools and returned an allowed blog resource. [Comparison commands and measurements](../benchmarks/README.md#public-compatibility-comparison).
- [Public calls](../benchmarks/artifacts/public-probes.json), [earlier tool lists](../benchmarks/artifacts/server-probes-10.json), and the [public walkthrough](public-mcp-walkthrough.md).
- [GitHub account check](research/github-auth-smoke.json), [Feishu app check](research/feishu-app-auth-smoke.json), and [prior read-only service checks](../benchmarks/artifacts/live-gateway-contracts.json).
