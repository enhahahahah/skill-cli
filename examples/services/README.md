# 真实服务：独立配置与逐个调用

这里提供七份单服务配置及 [all.json](all.json) 汇总配置，可直接调用 MCP / OpenAPI，**不需要启动插件网关**。经网关调用时使用 [service-gateway](../service-gateway/README.md)。所有命令从仓库根目录执行。

[服务目录](../../docs/service-catalog.md)列出每个服务的命令、定义地址和验证结果。[public.json](public.json) 用于公开服务，[mcp-metadata.json](mcp-metadata.json) 用于 OAuth 元数据检查。

| 服务 | 配置 | 凭据 / 应用权限 | 示例操作 |
|---|---|---|---|
| GitHub | [github.json](github.json) | Keyring `github`，个人访问令牌；远端只读 MCP | get_me、search_repositories |
| 飞书 | [feishu_app.json](feishu_app.json) | Keyring `feishu-demo-app-id` / `feishu-demo-app-secret`，发布生效的 `tenant:tenant:readonly` | tenant_v2_tenant_query |
| 钉钉 | [dingtalk.json](dingtalk.json) | Keyring `dingtalk-app-key` / `dingtalk-app-secret`，发布生效的 `qyapi_get_department_list` | getDepartmentDetail、listSubDepartments |
| DeepWiki | [deepwiki.json](deepwiki.json) | 无 | read_wiki_structure |
| Microsoft Learn | [mslearn.json](mslearn.json) | 无 | microsoft_docs_search |
| Cloudflare 文档 | [cloudflare.json](cloudflare.json) | 无 | search_cloudflare_documentation |
| APIs.guru | [apisguru.json](apisguru.json) | 无；本目录附带 [OpenAPI spec](specs/apisguru.yaml) | getMetrics |

## 准备命令与依赖

以下使用已加入 PATH 的 `skill-cli`。仓库构建版本在 Bash 中用 `./bin/skill-cli`，PowerShell 中用 `.\bin\skill-cli.exe` 替代。

只有飞书、钉钉需要 Node 和官方 MCP 包；其他配置无需 Node。安装固定版本：

```bash
npm install --prefix .skill-cli-tools --ignore-scripts --save-exact @larksuiteoapi/lark-mcp@0.5.1 dingtalk-mcp@1.1.21
```

PowerShell 使用相同命令。配置中的 Node 脚本路径以仓库根目录为工作目录；spec 路径相对 JSON 文件解析。钉钉复用 `examples/service-gateway/dingtalk-memory.mjs` 启动器，只依赖其中的 Node 文件，无需编译或启动 Go 网关；它把官方 MCP 的 token 缓存限制在内存并抑制含临时 token 的诊断日志。

## 保存应用凭据

GitHub 在个人访问令牌设置中获取 PAT；飞书、钉钉在各自开发者后台应用的“凭证与基础信息”获取应用凭据。应用权限必须完成平台要求的发布/审批。飞书的应用身份流程不使用个人 OAuth `auth login`。

已有以下环境变量时，两个 shell 都执行相同命令：

```bash
skill-cli auth set github --from-env GITHUB_TOKEN
skill-cli auth set feishu-demo-app-id --from-env FEISHU_APP_ID
skill-cli auth set feishu-demo-app-secret --from-env FEISHU_APP_SECRET
skill-cli auth set dingtalk-app-key --from-env DINGTALK_APP_KEY
skill-cli auth set dingtalk-app-secret --from-env DINGTALK_APP_SECRET
```

也可安全输入单个值，再存入系统凭据库。**Bash：**

```bash
read -r -s -p 'DingTalk AppKey: ' DINGTALK_APP_KEY; echo
read -r -s -p 'DingTalk AppSecret: ' DINGTALK_APP_SECRET; echo
export DINGTALK_APP_KEY DINGTALK_APP_SECRET
skill-cli auth set dingtalk-app-key --from-env DINGTALK_APP_KEY
skill-cli auth set dingtalk-app-secret --from-env DINGTALK_APP_SECRET
unset DINGTALK_APP_KEY DINGTALK_APP_SECRET
```

**PowerShell：**

```powershell
$env:DINGTALK_APP_KEY = Read-Host 'DingTalk AppKey'
$env:DINGTALK_APP_SECRET = [System.Net.NetworkCredential]::new(
  '', (Read-Host 'DingTalk AppSecret' -AsSecureString)
).Password
skill-cli auth set dingtalk-app-key --from-env DINGTALK_APP_KEY
skill-cli auth set dingtalk-app-secret --from-env DINGTALK_APP_SECRET
Remove-Item Env:\DINGTALK_APP_KEY, Env:\DINGTALK_APP_SECRET
```

GitHub 和飞书沿用相同方式，换成表中的环境变量与别名。已存好的凭据不需要重复设置；`auth status NAME --check` 可以检查是否可读取，不证明上游权限有效。

## 逐个调用

以下命令在 Bash / PowerShell 中相同。`--timeout 90s` 覆盖冷启动和网络请求；涉及工具发现的调用另设 `--provider-timeout 30s`。只连接选中的提供方，不要求其他服务已配置凭据。

```bash
# 1. GitHub：本人信息、查找项目
skill-cli --config examples/services/github.json list github
skill-cli --config examples/services/github.json describe github.search_repositories
skill-cli --config examples/services/github.json call github.get_me
skill-cli --config examples/services/github.json call github.search_repositories query=repo:wolvever/skill-cli perPage=1

# 2. 飞书：应用身份查询租户
skill-cli --config examples/services/feishu_app.json --timeout 90s --provider-timeout 30s describe feishu_app.tenant_v2_tenant_query
skill-cli --config examples/services/feishu_app.json --timeout 90s call feishu_app.tenant_v2_tenant_query

# 3. 钉钉：查询根部门及子部门
skill-cli --config examples/services/dingtalk.json --timeout 90s call dingtalk.getDepartmentDetail dept_id=1
skill-cli --config examples/services/dingtalk.json --timeout 90s call dingtalk.listSubDepartments dept_id=1

# 4. DeepWiki：浏览 React 仓库的文档结构
skill-cli --config examples/services/deepwiki.json call deepwiki.read_wiki_structure repoName=facebook/react

# 5. Microsoft Learn：搜索官方文档
skill-cli --config examples/services/mslearn.json call mslearn.microsoft_docs_search 'query=Azure Functions timeout limits'

# 6. Cloudflare：搜索 Workers 文档
skill-cli --config examples/services/cloudflare.json call cloudflare.search_cloudflare_documentation 'query=Workers KV get text value'

# 7. OpenAPI：查询 APIs.guru 目录指标
skill-cli --config examples/services/apisguru.json describe apisguru.getMetrics
skill-cli --config examples/services/apisguru.json call apisguru.getMetrics
```

可信本地 stdio 身份配置继续显式选择；公开 MCP 可导入本机注册表后省略 config：

```bash
skill-cli --config examples/services/dingtalk.json call dingtalk.getDepartmentDetail dept_id=1
skill-cli import https://mcp.deepwiki.com/mcp --name deepwiki
skill-cli search "repository documentation" --provider deepwiki --limit 3
```

显式 config 仅隔离本次调用，不改变当前 profile。汇总查看使用 `skill-cli --config examples/services/all.json list`；只想浏览摘要时用 `list` 或 `search --providers`，不要为了调用一个工具就枚举所有服务器。

## 判断结果

- GitHub：get_me 返回本人字段；搜索结果应含 `wolvever/skill-cli`。
- 飞书：text JSON 中有 tenant 信息；钉钉：`errcode=0` 且有 result。缺少部门权限可能返回 `errcode=88`、`sub_code=60011`。
- 文档服务：应有非空工具结果及相应官方文档链接；这不是对回答语义正确性的自动评分。
- APIs.guru：HTTP status 为 200，body 含 `numAPIs` 等指标。

MCP 不保证返回 structuredContent；检查 `data.content[].text` 的 JSON。外层 `ok:true` 不代表服务业务成功。示例不执行消息发送、创建记录或其他写操作。更多结果类型和错误处理见[使用手册](../../docs/usage.zh-CN.md)。

本地 APIs.guru spec 沿用发布方的 CC0 1.0 标注，来源与文件摘要见 [specs/README.md](specs/README.md)。
