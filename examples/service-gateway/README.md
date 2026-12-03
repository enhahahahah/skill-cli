# 配置目录与原生调用

这是一个可独立复制的 Go + chi 模块，支持静态配置目录和可选的 Runtime 执行网关。配置目录提供与本机文件相同的完整 Config：Agent 通过 --config URL 原生加载并直接调用，不安装或转换配置。目录不生成统一操作参数、不代替本机调用，也不签发服务商凭据。

## 两个配置读取接口

| 请求 | 内容 |
|---|---|
| `GET /api/v1/skill-configs/{name}` | 返回 `{name, revision, description, providers}`；一个配置可以包含多个 Provider |
| `GET /api/v1/skill-configs/{skill}/providers/{provider}/openapi` | 下载该 OpenAPI Provider 的完整原始 JSON/YAML 规范 |

`revision` 是大于零的 JSON 整数，由维护者在整个配置或规范改变时递增。详情里的 `providers` 是按本地提供方名称索引的映射；GitHub 示例包含 `github` 和 `github_docs` 两个 Provider。目录响应不包含 `schema_version` 或 `visibility_id`。MCP/HTTP Provider 使用其真实服务 URL，OpenAPI 的 `spec` 指向规范下载接口。这个接口提供当前快照，不声明不可变版本地址或跨两个请求的版本锁定。

本目录的 `skill-configs.json` 和 `fixtures/github.yaml` 可以直接启动。规范文件路径相对配置文件解析。启动时读取并验证规范：支持自包含 OpenAPI 3.0/3.1 JSON/YAML，拒绝外部引用；单规范上限 16 MiB，规范快照合计 64 MiB，每个配置最多 32 个 Provider，最多 1,000 个配置。请求中不能选择本机文件路径。文件在进程运行期间改变不会跳过验证；修改文件和 revision 后重启服务。

## 启动配置目录

无需启动 Runtime，也无需提供后端令牌。以下前端值仅用于本机演示。生产环境使用随机令牌和 HTTPS。

Bash：

```bash
cd examples/service-gateway
export PLUGIN_GATEWAY_TOKEN=local-directory-demo-01234567890123456789
go run . --config skill-configs.json
```

PowerShell：

```powershell
Set-Location examples/service-gateway
$env:PLUGIN_GATEWAY_TOKEN = 'local-directory-demo-01234567890123456789'
go run . --config skill-configs.json
```

在另一个终端设置相同 PLUGIN_GATEWAY_TOKEN 环境变量，然后为该来源配置下载认证；Bash 和 PowerShell 命令相同：

```bash
skill-cli config source-auth set http://127.0.0.1:8788 --env PLUGIN_GATEWAY_TOKEN --header Authorization
skill-cli --config http://127.0.0.1:8788/api/v1/skill-configs/github describe
skill-cli --config http://127.0.0.1:8788/api/v1/skill-configs/github describe github
skill-cli --config http://127.0.0.1:8788/api/v1/skill-configs/github list
skill-cli --config http://127.0.0.1:8788/api/v1/skill-configs/github describe github.getRepository
skill-cli --config http://127.0.0.1:8788/api/v1/skill-configs/github call github.getRepository owner=cli repo=cli
```

第一条 describe 返回配置的安全摘要；第二条给 Provider 简要投影，均不获取 schema/spec 或解析业务秘密。完整操作 describe 才加载规范。call 原生使用完整配置，保留白名单、Header、OAuth、分页等设置，不经过来源建议/参数转换；不会写入默认注册表。

每条命令重新完整 GET 配置，当前 CLI 无条件缓存；schema 和业务请求另计。来源下载 token 只用于配置/同源规范，不能自动发送给 GitHub 业务 API。最后一步读取公开仓库，受上游限流约束；Notion 等仍需独立的业务账户授权。

需要完整规范化配置时显式保存私有文件，再按同一 --config 模型加载；不要从安全摘要重建配置：

```bash
skill-cli --config http://127.0.0.1:8788/api/v1/skill-configs/github --out ./github-config.json
skill-cli --config ./github-config.json describe
```

仅想安装单个规范时可直接导入已知 spec URL；它只 GET 规范一次，不额外读取配置：

```bash
skill-cli import http://127.0.0.1:8788/api/v1/skill-configs/github/providers/github/openapi --type openapi --name github
```

当前只按已知名称读取配置和规范，GET /api/v1/skill-configs 集合返回404；Skill 元数据与列表均为未来规划。

## 认证、缓存与代理边界

所有目录接口都先验证前端 Bearer Token，再处理详情、规范或条件请求。详情和规范支持标准 `ETag` / `If-None-Match`；无令牌的条件请求仍返回 401，不能用旧 ETag 绕过认证。响应使用 `Cache-Control: private, no-cache`；规范保留原始字节和对应 JSON/YAML Content-Type，不按 Accept 转换格式。

`public_url` 必须由可信本地配置明确指定，控制响应中的绝对规范地址；服务不信任请求的 Host、Forwarded 或 X-Forwarded-* 来生成链接。放在反向代理后时，把它设置为客户端实际访问的 HTTP(S) 来源，并在代理中保留 `/api/v1/skill-configs` 路径。默认服务只监听回环 IP，代理负责 TLS 和部署边界。目录接口不会访问服务 URL、下载远端规范或连接 Runtime；静态 `openapi_file` 只在启动时读取。

这是一个前端令牌对应全部已配置条目的单身份示例。生产多身份服务必须逐次验证配置与规范的访问权限；示例没有实现租户身份、细粒度授权或临时凭据签发。公开定义的结构不支持 command、env、本机密钥引用或自定义客户端凭据，避免把主机执行配置下发给 Agent。

以下章节是独立的 Runtime 执行网关用法，对应 `/api/v1/skills`。它需要另一份 `gateway.json`、Runtime 和不同的后端令牌；与上面的配置目录流程分别使用。

---

# 通过 Runtime 网关执行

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

以下命令在 Bash / PowerShell 相同。`catalog use` 保存当前 profile 的目录鉴权设置；每条发现与调用命令仍通过 `--catalog` 显式选择旧版高级执行服务。可先用 `profiles create service-demo`、`profiles use service-demo` 创建独立配置，结束后切回原 profile。

```bash
skill-cli catalog use http://127.0.0.1:8788/api/v1/skills --token-env PLUGIN_GATEWAY_TOKEN
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills search github
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills list github
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills describe github.search_repositories
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call github.search_repositories query=repo:wolvever/skill-cli perPage=1
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call github.get_me
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call feishu_app.tenant_v2_tenant_query
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills describe dingtalk.getDepartmentDetail
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call dingtalk.getDepartmentDetail dept_id=1
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call deepwiki.read_wiki_structure repoName=facebook/react
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call mslearn.microsoft_docs_search 'query=Azure Functions timeout limits'
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call cloudflare.search_cloudflare_documentation 'query=Workers KV get text value'
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call apisguru.getMetrics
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
