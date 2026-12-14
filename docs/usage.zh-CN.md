# skill-cli 使用手册

skill-cli 为智能体和脚本提供统一工具入口：导入 MCP 或 API 定义，再用 `list → search → describe → call` 发现和调用。普通使用不需要网关，不需要给每条命令传配置文件；远端目录与本机执行网关是可选模式。

本文包含 Bash 与 PowerShell 示例。`example.com` 是部署模板。`skill-cli capabilities call` 返回当前可执行文件实际支持的参数，不读取服务定义或凭据。

## 1. 安装与第一次调用

从 [GitHub Releases](https://github.com/wolvever/skill-cli/releases) 下载程序与 checksums.txt，核对 SHA-256 后安装，详见[安装与升级](install.zh-CN.md)。独立程序不需要 Go；stdio 服务可能需要自己的 Node/Python 环境。

**Bash，源码构建：**

```bash
git clone https://github.com/wolvever/skill-cli.git
cd skill-cli
go build -o bin/skill-cli ./cmd/skill-cli
export PATH="$PWD/bin:$PATH"
skill-cli version
```

**PowerShell，源码构建：**

```powershell
git clone https://github.com/wolvever/skill-cli.git
Set-Location skill-cli
go build -o bin/skill-cli.exe ./cmd/skill-cli
$env:PATH = "$(Join-Path $PWD 'bin');$env:PATH"
skill-cli version
```

已有仓库直接构建即可。PATH 修改仅影响当前终端；version 返回 JSON，帮助和 `--version` 为纯文本。

下面导入与调用命令在两种 shell 中相同：

```bash
skill-cli import https://mcp.deepwiki.com/mcp --name deepwiki
skill-cli list
skill-cli search "repository documentation" --provider deepwiki --limit 3
skill-cli describe deepwiki
skill-cli describe deepwiki.read_wiki_structure
skill-cli call deepwiki.read_wiki_structure repoName=wolvever/skill-cli
```

import 安装定义与可持久化目录，不调用业务操作。describe 提供方显示服务信息；describe 完整操作 ID 只输出一个工具 schema。复制发现结果里的工具名，不猜测名称。

### 本地 demo

终端 A，在仓库根目录启动：

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

终端 B，两种 shell 相同：

```bash
skill-cli --config examples/demo.json list
skill-cli --config examples/demo.json search "add numbers" --limit 3
skill-cli --config examples/demo.json describe demo.add
skill-cli --config examples/demo.json call demo.add a=2 b=3
skill-cli --config examples/demo.json --pretty call demo.add a=2 b=3
```

成功结果含 `structuredContent.sum = 5`。显式 `--config` 是隔离配置：只读该文件，不合并注册表，不自动安装临时示例。pretty 为人类缩进 JSON，默认紧凑输出适合 agent。

## 2. 安装与更新服务

```bash
skill-cli import https://mcp.deepwiki.com/mcp --name deepwiki
skill-cli import ./examples/petstore.yaml --name pets
skill-cli import https://api.example.com/openapi.json --name work --type openapi
skill-cli import ./examples/petstore.yaml --name pets --out ./pets.json
```

默认安装到当前 profile 注册表。省略 type 自动识别；省略 name 从标题、文件名或主机名生成名称，脚本需要稳定 ID 时明确指定。`--out FILE` 只导出隔离配置，不改变注册表。重名替换需 `--replace`；失败保留原定义。

OpenAPI 规范保存为内容摘要快照。显式配置 `--url` 时用该地址。省略时依次查看操作、路径、根级的 `servers`。CLI 将同一 Provider 的操作限制在同一来源（协议、主机、端口）。`--refresh` 检查当前定义下的工具。`update` 检查已安装的远程来源和规范，`upgrade` 更新 CLI 二进制。

已有 `mcpServers` 配置时可选择一个 HTTPS 服务导入。本例从本地文件选择 `nuxt`，安装为 `docs`。导入返回 `verified:false`，命令 `list docs` 才会连接上游检查。

```bash
skill-cli import ./mcp.json --entry nuxt --name docs
skill-cli list docs
```

### 安装整份 Skill Conf

下面的命令在 Bash 和 PowerShell 中相同。把网关域名与配置名替换为实际值。

```bash
skill-cli import https://skill.miaoda.cn/api/v1/skills/weekly-report/skillconf --name weekly
skill-cli list
skill-cli --conf weekly describe
skill-cli --conf weekly list github
skill-cli --conf weekly describe github.getUser
skill-cli update weekly
skill-cli update --force
```

导入会一起保存配置和已验证的 OpenAPI 快照。导入后当前 profile 的发现与调用立即可见，不需要切换配置。`--conf` 是 `--config` 的短写，可选择安装名、文件或完整 URL。安装名和本地导出的快照可省去反复下载。远程 URL 是本次命令的即时配置来源。

在明确选定配置后，`describe getUser` 可解析唯一同名操作。多个候选或发现不完整时，保留同一 `--conf` 并使用完整 `Provider.operation`。CLI 在 MCP 工具调用前通过工具目录检查名称，仍需要连接成功并具备发现权限。显式选择无扩展名的文件时加路径，例如 `--conf ./my-config`。

`update` 分别检查配置和规范。配置 revision 不变时，独立更新的规范仍可生效。`update --force` 完整重拉并校验选中的远端定义。某份配置有依赖检查失败时保留旧版本。

```bash
skill-cli import https://api.example.com/openapi.json --name work --type openapi --url https://api.example.com
skill-cli import https://api.example.com/openapi.json --name work --type openapi --replace
skill-cli list work --refresh
```

远端定义是声明式数据，不能选择本机 Keyring、环境变量、秘密管理器命令或启动 stdio。仅运行用户认可的本地程序；元数据探测可能启动该程序。

### 本机目录与缓存边界

普通命令从当前 profile 的注册表读定义。提供方记录包含来源与可持久化 Capability；OpenAPI 快照另存于同 profile 的 specs 目录。符合公共缓存条件的 MCP 目录可跨进程用于 list/search/describe；带凭据、Header、私有下载绑定或 query 等不符合条件的来源实时发现，不保证离线可用。

`--refresh` 明确检查当前元数据。失败不以旧缓存伪装为成功。提供方缺失时给出错误与有界名称建议，不自动远端安装同名服务。元数据存在不证明服务在线、认证或权限有效。

### 可直接运行的隔离配置

下面保存为仓库根目录的 providers.json；本地 demo 应已启动，spec 相对配置文件解析：

```json
{
  "providers": {
    "deepwiki":{"type":"mcp","transport":"http","url":"https://mcp.deepwiki.com/mcp"},
    "rest":{"type":"http","url":"http://127.0.0.1:8080"},
    "pets":{"type":"openapi","spec":"examples/petstore.yaml","url":"http://127.0.0.1:8080"}
  }
}
```

```bash
skill-cli --config providers.json call pets.getPet --string id=42
```

stdio 的 command 为程序与独立参数数组，env 为子进程环境。非空 allow 同时限制发现和执行；空或省略表示不限制。设置操作白名单后不能用原始 HTTP 绕过。

### Profile

```bash
skill-cli config profiles create work
skill-cli config profiles use work
skill-cli --profile work import https://mcp.deepwiki.com/mcp --name deepwiki
skill-cli --profile work list
skill-cli config profiles list
```

profile 区分安装定义、代理、目录与 OAuth 身份。Keyring 显式别名仍指向同 OS 用户的同一凭据；profile 不是进程安全边界。删除重建同名 profile 会获得新内部身份。

## 3. 搜索与检查

```bash
skill-cli search "repository documentation" --limit 3
skill-cli search "工单" --provider issues --limit 5
skill-cli search "documentation" --providers --limit 3
skill-cli list deepwiki --limit 10
skill-cli describe deepwiki
skill-cli describe deepwiki.read_wiki_structure
skill-cli describe deepwiki.read_wiki_structure --compact
```

提供方搜索返回服务摘要，工具搜索返回操作候选，完整 schema 在 describe 时才输出。自写 Go BM25 对名称、描述、参数名和可信 skill 摘要排序；中文使用有界片段，无模型、SQLite、向量库或搜索服务设置。

用动作明确的查询，例如 `search "show the monitor configuration policy"`。可信本机 Provider 可以用 `"read_only":["GetMonitorConfigPolicy"]` 声明只读候选。显式运行 `search --read-only` 时，CLI 在排序和截断前应用该名单和已有操作权限。`describe --compact` 返回参数位置、必填信息和鉴权摘要。看到 `full_schema_required:true` 时，运行常规 `describe` 获取完整定义。

文字相关不等于业务能力：部署文档工具不能执行部署。找不到时看名称建议、调整查询或浏览一个提供方，不默认枚举全部 schema。原生搜索默认 10 条；limit 0 返回全部匹配，full 恢复完整描述与注解。可信配置可用 `"search_aliases":{"工单":["issue"]}` 补充定向术语，不增加权限。

best-effort 返回 `{items,complete,failures}`，必须检查不完整状态；不能把失败当作没有工具。list --tools 可汇总工具，但实时来源可能因此连接。

### 读取 MCP Resources

把以下配置保存为 `nuxt.json`。在 Bash 和 PowerShell 中都可以用下面的命令读取 Nuxt 博客目录。

```json
{
  "providers": {
    "nuxt": {
      "type": "mcp",
      "transport": "http",
      "url": "https://nuxt.com/mcp",
      "allow_resources": ["resource://nuxt-com/blog-posts"]
    }
  }
}
```

```bash
skill-cli --conf nuxt.json resource list nuxt
skill-cli --conf nuxt.json resource read nuxt resource://nuxt-com/blog-posts
```

资源 URI 交给 MCP Provider 读取。需要下一页时，将返回的 `nextCursor` 原样传给 `resource list --cursor`。资源权限按本机配置中的 URI 单独控制。

## 4. 统一 call

### 按 schema 调用

```bash
skill-cli --config examples/demo.json call demo.add a=2 b=3
skill-cli call pets.getPet --string id=42
skill-cli call work.createTask --args @args.json
```

key=value 对合法 JSON 推断类型，其余为字符串；string 明确保留数字字符串或 true 文本。shell 引号不改变类型推断。重复键、赋值与 args 混用会失败。

复杂参数保存为 args.json。OpenAPI JSON body 放在 body 字段；path/query 参数使用 describe 返回的名字：

```json
{
  "body": {
    "title":"Release checklist",
    "owner":{"id":"42","name":"陈晨"},
    "labels":["release","review"],
    "steps":[{"name":"test","required":true}],
    "metadata":{"attempt":2,"notify":false}
  }
}
```

PowerShell 可写 `--args '@args.json'`。stdin 支持 args -，但简单赋值或文件通常更准确。

### Dry-run 与契约

```bash
skill-cli --config examples/demo.json call demo.add a=2 b=3 --dry-run
skill-cli --config examples/demo.json call demo.add a=2 b=3 --expect-contract sha256:替换为返回摘要
```

schema dry-run 返回完整契约、contractHash、invoked:false。之后用同参数和摘要执行；定义或目标变化则拒绝。元数据检查可能连接/启动 MCP，但不发业务调用；摘要不是授权、审批或远端状态锁。

### 原始 HTTP

```bash
skill-cli --config examples/demo.json call rest /pets/42
skill-cli call https://httpbin.org/anything --json '{"message":"hello"}'
```

provider.operation 是 schema 操作；provider /path 或 HTTP(S) URL 是原始 HTTP。操作名拼错直接失败，不降级。完整 URL 使用无凭据临时提供方，不继承注册表身份。

| 参数 | 作用 |
|---|---|
| -X METHOD / --request | HTTP 方法 |
| -H 'Name:value' / --header | 普通头，不能覆盖鉴权、Cookie、Host 或 framing |
| --json JSON / --json @file | 校验 JSON 并设置 Content-Type；@- 读 stdin |
| -d DATA / --data | form 文本，可重复；@file / @- 显式读取 |
| --data-binary @file | 保留原始 body 字节 |
| -G / --get | data 放入 query，默认 GET |
| --data-urlencode name=value | 编码 query/form 字段 |
| -F field=value / -F field=@file | multipart 字面字段/文件 |
| -T file / --upload-file | 原始文件上传，默认 PUT |
| -o file / --output | 私有原子下载，stdout 是 JSON 回执 |
| -N / --no-buffer | 收到响应体就写入 stdout，适合 SSE 等流式响应 |

body/form 默认 POST，T 默认 PUT，X 覆盖。互斥 body 模式不能混用。raw 没有操作 schema，不接受 expect-contract；raw dry-run 检查路由、文件与大小等约束，不发 HTTP、不发布文件。

**Bash：**

```bash
skill-cli --config examples/demo.json call rest /echo --json '{"message":"你好","items":[1,2]}'
skill-cli --config examples/demo.json call rest /pets/42 -G --data-urlencode verbose=true
```

**PowerShell：**

```powershell
'{"message":"你好","items":[1,2]}' | Set-Content -Encoding utf8 args.json
skill-cli --config examples/demo.json call rest /echo --json '@args.json'
skill-cli --config examples/demo.json call rest /pets/42 -G --data-urlencode verbose=true
```

鉴权放在 provider headers/Keyring/环境引用配置，不把 token 写进 H、业务参数或 URL。

### SSE 实时响应

从仓库根目录启动示例服务。另开一个终端运行后面的命令。Bash 和 PowerShell 使用同一组命令。

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

先检查操作的 `responseStreams`。OpenAPI 操作声明 `text/event-stream` 后，`call -N` 会请求该媒体类型。

```bash
skill-cli --conf examples/openapi-sse/providers.json describe jobs.watchProgress
skill-cli --conf examples/openapi-sse/providers.json call jobs.watchProgress jobId=42 -N
```

`-N` 把响应体实时写入 stdout。Agent 和脚本可加 `--stream-format ndjson`，按行读取完整事件。事件的 `data` 保留为字符串，示例中它包含 JSON。POST 操作也可以接收 SSE 响应。

```bash
skill-cli --conf examples/openapi-sse/providers.json call jobs.watchProgress jobId=42 -N --stream-format ndjson --idle-timeout 90s
skill-cli --conf examples/openapi-sse/providers.json call jobs.startJob --args '@examples/openapi-sse/start-job.json' -N --stream-format ndjson
skill-cli call http://127.0.0.1:8080/jobs/42/events -N -H 'Accept: text/event-stream'
```

NDJSON 示例会先输出两条进度，最后输出完成事件。

```jsonl
{"id":"41","event":"progress","data":"{\"percent\":20}"}
{"id":"42","event":"progress","data":"{\"percent\":60}"}
{"id":"43","event":"completed","data":"{\"resultId\":\"r123\"}"}
```

默认给配置加载、连接和等待响应头留 30 秒。收到响应头后，SSE 默认最多等 90 秒收到第一条完整且数据非空的事件，之后每收到一条这样的事件重新计时。注释心跳、半条事件和空数据事件都不会重置计时。即使服务每 15 秒发一次心跳，连续 90 秒没有业务事件仍会返回 `STREAM_IDLE_TIMEOUT`。

示例服务每隔约 700 毫秒推送下一条事件。用 200 毫秒的空闲时限测试失败路径，第一条进度仍可读取，等待下一条时命令退出并报告 `STREAM_IDLE_TIMEOUT`。

```bash
skill-cli --conf examples/openapi-sse/providers.json call jobs.watchProgress jobId=42 -N --stream-format ndjson --idle-timeout 200ms
```

流式模式默认没有总时限。若调用最多只能运行两分钟，在命令上加 `--timeout 2m`。直接 HTTP 响应为其他媒体类型时，`-N` 也能实时输出，显式设置的空闲时限按收到字节重新计时。`--idle-timeout` 和 `--stream-format` 都需与 `-N` 一起使用。普通 `call` 仍在总时限内读取完整响应，再输出一个 JSON 信封。

stdout 只输出流数据，可以用 shell 重定向保存。CLI 在 stderr 输出 JSON 错误，失败时返回非零退出码。事件流含有效 ID 时，`data.lastEventId` 可用于定位最后处理的事件。`--max-bytes` 在 SSE 模式限制单条事件或单行的大小，整个事件流可以超过该预算。若把输出交给另一个进程，该进程需要持续读取。下游停止读取时，系统管道可能阻塞写入，取消网络请求无法解除该阻塞。

流式调用通过本机 CLI 执行，搭配 `--conf` 选择配置，支持直接访问配置内的 HTTP 服务。需要检查调用契约或保存普通调用的 JSON 信封时，使用不带 `-N` 的命令。若操作同时接收文件并返回 SSE，可以把本章的 `-N` 与下章的 `--file` 一起使用。

已经收到的事件可以继续使用。服务端正常关闭连接代表传输结束，任务是否完成由业务事件或状态接口决定。发生中断后，先保存已收到的事件 ID，再按服务文档查询进度或续读。直接 HTTP 调用可以按服务约定传入 `-H 'Last-Event-ID: 42'`。CLI 不会自动重新提交 POST。

## 5. 文件、结果与错误

### 按 OpenAPI 操作上传

在仓库根目录启动本地示例服务。以下命令在 Bash 和 PowerShell 中相同。

如果在 Windows 上使用 Git Bash，先运行 `export MSYS2_ARG_CONV_EXCL='*'`，让 `/body` 等绑定路径保持原样。

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

先用 `describe` 查看操作接收的媒体类型和文件字段，再用 `--file '/字段路径=本地文件'` 传入文件。路径以调用参数对象为根。例如 `/body` 是完整请求体，`/body/file` 是请求体中的字段，`/body/attachments/0` 是数组的第一项。普通参数仍用 `--args` 传入。示例使用小文本文件检验封装和字节传输，服务端返回格式、字节数与 SHA-256。

```bash
skill-cli --conf examples/openapi-uploads/providers.json describe uploads.uploadPdf
skill-cli --conf examples/openapi-uploads/providers.json call uploads.uploadPdf --file '/body=examples/openapi-uploads/sample.txt' --dry-run
skill-cli --conf examples/openapi-uploads/providers.json call uploads.uploadPdf --file '/body=examples/openapi-uploads/sample.txt'
```

以下每条命令覆盖一种请求形态。JSON 和表单字段需要 Base64 时，CLI 依照规范转换文件，调用方直接传路径。

```bash
# 命名 multipart，两个附件同名，并带 JSON 元数据 part
skill-cli --conf examples/openapi-uploads/providers.json call uploads.attach --args '@examples/openapi-uploads/metadata.json' --file '/body/attachments/0=examples/openapi-uploads/sample.txt' --file '/body/attachments/1=examples/openapi-uploads/sample.txt'
# OpenAPI 3.2 有序 multipart
skill-cli --conf examples/openapi-uploads/providers.json call ordered.uploadMixed --args '@examples/openapi-uploads/ordered-metadata.json' --file '/body/1=examples/openapi-uploads/sample.txt'
skill-cli --conf examples/openapi-uploads/providers.json call ordered.uploadRelated --args '@examples/openapi-uploads/ordered-metadata.json' --file '/body/1=examples/openapi-uploads/sample.txt'
# JSON 字段接收 Base64。该操作还支持其他媒体类型，显式选择 JSON
skill-cli --conf examples/openapi-uploads/providers.json call uploads.ingest --content-type application/json --file '/body/file=examples/openapi-uploads/sample.txt'
# URL 编码表单和整个编码文本体
skill-cli --conf examples/openapi-uploads/providers.json call uploads.uploadForm --file '/body/file=examples/openapi-uploads/sample.txt'
skill-cli --conf examples/openapi-uploads/providers.json call uploads.uploadText --file '/body=examples/openapi-uploads/sample.txt'
# XML 字段和已序列化的完整二进制请求体
skill-cli --conf examples/openapi-uploads/providers.json call uploads.uploadXml --args '@examples/openapi-uploads/xml-metadata.json' --file '/body/file=examples/openapi-uploads/sample.txt'
skill-cli --conf examples/openapi-uploads/providers.json call uploads.uploadContainer --file '/body=examples/openapi-uploads/sample.txt'
# 极小文件编码到 query、path 和 header
skill-cli --conf examples/openapi-uploads/providers.json call uploads.importSmall --file '/file=examples/openapi-uploads/sample.txt' --file '/pathFile=examples/openapi-uploads/sample.txt' --file '/X-Upload-File=examples/openapi-uploads/sample.txt'
# Swagger 2.0 文件表单
skill-cli --conf examples/openapi-uploads/providers.json call legacyUpload.uploadFile --file '/body/file=examples/openapi-uploads/sample.txt'
```

`describe` 的 `requestBodyOptions` 列出媒体类型、对应的 `bodySchema` 和 `fileBindings`。示例中的 `/body/attachments/*` 表示数组元素，调用时填上具体下标。当多个媒体类型都支持同一绑定时，用 `--content-type` 选择。文件位置和 schema 允许时，可用 `--file-encoding '/body/file=data-url'` 指定编码。支持 `raw`、`base64`、`base64url`、`base64url-padded`、`data-url`、`hex`、`text` 和 `bytes`。其中 `data-url` 要求字段声明 `contentMediaType`，`text` 要求 UTF-8，`bytes` 对应整数数组。完整 XML、Protobuf 或自定义容器可按声明的媒体类型发送已序列化的文件。结构化 XML 支持明确描述的元素、属性与数组映射。

Multipart 支持规范声明的具体 part 媒体类型和受支持的固定 part 头。需要嵌套 multipart 或自定义 MIME 封装时，先构造完整请求体，再走下节的手工 HTTP 传输。

上传计划只返回目标、媒体类型、文件绑定位置、字节数与 `contractHash` 等元数据。需要固定契约时，确认计划后在相同命令上换用 `--expect-contract HASH`。默认传输预算为 64 MiB，最多绑定 32 个文件。源文件总量与编码后的请求体各自校验，结构化编码另有 64 MiB 缓冲上限。URL 与上传参数头适用 8 KiB 上限。预签名上传、分片和断点续传按上游协议逐步调用。

### 手工 HTTP 文件传输

**Bash：**

```bash
printf 'hello skill-cli\n' > sample.txt
skill-cli --config examples/demo.json call rest /files/raw -X POST -T ./sample.txt -H 'Content-Type:text/plain'
skill-cli --config examples/demo.json call rest /files/multipart -F attachment=@./sample.txt -F title=demo
skill-cli --config examples/demo.json call rest /files/download -o ./download.bin
```

**PowerShell：**

```powershell
Set-Content -Path ./sample.txt -Value 'hello skill-cli' -Encoding utf8
skill-cli --config examples/demo.json call rest /files/raw -X POST -T ./sample.txt -H 'Content-Type:text/plain'
skill-cli --config examples/demo.json call rest /files/multipart -F 'attachment=@./sample.txt' -F title=demo
skill-cli --config examples/demo.json call rest /files/download -o ./download.bin
```

本机文件通过原生模式下显式文件参数打开。传给服务的是编码后的字段或文件字节。预签名 PUT 可把签发方返回的 URL 作为此次 HTTP 调用的目标，并使用它要求的请求头。

o 保存原始响应，output-file 保存 JSON，不能同用。父目录需存在；默认不覆盖，明确替换普通文件时加 overwrite；o - 不把二进制写 stdout。服务端文件名不参与路径选择。

下载边读边计算字节/SHA-256，先写同目录私有文件，完整后原子发布。transfer-max-bytes 默认 64 MiB，上限 1 GiB；multipart 头/boundary 计入发送前预算。最多 32 文件、64 字段，头与字面字段共不超过 1 MiB。JSON 仍受 max-bytes 限制。

Raw HTTP transfers use a fresh connection for each request. This avoids transparent replay when Go detects a stale reused connection and keeps streaming uploads on a single attempt. On a transfer failure, inspect `data.failure_stage` and `data.failure_reason`. For example, `tls` / `tls_handshake` means TLS negotiation failed, `response_headers` / `response_protocol` means the HTTP response was invalid, and `response_body` / `response_incomplete` means the body ended early. A local publication failure is reported separately from an upstream request failure. Check provider state before retrying an operation with an unknown outcome.

源必须普通文件，拒绝符号链接。保留描述符并检查大小/修改时间，但不是不可变快照，不应并发改写。上传摘要不证明服务端持久化；multipart 摘要包含完整 MIME body。

回执不含本机路径；成功下载含 status、download.bytes、download.sha256、saved:true。invocation_attempted 仅表示发起调用。断连、源变化或发布失败可能已有上游效果，先检查，不因缺文件重放写操作。Unix 文件 0600，Windows 使用当前用户受保护 ACL；崩溃残留 .skill-cli-transfer-* 由操作者清理。

### 选择与保存结果

```bash
skill-cli --config examples/demo.json call demo.add a=2 b=3 --select /structuredContent/sum
skill-cli --config examples/demo.json call demo.add a=2 b=3 --output-file sum.json
skill-cli --config examples/demo.json call demo.add a=2 b=3 --store-result
skill-cli result list
skill-cli result get result_替换为ID
skill-cli result delete result_替换为ID
```

select 是相对 data 的 RFC6901 路径，不执行 jq/脚本；缺字段失败，原失败不变成功。max-output-bytes 限制选择后整条 stdout，max-bytes 限制缓冲 JSON，不是总内存预算。

只有显式 store-result 保存选中信封，下载只保存回执。默认 TTL 24 小时、每 profile 256 MiB，可用 result-ttl/result-quota 调整。本地明文受 OS 权限保护，不随上游撤权消失；按访问清理当前分区，删除 profile 不会后台擦除旧目录。

### 判断业务结果

多页结果需要已配置的 GET 分页映射，并明确限制页数/条数。例如使用随仓库提供的本地 demo 配置：

```bash
skill-cli --config examples/pagination.json call records /paged-records --paginate --max-pages 3 --max-items 10
```

部分结果仍是 incomplete，不能因为已有 items 就假设完整。MCP 和远端执行目录不自动分页，注解也不授权无限循环。

stdout 是一条 ok/data 或 ok:false/error/code/hint/data JSON；失败退出非零，包括 MCP isError。检查结构化纠错信息后可在用户意图内修正参数；超时/断连先确认结果。

外层 ok:true 或没有 isError 不保证业务成功。部分 MCP 把 API JSON 放在 content[].text，需要读取业务 code/status。例如钉钉 errcode:88 是权限不足，errcode:0 才是该 API 成功；不要把连接成功写成业务成功。按供应商定义判断，不把一家规则套给所有工具。

选择字段、存储或打印失败可能发生在调用之后。保留原结果/恢复 ID，不因此重复 mutation；认证失败不自动登录、升权或重放。

## 6. 凭据与 OAuth

### Headers、env 与 Keyring

网络请求用 headers，stdio 用 env；支持固定值与 `${VARIABLE}` / `${keyring:别名}`，无需重复 Header 配置。保存为 github.json：

```json
{"providers":{"github":{"type":"http","url":"https://api.github.com","headers":{"Authorization":"Bearer ${keyring:github}","Accept":"application/vnd.github+json"}}}}
```

用户或秘密管理器已提供 GITHUB_TOKEN 后，两种 shell 相同：

```bash
skill-cli auth set github --from-env GITHUB_TOKEN
skill-cli auth status github --check
skill-cli --config github.json call github /user
skill-cli auth set github --from-env NEW_GITHUB_TOKEN --replace
skill-cli auth delete github
```

github 是自选别名，配置与存储同名即可。配置里的 Keyring 引用指向秘密存储，Windows、macOS 和 Linux 的默认存储相同。

`skill-cli config secret-store` 显示当前使用的存储及其来源。默认是 `file`：Keyring 引用、`auth set` 保存的凭据和 OAuth 会话保存在设置目录下的 `secrets/`（macOS 为 `~/Library/Application Support/skill-cli/secrets`），每项一个仅当前用户可读写的明文文件。执行 `skill-cli config secret-store keyring` 可改用系统凭据库（Windows Credential Manager、macOS Keychain、Linux/BSD Secret Service），该选择对所有 profile 生效。

两种存储互不相通，切换后需要重新执行 `auth set` 或 `auth login`。文件存储只靠文件权限保护，备份和同步工具可能复制这些文件；两种存储都不是对同 OS 用户其他进程的隔离边界。环境变量 `SKILL_CLI_SECRET_STORE=file` 或 `keyring` 可以为单个进程覆盖已保存的选择，它需要在每个使用凭据的进程中设置；取值错误时返回 `CONFIG_ERROR`。

普通 Keyring 条目上限 2,560 字节，env/command 上限 64 KiB，OAuth 分块保存。可信 credentials 可引用既有秘密管理器命令，不隐含 shell。status --check 只证明本地就绪；新 HTTP 取新值，已有流/stdio 需重启，删本地副本不撤销上游。

### 飞书应用身份

[examples/services/feishu-app.json](../examples/services/feishu-app.json) 用官方 stdio MCP 与应用身份，需 tenant:tenant:readonly 权限并发布生效：

```bash
npm install --prefix .skill-cli-tools --ignore-scripts --save-exact @larksuiteoapi/lark-mcp@0.5.1
skill-cli auth set feishu-demo-app-id --from-env FEISHU_APP_ID
skill-cli auth set feishu-demo-app-secret --from-env FEISHU_APP_SECRET
skill-cli --config examples/services/feishu-app.json describe feishu_app
skill-cli --config examples/services/feishu-app.json call feishu_app.tenant_v2_tenant_query
```

Keyring 通过 APP_ID/APP_SECRET 注入子进程。获取应用 token、MCP 初始化、业务授权是不同检查；权限不足需控制台开通发布，再明确调用。不要写真实 App Secret。

### MCP OAuth

```json
{"providers":{"work":{"type":"mcp","transport":"http","url":"https://mcp.example.com/mcp","oauth":{"scopes":["read"]}}}}
```

```bash
skill-cli --config oauth.json auth discover work
skill-cli --config oauth.json auth login work --browser
skill-cli --config oauth.json auth status work --oauth
skill-cli --config oauth.json auth logout work --revoke
```

显式登录支持 PKCE、回环回调、声明的设备授权。预注册 secret 从 Keyring 引用；device 模式需 client_id。会话在秘密存储中，请求前按需刷新；401 不重放，撤销失败保留会话。普通调用不交互登录；见 [OAuth](oauth.md)。

### Resume device authorization

Use this flow when your MCP server advertises a device authorization endpoint. Configure a registered client in the provider's OAuth settings before you start. For Tencent Docs, first confirm the registration and device settings with the service operator. The live discovery check confirmed the endpoints.

Save `device.json` with your server URL, registered client, and issuer. The following file uses example values.

```json
{
  "providers": {
    "work": {
      "type": "mcp",
      "transport": "http",
      "url": "https://work.example.com/mcp",
      "oauth": {
        "issuer": "https://auth.example.com",
        "client_id": "work-cli",
        "redirect_url": "http://127.0.0.1:8765/callback"
      }
    }
  }
}
```

```bash
skill-cli --conf device.json auth discover work
skill-cli --conf device.json auth login work --handoff
skill-cli --conf device.json auth status work --flow auth_FLOW_ID
```

These commands work in Bash and PowerShell. A login response looks like this:

```json
{
  "ok": true,
  "data": {
    "flow_id": "auth_0123456789abcdef0123456789abcdef",
    "status": "user_action_required",
    "verification_uri": "https://auth.example.com/device",
    "user_code": "ABCD-EFGH",
    "expires_at": "2026-12-07T09:00:00Z",
    "poll_after_seconds": 5
  }
}
```

Show the link and user code to the user, then release the current task. The server can also supply a prefilled link in `verification_uri_complete`. The CLI keeps the device code in the secret store: owner-only files by default, or the OS keyring after `config secret-store keyring`. Both commands must use the same store. When the user finishes, run the status command with the returned flow ID.

| Status | Action |
| --- | --- |
| `user_action_required` | Ask the user to visit the verification page and follow its instructions. |
| `pending` | Wait at least `poll_after_seconds` before the next check. |
| `authorized` | Resume the original task. |
| `denied` or `expired` | End the pending task or start a new flow with the user's agreement. |
| `failed` | Check the registered client's OAuth settings before starting a new flow. |

If a status check returns `AUTH_FLOW_BUSY`, wait one second before trying again.

Run both commands on the same host, under the same OS user and CLI profile. If the server uses browser PKCE instead, run `auth login PROVIDER --browser` on the host that receives the loopback callback. [Authorization design and service examples](auth-design.md)

### Bind OpenAPI security schemes

Use a trusted local config with an explicit service URL. Map the scheme declared in the spec to a named credential. For example, if the spec declares `PartnerKey` as an API key in the `X-Partner-Key` header, save the following as `orders.json`. Replace the example origin and spec path with your service values.

```json
{
  "credentials": {
    "orders-key": {"source": "keyring"}
  },
  "providers": {
    "orders": {
      "type": "openapi",
      "url": "https://orders.example.com",
      "spec": "./orders.yaml",
      "auth_bindings": {
        "PartnerKey": {"credential": "orders-key"}
      }
    }
  }
}
```

```bash
skill-cli auth set orders-key --from-env ORDERS_API_KEY
skill-cli --conf orders.json describe orders.listOrders
skill-cli --conf orders.json call orders.listOrders
```

For a managed OAuth scheme, add this entry inside `providers.orders.auth_bindings`. The name must match the scheme in the spec. Register the loopback URL with the issuer. Use one managed OAuth binding per provider.

```json
{
  "UserOAuth": {
    "oauth": {
      "issuer": "https://auth.example.com",
      "client_id": "orders-cli",
      "redirect_url": "http://127.0.0.1:8765/callback",
      "scopes": ["orders:read"]
    }
  }
}
```

```bash
skill-cli --conf orders.json auth login orders --browser
skill-cli --conf orders.json auth status orders --oauth
```

The CLI renews the session before a request when needed. `AUTH_REQUIRED` asks the user to sign in. `OAUTH_UNAVAILABLE` indicates a temporary token service problem.

When bindings are configured, use named operations such as `orders.listOrders`. The CLI checks each operation's security requirements before it sends the request. It supports API keys in headers and bearer tokens. If more than one usable security alternative remains, set `auth_preference` to the scheme names in the preferred alternative, for example `["PartnerKey", "UserOAuth"]`.

The [DingTalk example](../examples/services/auth/dingtalk.json) uses a trusted command source for a short-lived application token. Set `DINGTALK_APP_KEY` and `DINGTALK_APP_SECRET` in the environment for an app with department search permission. Use Python 3 and run from the repository root.

```bash
skill-cli --conf examples/services/auth/dingtalk.json describe dingtalk.searchDepartments
skill-cli --conf examples/services/auth/dingtalk.json call dingtalk.searchDepartments --args '@examples/services/auth/search.json'
```

The command source gets an application token from DingTalk. The provider sends it in `x-acs-dingtalk-access-token`. The application credentials remain in the local environment. [Credential configuration](credentials.md)

### 私有来源和代理

定义下载与业务认证独立；可信本地 source-auth 给固定来源绑定 Keyring/env，文档不能选另一来源秘密。拒绝重定向、跨来源秘密转发和来源 URL 中的凭据/query。

```bash
skill-cli auth set spec-source --from-env SPEC_TOKEN
skill-cli config source-auth set https://specs.example.com --keyring spec-source --header Authorization
skill-cli import https://specs.example.com/openapi.json --name work
```

```bash
skill-cli proxy set http://127.0.0.1:7890
skill-cli proxy show
skill-cli --proxy http://127.0.0.1:7890 list
skill-cli proxy clear
```

代理 URL 无密码，未选择时可用环境代理。OAuth 私网需显式可信 network 策略，普通代理不绕过目的地址限制。

## 7. 本机任务与可选执行网关

### 用同一组参数前台执行或启动任务

在仓库根目录运行 `go run ./examples/demo-server --listen 127.0.0.1:8080`，它提供示例 MCP 服务。实际使用时换成自己的本地配置与服务。以下命令在 Bash 和 PowerShell 中相同。

```bash
skill-cli --conf examples/demo.json describe demo.slow_add
skill-cli --conf examples/demo.json call demo.slow_add a=2 b=3 seconds=4
skill-cli --conf examples/demo.json task start demo.slow_add a=2 b=3 seconds=4
```

`call` 等待结果后退出。`task start` 启动一个一次性 CLI worker，返回 `data.task_id` 和 `data.state` 后退出。worker 执行同一调用，无需本地监听端口或常驻进程。把返回的 ID 传给另一个 CLI 进程即可查询。同一 profile 可以访问自己的任务。

```bash
skill-cli task status <task_id>
skill-cli task wait <task_id> --wait-timeout 2s
skill-cli --timeout 30s task wait <task_id> --follow
```

以上 `<task_id>` 表示实际 ID，请替换整段占位符。如果仍在运行，`task wait` 正常退出并返回 `queued` 或 `running`。完成后结果在 `data.result`。再次等待时传入原 ID。等待时限只影响这次查询。停止执行可使用 `task cancel <task_id>`。上游已经接收的任务可能继续执行。

`task start` 的 worker 默认最多运行 30 分钟。可用 `--timeout` 设置更短的执行时限。若 worker 在发送请求后丢失且没有保留结果，状态为 `outcome_unknown`。此时先用服务端记录核对结果。CLI 不会重新提交。使用同一 profile、同一 `SKILL_CLI_HOME` 读取本机任务。需要运行 worker 的环境须允许同一 CLI 启动普通子进程。本机任务和结果保存在 profile 的 `tasks` 目录，当前由用户按需清理。

### 在本机配置长时限 OpenAPI 操作

在本机 Skill Conf 的 OpenAPI Provider 下添加 `execution`。键使用 OpenAPI 的 `operationId`。平台通过环境变量 `SKILL_CLI_CATALOG_URL` 指定 Skill Hub 时，从该地址及其子路径下载或 import 的配置也可以携带 `execution`，写法相同；其他远程地址的配置携带 `execution` 会返回 `CONFIG_ERROR`。OpenAPI 仍定义业务地址、参数与响应媒体类型。以下规则适用于响应包含 `base_resp.status_code`、`data.status` 和 `data.audio` 的音乐操作。

```json
{
  "providers": {
    "music": {
      "type": "openapi",
      "spec": "./music.openapi.json",
      "execution": {
        "generate": {
          "response_header_timeout": "4m",
          "event_idle_timeout": "100s",
          "total_timeout": "8m",
          "success_code_pointer": "/base_resp/status_code",
          "complete_when": {"pointer": "/data/status", "equals": 2},
          "save": {"pointer": "/data/audio", "encoding": "hex", "format": "mp3"}
        }
      }
    }
  }
}
```

用自己的 OpenAPI 文件替换示例路径。该操作应声明 `text/event-stream`。按服务所需的请求字段准备 `music-args.json`，其中 `body` 对应 OpenAPI 的 JSON 请求体。按同一 Provider 的 `headers` 或 `auth_bindings` 配置凭据。

```bash
skill-cli --conf music.conf.json describe music.generate
skill-cli --conf music.conf.json call music.generate --args '@music-args.json'
skill-cli --conf music.conf.json task start music.generate --args '@music-args.json'
```

前台 `call` 与本机 worker 都等待完整的成功事件，检查 MP3 文件头，并返回本地文件路径、格式和字节数。中间事件不会出现在 agent 的输出里。`--max-bytes` 控制单条 SSE 事件的大小，默认 16 MiB。需要实时读取原始流或通过 `--file` 上传并读取流时，用 `call -N`。

如果 API 先返回任务 ID，再用 GET 查询状态，可在该 Provider 添加以下规则。示例中 `submit` 返回 `{"data":{"task_id":"abc"}}`，`getStatus` 接受路径参数 `id`，状态位于响应的 `data.status`。两个操作都应在同一份 OpenAPI 定义中，并在设置了操作白名单时列入白名单。

```json
{
  "execution": {
    "submit": {
      "total_timeout": "8m",
      "poll": {
        "operation": "getStatus",
        "task_id_pointer": "/data/task_id",
        "argument": "id",
        "status_pointer": "/data/status",
        "success": ["succeed"],
        "failure": ["failed"],
        "interval": "2s"
      }
    }
  }
}
```

CLI 只提交一次，拿到 ID 后查询 GET，直到完成、失败或达到时限。若已经知道上游 ID，错误结果会保留该 ID，便于后续核对。

### 经已有服务执行任务

跨进程保持会话时才需本机 serve。主机设置至少 24 字符随机 SKILL_CLI_GATEWAY_TOKEN。

**Bash：**

```bash
export SKILL_CLI_GATEWAY_TOKEN=替换为至少24字符的随机令牌
skill-cli --config examples/demo.json serve --listen 127.0.0.1:7331 --tasks
```

**PowerShell：**

```powershell
$env:SKILL_CLI_GATEWAY_TOKEN = '替换为至少24字符的随机令牌'
skill-cli --config examples/demo.json serve --listen 127.0.0.1:7331 --tasks
```

调用端设置相同令牌：

```bash
skill-cli --gateway http://127.0.0.1:7331 call demo.add a=2 b=3
skill-cli --gateway http://127.0.0.1:7331 task start demo.slow_add a=2 b=3 seconds=2
skill-cli --gateway http://127.0.0.1:7331 task status task_替换为ID
skill-cli --gateway http://127.0.0.1:7331 --timeout 60s task wait task_替换为ID --follow --wait-timeout 5s
```

status 默认元数据，wait 取结果/原错误。follow 只观察同一 ID，总时长受 timeout 约束，wait-timeout 是单次等待。超时/Ctrl+C 不取消任务，恢复用原 ID，不重新提交。cancel 请求取消；运行中取消/unknown 不证明上游撤销。

任务为有界 worker/队列/TTL 的内存包装，重启丢失，不补发，不是原生 MCP Tasks；serve 不默认启用。网关只监听回环并检查 Host/Origin/token，不是多租户或 OS 隔离。

```bash
skill-cli --gateway http://127.0.0.1:7331 stats
skill-cli --trace --config examples/demo.json call demo.add a=2 b=3
skill-cli doctor
skill-cli doctor --connect
```

trace 在 stderr 输出有界编号、动作、耗时、代码，不记录业务参数/正文；stdout 保持 JSON。doctor 默认离线；connect 明确探测元数据，可能启动 stdio，不调用业务。

## 8. 本机与远端使用同一配置

--config 接受本机文件或完整 HTTP URL，使用同一原生 Config。对象可含可选 name/revision/description 和一个或多个 providers；普通 providers-only 文件保持可用。提供元数据时配合法 name 与正整数 revision。Skill 与配置同名，revision 可独立维护；未来 Skill 元数据的 config 只保留指向同名配置的 url。

私有配置和同源规范先配置来源下载绑定；公开来源无需认证：

```bash
skill-cli auth set skill-source --from-env SKILL_SOURCE_TOKEN
skill-cli config source-auth set https://directory.example.com --keyring skill-source --header Authorization
skill-cli --config https://directory.example.com/api/v1/skill-configs/weekly-report describe
skill-cli --config https://directory.example.com/api/v1/skill-configs/weekly-report describe github
skill-cli --config https://directory.example.com/api/v1/skill-configs/weekly-report describe github.getUser
skill-cli --config https://directory.example.com/api/v1/skill-configs/weekly-report call github.getUser
```

无目标 describe 是安全配置摘要；Provider describe 是简要投影；Provider.operation describe 才取得操作 schema。摘要不解析凭据，不保证输出完整原配置，命令/文件/模板等敏感值不原样打印。需要完整规范化配置时导出受保护文件，再按私有配置管理：

```bash
skill-cli --config https://directory.example.com/api/v1/skill-configs/weekly-report --out ./weekly-report.json
skill-cli --config ./weekly-report.json describe
```

call 直接使用完整 ProviderConfig，保留 allow、headers、OAuth、pagination，不经逐项来源导入。远端信任规则仍有效：不能选择本机 Keyring/env/命令或启动 stdio。配置/spec 的来源鉴权与业务鉴权独立，不自动把来源 token 发给业务或其他 origin。

直接传远端 URL 时，每条命令完整 GET 配置。需要反复使用时先 `import URL --name NAME`，再用 `--conf NAME` 选择本地安装。`update` 使用可用的 ETag 检查配置和规范，服务端每次先重新授权。

配置示例服务提供 GET /api/v1/skills/{name}/skillconf 和 GET /api/v1/providers/{name}/openapi，保留既有 /api/v1/skill-configs 读取路径。--config URL list/search 是在已加载配置内检查 Provider/工具，不是浏览配置集合。已知规范 URL 可独立 import，只取规范一次；整套策略使用完整 --config。未来 Skill 列表、Skill 元数据、配置列表尚未实现，cursor 只属于未来列表；说明/包可通过静态 URL 提供。完整五条规划和当前状态见 [API 清单](skill-config-directory.zh-CN.md) · [HTML](skill-config-directory.html)。

已发布 v0.3 /api/v1/skills 的 --catalog 高级执行协议与未来真实 Skill 元数据路由冲突，启用未来 API 前需要迁移或另用版本/路径。其 OAuth、operation/revision/invoke 不是当前配置对象的读取模型。

## 9. 存储、升级和支持范围

| 位置 | 内容与边界 |
|---|---|
| 用户配置目录 skill-cli/settings.json | profile、代理、可选目录/OAuth 引用，不存服务商 token |
| profiles/default 或 profiles/内部ID/providers/ | 提供方 JSON 内含来源与可持久化 Capability，不是授权 |
| 同 profile 的 specs/ | 摘要命名的规范快照，更新需明确导入 |
| 设置目录 secrets/ | 默认存储：Keyring 引用、`auth set` 凭据与 OAuth 会话；明文，仅靠文件权限保护 |
| OS 凭据服务（可选） | 执行 `config secret-store keyring` 后的 Keyring 引用与 OAuth 会话 |
| 用户缓存目录 oauth-locks/ | 协调锁，不存 token |
| results/ 分区 | 明确保存的 JSON 明文，OS 权限、TTL/配额 |
| 下载目录 .skill-cli-transfer-* | 本次暂存，崩溃残留需清理 |

SKILL_CLI_HOME 指定设置根；默认 Windows `%APPDATA%\skill-cli`，macOS `~/Library/Application Support/skill-cli`，Linux XDG_CONFIG_HOME 或 `~/.config/skill-cli`。没有 SQLite、磁盘 BM25 索引或向量服务，BM25 在内存构建。

SKILL_CLI_CACHE_DIR 指定缓存根，包含 oauth-locks、registries 和未设置 SKILL_CLI_HOME 时的 results；默认 Windows `%LOCALAPPDATA%\skill-cli`，macOS `~/Library/Caches/skill-cli`，Linux XDG_CACHE_HOME 或 `~/.cache/skill-cli`。macOS 没有对应的系统环境变量，隔离的测试和沙箱使用这一变量。刷新同一个 OAuth 会话的进程必须共用该目录。Keyring 使用时仍在内存成为明文，没有防调试/擦除/同用户进程隔离保证。

```bash
skill-cli version
skill-cli upgrade --check
skill-cli upgrade
```

独立程序从平台版本清单读取（地址依次取 SKILL_CLI_UPDATE_URL、SKILL_CLI_CATALOG_URL 所在主机的 /api/v1/skill-cli/latest、线上的 https://skill.miaoda.cn/api/v1/skill-cli/latest；压缩包始终只从 skill-cli.bj.bcebos.com 下载）最新版本号和压缩包地址（只提供最新版本），下载后检查摘要、格式、架构、版本再替换，失败尝试恢复；Go/包管理器安装走原渠道，不后台强更。校验和不替代发布者签名。

支持 MCP stdio/Streamable HTTP/旧 SSE 工具，OpenAPI 3.0/3.1/3.2 与规范化 Swagger 2.0 JSON/YAML。kin-openapi 解析内部引用、JSON body、query form/deepObject 平面参数、spaceDelimited/pipeDelimited 标量数组及 path/header simple。文件上传遵循对应媒体类型和绑定规则，外部引用、cookie 参数、未知 collectionFormat、自定义 dialect 和复杂嵌套 URL 序列化会返回错误。

HTTP 参数是常见 curl 风格子集。GraphQL、gRPC、通用 JSON-RPC、SDK 生成与原生 MCP resources/prompts/tasks/subscriptions 未暴露。描述、schema、注解都不证明意图或授权。
