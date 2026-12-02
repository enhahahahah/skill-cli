# 用三个目录接口调用真实服务

此示例是一个可独立复制的 Go + chi 模块。它把三个插件目录接口连接到已运行的 `skill-cli serve`，复用后者的 MCP 会话、OpenAPI 解析和凭据管理。`../plugin-gateway` 是内置加法工具的最小示例；这里连接实际服务。

如需先逐个直接调用服务，使用 [real-services 的独立 JSON 配置](../real-services/README.md)，不必启动本目录的网关。其他功能见[完整示例索引](../README.md)。本目录 runtime.json 的 OpenAPI 规范来自 examples/real-services/specs，不依赖 benchmark 文件。

```text
Agent / skill-cli
       │ PLUGIN_GATEWAY_TOKEN
       ▼
chi 插件网关：摘要搜索 → 按需获取选中 skill → 校验版本并调用一次
       │ SKILL_CLI_GATEWAY_TOKEN（不同的令牌）
       ▼
可信主机 skill-cli serve：操作白名单、参数校验、凭据、会话
       ├─ GitHub / DeepWiki / Microsoft Learn / Cloudflare：HTTP MCP
       ├─ 飞书 / 钉钉：官方 stdio MCP 子进程
       └─ APIs.guru：OpenAPI → HTTP GET
```

这是单身份参考实现。生产网关的多租户授权、审批、审计、临时凭据签发和持久幂等账本应在独立服务中实现。示例不确认持久去重；连接中断后不要盲目重放写操作。

## 准备主机

在仓库根目录构建。Windows 可将下面的 `skill-cli` 换成 `.\bin\skill-cli.exe`，Bash 换成 `./bin/skill-cli`。

```bash
go build -o bin/skill-cli ./cmd/skill-cli
npm install --prefix .skill-cli-tools --ignore-scripts --save-exact @larksuiteoapi/lark-mcp@0.5.1 dingtalk-mcp@1.1.21
```

Windows 构建使用 `go build -o bin/skill-cli.exe ./cmd/skill-cli`。Node 脚本路径以仓库根目录为工作目录；OpenAPI `spec` 路径相对 JSON 文件解析。

把已有环境变量存入凭据库，Bash / PowerShell 命令相同：

```bash
skill-cli auth set github --from-env GITHUB_TOKEN
skill-cli auth set feishu-demo-app-id --from-env FEISHU_APP_ID
skill-cli auth set feishu-demo-app-secret --from-env FEISHU_APP_SECRET
skill-cli auth set dingtalk-app-key --from-env DINGTALK_APP_KEY
skill-cli auth set dingtalk-app-secret --from-env DINGTALK_APP_SECRET
```

在[钉钉开发者后台](https://open-dev.dingtalk.com/)创建企业内部应用，从“凭证与基础信息”获取 Client ID / AppKey 和 Client Secret / AppSecret；需要企业开发者权限。在“权限管理”申请 `qyapi_get_department_list`，并完成发布或审批。参见[官方 MCP 说明](https://github.com/open-dingtalk/dingtalk-mcp)。

```powershell
$env:DINGTALK_APP_KEY = Read-Host 'AppKey / Client ID'
$env:DINGTALK_APP_SECRET = [System.Net.NetworkCredential]::new(
  '', (Read-Host 'AppSecret / Client Secret' -AsSecureString)
).Password
skill-cli auth set dingtalk-app-key --from-env DINGTALK_APP_KEY
skill-cli auth set dingtalk-app-secret --from-env DINGTALK_APP_SECRET
Remove-Item Env:\DINGTALK_APP_KEY, Env:\DINGTALK_APP_SECRET
```

飞书使用自建应用身份，需要 `tenant:tenant:readonly` 权限并发布生效；这与个人 OAuth 授权是不同的路径。[飞书官方配置说明](https://github.com/larksuite/lark-openapi-mcp/blob/main/docs/usage/configuration/configuration.md)。GitHub 使用个人令牌，示例同时限制远端 `/readonly` 接口和本地操作白名单；令牌仍需具有所访问资源的权限。[GitHub 官方说明](https://github.com/github/github-mcp-server/blob/main/docs/remote-server.md)。

`runtime.json` 是完整主机配置，凭据用 `${keyring:名称}` 引用。钉钉通过 `dingtalk-memory.mjs` 启动固定版本官方实现：覆盖磁盘 token 缓存，只保留进程内缓存，并抑制可能包含临时 token 的诊断日志。包装器不改变业务请求和响应，不替代应用权限检查。MCP 子进程接收所需应用凭据，应在可信主机运行。

## 启动 Runtime 和插件网关

下面两个公开值仅用于本地演示，不是服务商凭据。生产部署使用不同的随机令牌、HTTPS 和服务端授权。

**终端 A，仓库根目录，Bash：**

```bash
export SKILL_CLI_GATEWAY_TOKEN=local-runtime-demo-01234567890123456789
skill-cli --config examples/service-gateway/runtime.json --provider-timeout 30s serve
```

**终端 A，PowerShell：**

```powershell
$env:SKILL_CLI_GATEWAY_TOKEN = 'local-runtime-demo-01234567890123456789'
skill-cli --config examples/service-gateway/runtime.json --provider-timeout 30s serve
```

**终端 B，Bash：**

```bash
export SKILL_CLI_GATEWAY_TOKEN=local-runtime-demo-01234567890123456789
export PLUGIN_GATEWAY_TOKEN=local-frontend-demo-01234567890123456789
cd examples/service-gateway
go run . --config gateway.json
```

**终端 B，PowerShell：**

```powershell
$env:SKILL_CLI_GATEWAY_TOKEN = 'local-runtime-demo-01234567890123456789'
$env:PLUGIN_GATEWAY_TOKEN = 'local-frontend-demo-01234567890123456789'
Set-Location examples/service-gateway
go run . --config gateway.json
```

两个服务分别只监听 `127.0.0.1:7331` 与 `127.0.0.1:8788`。端口占用时修改监听参数及 `gateway.json` 的 `backend_url`。结束时分别 Ctrl+C。

`--provider-timeout 30s` 为官方 Node MCP 的冷启动和工具发现预留明确期限；不是自动重试。首次调用可能较慢，后续调用复用同一 Runtime 的连接。发现失败返回 HTTP 错误，不伪装成成功的 skill 定义。

## Agent 逐个发现、检查、调用

终端 C 先设置与 B 相同的前端令牌：

```bash
export PLUGIN_GATEWAY_TOKEN=local-frontend-demo-01234567890123456789
```

```powershell
$env:PLUGIN_GATEWAY_TOKEN = 'local-frontend-demo-01234567890123456789'
```

以下命令在 Bash / PowerShell 相同。`catalog use` 保存当前 profile 的选择；可先用 `profiles create service-demo`、`profiles use service-demo` 创建独立配置，结束后切回原 profile。

```bash
skill-cli catalog use http://127.0.0.1:8788/api/v1/skills --token-env PLUGIN_GATEWAY_TOKEN
skill-cli search github
skill-cli list github
skill-cli describe github.search_repositories
skill-cli call github.search_repositories query=repo:wolvever/skill-cli perPage=1
skill-cli call github.get_me
skill-cli call feishu_app.tenant_v2_tenant_query
skill-cli describe dingtalk.getDepartmentDetail
skill-cli call dingtalk.getDepartmentDetail dept_id=1
skill-cli call deepwiki.read_wiki_structure repoName=facebook/react
skill-cli call mslearn.microsoft_docs_search 'query=Azure Functions timeout limits'
skill-cli call cloudflare.search_cloudflare_documentation 'query=Workers KV get text value'
skill-cli call apisguru.getMetrics
skill-cli catalog clear
```

`github` 这个 skill 提供 `get_me`、`search_repositories` 两个 Capability，分别映射到同名 Provider 的两个工具。一个 skill 也能组合多个 Provider：为各 operation 配置不同的 `target` 即可。Agent 只使用 `skill.operation`，提供方与凭据留在主机。

MCP 结果通常在 `data.content[].text`，不保证有 `structuredContent`。部分服务把业务错误放在 text 的 JSON 中，即使未设置 MCP `isError`，也必须检查 `errcode` / `code`。钉钉缺权限时返回 `errcode=88`、`sub_code=60011`，不能因为 CLI 外层 `ok:true` 就视为成功。开通权限后重跑只读查询。

## 三个接口的实现规则

| 接口 | 行为 |
|---|---|
| `GET /api/v1/skills?q=github&limit=5&cursor=...` | 仅检索本地发布摘要，不连接 MCP，不拉所有 schema |
| `GET /api/v1/skills/github` | 仅获取选中 skill 的工具 schema，返回内容绑定 revision，支持鉴权后的 ETag / 304 |
| `POST /api/v1/skills/github/invoke` | 提交 operation、GET 返回的 revision、arguments；检查最新 schema、plan、contractHash 后调用一次 |

搜索摘要中的 `revision` 是配置的发布提示。GET 返回的 revision 加入 schema、操作映射、运行身份摘要，才是调用必须提交的版本。变化返回 `409 REVISION_CHANGED`，不会自动执行新版本。

游标绑定查询、注册表和前端身份，五分钟过期。凭据轮换会改变可见性及版本上下文。业务失败使用 HTTP 200 的 `ok:false` envelope，保留脱敏结构化纠错信息；鉴权、网络和版本失败使用相应 HTTP 错误。响应限制 16 MiB；此示例不代理文件传输或后台任务。

## 测试

```bash
# examples/service-gateway 下；不访问公网、不需要凭据
go test ./...
go vet ./...
node --test dingtalk-memory.test.mjs
```

真实只读测试在仓库根目录运行。先把本模块编译到 `bin/service-gateway`（Windows 加 `.exe`），再执行：

```bash
python scripts/service_gateway_live.py --only github.get_me,feishu_app.tenant_v2_tenant_query,dingtalk.getDepartmentDetail
```

脚本生成两条临时本地网关令牌、启动并清理自己的两个进程，仅报告状态、基本结果检查、耗时，不输出账号资料、正文、令牌或 vendor 日志。需要上述依赖与凭据。默认 CI 不访问真实服务。
