# chi 插件网关最小示例

这个示例实现 skill-cli 的三个远端目录接口。核心代码在 [main.go](main.go)，使用 [chi](https://github.com/go-chi/chi) 路由和现有 JSON Schema 校验库，不依赖数据库。内置一个 `demo` skill，提供 `add`、`echo` 两个操作。

| 接口 | 返回或执行 |
|---|---|
| `GET /api/v1/skills?q=add&limit=5` | 搜索 skill 摘要，不返回 schema |
| `GET /api/v1/skills/demo` | 返回 revision 和两个操作的 schema；支持 ETag / 304 |
| `POST /api/v1/skills/demo/invoke` | 校验 revision、参数，再执行选中的操作 |

## 1. 启动服务

在仓库根目录执行。以下公开 Token 仅用于本地演示；服务器默认监听 `127.0.0.1:8788`。

**Bash：**

```bash
export SKILL_GATEWAY_TOKEN=local-demo-token-0123456789
go run ./examples/plugin-gateway
```

**PowerShell：**

```powershell
$env:SKILL_GATEWAY_TOKEN = 'local-demo-token-0123456789'
go run ./examples/plugin-gateway
```

可用 `--listen 127.0.0.1:9000` 更换端口。Ctrl+C 停止服务。

## 2. 用 skill-cli 调用

打开另一个终端，设置相同的演示 Token。`skill-cli` 应已安装或加入 PATH；使用本仓库编译版本时，Bash 可用 `./bin/skill-cli`，PowerShell 可用 `.\bin\skill-cli.exe` 替换命令名。

**Bash：**

```bash
export SKILL_GATEWAY_TOKEN=local-demo-token-0123456789
skill-cli catalog use http://127.0.0.1:8788/api/v1/skills --token-env SKILL_GATEWAY_TOKEN
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills search add
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills list demo
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills describe demo.add
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call demo.add a=2 b=3
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call demo.echo text=hello
```

**PowerShell：**

```powershell
$env:SKILL_GATEWAY_TOKEN = 'local-demo-token-0123456789'
skill-cli catalog use http://127.0.0.1:8788/api/v1/skills --token-env SKILL_GATEWAY_TOKEN
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills search add
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills list demo
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills describe demo.add
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call demo.add a=2 b=3
skill-cli --catalog http://127.0.0.1:8788/api/v1/skills call demo.echo text=hello
```

加法结果的 `data` 为 `{"sum":5}`，echo 为 `{"text":"hello"}`。加 `--pretty` 可以格式化 JSON。演示结束后执行 `skill-cli catalog clear`，清除保存的演示目录选择。

这里使用 **catalog use** 保存 `/api/v1/skills` 的目录鉴权设置；每条发现与调用命令仍通过 `--catalog` 显式选择该目录，不加时命令读取本机已安装的 Provider。`--gateway` 用于连接 `skill-cli serve` 的 `/v1/invoke`，是另一套本机执行接口。

## 3. 服务端处理顺序

```text
chi 路由 → Bearer 认证 → 查找 skill
                         ├─ search：返回摘要
                         ├─ get：ETag 检查 → 返回配置或 304
                         └─ invoke：revision → 查找操作 → JSON Schema → run(arguments)
```

`invoke` 请求体形如：

```json
{"operation":"add","revision":"1","arguments":{"a":2,"b":3}}
```

CLI 自动附带 `X-Skill-Invocation-ID`。成功响应形如：

```json
{"ok":true,"data":{"revision":"1","result":{"sum":5}}}
```

错误使用同一 JSON 结构，例如旧版本返回 HTTP 409：

```json
{"ok":false,"code":"REVISION_CHANGED","error":"Reload the skill; no operation was executed"}
```

服务端在执行前校验参数，即使绕过 CLI 直接发 HTTP，也不能传错类型或增加未知字段。`add` 接受两个 -1,000,000,000 到 1,000,000,000 的整数；`echo.text` 最多 4096 个字符。请求体上限 1 MiB。

## 4. 替换成真实插件

替换 `demo` 的操作定义和对应 `run` 函数：schema 描述输入，`run` 里调用实际 MCP/HTTP 服务。配置变化时更新 `Revision`；ETag 由配置内容自动计算。真实权限校验仍应在网关执行。

这是单身份、单 skill 示例：`next_cursor` 始终为 null，非空 cursor 返回 `CURSOR_EXPIRED`。它不实现 OAuth 签发、多租户授权、审批、持久去重或审计，也不声明去重成功，因此 CLI 显示 `meta.gateway.deduplication: not_confirmed`。每个 POST 都会执行；不要给它添加虚假的 `recorded/replayed` 响应头。

服务器仅允许回环 IP；部署到其他机器前需要接入 HTTPS 和真实身份/授权服务。完整协议见 [gateway-protocol.openapi.json](../../docs/gateway-protocol.openapi.json)。

## 测试

```bash
go test ./examples/plugin-gateway
go test -race ./examples/plugin-gateway
```
