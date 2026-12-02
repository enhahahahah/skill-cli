# skill-cli 技术设计：按需插件目录与版本管理

本方案面向数千个插件：服务端搜索摘要，CLI 按需获取一个 skill 的 JSON 配置及其中操作定义，再调用目标操作。再次使用时通过条件请求检查版本，不同步整个目录。所有插件网关接口统一使用 **`/api/v1/skills`** 前缀，搜索写作 `GET /api/v1/skills?q=...`。

三接口的可运行参考实现见 [chi 插件网关最小示例](../examples/plugin-gateway/README.md)。它只演示单身份静态目录、ETag、revision 与输入 schema 校验；生产网关仍由独立项目承担。

本文区分现有实现与拟新增协议。CLI 的本地配置、MCP/OpenAPI/HTTP 调用、BM25、Keyring、OAuth 和本机单身份网关已经实现；远端目录搜索、单 skill 下载、版本缓存及统一调用适配已在 CLI 实现；远端插件网关服务需要另行按契约部署，本文不表示生产网关已经上线。

## 1. 目标与边界

| 目标 | 设计选择 |
|---|---|
| 插件持续增加而不重发 skill | 通用 skill 只教授 search → describe → call；插件信息由网关提供 |
| 不一次拉取上千份配置 | 搜索返回少量摘要；选中后 GET 一个 skill |
| 控制模型上下文 | 搜索只返回摘要；选中 skill 后，describe 只输出目标操作 schema |
| 地址迁移和插件升级 | stable skill ID + 不可变 revision；网关对外保持稳定入口 |
| 按版本更新 | 对正在使用的 skill 做 ETag 条件请求；invoke 检查 revision |
| 不向 agent 暴露供应商长期密钥 | 上游认证留在插件网关；客户端使用受限网关身份 |
| 无额外本地服务 | 第一阶段使用 JSON 文件与内存索引，不引入 SQLite/向量数据库 |

插件网关负责供应商适配与最终授权；skill-cli 负责发现、检查、参数处理和发起调用。skill JSON 是声明式能力配置，不允许携带任意安装脚本、stdio 命令、秘密值或本机环境变量读取指令。

## 2. 总体架构

![按需目录、CLI 和插件网关架构](assets/gateway-lazy-architecture.svg)

系统有两个不同的“网关”：

| 组件 | 部署位置与作用 |
|---|---|
| 本机执行网关：skill-cli serve | 现有能力；回环地址、单配置单身份；复用 Runtime/MCP 会话，不是企业目录服务 |
| 远端插件网关 | 本方案的服务端；按用户权限搜索、发布 skill 配置、解析版本、代理 API/MCP、持有供应商凭据 |

远端插件网关可以拆成目录发布、检索、配置读取、调用路由和凭据服务等内部模块；外部仍暴露统一 API。服务端存储和检索引擎可独立选择，不要求与 CLI 的 BM25 实现相同。

## 3. skill-cli 内部模块

![skill-cli 模块设计与现有/新增边界](assets/skill-cli-module-design.svg)

| 模块 | 现有实现 | 本方案新增职责 |
|---|---|---|
| 命令前端 internal/cli | Cobra；类型化 key=value；统一 JSON 输出 | 搜索路由与远端目录连接设置；不要求 agent 手动下载配置 |
| 配置加载 | 本地/远程 JSON；MCP/OpenAPI 导入 | 校验目录 wire document，转换成内部 ProviderConfig |
| Capability Runtime | Request 分发、allow、schema/契约检查、Provider 生命周期 | 只装载选中的 skill；缓存版本进入调用契约 |
| 发现与检索 | Go 自写 BM25 与 trigram 回退；匿名元数据内存缓存 | 远端跨插件搜索；本地仅检索已取得的工具和 skill |
| 协议适配 | 官方 MCP Go SDK、kin-openapi、Go net/http | 使用固定 invoke 路径；请求体携带 revision，供应商适配由网关完成 |
| 凭据与 OAuth | go-keyring、环境变量、秘密管理器命令、PKCE/刷新 | 将网关身份与目录缓存身份绑定；不从配置中接受新认证来源 |
| 本地目录缓存 | 已实现跨进程的 skill 配置缓存 | 按网关/令牌摘要分区，原子保存完整配置、身份视图、revision 与 ETag |

核心概念：

| 概念 | 定义 |
|---|---|
| skill ID | 稳定的能力包标识，名称/地址改变时不变；不等于用户可修改的显示名称 |
| skill revision | 某份 skill 配置与其操作契约的不可变版本；客户端不比较数值大小 |
| ProviderConfig | CLI 内部的协议、入口、白名单与凭据引用配置 |
| Capability | 一项操作的 ID、描述、输入/输出 schema 与注解 |
| visibility ID | 服务端生成的不透明可见范围标识；随账号/权限视图变化，不能当作授权令牌 |
| ETag | 指定身份视图下某个 HTTP 表示的校验标识，用于条件请求 |
| contractHash | 对执行所依赖契约的摘要；用于发现变化，不证明用户已授权 |

Wire skill document 与内部 ProviderConfig 不直接等同。网关返回的 JSON 必须先通过专用解析与信任策略，不能原样合并进本地高权限配置；远端操作通过统一 invoke 接口执行。

### 3.1 Skill、Provider、Capability 的关系

Skill 组织一组相关能力，Provider 定义如何连接服务，Capability 表示可以执行的具体工具操作。**一个 Provider 可以提供多个 Capability；一个 Skill 在概念上可以使用一个或多个 Provider。** 它们是三个层次，不是三个独立服务。本文第一版远端目录为简化发布与路由，暂约定一个 Skill JSON 包装一个 Provider；这是一项设计约束，不是 Skill 的定义。

| 概念 | 职责 | 回答的问题 |
|---|---|---|
| Skill（能力包） | 发布用途说明、版本和 Provider 连接信息 | 这组能力能解决什么问题？ |
| Provider（服务提供方） | 定义协议、入口、认证绑定和操作白名单 | 连接哪个服务，通过什么方式连接？ |
| Capability（工具操作） | 定义一项操作的 ID、描述、输入/输出 schema 和注解 | 具体执行什么，需要什么参数？ |

**当前实现与目录设计的边界：** 当前本地配置直接定义 Provider，再由 Provider 发现 Capability；Skill 尚不是独立的运行时对象。现有通用 SKILL.md 是教 agent 使用 CLI 的指令文件，也不等同于一个 Provider。新目录中的 Skill JSON 是发布单元，包装某组能力的用途、版本和连接配置，经校验后转换成内部 ProviderConfig。

### 3.2 具体例子：手册中的飞书应用

使用手册提供了 [examples/feishu-app.json](../examples/feishu-app.json)，通过本地 stdio 连接飞书官方 OpenAPI MCP，并从系统凭据库读取应用凭据。其概念关系如下：

```text
Skill：飞书应用能力包（目录方案中的发布单元）
  │  用途、说明、版本与连接配置
  │
  └─ Provider：feishu_app（当前配置中已存在）
       │  协议：MCP stdio
       │  服务：飞书官方 OpenAPI MCP 子进程
       │  认证：Keyring → APP_ID / APP_SECRET 环境变量
       │
       └─ Capability：tenant_v2_tenant_query
            功能：读取当前应用所属的租户信息
            输入：无必填参数
```

这里的“飞书应用能力包”用于解释新目录的包装层；该本地示例文件并没有声明一个已经实现的独立 Skill 对象。文件中的 `providers.feishu_app` 是实际 Provider 配置，`tenant_v2_tenant_query` 则是 MCP 发现返回的操作名。

| 层级 | 示例中的具体内容 |
|---|---|
| Skill | 飞书应用能力的用途、使用说明；在新目录设计中还包含 ID 和 revision |
| Provider | providers.feishu_app；配置 command、transport、env 和 allow |
| Capability | tenant_v2_tenant_query；MCP 提供其工具描述与输入 schema |

命令中的目标层次也不同，以下命令在 Bash 与 PowerShell 中相同：

```bash
# 查看 feishu_app 提供哪些工具操作
skill-cli --config examples/feishu-app.json list feishu_app

# 查看一个具体操作的参数定义
skill-cli --config examples/feishu-app.json describe feishu_app.tenant_v2_tenant_query

# 执行这个操作
skill-cli --config examples/feishu-app.json call feishu_app.tenant_v2_tenant_query
```

完整操作 ID 的组成是：

```text
feishu_app . tenant_v2_tenant_query
──────────   ────────────────────
Provider 名        操作名
```

该示例通过官方 MCP 的 tools 选项和 CLI 的 allow 只暴露一个只读操作，便于验证。Provider 一般可以提供多个 Capability；增加操作还需同步调整服务器启用的工具、CLI 白名单及上游应用权限。租户查询需要 tenant:tenant:readonly 权限，能发现工具不等于已经取得执行权限。

OpenAPI 遵循相同概念：手册中的 pets 是 Provider，getPet 是从规范解析出来的 Capability，完整 ID 为 pets.getPet。区别在于 MCP 通过协议发现工具，OpenAPI 通过规范解析操作；上层调用均使用 describe / call。

### 3.3 一个 Provider 提供多个 Capability：本地 demo

飞书示例为了验证认证而只启用一个工具。手册的 [examples/demo.json](../examples/demo.json) 更适合展示一对多关系：其中 demo 是一个 MCP Provider，连接一个服务入口 `http://127.0.0.1:8080/mcp`，提供多个独立工具操作。

```text
Provider：demo
连接入口：http://127.0.0.1:8080/mcp
  ├─ Capability：demo.add             两个数字相加
  ├─ Capability：demo.echo            回传输入内容
  ├─ Capability：demo.search_issues   搜索演示问题
  ├─ Capability：demo.number_string   验证数字字符串格式
  └─ Capability：demo.fail            返回演示错误
```

这些不是五个 Provider，而是同一服务提供的五项操作。它们共享 Provider 的连接与认证配置，各自有不同的参数 schema 和执行逻辑。serve 模式可复用同一 MCP 会话；独立 CLI 进程不会自动共享会话。

在仓库根目录，终端 A 启动服务：

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

终端 B 执行以下命令，Bash 与 PowerShell 相同：

```bash
# 同一个 Provider 的工具列表
skill-cli --config examples/demo.json list demo

# 同一个 Provider 下的两个不同 Capability
skill-cli --config examples/demo.json describe demo.add
skill-cli --config examples/demo.json call demo.add a=2 b=3
skill-cli --config examples/demo.json describe demo.echo
skill-cli --config examples/demo.json call demo.echo message=hello
```

add 返回求和结果，echo 回传输入；二者通过相同的 demo 入口执行，而不是建立不同的服务配置。工具的实际输入字段以 describe 为准。

### 3.4 一个 Skill 可以使用多个 Provider 吗

**可以。** 例如“把 GitHub Issue 整理到腾讯文档”是一个任务型 Skill，可能使用两组服务能力：

```text
Skill：将 GitHub Issue 整理到腾讯文档
  ├─ Provider：github
  │    ├─ Capability：搜索 Issue
  │    └─ Capability：读取 Issue 详情
  └─ Provider：tencent_docs
       ├─ Capability：创建文档
       └─ Capability：更新文档内容
```

上图的操作中文名称用于说明业务职责，不是可直接执行的工具 ID；真正调用前应通过 list/describe 取得服务当前定义。一个服务也可以被多个任务型 Skill 复用，例如“整理 Issue”和“汇总代码评审”都使用 github Provider。因此概念上 Skill 与 Provider 可以是多对多，Provider 与 Capability 是一对多。

需要区分三个具体层面：

| 层面 | 是否可以涉及多个 Provider | 当前含义 |
|---|---|---|
| Agent 的 SKILL.md 指令文件 | 可以 | 指导 agent 分别调用已有的多个服务；不自动授予这些服务的访问权 |
| 当前本地 providers 配置 | 可以 | 一个配置文件定义多个 Provider；这本身不等于定义了一个组合 Skill |
| 本文第一版远端 Skill JSON | 暂不包含多个 Provider | 一个发布记录包装一个 Provider，保持配置、版本和路由简单 |

多 Provider 的 Skill 会涉及各自的认证、工具命名空间、版本依赖和中间结果传递；不能只增加一个 providers 数组就假定组合执行已实现。第一阶段可由 agent 的 Skill 指令按步骤调用多个独立能力包。若后续引入可发布的组合 Skill，应显式引用各 Provider/Skill 的稳定 ID、版本约束和所需操作，并逐项授权，不能把多步操作承诺成一个自动回滚的事务。

### 3.5 Runtime 与发现、凭据、协议适配的关系

Runtime 是执行上下文和协调者；发现、凭据、协议适配是它组织使用的功能模块。这些模块运行在同一个 Go 程序中，不是四个独立服务，也不是每次请求必须依次经过的固定流水线。

| 部分 | 职责 | 与其他模块的关系 |
|---|---|---|
| Runtime | 接收 Request、选择 Provider、检查白名单、组织参数验证与执行、封装结果 | 协调功能模块，并管理 Provider、会话、目录缓存的生命周期 |
| 发现与搜索 | 取得工具目录、搜索相关操作、提供 schema | 需要外部元数据时使用协议适配器；本地提供方摘要搜索不连接业务服务 |
| 凭据与 OAuth | 解析引用、读取系统密钥、取得或刷新访问令牌 | 为协议连接/请求提供认证；也可被 auth 管理命令直接使用 |
| 协议适配 | 把发现和调用转换成 MCP 消息或 HTTP 请求 | 与外部服务通信，在需要认证时使用凭据模块 |

```text
Runtime：协调请求，管理生命周期
  ├─ 发现与搜索 ──使用──→ 协议适配
  ├─ 调用执行   ──使用──→ 协议适配 ──→ 外部服务
  │                         └─使用→ 凭据 / OAuth
  └─ 管理状态：Provider 实例、MCP 会话、目录缓存
```

这里的箭头表示调用/依赖关系；Provider、会话和目录缓存是 Runtime 管理的状态，不是三个功能模块都会写入的公共存储。BM25 索引在搜索时临时构建，不作为跨请求持久索引保存。凭据模块访问自己的系统凭据存储，OAuth 会话也不存进工具目录缓存。

以手册中的 GitHub 提供方为例，describe 与 call 走不同的业务路径：

```text
skill-cli describe github.get_me
  → Runtime 选择 github Provider
  → 发现模块取得工具定义
  → 需要远端元数据时，通过 MCP 适配器连接 GitHub
      └─ 凭据模块从 Keyring 读取令牌，注入认证信息
  → 向 agent 返回 get_me 的 schema

skill-cli call github.get_me
  → Runtime 检查目标和白名单，组织参数验证
  → MCP 适配器发送 tools/call
      └─ 凭据模块提供本次请求需要的令牌
  → Runtime 返回统一结果
```

已有会话可在同一 Runtime 中复用，元数据是否复用取决于缓存策略。两段路径是职责说明，不意味着每一步都会产生独立网络请求；例如参数验证可能读取工具定义，而本地摘要搜索可以只使用配置。

auth login、auth set、auth status 等管理命令可直接使用凭据/OAuth 模块，不必经过业务调用 Runtime。直接运行 CLI 时，Runtime 随命令结束而关闭；serve 模式将同一个 Runtime 保留在可信宿主上，以复用连接与会话。

### 本机会话恢复与 Runtime 重载

MCP 会话由带引用计数的 managedProvider 管理。目录读取遇到 SDK 的 ErrConnectionClosed、ErrSessionMissing 等类型化传输错误时，只退休当前匹配的 Provider 实例，清空该代目录，再单次重建与重读；总时限不延长。初次连接失败不由 Runtime 重试。SDK 的一次 Connect 内可能包含协议协商及旧版 initialize 回退，这不属于业务调用重放。认证、限流、业务错误和取消不触发重连。业务 Invoke 断连只退休实例并返回 CONNECTION_LOST，绝不自动再次发送 tools/call。

退休实例停止接收新任务；已经持有租约的调用继续完成，最后一个租约释放后才关闭会话。迟到的旧错误不能删除新实例。describe/plan 将 MCP 目录与会话代号绑定；期间发生切换则返回 CONTRACT_CHANGED，不把旧 schema 与新会话组合执行。Runtime.Close 取消其派生的请求上下文，避免嵌入调用方使用无限期 context 时阻塞关闭。

本机执行网关可用独立管理令牌启用 POST /v1/admin/reload，客户端命令为 skill-cli --gateway URL gateway reload。该接口不属于远端插件目录的三个 API。Host、Origin、方法、管理令牌和仅含空对象的请求体全部通过检查后，才读取启动时固定的配置来源；不接受来源覆盖。业务令牌无权重载，管理令牌不得与业务令牌相同。远端配置继续执行原有不可启动本机程序或定义宿主凭据的规则。

重载按序构造候选 Runtime 并原子替换指针。每个入站请求持有一代 Runtime 租约，新请求取得新代，旧代在其请求全部结束后关闭。旧会话、凭据解析器和目录缓存不迁入新代。配置解析失败保持当前代；成功只表示配置已验证，连接仍惰性建立。正常重载不取消旧请求；网关关闭先执行有期限的 HTTP drain，再取消各代 Runtime。代理、监听参数和管理/业务令牌不热更新，SIGHUP 与自动文件监听不在本实现范围。

## 4. 第一阶段只提供三个接口

| 方法与路径 | 用途 |
|---|---|
| GET /api/v1/skills?q=...&limit=5&cursor=... | 搜索可见 skill 摘要；不下载全部插件配置 |
| GET /api/v1/skills/{skill_id} | 按需获取一个 skill 的配置及其操作定义，支持 If-None-Match |
| POST /api/v1/skills/{skill_id}/invoke | 调用该 skill 中的一项操作，网关统一适配上游 MCP/API |

三个接口分别对应“找能力、了解能力、执行能力”。第一阶段不提供历史版本读取、批量 check、独立工具清单/schema、OpenAPI 下载或远端 MCP 兼容入口。当前 skill-cli 直连 MCP/OpenAPI 的模式不受这项远端协议设计影响。

CLI 命令到网关接口的对应关系：

| CLI 行为 | 网关交互 | 本地处理 |
|---|---|---|
| search | GET /api/v1/skills?q=... | 输出少量 skill 摘要 |
| list 某个 skill / describe 操作 | GET /api/v1/skills/{skill_id}；已有缓存时带 ETag | 从 operations 中列出摘要或提取一个操作的 schema |
| call 操作 | POST /api/v1/skills/{skill_id}/invoke | 解析参数、验证输入，并附带 operation、revision、arguments |
| 再次使用缓存 | 仍使用同一个配置 GET，未变化返回 304 | 复用当前身份分区中的完整配置 |

若 call 时尚无当前配置，先调用配置 GET；已有会话中的配置仍需按条件请求策略确认有效性。调用图中的 describe 与 call 分别表示准备阶段和执行阶段，不把 describe 实现成新的远端接口。

**按需加载的粒度是一个 skill，不是一个工具 schema。** 获取选中的 skill 时，同时下载其可见操作定义；CLI 在本地用这些定义处理 list/describe 和参数验证，向 agent 的搜索输出仍只展示摘要，describe 才展示目标操作的 schema。这样减少接口数量，但一个 skill 内的全部操作 schema 仍有网络下载和本地内存成本，不能宣称只下载了一个工具的 schema。

## 5. 搜索：只返回少量摘要

```http
GET /api/v1/skills?q=查询在线文档&limit=5 HTTP/1.1
Authorization: Bearer <gateway-token>
```

```json
{
  "schema_version": 1,
  "visibility_id": "view_42",
  "items": [
    {
      "id": "github",
      "name": "GitHub",
      "description": "读取用户信息和仓库内容",
      "revision": "3"
    }
  ],
  "next_cursor": null
}
```

q 为空时按稳定顺序分页浏览；默认 limit=5，上限 50。服务端先按账号权限过滤，再排序。cursor 绑定查询、身份视图和搜索快照；游标过期返回 CURSOR_EXPIRED，客户端重新搜索。客户端不必获取全量目录或维护全局目录版本。

![搜索摘要与单 skill 获取交互](assets/gateway-search-sequence.svg)

## 6. 按需获取单个 skill

```http
GET /api/v1/skills/github HTTP/1.1
Authorization: Bearer <gateway-token>
If-None-Match: "github-r3-view42"
```

首次获取或配置变化时返回 200，并附带 ETag。响应示例：

```http
ETag: "github-r3-view42"
X-Skill-Visibility-ID: view_42
Cache-Control: private, max-age=0, must-revalidate
Vary: Authorization
```

```json
{
  "schema_version": 1,
  "visibility_id": "view_42",
  "id": "github",
  "revision": "3",
  "name": "GitHub",
  "description": "读取用户信息和仓库内容",
  "operations": [
    {
      "id": "get_me",
      "description": "读取当前用户信息",
      "inputSchema": {
        "type": "object",
        "properties": {},
        "additionalProperties": false
      },
      "annotations": {"readOnlyHint": true}
    }
  ]
}
```

operations 包含该 skill 对当前身份开放的操作，可有多项，输入 schema 为必需，输出 schema 可选。未变化时返回 304、无响应体，并带当前 X-Skill-Visibility-ID。服务端必须先授权再判断 ETag；客户端只在身份一致且本地内容完整时接受 304。

网关在服务端把 MCP 工具或 OpenAPI 操作转换成统一 operations，因此第一阶段不需要给 CLI 额外暴露 OpenAPI 原文或供应商连接配置。上游地址和长期凭据保留在网关。skill JSON 不包含任意脚本、环境变量读取指令或新的凭据发送目标。

schema_version 表示文档格式，revision 表示这个 skill 及其操作契约的内容版本。revision 是不透明字符串，不比较大小，也不放进 URL 路径；内容变化时创建新 revision。第一阶段只读取当前版本，不提供历史版本固定执行。

## 7. 调用插件：一个统一入口

```http
POST /api/v1/skills/github/invoke HTTP/1.1
Authorization: Bearer <gateway-token>
Content-Type: application/json
```

```json
{
  "operation": "get_me",
  "revision": "3",
  "arguments": {}
}
```

三个字段分别表示操作名、客户端读取并验证过的 skill 版本、输入参数。skill_id 已在路径中，不必在请求体重复。revision 是必填的乐观并发检查条件，不是强迫服务端执行任意历史版本的指令。

服务端按以下顺序处理：验证身份与操作权限 → 解析当前 skill 版本 → 检查请求 revision → 按该版本验证参数 → 路由到供应商 MCP/API → 封装结果。revision 不一致时，在发送上游业务请求前返回 409 REVISION_CHANGED，不能静默切换到新版执行。版本检查与执行计划解析应绑定同一份服务端配置，不能检查旧版后又按新版派发。

已派发的请求依照当时接受的版本继续处理，除非服务端明确中止；发布新版本不意味着已经发出的请求没有执行。

成功响应：

```json
{
  "ok": true,
  "data": {
    "revision": "3",
    "result": {"login": "example-user"}
  }
}
```

结果为示意值，不是真实账号数据。结果结构由操作定义决定，原始供应商响应不必直接暴露。

版本不一致：

```json
{
  "ok": false,
  "code": "REVISION_CHANGED",
  "error": "Skill revision changed",
  "hint": "Reload this skill and validate the operation again."
}
```

CLI 重新 GET 该 skill 并检查新定义，但不自动重放有副作用操作。超时/断连后结果可能未知；第一阶段不承诺自动重试、通用幂等或 exactly-once。

![单 skill 配置与统一调用交互](assets/gateway-invoke-sequence.svg)

![读取后发生版本变化的拒绝与恢复交互](assets/gateway-revision-sequence.svg)

网关模式中，CLI 仅发送网关身份和统一操作请求，不直接连接供应商 MCP，也不自行拼接供应商 API。网关将 operation 映射为 MCP tools/call 或相应 HTTP 请求，并持有供应商凭据。直连模式继续使用 CLI 现有协议适配器，两条路径不混用。

## 8. 版本更新：按使用触发条件请求

第一阶段不维护全局 delta，也不提供批量版本检查。只在再次使用一个已缓存 skill 时，携带它的 ETag 请求同一个配置接口：

| 响应 | 客户端行为 |
|---|---|
| 304 | 身份视图一致且缓存完整时，复用该配置 |
| 200 + 新 revision | 校验完整响应，再原子替换当前指针 |
| 404 SKILL_NOT_AVAILABLE | 停止使用；不回退旧版本或其他账号 |
| 下载失败/内容无效 | 本次请求失败，不发布半份新配置 |

这是最小的按需版本更新机制。离线很久也无需重放全局日志；再次使用时直接获取当前配置。若未来确有大量已缓存条目的批量检查需求，再单独评估 delta/check 接口。

![条件获取与配置更新交互](assets/gateway-delta-sequence.svg)

调用前确认配置不能锁定权限或版本；invoke 仍独立验证授权和 revision，以处理读取与调用之间发生的变化。

## 9. 本地缓存与身份隔离

![单 skill 缓存状态机](assets/gateway-cache-state.svg)

客户端只缓存访问过的 skill，用 JSON 文件与内存索引，不引入 SQLite。实际分区使用网关 URL 摘要与 URL+令牌摘要；每个 skill 的 current.json 原子保存身份摘要、visibility_id、revision、ETag 与完整 operations。目录组件使用摘要，不把远端 ID 原样拼接成文件路径。

```text
<UserCacheDir>/skill-cli/registries/
  <gateway-hash>/<gateway-token-hash>/
    skills/<skill-id-hash>/
      current.json
      current.lock
```

current.json 包含该 skill 的 operations 和校验元数据。完整校验后原子替换这个单文件，并发访问使用文件锁；不单独发布会与配置不一致的指针。没有完整缓存时不接受 304。令牌变化切换分区；304 必须带与缓存一致的 visibility header，否则明确失败，不回退旧配置。

当前实现保守地按令牌摘要隔离，轮换令牌也重新建立缓存，不尝试推断两个令牌是否属于同一账号。visibility_id 是服务端视图标识，不是授权令牌。默认在线调用需要实时确认当前权限；本地缓存和旧 revision 不构成离线执行许可。

![撤权后缓存不能绕过授权](assets/gateway-auth-sequence.svg)

## 10. 现有模块、存储与密钥保护

| 数据/模块 | 现有实现或设计 |
|---|---|
| 本地 BM25 | search.go + search_language.go，自写 Go 标准库实现，k1=1.2、b=0.75；汉字二元片段与有界别名扩展，没有第三方检索库或向量模型 |
| BM25 索引 | 每次搜索在内存构建，不落盘；远端跨插件搜索由网关维护 |
| 匿名工具目录缓存 | 已实现；Runtime 内存中的 Capability JSON + TTL + generation，默认 TTL=0 |
| Provider/MCP 会话 | 已实现；Runtime 内复用，结束时关闭 |
| 单 skill 配置磁盘缓存 | 已实现；按网关/令牌摘要隔离，原子保存最新配置与版本，不保留历史配置文件 |
| OpenAPI 导入快照 | 已实现；配置旁 .skill-cli-specs/，与远端三接口设计独立 |
| OAuth 锁文件 | 已实现；UserCacheDir/skill-cli/oauth-locks/，不保存 token |
| 业务结果 | 不默认作为元数据缓存保存 |

### 中文检索与术语别名

主索引保留英文、camelCase、标识符切分与完整 ID 优先规则，中英文交界额外切开。辅助索引把连续汉字切成重叠二元片段，不依赖词典、模型下载、SQLite 或后台服务。辅助统计独立于主 BM25，得分权重 0.35，避免改变纯英文检索的文档长度统计。不索引通用单汉字；查询含多个不同片段时，纯片段候选至少命中两个，防止“人工智能”仅凭“智能”匹配“智能手机”。这仍是词法检索，不能保证识别动作反义、否定或跨语言概念。

每个字段最多读取 4,096 个 rune，每个工具最多保留 2,048 个不同汉字片段；查询最多读取前 128 个 rune，保留 64 个片段。这些限制只作用于辅助片段，原有主索引继续处理完整文本。相同字段中重复片段只记一次，降低重复元数据造成的膨胀。

可信本地配置可以设置顶层 `search_aliases`，例如 `{"工单":["issue"],"加法":["add"]}`。匹配原始查询后，目标词以 0.6 查询权重加入；不递归展开、不修改参数或授权。中文来源按字面短语匹配；英文来源检查字母/数字边界，issue 不匹配 reissue。最多 128 个来源，每个 1–4 个目标，每项 64 rune，总 UTF-8 字节数 16 KiB，每次查询最多新增 64 个索引特征。大小写归一后的重复来源/目标、空值与控制字符被拒绝。索引持有配置副本，外部修改映射不改变已有索引。

远程配置不得提供 `search_aliases`；全局远端目录查询原样交给网关。单 skill 本地检索使用汉字片段但不加载原生配置别名，避免目录模式隐式读取无关配置。别名是检索元数据，不是命令、环境变量模板或权限策略。调用仍需 describe/schema 检查和服务端鉴权。

回归测试固定 30 个中文动作/对象查询和 15 个字面干扰/单字/无关负例，检查 Top1、Recall@5 与误召回，同时保留英文排序、拼写回退、完整 ID 优先测试；这些是受控词法测试，不代表实际模型任务成功率。

![凭据存储与使用边界](assets/skill-cli-credentials.svg)

现有 go-keyring 使用 Windows Credential Manager、macOS Keychain 或 Linux Secret Service；没有自建加密 SQLite 文件，保护依赖 OS。环境变量来源没有额外加密，实际使用时秘密会成为进程内明文，或进入可信 stdio 子进程环境。Keyring 不能隔离同 OS 用户的其他进程。

远端目录与 invoke 使用可信宿主提供的网关身份；供应商长期令牌放在远端网关。skill JSON 不能指定读取本机密钥或把令牌发送到其他来源。网关按 tenant、principal、skill、operation 和资源范围实时授权。

现有 skill-cli serve 是回环地址上的单身份执行网关，负责复用 Runtime；它不等于本方案的远端插件网关。两个组件的身份与部署边界必须分别管理。

## 11. CLI 体验与错误处理

agent 仍使用 search → describe → call。目录连接配置完成后，由 CLI 内部调用三个远端接口，agent 不手工执行下载、版本同步或规范导入。远端目录客户端已实现，网关部署后可执行：

```bash
# 由可信环境提供网关 Token，然后存入系统凭据库
skill-cli auth set work-catalog --from-env SKILL_GATEWAY_TOKEN
skill-cli catalog use https://gateway.example.com/api/v1/skills --credential work-catalog
skill-cli search "读取 GitHub 用户信息" --limit 5
skill-cli describe github.get_me
skill-cli call github.get_me
```

search 调用搜索接口；describe 按需获取/复用 github 的配置，再在本地取 get_me 的 schema；call 在本地验证后调用 github/invoke，附带所使用的 revision。配置里的其他操作定义不会全部输出给模型。search 默认返回网关 skill 摘要并保留 next_cursor，后续页使用 --cursor；search --provider github 则只拉取该 skill 并在本地对其操作做 BM25 排序。list --tools 不在远端目录模式提供。

plan、call --dry-run 只校验不调用；--expect-contract 比较包含网关 URL、身份摘要、visibility、revision 和操作 schema 的契约。REVISION_CHANGED 时重新读取配置并报告当前 revision，但不会第二次 invoke。catalog status 查看保存的入口，catalog clear 退出远端目录默认模式；config use 也会切回本地模式。显式 --config 或 --gateway 不会误用保存的目录，--catalog 与显式 --config/--gateway 同时出现会报错。

| HTTP / code | 客户端处理 |
|---|---|
| 401 AUTH_REQUIRED | 显式登录或由可信宿主刷新，不回退其他账号 |
| 404 SKILL_NOT_AVAILABLE | 不存在、下架或不可见，统一停止使用 |
| 409 REVISION_CHANGED | 重新获取配置并验证，不自动重放业务操作 |
| 409 CURSOR_EXPIRED | 重新搜索，不拼接过期分页 |
| 429 RATE_LIMITED | 遵循 Retry-After，业务调用不盲目重试 |
| 5xx / TIMEOUT | 返回明确失败；未知结果不当作未执行 |

## 12. 验证标准与后续扩展

| 场景 | 必须验证的结果 |
|---|---|
| 全局 1,000 / 10,000 个 skill | 搜索只返回 top-k 摘要，选择前不下载完整配置 |
| 仅访问一个 skill | 只获取该 skill，不连接全部 MCP |
| 一个 skill 有多个操作 | 配置统一包含这些操作，调用时明确指定 operation |
| 版本未变化 | 同身份条件请求返回 304 |
| 配置已更新 | 返回新版完整 skill JSON，原子发布，不下载所有插件 |
| 读取与调用之间升级 | invoke 返回 REVISION_CHANGED，不按新版偷偷执行旧参数 |
| 权限撤销或账号切换 | 缓存和 ETag 不能绕过授权 |
| 下载中断与并发写入 | 不发布不完整配置，不错误推进 revision |
| token 与性能测量 | 区分网络下载、内存 schema 与模型输出，报告真实请求数 |

一个 skill 的 schema 特别大时，应先限制响应大小、压缩传输并合理拆分 skill。第一阶段按 skill 加载，单工具 schema 懒加载、历史版本 API、批量 delta 和 MCP 兼容入口都不在必要接口范围，后续根据测量再增加。

## 13. CLI 可执行文件升级

CLI 升级与 skill revision 更新是独立流程。upgrade/update 只管理本机可执行文件；不会触发插件调用、改变提供方凭据或自动更新运行中的 serve 进程。此功能已经实现，不属于远端三个目录接口的待实现范围。

流程为：识别安装来源 → 获取稳定 Release 元数据 → 验证平台资产和 SHA-256 → 校验 ELF/Mach-O/PE 与架构 → 同目录暂存并运行 version → 保留旧文件、替换、再次验证 → 成功或回滚。--check 在资产元数据检查后返回，不替换可执行文件。

安装来源判断参考 Codex/OpenCode 的安装上下文设计：独立二进制可自替换；go install 的版本化构建与识别出的包管理器路径交还原安装方式。升级使用固定官方仓库，不执行下载的 shell 安装脚本，没有后台自动更新，也不自动提权。

Windows 保留旧路径备份，使用改名与恢复步骤；Unix 备份旧内容后同目录原子替换。目标摘要与更新锁用于发现并发修改。候选 version 检查有期限和输出上限，安装后校验失败尝试恢复旧文件；恢复失败明确返回备份路径。

关键实现：internal/cli/upgrade.go、upgrade_installation.go、upgrade_verify.go。集成测试编译真实候选程序，并启动一个测试程序副本执行运行中自替换，避免只测试静态文件写入。线上项目尚无正式 Release 时返回 UPDATE_UNAVAILABLE，不把本地 fixture 验证当作生产下载验证。

升级命令、备份和失败恢复说明见[使用手册](usage.zh-CN.md)。

相关文档：[使用手册](usage.zh-CN.md)、[HTML 使用手册](expert-guide.html)、[HTML 技术设计与交互图](architecture.html)。


### 有界观测与诊断

统一调用入口可用 `--trace` 向 stderr 输出请求编号、动作、结果码和耗时，参数、目标及错误正文不进入事件。HTTP 传输可携带本地随机生成的 `X-Skill-CLI-Request-ID`。Runtime 只保留固定动作集合的计数、错误、在途数量和累计耗时，通过已有鉴权网关的 stats 动作读取，不持久化或外传。stdio stderr 对显式注入的环境值保留缓冲尾部做跨块脱敏；继承环境与工具结果不在脱敏保证内。
## OAuth 客户端扩展

预注册客户端配置由本地 oauth.client_id、client_secret_credential 和 token_endpoint_auth_method 组成，支持 basic/post。引用仅允许可信本地配置，远端配置或 catalog_source 不能要求读取本地 keyring。密钥经现有 OS Store 读取；授权码交换、刷新和撤销才使用，普通元数据发现不发送。预注册密钥不复制到分块 OAuth 会话，刷新/撤销重新读取以支持轮换。DCR 仍保留原有公开客户端与服务端下发密钥行为。

显式 auth login --device 使用 RFC8628：读取受保护资源与 issuer 元数据，取得公布的设备端点，向用户展示验证网址/用户码，按 interval 轮询；authorization_pending 继续等待，slow_down 加 5 秒，拒绝、到期、取消或未知错误结束。使用现有 golang.org/x/oauth2 DeviceAccessToken；请求保持有界，默认直连 DNS 检查，可使用可信本地显式网络策略，不跟随重定向。设备响应限制有效期 1–86,400 秒、间隔 0–3,600 秒、设备码 8 KiB、用户码 256 字节且拒绝控制字符。默认间隔 5 秒，登录总期限仍由 --login-timeout 限定。仅成功令牌入 OS 存储，设备码与用户码不持久化。要求预注册客户端，不为设备模式执行 DCR。

固定版本 MCP SDK 不暴露 device_authorization_endpoint 且要求 PKCE。客户端从同一有界响应捕获该扩展；仅当 issuer 严格一致且公布设备端点时，允许解码设备专用元数据，随后验证所有实际使用端点。浏览器 Login 仍单独要求 authorization_endpoint 与 S256，不能借设备元数据绕过 PKCE。所有连接沿用地址验证。设备模式不监听回调，但预注册配置仍要求 redirect_url。

显式 auth logout --revoke 实施 RFC7009：重取元数据并验证存储会话的 issuer/resource，撤销 refresh 和 access token 后才删除 OS 会话。无撤销端点、认证方法不兼容、重定向、网络/上游错误均明确失败，保留本地数据；部分远端撤销不会回滚，也不会自动重放业务调用。普通 logout 不增加远端请求。撤销端点成功只表示接受请求，不证明其他授权全部失效。

协议参考：[RFC8628](https://www.rfc-editor.org/rfc/rfc8628)、[RFC7009](https://www.rfc-editor.org/rfc/rfc7009)。
## OpenAPI 导入、引用与独立业务地址

![OpenAPI 配置生成与业务目标解析](assets/openapi-import-flow.svg)

### 参数与状态转换

| 输入 | 新 Provider | 已有 OpenAPI Provider |
|---|---|---|
| --spec SOURCE | 必填；读取并验证来源 | 提交就表示替换定义，必须 --replace |
| --url URL | 可选；保存业务地址覆盖 | 独立更新覆盖，不需要 --replace |
| 省略 --url | 无覆盖，按 servers 推导 | 保留旧覆盖；原本也无覆盖则按 servers 推导 |
| --clear-url | 可与首次 spec 一起使用 | 删除覆盖，重新按 servers 推导；与 --url 互斥 |
| --reference | spec 指向原始 URL / 绝对本地文件 | 改变定义保存方式也提交 spec 并确认 --replace |

OpenAPI 的 --replace 只确认定义更新，不是“允许修改任意 Provider 属性”的总开关。MCP 的连接配置替换仍沿用其原有确认方式；OpenAPI 与 MCP 不能互相覆盖类型。引用模式不增加另一套 Provider 格式，也不额外登记全部工具 schema。

### 两种定义保存方式

默认快照把原始规范字节保存在配置旁 `.skill-cli-specs/<SHA-256>.json`，Provider.spec 指向该文件；原文件变动不影响已有快照。引用导入不写快照，Provider.spec 保存原始 URL 或绝对本地路径。两者导入时都验证实际读取的那份字节，不进行第二次下载来决定最终保存的定义。

| Provider 字段 | 职责 |
|---|---|
| spec | 定义位置：不可变快照或动态来源引用 |
| spec_base_url | 远程定义的原始 URL；快照需要它解析相对 servers，不是业务地址覆盖 |
| url | 可选的业务地址覆盖；没有时由当前规范推导 |
| headers / 凭据引用 | 业务认证，仅发送给本次解析的业务 origin |
| source-auth 来源绑定 | 可信本地下载认证，按来源的协议/主机/端口匹配，不来自远端文档 |

servers 按规范顺序选择首个可用 HTTP(S) 地址，使用 server 变量默认值。绝对 URL 直接使用；相对 URL 按原始远程 spec URL 解析，本地规范的相对地址需提供 --url。没有可用地址时返回 OPENAPI_URL_REQUIRED 并提示 --url。Swagger 2.0 先规范化，其 host/schemes/basePath 进入同一流程。

引用的“动态”发生在下一次加载 Provider 时。常驻 Runtime 继续使用已有的加载、缓存、--refresh 与管理重载机制，不在每次调用中隐藏地重建连接。plan/guard 会读取新定义；契约摘要加入实际解析出的业务地址，避免仅 servers 变化时旧契约仍通过。需要固定目标或固定秘密接收方时，使用 url 覆盖。

### 验证与原子发布

1. 读取目标配置并检查 Provider 类型、参数组合及 --replace。
2. 在内存候选 Provider 中应用 url / clear-url 和新 spec 来源。
3. 读取有大小上限的规范，暂存同一份字节；验证配置、schema、servers 与操作映射，不执行业务操作。
4. 快照模式写入内容寻址文件，再通过 AtomicWrite 一次发布完整 Provider 配置。引用模式直接发布来源引用。

任一步验证失败均不改变已发布配置，因此不能出现“新 spec 无效但业务地址已经切换”。写入最终配置失败时，原配置仍有效，可能留下尚未被引用的快照；它不影响调用，不自动删除历史快照。不同来源的凭据绑定、已有业务 Header 和其他 Provider 配置保持不变。

### HTTP 地址与来源边界

显式选择的配置下载、spec 下载、--catalog 入口及业务地址均接受 HTTP/HTTPS、域名、IPv4/IPv6 和自定义端口。来源 URL 仍拒绝内嵌用户信息、查询参数、片段与重定向；catalog 入口仍固定 `/api/v1/skills`。HTTP 不提供传输加密，采用哪种协议由调用方明确选择。

远程配置中的相对 spec 按配置 URL 解析。派生目标仍保留来源约束：所选 origin 可连接自身地址，包括私网 DNS/IP；跨 origin 的派生目标需通过公网 IP 检查，不能由下载内容暗中选择其他私网目标。已有回环测试来源可以访问回环测试服务。若需要另一个内网业务 origin，在可信本地配置中明确提供 URL。派生连接保留直接 DNS 检查，不把代理 DNS 当作已验证的目标。

下载认证和业务认证分开解析。配置/spec 的 source-auth 只用于匹配的下载 origin；远端文档不能调用另一个 origin 的本机凭据绑定。Provider headers 的 env/keyring 值在业务请求阶段读取，不转交给 spec 下载。业务客户端拒绝跨 origin 凭据转发；OAuth 继续使用自己的授权和资源网络策略，HTTP 支持不自动放宽 OAuth issuer/私网规则。

### 聚合网关也是协议目标

| 网关对外协议 | CLI 接入方式 |
|---|---|
| 普通 OpenAPI 路径，例如 POST /images | 作为 OpenAPI Provider；import 或引用其规范即可 |
| 单个统一 /invoke | 网关自己的 OpenAPI 描述 envelope、路径、请求和响应；普通 import 只能发现这个公开操作 |
| 需要按 skill/operation 发现与强类型调用 | Skill 定义提供每个 operation 的 schema，通过 --catalog 的三接口下载与调用 |

统一 /invoke 的普通 OpenAPI 不会自动展开隐藏的上千个操作，也不会猜测它们的参数。网关可将三接口的按操作请求适配到自己的 /invoke；服务端仍验证 Skill schema、权限和版本。第三方 API 可以直连，聚合网关也可作为普通 API 目标，不要求全部服务先包装成 MCP。

MCP 通常只保存连接配置，工具定义实时发现。未来 GraphQL/gRPC 可按同一原则使用自省/反射或静态定义引用；这不是本轮新增的协议实现。

实现入口：internal/cli/import_openapi.go、internal/capability/openapi.go、internal/hostutil/network.go 与 internal/catalog/client.go。可运行配置见 [examples/openapi-import](../examples/openapi-import/README.md)。

## OpenAPI 与 Swagger 输入兼容

OpenAPI 3.0/3.1 JSON/YAML 继续由 kin-openapi 解析。Swagger 2.0 先通过 openapi2.UnmarshalFromData 与 openapi2conv.ToV3WithLoader 规范化到 3.0.3，再走相同的发现、describe 内部引用打包、schema 校验、请求构造、dry-run 和凭据检查；不新增依赖或另一条执行路径。版本头拒绝同时出现 swagger/openapi，所有 loader 禁用外部引用。来源下载不发送 provider 密钥。服务地址来自显式配置或规范 server/Swagger host+basePath，继续执行既有目标约束；规范 securityDefinitions 不自动认证。

转换前将 Swagger query 数组省略的 collectionFormat 显式设为 csv，防止转换器默认 form/explode 改变原意；支持 csv/multi/ssv/pipes，拒绝 tsv/未知值，非 query 数组只支持 csv。Swagger formData 明确拒绝，可迁移到已有 OpenAPI multipart 内联文本接口。内部 definitions/parameters 引用保留并在转换器内解析，外部网络/文件引用不读取。

query spaceDelimited/pipeDelimited 仅接受标量数组、explode=false。每个元素先独立 QueryEscape，再加入结构分隔符 %20 或 |；例如 pipe 元素 a|b 编码 a%7Cb，分隔符本身为 |，避免整串最后编码造成边界混淆。保持元素顺序和空数组 values=；嵌套值、对象/标量误用和跨参数 query 键冲突均在发送前失败。URL/header 其余序列化与认证头保护不变；dry-run 复用同一路径，零业务调用。该兼容范围不等于完整 Swagger/OpenAPI 符合性。


## 私有来源认证与 OAuth 网络边界

![私有来源和 OAuth 网络模块](assets/skill-cli-source-network.svg)

SourceAccess 是单次 CLI/宿主上下文中的不可变 origin→Header/keyring/env 引用表；设置存在本地 settings.json，运行时 Store 指针和解析值不序列化。hostutil.Fetch/FetchSource 使用每请求凭据，不继承 Provider headers，不跟随重定向。加载器把访问上下文作为不导出的字段附在 Provider 配置中，供延迟 spec 下载使用；本机网关重载使用启动时捕获的同一上下文，不从远端请求选择本地身份。 修改来源的 origin、Header 或 keyring/env 引用需要重启 serve，gateway reload 不重新读取绑定表；同一已绑定来源的凭据值仍在每次 GET 时重新解析，新 CLI 进程则读取最新绑定。远端 A 配置只能把认证传递到 A 同源 spec，跨源 B 即使有本地绑定也匿名读取；catalog_source 保留这个边界。三接口目录本身继续使用独立 catalog 认证。私有解析错误采用无响应正文的错误信息。带私有来源绑定的配置/spec 不进入匿名目录缓存；已经解析的提供方规范仍通过显式 refresh 或重载更新。

OAuth NetworkPolicy 存在可信本地 provider 的 oauth.network；remote/catalog_source 在任何 CA 读取前拒绝。策略被复制后参与会话键，包括 exact allowed_origins、allowed_cidrs、ca_file、proxy/proxy_dns；不支持关闭 TLS。所有实际 OAuth 请求及公布的端点都验证 origin，直接解析得到的每个 IP 都必须满足地址策略，随后只连接已检查地址。CIDR 仅为私网/回环提供例外，不放行元数据、链路本地、保留/转换地址。CA 只读有界普通本地 PEM 并扩展系统根。

HTTP Transport 的 Proxy 保持 nil。自定义 DialContext 先连接并验证代理地址；HTTPS 代理先做外层 TLS，再发送有界 CONNECT 到已验证目标 IP:port。返回隧道给 Go Transport，由其对原 URL 主机做内层 TLS，保留原 SNI/Host。CONNECT 总期限服从原请求且最多十秒，响应头最多 32 KiB；不转发 provider/source 凭据给代理。proxy_dns=true 才 CONNECT 原目标主机名；此模式的隐藏 DNS/IP/元数据阻断明确由代理 ACL 承担，CLI 不宣称端到端 IP 绑定。已知元数据主机和危险 IP 字面量仍在客户端拒绝。浏览器的后续网络解析不在 CLI 控制内。

oauthclient.NewResourceTransport 为实际 MCP HTTP/SSE 复用同一地址/CA/CONNECT 策略，再由 authTransport 包裹；额外固定最初 MCP origin，不能因为策略允许 issuer 就向它发送资源 Bearer。资源流不套用认证元数据的 1 MiB/20 秒上限，沿用 MCP 协议限额与调用期限。SDK 会话关闭后释放其 HTTP 空闲连接。

现有 OAuth 发现、issuer/resource/PKCE、DCR、设备码轮询、刷新、撤销与无重放语义复用同一客户端，不新增供应商私有授权协议。配置和用例见使用手册的“私有配置和规范下载”“私网 OAuth、企业代理和本地 CA”。

## Agent 入口与渐进式 CLI 接口

通用 skill 按配置、回环执行网关与远端 skill 目录区分入口，不枚举插件。capabilities 默认仅输出本机程序支持的协议与顶层命令索引；capabilities COMMAND SUBCOMMAND 通过 Cobra 已注册命令提取一个命令的语法及 flag 类型、描述与声明默认值。接口不解析用户配置或访问凭据，不能把当前 flag 值当作默认值回显。schema_version 用于机器接口兼容识别，具体插件仍走 search/describe/call。新命令注册后自动出现在索引；旧发行版可用 --help，agent 无需因每个插件上架而更新 skill。
## 显式任务生命周期与 Runtime 租约

serve --tasks 启用 internal/taskqueue 的有界内存队列。唯一新增接口为经过同一 Host/Origin/调用令牌校验的 POST /v1/tasks，body.action 为 start/status/wait/cancel；start 嵌入既有 capability.Request，只接受 call/request。客户端不能覆盖配置或端点，执行复用原有 schema、契约、白名单与鉴权。不默认启用，不等于原生 MCP Tasks。

```text
认证 start → 队列/预算检查 → 当前 generation 租约 → queued → worker → running
                                                     取消/截止 → cancelling
                                                                    ↓
status → 有界元数据                 wait → 实际结果 / 原始错误 / unknown
reload → 新 generation              旧 generation → 租约归零后关闭
```

租约在接收而非 worker 开始时取得，避免排队期间 reload 改变目的地。排队取消/截止会移除任务、释放租约且不执行；运行取消只传 context，不证明上游撤销。忽略 context 的提供方继续占用原 worker，不创建替代 worker。Close 在任务锁外取消/释放排队租约，再发 Runtime 关闭信号；代次关闭与 worker join 共用有界等待，停机后的业务结果可能不确定。

状态为 queued/running/cancelling/succeeded/failed/cancelled/unknown。运行后的网络不确定性、取消和超时标记 unknown，同时保留原错误码；failed 也不表示业务回滚。wait 完成后重新查询存在性/TTL，避免调度延迟绕过过期限制；轮询截止不取消业务。结果按原始 envelope 序列化保存，显式 wait 返回 task+result，保留原 isError/业务错误及非零退出。结果预算不足时不保留完整载荷，result_available=false 并返回 TASK_RESULT_UNAVAILABLE，禁止为输出重放调用。

默认 workers2/queue16/records128、排队 JSON8MiB、结果 JSON32MiB；参数有数量/时间/字节上限。TTL 从真实终态开始，按本机时钟惰性回收；deadline 从接收开始，包含排队。序列化预算不是 RSS 上限，保留的 Runtime 代次可能另占资源。元数据只含固定形状 ID、状态、时间、代次、经过校验的 request_id、结果可用性与错误码，不含目标、参数、URL 或凭据。后台只复制合法 request_id，不继承客户端取消或其他任意 context 值。

task ID 含每次启动的随机32hex和任务随机32hex。崩溃、重启、过期或其他实例 ID 均 TASK_UNKNOWN，不持久化恢复，不自动重发。网关仍为单配置、单可信身份，共享令牌不隔离 agent 或租户。配置代次不冻结动态凭据、schema 和上游数据，expect-contract 仍可在 worker 调用前约束契约。tasks 不扩展远端目录协议，结果可由客户端已有 select/output-file/store-result 处理。


## 结果处理与本地结果存储

统一 CLI 输出入口在 native、local gateway、remote catalog 执行之后处理输出。internal/outputs 提供有界 JSON Pointer 投影、私有文件暂存和原子发布；internal/resultstore 负责 OS 用户/不可变 profile ID 分区、随机句柄、TTL、配额和跨进程文件锁。协议 Runtime 不依赖结果存储；默认没有结果磁盘写入。

```text
协议执行 → 原始 envelope → 有界投影 → stdout JSON
                                  ├→ 私有原子文件 → stdout 回执
                                  └→ 本地结果存储 → stdout 随机 ref
result get → 长度/摘要/envelope 检查 → 同一投影与输出入口
```

投影使用 RFC6901 相对 data 的显式路径，最多 32 项/深度32/总4 KiB，数组只接受规范索引；不运行表达式、通配符或外部程序。错误字段不属于投影根，选中 null 与缺失字段分开处理。原始错误不能因投影、导出或再次 get 变成成功。输入/上游/筛选前缓冲继续受 max-bytes 限制，整个最终 stdout JSON（含 pretty 与换行）另受 max-output-bytes 限制；有效预算至少256字节。pretty 在分配缩进缓冲前计算展开大小，输出文件同样受 max-bytes 约束。没有 JSON token 流式投影或100MB流式落盘保证。

输出文件在同一目录暂存、设置0600/当前 Windows 用户受保护ACL、写入和Sync后发布。默认使用硬链接发布保证并发无覆盖；显式 overwrite 才原子替换普通目标，符号链接拒绝。已知路径/权限/最低配额问题先探测；调用后的故障回执包含原始结果状态与 invocation_attempted（仅指命令尝试），明确提示不能为输出重放修改操作。

结果目录为 UserCacheDir/skill-cli/results/<SHA256(profileID-or-default)>/（SKILL_CLI_HOME 覆盖基础目录）。每条记录是有界 JSON 元数据头、换行、完整 envelope 载荷；头只含版本、ref、字节数、创建/过期时间、SHA256。句柄仅 result_+32位随机十六进制，不含服务端路径。list/quota/TTL 仅读元数据头和文件大小，get 才读取并校验载荷，避免 list 载入所有大结果。private目录/文件权限不等于加密或隔离同 OS 用户/管理员；profile 分区防止误混用，不是强安全边界。

TTL 默认24小时、范围1秒至7天，按本机时钟在被访问分区中惰性清理，不承诺时点擦除。删除/重建profile留下的旧ID分区需操作者维护，没有根目录级后台清理或全局配额；单profile默认256MiB、上限1GiB、最多4096项，异常普通暂存文件同样计费，未知非普通路径失败。损坏头计入配额并可按ref删除；payload摘要在get时核验。配额不足不淘汰未过期记录。存储使用现有 flock 协调同profile跨进程操作，不使用 SQLite、数据库服务或后台线程。OS凭据不会被枚举写入元数据，但调用结果可能自行含有敏感内容，显式保存意味着落盘该载荷。远端撤权不删除本地副本。


## 诊断与内存观测

`doctor` 在 CLI 层组合配置校验、PATH 查找与显式元数据探测。默认不访问网络、不解析凭据、不启动子进程；指定 `--connect` 后复用当前配置 / 本机网关 / 远端目录的既有客户端与授权边界。普通 HTTP 提供方不发送试探业务请求。检查结果区分 ready、failed、not_checked，不能把元数据可用等同于业务授权。

本机 invoke 在 Host、Origin、方法与令牌检查通过后，接收合法的 32 位十六进制诊断 request ID，否则生成新的 ID；通过 context 传入协议适配器，并在响应头返回同一 ID。日志只保留受限动作名、稳定错误码、耗时和诊断 ID，不记录参数、目标或错误原文。

Runtime 按有限动作名统计并发数、错误、总 / 最大耗时及固定八桶直方图。目录缓存按内部查找统计全局命中 / 未命中 / 绕过（并发复查可能使一次操作产生多次计数）、当前序列化字节与条目数；不增加按租户、凭据或工具名的高基数标签。快照在锁内复制，调用者不能修改内部计数。延迟桶为互斥区间，所有已完成请求之和等于桶计数之和，不把桶统计伪装成精确 P95/P99。进程退出或 Runtime 换代后统计重新开始；持久审计、聚合和多租户监控由独立网关负责。
## 网关调用协议：身份、审批、去重与限流

本仓库实现 CLI 客户端和可验证的协议契约，[OpenAPI 契约](gateway-protocol.openapi.json) 供独立网关项目对接。外部接口保持三个：`GET /api/v1/skills?q=...`、`GET /api/v1/skills/{skill_id}`、`POST /api/v1/skills/{skill_id}/invoke`。不新增 CLI 内的生产租户服务、凭据代理或审批服务。

![一次调用与网关确认](assets/gateway-invocation-contract.svg)

| 字段或头 | 契约 |
|---|---|
| Authorization: Bearer | 系统凭据库引用或可信进程提供的临时环境变量；服务端据此确定租户、主体与权限 |
| X-Skill-Invocation-ID | `inv_` + 32 位小写十六进制；每次真实调用生成，也允许用户显式复用；不同于诊断 request ID |
| X-Skill-Approval-Token | 外部签发的秘密证明，仅经显式系统凭据引用发送给 invoke；不得写入缓存、日志或输出 |
| 响应 X-Skill-Invocation-ID + X-Skill-Deduplication | 必须匹配本次 ID 且状态为 recorded/replayed 才确认去重；不匹配为协议错误，无确认记为 not_confirmed |
| 响应 X-Skill-Approval-Request-ID | 非秘密审批引用，仅接受 1–128 位字母、数字、下划线和连字符 |
| 响应 Retry-After | 解析秒数或 HTTP 日期，0–86400 秒；客户端不等待或自动重试 |

invoke JSON 请求体仍是 `operation`、`revision`、`arguments`。成功响应仍为 `ok:true,data:{revision,result}`，结构化业务失败可返回 `ok:false,code,data`。HTTP 状态、调用 ID、去重确认、审批引用、限流秒数输出到独立的 `meta.gateway`，不改变业务 `data` 的形状；结果筛选、文件导出与句柄保留这些元数据。

服务端必须在同一身份上下文中，把调用 ID 绑定 skill、operation、revision、规范化参数摘要；相同 ID 不同输入应拒绝。审批证明还应绑定这些字段、有效期和授权范围。网关持久化幂等记录、定义保留期限、验证版本策略并记录审计；客户端既不代替这些检查，也不把 recorded 理解为业务成功。`replayed` 表示网关返回已记录结果，不表示 CLI 再执行一次。

临时令牌在每次创建客户端时解析，客户端存活期间不更换认证上下文；目录缓存按网关 URL 与令牌摘要隔离，避免带着旧身份缓存切换主体。CLI 不自动请求或刷新独立网关的令牌。供应商 MCP OAuth 的刷新仍由原有 OAuth 模块负责。

权限和版本检查先于业务调用。409 REVISION_CHANGED 按契约表示未执行，CLI 重新读取定义供检查但不自动重放。超时、断网、5xx 与缺少去重确认都不能推断业务未执行。白名单元数据及结构化结果会脱敏本次网关令牌与审批证明；上游原始错误正文和任意提示不直接回显。持久审计与多租户强隔离属于独立网关的职责。


## 显式分页与网络策略的组合

HTTP/OpenAPI 的 GET 只有显式指定 `--paginate` 且存在分页映射时才逐页执行。分页通过独立 HTTP/1 连接读取每页，关闭连接复用，防止 Go HTTP 客户端在复用连接丢失响应时透明重放 GET。普通请求和 MCP 元数据/会话仍可以复用连接，不受分页设置影响。OAuth MCP 的 HTTP/SSE 资源连接继续走校验 origin、CA、代理与地址策略的 ResourceTransport；OAuth 资源与分页的组合明确拒绝，不以普通 HTTP 传输覆盖认证网络策略。分页结果再经过统一 JSON Pointer 筛选、有界输出和 profile 分区结果存储。



## 完整模块关系与执行路径

![skill-cli 入口、执行与输出模块](assets/skill-cli-execution-modules.svg)

Runtime 是本机协议执行的编排器，发现、凭据与协议适配为其提供服务；它不是命令前端、任务队列或结果存储的总称。CLI 根据选定来源选择三条路径：直接调用 Runtime，通过回环 RPC 调用同类常驻 Runtime，或通过 internal/catalog 调用独立生产网关。远端目录模式不把下载的 skill 当成本地 ProviderConfig 执行。

### 可独立部署的真实服务参考网关

[examples/service-gateway](../examples/service-gateway/README.md) 是独立 Go module，使用 chi 与标准库，不依赖本仓库的 internal 包，也不链接进 CLI 二进制。它把三个 `/api/v1/skills` 接口映射到可信主机 `skill-cli serve` 的 `/v1/invoke`。这是单身份集成参考；生产服务的多租户授权、审计、审批、凭据签发和持久幂等仍由独立项目实现。

```text
Agent CLI（仅前端令牌）
  │ GET /api/v1/skills?q=github           摘要搜索，无上游连接
  │ GET /api/v1/skills/github            只取该 skill 的工具 schema
  │ POST /api/v1/skills/github/invoke    operation / revision / arguments
  ▼
chi reference gateway（本地不可变操作映射、独立后端令牌）
  │ describe → 内容版本检查 → plan → 比较契约 → call(expectedContract)
  ▼
skill-cli serve（单配置、单身份、常驻 Runtime）
  ├─ 发现 / schema 校验 / Provider 操作白名单
  ├─ 系统凭据库 → 请求 Header 或 stdio 子进程环境
  └─ MCP HTTP / stdio、OpenAPI / HTTP
       ▼
飞书 / 钉钉 / GitHub / 公共文档服务 / REST API
```

搜索只读取本地发布摘要，其 revision 是发布提示；选中 skill 的 GET 返回绑定 schema、操作映射和运行身份的内容版本。Invoke 必须提交 GET 的版本。服务端重新检查选中 skill，再用 Runtime plan 的 contractHash 约束单次 call，防止 schema 在检查与执行之间变化。所有调用都不会自动重放；该示例不返回持久去重确认。

一个 skill 可以包含多个 Provider 的操作。例如 `team` skill 的 `find_repo → github.search_repositories`、`tenant_info → feishu_app.tenant_v2_tenant_query`，分别由 GitHub 与飞书 Provider 执行。当前 `gateway.json` 使用按服务分组的 skill，其中 GitHub、钉钉各有两个操作。

业务错误通过 HTTP 200 的 `ok:false` envelope 保留结构化纠错信息；网络、鉴权、版本错误使用相应 HTTP 状态。游标绑定查询、注册表与身份，五分钟过期；先鉴权再处理条件请求。单个响应和聚合 schema 限制 16 MiB。独立模块的测试、Node 包装器测试由 CI 单独执行，因为根模块 `go test ./...` 不会跨越嵌套 Go module。

钉钉官方 MCP 的磁盘 token 缓存和包含临时 token 的诊断输出由固定版本启动器覆盖：只使用进程内缓存，保留 MCP stdout，抑制 vendor stderr，失败时只打印固定提示。此机制不约束任意第三方进程；可信主机边界仍是必要前提。真实检查脚本不输出原始业务数据，也会检查服务 JSON 的业务错误码，不能把外层 MCP 成功等同于业务成功。

| 模块 | 具体实现与职责 |
|---|---|
| 命令与配置档案 | internal/cli、Cobra；不可变 profile ID；本地 settings / 显式来源优先级 |
| 工具发现 | internal/capability；MCP tools/list、OpenAPI 解析；自写 Go BM25，按需重建内存索引，无检索数据库 |
| 凭据与网络 | internal/credentials、internal/oauthclient、internal/hostutil；OS 凭据库 / env / command；显式来源绑定与安全网络策略 |
| 本机执行 | internal/capability.Runtime；契约、白名单、协议适配、提供方与 MCP 会话生命周期；MCP Go SDK / kin-openapi / net/http |
| 回环常驻服务 | internal/cli.gatewayRuntime；单身份授权与 Runtime 换代；不是多租户生产网关 |
| 可选后台任务 | internal/taskqueue.Manager；接受任务时租用当前代次；固定工作数、有界队列、内存状态、显式取消和观察；不重新执行未知结果 |
| HTTP 分页 | internal/capability + internal/jsonpointer；显式规则、GET、总预算、同源同路径约束；独立 HTTP/1 连接避免隐式重发 |
| 远端目录客户端 | internal/catalog.Client；三个 API、身份分区缓存、ETag 校验、调用确认和审批证明传递；不承担服务端授权 |
| 统一输出 | internal/outputs；只筛选 data 的 RFC6901 路径、保留 envelope 错误与执行元数据；有界原子导出 |
| 可选结果句柄 | internal/resultstore；按 profile ID 分区、私有文件、随机引用、TTL、配额与完整性检查；默认不保存业务结果 |
| 诊断与统计 | doctor、trace、Runtime 指标；元数据探测需显式允许，有限动作标签与固定延迟桶；不替代持久审计 |

磁盘上没有 SQLite 或 BM25 索引。匿名元数据缓存位于 Runtime 内存；远端目录的声明式配置位于 OS 用户缓存目录下的 skill-cli/registries，并按入口和令牌摘要隔离。显式保存的业务结果位于 skill-cli/results（设置 SKILL_CLI_HOME 时在其 results 子目录），按不可变 profile ID 分区，内容是受文件权限保护的明文 JSON，具有 TTL 与配额。系统凭据库独立保存令牌和 OAuth 会话；OAuth 锁目录只协调刷新，不保存令牌。文件权限和档案隔离不构成同一 OS 用户内的安全隔离边界。



## 网关 OAuth 与短期身份

目录认证复用 HTTP 受保护资源 OAuth 客户端，不依赖 MCP tools 协议。collection `/api/v1/skills` 是资源地址；RFC 9728 的 challenge/元数据指向受信任 issuer，RFC 8414 元数据提供标准授权端点。授权码使用 PKCE S256，设备授权必须由服务声明，令牌交换与刷新包含 RFC 8707 resource。JWT 校验、账号绑定、权限与短期令牌签发由外部网关/授权服务器实现，CLI 不自行推断 tenant 或 principal。

可信本地 `catalog use --oauth-config` 将有界 OAuth 配置快照写入所选 profile。远程配置、skill 元数据与运行参数不能提供本机密钥引用或放宽 OAuth 网络策略。公开客户端信息和引用可存在 settings.json；访问/刷新令牌只存在 OS 凭据库。独立的 catalog 会话标记加 profile 身份、collection 和 OAuth 配置组成会话键，避免与同址 MCP 提供方共享登录。

```text
本机选定 profile → OAuth Manager.Token → 必要时刷新并持久化
                                  ↓ 一个已解析令牌
                 新 catalog.Client：身份摘要 + 缓存分区
                       GET skill → 校验 → POST invoke
                           同一次操作固定令牌
```

目录资源连接复用 checked ResourceTransport 的 origin、DNS/IP、CA、代理边界；认证附加由目录客户端负责，传输层不再自动取新令牌。因此同一客户端的条件缓存、契约检查与调用不会跨令牌身份。每个新逻辑操作可以产生新客户端，轮换令牌后不会使用旧分区的 ETag。HTTP 401 原样失败，不触发业务调用重放。只读诊断可显式连接，普通 session status 不请求网络。撤销失败保留本地会话；清除配置不等于注销。

标准依据：[RFC 9728](https://www.rfc-editor.org/rfc/rfc9728.html)、[RFC 8707](https://www.rfc-editor.org/rfc/rfc8707.html)。这些规则是客户端契约，不等于仓库提供生产身份网关。
