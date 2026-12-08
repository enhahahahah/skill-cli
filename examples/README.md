# skill-cli 示例索引

所有命令默认从仓库根目录执行。已安装的命令名为 `skill-cli`；使用仓库二进制时，Bash 替换为 `./bin/skill-cli`，PowerShell 替换为 `.\bin\skill-cli.exe`。配置仅保存凭据引用，不包含真实密钥。

| 场景 | 配置文件 | 使用步骤 |
|---|---|---|
| 钉钉待办 Skill 模板 | [dingtalk-todo/SKILL.md](services/dingtalk-todo/SKILL.md) | 用 import、describe、call 调用，部署前替换示意地址并核对操作 schema |
| 真实服务，逐个直接调用 | [services/](services/README.md)、[public.json](services/public.json) | [服务目录与逐项测试命令](../docs/service-catalog.md) |
| 真实服务经三个目录接口调用 | [service-gateway/runtime.json](service-gateway/runtime.json)、[gateway.json](service-gateway/gateway.json) | [chi 网关部署与 Bash / PowerShell 调用](service-gateway/README.md) |
| 无凭据本地 MCP / SSE / OpenAPI / HTTP | [demo.json](demo.json) | [完整手册](../docs/usage.zh-CN.md)，服务端 `go run ./examples/demo-server --listen 127.0.0.1:8080` |
| OpenAPI 快照 / 引用 / 单独改地址 | [openapi-import/pets.json](openapi-import/pets.json)、[reference.json](openapi-import/reference.json) | [省略 --url、--reference、--clear-url 的完整步骤](openapi-import/README.md) |
| 异步任务与持续等待 | [async-tasks.json](async-tasks.json) | [提交、wait --follow、超时恢复与取消](async-tasks/README.md) |
| 原始文件、multipart 上传与流式下载 | [http-files/config.json](http-files/config.json) | [完整双 shell 示例](http-files/README.md) |
| 按 OpenAPI 操作上传文件 | [openapi-uploads/providers.json](openapi-uploads/providers.json) | [完整双 shell 示例](../docs/usage.zh-CN.md#按-openapi-操作上传)，服务端 `go run ./examples/demo-server --listen 127.0.0.1:8080` |
| OpenAPI SSE 流式响应 | [openapi-sse/providers.json](openapi-sse/providers.json) | [实时输出、NDJSON 和事件间超时](../docs/usage.zh-CN.md#sse-实时响应)，服务端 `go run ./examples/demo-server --listen 127.0.0.1:8080` |
| 目录 OAuth、短期令牌、撤销 | [catalog-oauth.json](catalog-oauth.json) | [配置模板与无账号本地认证演示](catalog-oauth/README.md) |
| MCP OAuth | [oauth.json](services/oauth.json) | [OAuth 手册](../docs/oauth.md)；真实服务需具备相应个人/组织授权 |
| 个人腾讯文档 / GitHub MCP | [personal-mcp.json](services/personal-mcp.json) | [手册的个人账号示例](../docs/usage.zh-CN.md#个人账号示例腾讯文档与-github) |
| 凭据、env / keyring / command 引用 | [credentials.json](credentials.json) | [凭据说明](../docs/credentials.md) |
| HTTP 分页 | [pagination.json](pagination.json)、[pagination-api.json](pagination-api.json) | [手册的分页章节](../docs/usage.zh-CN.md) |
| GLM / 兼容模型评测 | 使用环境变量 `OPENAI_API_KEY`、`OPENAI_BASE_URL`；不保存密钥配置 | [评测命令与测量范围](../benchmarks/README.md)、[GLM-5.3 结果](../benchmarks/RESULTS-GLM53.md) |

`config validate` 只做本地配置检查，不证明依赖已安装、网络可用或账号有权限。说明中标为模板的 OAuth 域名与客户端 ID 必须按自己的网关替换。
