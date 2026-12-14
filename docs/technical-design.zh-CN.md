# skill-cli 技术设计：本机安装、渐进发现与统一调用

skill-cli 的核心是独立运行的原生 CLI。服务定义通过 import 安装到当前 profile；本机目录承担渐进发现，Runtime 统一执行 MCP/OpenAPI/HTTP。普通流程无需远端插件网关，也不需要配置一个默认远端来源来补齐缺失提供方。

本文描述实现边界、模块和交互。远端目录、代理和本机 serve 为独立可选能力，不能改变原生命令的来源或身份。使用方式见[使用手册](usage.zh-CN.md)，HTML 图示见[架构文档](architecture.html)。

## 1. 核心路径与边界

| 用户动作 | 数据来源 | 是否调用业务 |
|---|---|---|
| import SOURCE | 明确的 HTTP MCP 入口或 OpenAPI/Swagger 定义 | 否；可能下载定义或初始化远端 MCP |
| list / search / describe | 已安装定义与可持久化 Capability；不满足缓存条件者实时发现 | 否 |
| call provider.operation | 精确提供方/操作，schema 校验后执行 | 是 |
| call provider /path | 指定提供方地址/鉴权下的原始 HTTP | 是，无操作 schema |
| call HTTP(S)URL | 临时无凭据 HTTP 提供方 | 是，不继承其他身份 |
| call --dry-run | schema 契约或 raw 路由/输入约束 | 否 |

明确 --config FILE 使用隔离配置，不合并或写入默认注册表。缺失提供方返回有界建议；错误不能触发静默下载、自动安装、身份切换或从 schema 操作降级为原始 HTTP。

## 2. 总体架构

![原生 CLI 架构](assets/native-runtime-architecture.svg)

本地注册表是默认定义来源。import 获取并验证元数据，发布提供方记录和规范快照；发现阶段只向模型输出小摘要，describe 取一个操作。Runtime 在调用时解析凭据、检查白名单/输入/契约，并通过协议适配器执行一次。

远端服务最终检查账户、资源与业务权限。客户端 schema 和注解不是授权，结果缓存不是权限凭证。MCP 正常响应也可能包含供应商业务错误，需要检查返回的业务 code/status。

## 3. 模块与 Runtime 的关系

| 模块 | 实现与职责 |
|---|---|
| CLI 前端 internal/cli | Cobra；import/list/search/describe/call；curl 风格 raw 参数；统一 JSON 与退出码 |
| 本机注册表与导入 | 按 profile 保存提供方记录、来源和 Capability；规范摘要快照；验证后原子发布 |
| Capability Runtime internal/capability | 协调定义选择、发现、输入校验、白名单、契约、凭据和适配器生命周期 |
| 发现与检索 | 自写 Go BM25，无检索库；标识符拆分、有界中文片段、显式术语别名；按需完整 schema |
| 凭据与 OAuth | 秘密存储（默认私有文件，可选 go-keyring）、env、可信命令；PKCE/设备授权/刷新/撤销；跨进程刷新锁 |
| 协议适配 | MCP 官方 Go SDK；OpenAPI kin-openapi；HTTP Go net/http |
| 输出和本机文件 | 字段投影、JSON 导出、分区结果库、流式传输、私有暂存和原子发布 |
| 可选 serve | 回环鉴权网关，跨进程复用 Runtime/MCP 会话；可显式启用内存任务 |

Runtime 是协调层；发现、凭据和协议适配是它调用的组件，不是三个与 Runtime 平行的外部服务。发现可以只读取安装目录；执行阶段使用相同提供方定义解析凭据，再委派适配器。Runtime 持有活动提供方实例和 MCP 会话，退出时关闭；磁盘记录不持有活动连接。

### 核心概念与具体例子

| 概念 | 定义 | demo 例子 |
|---|---|---|
| Skill | 给 agent 的任务说明或能力包发布单元 | 通用 SKILL.md 教会发现与调用 |
| Provider | 如何连接服务、鉴权、允许哪些操作 | demo：一个 HTTP MCP 入口 |
| Capability | 一个操作的 ID、说明、输入/输出 schema、注解 | demo.add、demo.echo、demo.slow_add |
| Contract | 本次执行依赖的定义与目标 | 参数 schema、提供方配置、业务地址等 |
| contractHash | 契约摘要，用于检测变化 | dry-run 返回，expect-contract 检查 |

一个 Provider 通常有多个 Capability：demo 同时提供 add、echo、slow_add，不能把 Provider 等同于单工具。OpenAPI 的 pets 也可提供 getPet、创建或查询等多项操作，实际集合取决于规范。

一个 Skill 在概念上可以组织多个 Provider，例如“发布准备”使用 GitHub 查询代码与飞书读取文档。当前原生配置以 Provider 为执行对象，Skill 不是额外的授权层；通用技能文件不会给全部服务授予权限。远端能力包对多个提供方的组织与路由由该目录服务定义。

## 4. 导入与本地安装

![导入和原子安装交互](assets/native-install-flow.svg)

import SOURCE 自动识别支持的定义，--name 明确稳定名称，--type 明确格式。默认安装当前 profile；--out FILE 导出隔离配置，不修改已安装注册表。重名替换需确认，失败保留可用版本。

OpenAPI/Swagger 由 kin-openapi 解析和规范化。外部引用禁用；内部引用经过同一 schema 校验路径。下载来源与业务 servers 是独立地址：来源认证仅用于固定来源，业务鉴权仅用于最终业务请求，禁止重定向/跨来源秘密转发。

JSON 文档先用 JSON 解码，YAML 使用对应解析器。`--url` 显式设置业务地址。省略时按操作、路径、根级 `servers` 的顺序选择，并将请求限制在 Provider 的业务来源内。调用契约摘要包含有效业务地址。MCP 配置文件可从本地的 `mcpServers` 按名称选择一个 HTTPS 服务，先保存定义，再单独验证连接。

规范快照按内容摘要保存。Skill Conf 导入把完整配置、来源、快照映射和可缓存的发现结果提交为一条安装记录，所有 Provider 检查通过后一次性发布。配置中的原始 spec URL 保持可追踪，运行时映射到已安装的本地快照，并按原 spec URL 解析相对 servers。

默认发现汇总当前 profile 内的安装记录，显式 --conf NAME 仅选择一个安装配置。重名检查与提交在同一把安装锁下完成，避免已有目标改指向。update 分别检查配置和各 spec 的 ETag，配置 revision 未改变时也检查 spec。update --force 重新下载和校验；失败保留对应安装记录。upgrade 负责 CLI 二进制。

### 注册表与磁盘布局

```text
用户配置根 / skill-cli
  settings.json
  secrets/                  # 默认秘密存储：Keyring 引用与 OAuth 会话，明文，仅文件权限
  profiles/
    default/ 或 <不可变 profile ID>/
      providers/<name>.json   # 定义、来源、可持久化 Capability
      bundles/<hash>.json   # 整份配置与依赖快照映射
      specs/<sha256>.json    # 本地规范快照

OS 凭据服务（可选）         # config secret-store keyring 之后的 Keyring 与 OAuth 会话
用户缓存根 / skill-cli
  oauth-locks/              # 只有锁，不存 token
  results/<profile 分区>/    # 显式保存的本地 JSON 明文
```

SKILL_CLI_HOME 可以选择设置根。Windows 默认配置根为 APPDATA/skill-cli，macOS 为 Library/Application Support/skill-cli，Linux 遵循 XDG_CONFIG_HOME。结果分区/锁按各自 OS 配置或缓存规则定位；不能用图里的路径推断 token 存在普通文件。SKILL_CLI_CACHE_DIR 可以重定位缓存根；macOS 没有对应的系统环境变量，隔离的测试与沙箱使用它。

提供方记录包含 Capability 目录，不另建 SQLite 或磁盘 BM25 数据库。规范与可持久化公共元数据是明文，应避免把敏感业务内容写入说明。credential/Header/query/私有来源绑定等不满足公共缓存策略的目录不持久化，实时发现；不能宣称所有私有服务离线可用。

## 5. 渐进发现与检索

![本机目录与按需 schema](assets/native-discovery-flow.svg)

先找 Provider 摘要，再找少量 Capability，最后 describe 一个候选。模型不需要加载全部 schema；索引读取完整目录与向模型输出全文是两件事。

BM25 由 Go 代码实现，不使用外部搜索库。名称、说明、参数名与可信 skill frontmatter 参与有权重的文档排序；英文标识符拆分，中文增加有界 Han 片段并检查足够重叠，避免单字泛匹配。术语别名有大小/数量上限、单次定向展开、不递归，不是自动翻译或语义推理。

具有明确读写意图的查询会调整候选顺序。显式 `--read-only` 只接受可信本机配置中列出的操作，且仍受操作白名单限制。完整 `describe` 保留契约及校验信息，`--compact` 输出有界参数和鉴权摘要。

查询只返回有界候选；完整 schema 在 describe 才输出。提供方/操作拼错返回有限建议，不能自动选择相似工具执行。对实时来源的 best-effort 保留 complete/failures，失败与“没有匹配”必须区别。

离线目录提升重复命令的启动体验，但不是服务健康证明。显式 refresh 失败保留错误，不把旧版本标成新验证成功。执行需继续检查真实授权及 schema/契约。

## 6. 统一调用与协议执行

![一次调用的校验与执行](assets/native-call-flow.svg)

### 命令路由

call provider.operation 按 schema 执行。call provider /path 或完整 HTTP URL 执行 raw HTTP。普通调用输出一条 JSON 信封，显式传入 `-N` 时实时输出 HTTP 响应。完整 URL 使用无凭据临时定义。

MCP Resources 使用已选 Provider 的会话。可信本机配置通过 `allow_resources` 指定 URI。列表保留服务器分页游标，读取时把 URI 交给 MCP 服务。读取结果仍使用统一输出信封和字节限制。

raw 没有操作 schema，但仍受目的地址、路径、Header、大小和凭据来源检查。提供方非空 allow 禁止 raw，不能绕过操作白名单。未知 schema ID 不自动降级成 URL/HTTP。普通 Header 不能覆盖鉴权、Cookie、Host、framing。

### dry-run 和漂移

schema dry-run 校验输入并返回 contractHash/完整契约/invoked:false；expect-contract 在执行前检查一致性。MCP 可以为检查建立连接或启动 stdio，不发业务调用。raw dry-run 只验证路由/文件/输入等约束，没有 schema 契约，不发 HTTP、不发布文件。

契约包括保守的定义和目标信息，描述变化也可能使摘要变化。摘要不签发权限、冻结远端状态或证明幂等。业务调用不自动重试；超时、断连、任务取消及输出失败可能已有上游效果。

### HTTP 流式响应与 SSE

OpenAPI 响应的 `responses.*.content.text/event-stream` 声明 SSE。完整 `describe` 展示 `responseStreams`，包含响应状态、媒体类型与可用的 OpenAPI 3.2 `itemSchema`。事件 schema 通过 spec 读取。Skill Conf 保留 spec 引用。列表和搜索使用操作摘要。 [OpenAPI 3.2 规范](https://spec.openapis.org/oas/v3.2.0.html#special-considerations-for-server-sent-events)

`call -N` 和普通调用复用目的地址、白名单、请求构造及凭据处理。流式执行使用独立的 HTTP/1.1 连接，以避免复用连接时底层传输自动重发。对声明 SSE 的 OpenAPI 操作，执行器请求 `text/event-stream` 并校验成功响应的媒体类型。SSE 使用未压缩响应。直接 HTTP 调用也可用 `-N` 实时转发字节。流式模式直接由本机 CLI 写 stdout，适用于从本地或远端读取的配置。`--gateway` 和 `--catalog` 继续使用各自的 JSON 执行接口。

流式输出与 dry-run、契约比较、分页、原子文件下载和 JSON 输出选项互斥。要保存连续流数据，调用方可以使用 shell 重定向。请求超时与流空闲超时独立控制，各自接收正数时长。

| 定时器 | 起点 | 结束或续期 |
|---|---|---|
| 启动，默认 30 秒 | 开始调用 | 收到响应头后解除 |
| SSE 事件空闲，默认 90 秒 | 收到响应头 | 解析出带非空 data 的完整事件时续期 |
| 总时限 | 开始调用 | 流式模式仅在显式指定 `--timeout` 后启用 |

原样输出按收到的字节写入。NDJSON 按完整事件写入，解析器处理 CR、LF、CRLF、注释、多行 data 与事件 ID。注释、数据为空的事件和未结束的事件不能延长空闲时限。`--max-bytes` 控制单条 SSE 事件或行的大小。普通非 SSE 响应使用 `-N` 时，显式设置的空闲时限按收到字节计算。 [SSE 解析规则](https://html.spec.whatwg.org/multipage/server-sent-events.html#parsing-an-event-stream)

stdout 专用于响应数据，输出使用有界缓冲和同步写入。如果下游停止读取，操作系统的管道写入可能阻塞。超时或取消会终止 HTTP 请求，阻塞的 stdout 写入须由下游恢复读取或关闭管道才会解除。错误使用 stderr 的 JSON 信封和非零退出码，包含已知的响应状态、读取字节数、解析事件数及 `lastEventId`。

超时或断连后不重新发送原请求。调用方可以利用业务任务 ID 或事件 ID，按上游协议重建观察连接。HTTP 正常 EOF 代表传输结束，业务完成由上游约定判断。

### 长任务与本机 worker

```text
call ────────────────────────────┐
task start → 一次性 worker ───────┤
                                 ↓
                      本机 Runtime 执行同一 Request
                                 │
                    OpenAPI 请求构造、权限和凭据
                                 │
         普通响应 / SSE 完成事件 / 单次提交后查询 GET
                                 │
                    JSON 结果或已验证的本地文件
                                 │
        task status / task wait ← 同一 profile 的任务记录
```

本机 `task start` 将解析后的 Request 经匿名管道交给相同版本的 CLI 子进程。父进程收到启动确认后允许执行。worker 取得任务锁并写入执行状态，再进入 Runtime。worker 持有任务记录的独占锁直到结束。等待进程不发送业务请求。它读取任务记录，在 worker 意外退出时恢复已保存的终态，或区分执行前终止和执行后结果未确认。短等待返回当前状态，取消通过同目录的标记通知 worker。

每个任务在本机 profile 下使用独立目录。状态和结果以原子写入方式保存。输入经管道传输。worker 复用本机配置、环境和凭据解析。最终业务结果可能有敏感信息，目录由系统文件权限保护。操作系统关闭整个进程树时，worker 也可能退出。它不会重新提交已发出的业务操作。

OpenAPI 媒体声明可以识别 SSE。业务完成条件、音频编码和任务状态值由可信本地 Skill Conf 的 `providers.<name>.execution.<operationId>` 声明。普通导入使用规范本身；需要处理长任务时在本机添加规则。远程配置和目录响应不能启用这些本机规则；例外是平台通过环境变量 `SKILL_CLI_CATALOG_URL` 指定的目录：从该地址（含其子路径）下载的配置可以声明 `execution`，其余远程限制不变。未设置该变量或下载地址不在其之下时，带 `execution` 的远程配置返回 `CONFIG_ERROR`。

| 规则 | 执行方式 |
|---|---|
| SSE 终态 | 给响应头、事件空闲和总时长单独计时。读取完整 JSON 事件，匹配配置的终态，校验 Hex 音频并原子发布 MP3。提前 EOF 或无效音频不发布文件。 |
| 提交后查询 | 提交一次，按 JSON Pointer 获取业务任务 ID。通过同一 Provider 的已允许 GET 操作轮询。识别已配置的成功和失败状态，保留已知的上游任务 ID。 |

显式传入 `--timeout` 可以收紧执行总时限。worker 最长运行 30 分钟。前台和 worker 使用相同的规则。策略留在本机 Skill Conf，OpenAPI 文件继续描述请求和响应。失败后优先查询原上游任务或本机任务记录，避免重复执行。

### 文件与结果

OpenAPI 上传使用同一份操作定义驱动 describe、dry-run 和 call。Skill Conf 记录 Provider、spec 引用和策略。已安装配置通过快照映射读取原始 spec，解析器从操作的媒体类型、schema 和 encoding 推导文件位置。describe 仅展示当前操作的媒体选择和绑定规则。其结果可随符合缓存条件的 Capability 保存，更新规范时重建。

CLI 将明确传入的 JSON Pointer 与已打开的常规文件传入原生 Runtime。网关 Request 数据结构无需表达本机文件路径。Runtime 校验 Provider 白名单和契约摘要。OpenAPI 适配器解释文件字段、确定传输表示，复用统一请求构造器处理业务地址、路径、参数和凭据。

| 请求形态 | 规范中的依据 |
|---|---|
| 原始字节、文本或预制容器 | requestBody.content 的媒体类型与 body schema |
| 命名 multipart | properties、数组 items、encoding 与 part 媒体类型 |
| 有序 multipart | OpenAPI 3.2 的 prefixItems、prefixEncoding、itemEncoding |
| JSON、表单、编码文本 | format: byte 或 contentEncoding，结合容器媒体类型 |
| 结构化 XML | schema 和支持的 xml 映射 |
| query、path、header | parameters 的 schema 编码与位置，经过现有参数序列化器 |

原始文件和二进制 part 使用有界流。结构化编码受请求预算限制。文件路径、序列化体、上传参数值和凭据不进入上传计划与 trace。Dry-run 组装和校验同一请求，但不发送业务请求。契约摘要包含选定表示与绑定方式，字节内容完整性由传输校验和或业务协议处理。预签名、分片和续传各自依照服务协议组织多次调用。

文件绑定和手工 HTTP 传输都在本机打开显式指定的文件，并保留普通文件描述符以检查变化。Multipart 在发送前计算完整请求体大小。手工 HTTP 下载以固定内存块计数并计算摘要，使用同目录暂存文件原子发布，默认保护已有文件并由调用方指定文件名。

output-file 是 JSON 信封，o 是原始下载；二者不混用。字段选择和结果库处理 JSON，仍缓冲且有 max-bytes 上限，不是无界流式 JSON。输出失败必须保留原结果状态、invocation_attempted 与已有恢复 ID，不能诱导模型重新提交 mutation。

## 7. 凭据与信任边界

HTTP headers 与 stdio env 统一支持固定值、环境引用和 keyring 引用。可信本地还可用命名 command 来源连接现有秘密管理器。远端定义不决定本地秘密来源；配置/规范下载与供应商 API 认证分离。

秘密存储在所有平台默认是设置目录下的 secrets/：每项一个以名称摘要命名的 0600 文件，明文，只依赖文件权限，CLI 无自建主密钥。`config secret-store keyring` 改用 go-keyring（Windows Credential Manager、macOS Keychain、Linux/BSD Secret Service），由 OS 负责静态保护；环境变量 SKILL_CLI_SECRET_STORE 可为单个进程覆盖该选择。两种存储互不相通，失败时不会在二者之间自动回退。OAuth access/refresh token 与分块会话保存在所选存储中，普通文件只保存配置引用与刷新锁。

See [Authorization for automated calls](auth-design.md) for device authorization across CLI processes, OpenAPI security scheme bindings, host UI handoff, and short-lived token renewal.

Device authorization stores the pending code in the configured credential store. The agent host receives a flow ID and verification URL and can later check the flow in a new CLI process. OpenAPI calls select a security requirement from the operation's spec, find the matching credential bindings in local configuration, then resolve credentials before sending the business request. OAuth refresh uses the same session lock across processes and saves rotated credentials before the request proceeds.

使用时秘密进入内存、HTTP Header 或可信子进程环境；没有同 OS 用户进程隔离、可靠内存擦除或防调试保证。删除本地副本不等于撤销上游。开放流/stdio 的旧凭据需重启；OAuth 请求前刷新不代表 401 后可以重放。

Unix 私有文件用 0600/目录 0700，Windows 输出暂存设置当前用户受保护 ACL。结果库是用户显式保存的本地明文副本，profile 分区与 TTL 不是远端撤权机制。

## 8. 可选目录与网关

### Skill Conf 与独立 OpenAPI 发布

Skill 的说明/包与可执行 Provider 配置分开，但共享同一个 Skill 名。weekly-report 的元数据将通过 config.url 指向 /api/v1/skills/weekly-report/skillconf；config 对象只保留 url。一个配置含一个或多个具名 Provider，每个 Provider 有多个 Capability；Skill 与配置的正整数 revision 可独立维护。

![按名读取配置与原生导入](assets/skill-config-directory-flow.svg)

| API | 状态 | 内容 |
|---|---|---|
| GET /api/v1/skills?q=...&limit=...&cursor=... | 未来，未实现 | Skill 摘要列表/搜索 |
| GET /api/v1/skills/{name} | 未来，未实现 | instructions_url / package_url / config:{url:同名配置地址} |
| GET /api/v1/skill-configs?q=...&limit=...&cursor=... | 未来，未实现 | 配置摘要列表/搜索 |
| GET /api/v1/skills/{name}/skillconf | 当前实现 | name / 正整数 revision / description / providers |
| GET /api/v1/providers/{name}/openapi | 当前实现 | 与 Skill 独立发布的完整 JSON/YAML 规范 |

当前发布最后两条 GET，示例网关保留原有的 /api/v1/skill-configs 路由。配置中的 spec 可以引用任意符合信任规则的规范地址。集合浏览 API 尚未实现；--config URL 的原生 list/search 仍可检查已加载配置内的 Provider/工具，不请求集合。未来 cursor 是上页最后一个 Skill 名，属于未来集合接口，不用于当前读取；Skill instructions/package 通过未来 URL 指向静态存储，不要求另增下载 API。schema_version 可选。响应没有 visibility_id 或公开 sources。

当前详情与规范先重新鉴权/授权，再比较 If-None-Match，未授权不返回304。规范是真实完整 JSON/YAML，不是操作摘要或本机路径。public_url 固定，不相信 Host/X-Forwarded-*；只读配置指定的自包含规范文件，格式不按 Accept 协商。

本机文件和远端完整配置使用同一 Config：可选 name/revision/description 加 providers。普通 providers-only 配置仍兼容；提供元数据时带合法 name 和正整数 revision。--config FILE/URL 直接加载且隔离于默认注册表，不自动安装。

无目标 describe 给安全配置摘要，describe Provider 给简要投影，describe Provider.operation 获取 schema。安全投影不解析秘密，不原样打印命令、文件或模板等敏感值，也不保证是完整配置快照；完整规范化导出使用 --config URL --out 私有文件。call 使用完整 ProviderConfig，保留 allow/headers/OAuth/pagination，不经过来源转换或逐项导入建议。

Config/spec 都走原生下载来源绑定和远端信任校验，禁止本机秘密来源/stdio 等远端指令。私有同源配置和规范可共享一个明确 source-auth origin 引用；业务凭据独立，不自动跨源转发。原生 URL 加载每命令完整 GET。已安装配置通过 update 做条件 GET，服务端先重新授权。已知完整规范 URL 可独立 import 一次 GET，但不等同于加载整套策略。--catalog 仅保留已发布旧执行协议，不用于这条配置读取路径。

完整清单与例子见 [Skill 与配置 API](skill-config-directory.zh-CN.md) · [HTML](skill-config-directory.html)。

### 既有远端执行目录：独立显式模式

v0.3 /api/v1/skills 高级执行客户端具有以下旧接口，与未来 Skill 元数据的同名路径冲突。启用未来 Skill API 前必须迁移或另用版本/路径，不能混合解释；下表不是当前两条配置 GET 或五条新规划 API 的组成：

| 接口 | 作用 |
|---|---|
| GET /api/v1/skills?q=...&limit=5&cursor=... | 搜索可见 skill 摘要 |
| GET /api/v1/skills/{skill_id} | 获取一个定义与完整操作，ETag 条件验证 |
| POST /api/v1/skills/{skill_id}/invoke | operation/revision/arguments；网关授权并执行 |

缓存按 collection 与 token 摘要分区；304 必须有相同 visibility，失败无旧版本回退。调用带 revision，409 只刷新定义不重放。OAuth 配置来自可信本地快照，单次操作固定 token；401 不刷新并重放。长期供应商凭据在该服务端，必须独立授权/审批/审计。

此模式的 Skill JSON 与本机 ProviderConfig 不直接等同；不合并进高权限 native 注册表。相关单身份实现见[service-gateway](../examples/service-gateway/README.md)，不是生产多租户服务。

### 本机 serve：会话与任务

serve 在回环绑定一套 Runtime/身份，验证 Host/Origin/token。它复用 MCP 连接，与远端目录的能力发布职责不同。显式启用的通用任务持有 Runtime generation lease；重载时旧任务在旧 generation 完成，pending 租约和 worker 有界。

任务仅内存保存，重启未知、不补发。follow 观察原 ID，总 timeout 限制整个等待；单次 wait-timeout 不延长总时限。取消/断连/unknown 不证明上游未执行。原始文件路径不交给任务或网关打开。通用任务不是原生 MCP Tasks。

## 9. 支持范围与验证

MCP 使用官方 Go SDK，支持 stdio、Streamable HTTP 和旧 SSE 的工具发现与调用。OpenAPI 使用 kin-openapi 解析 3.0、3.1、3.2 和已规范化的 Swagger 2.0。支持内部引用、JSON、所列参数序列化、上传格式和显式 SSE 流式响应。3.2 的有序 multipart 由上传模块解析。GraphQL、gRPC、通用 JSON-RPC、SDK 生成和原生 MCP resources/prompts/tasks/subscriptions 尚未暴露。

重要验证包括：隔离配置与 profile 不串源，导入失败不破坏旧定义，离线公共目录不连接，敏感来源不持久化，名称建议不代执行，schema ID 不降级，完整 URL 不继承秘密，dry-run 零业务调用，输入/契约失败零执行，实际断连单次请求，文件预算/权限/原子覆盖与错误完整性。

基准需区分发现召回/排序精度、业务参数/结果正确率、总模型 token 和实际调用次数。字段选择只将选中内容交给模型时才节约上下文；本机索引不是业务成功证明。
