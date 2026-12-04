# Skill 与配置 API：完整清单及当前实现

## 1. 五条业务 API 的实现边界

| 路由 | 状态 | 职责 |
|---|---|---|
| GET /api/v1/skills?q=...&limit=...&cursor=... | 未来规划，未实现 | 浏览/搜索真实 Skill 摘要 |
| GET /api/v1/skills/{name} | 未来规划，未实现 | Skill 元数据及 instructions_url、package_url、config.url |
| GET /api/v1/skill-configs?q=...&limit=...&cursor=... | 未来规划，未实现 | 浏览/搜索配置摘要 |
| GET /api/v1/skills/{name}/skillconf | 当前实现 | 按已知 Skill 名读取同名配置与 providers |
| GET /api/v1/providers/{name}/openapi | 当前实现 | 指定 Provider 的完整 JSON/YAML OpenAPI |

当前发布最后两条 GET。参考服务也保留原有配置路径供现有调用方使用。Skill/配置集合浏览 API 尚未实现；使用已知名称加载配置，或直接导入已知规范 URL。--config URL 下的原生 list/search 只查当前配置中的 Provider/工具，不请求集合 API。没有新业务 POST/invoke，也没有要求额外增加 SKILL.md 或包下载 API：未来 artifacts 通过 instructions_url/package_url 指向静态存储。

目录发布可复用的 Skill 配置：一个有名称、版本和说明的配置包可以包含一个或多个 Provider。Provider 名称是 providers 对象的稳定键；Capability 是这些 Provider 解析出来的工具操作，不是目录里的业务参数。

本机文件和 HTTP URL 使用同一个原生配置模型；--config 直接加载，不安装到注册表。配置服务只按名分发，不代理业务或转换参数。配置名可以是 weekly-report，内部 Provider 名分别为 github、feishu；工具目标仍是 github.getUser 等 Provider.operation。


## 2. 未来 Skill 元数据与同名配置

以下是规划示例，不是当前服务可调用的响应：

```json
{
  "name":"weekly-report",
  "revision":2,
  "description":"GitHub and Feishu weekly report",
  "instructions_url":"https://static.example.com/skills/weekly-report/SKILL.md",
  "package_url":"https://static.example.com/skills/weekly-report.zip",
  "config":{"url":"https://directory.example.com/api/v1/skills/weekly-report/skillconf"}
}
```

Skill 与配置共享名称 weekly-report，config 对象只保留 url。Skill revision=2 与下例配置 revision=3 可以独立维护，均为正整数；ETag 另校验响应表示。

未来集合分页的 cursor 是上一页最后一个 Skill 名，不是页号或权限标识；先授权过滤，再按查询与名称分页。集合接口和这些游标行为尚未实现，不用于当前 describe/spec 路径。

当前配置详情与规范每次先重新验证身份/授权，再判断 If-None-Match；未授权不能因为知道 ETag 就获得304。schema_version 可选。响应没有 visibility_id 或公开 sources 数组。

## 3. 多 Provider 详情

```http
GET /api/v1/skills/weekly-report/skillconf
Authorization: Bearer <目录访问令牌>
```

```json
{
  "name":"weekly-report",
  "revision":3,
  "description":"GitHub and Feishu weekly report",
  "providers": {
    "github": {
      "type":"openapi",
      "spec":"https://directory.example.com/api/v1/providers/github/openapi",
      "url":"https://api.github.com"
    },
    "feishu": {"type":"http","url":"https://open.feishu.cn/open-apis"}
  }
}
```

providers 的每个键都是独立的 Provider 注册名，对应一个 ProviderConfig；单 Provider 配置仍使用同样的对象结构。MCP 配置用 type:mcp、transport:http/sse 与 url；HTTP 用 type:http 和 url；OpenAPI 的 spec 指向完整规范 endpoint，可另用 url 覆盖业务 servers。

定义不包含供应商 token、本机 Keyring/env/命令引用、stdio 程序或任意安装脚本。读取配置不等于取得 GitHub/飞书权限；下载来源与供应商业务认证独立。

## 4. 完整规范 endpoint

```http
GET /api/v1/providers/github/openapi
Authorization: Bearer <目录访问令牌>
```

响应直接返回完整 JSON 或 YAML OpenAPI 文档。例如 YAML：

```yaml
openapi: 3.0.3
info:
  title: GitHub API
  version: '1'
servers:
  - url: https://api.github.com
paths:
  /user:
    get:
      operationId: getUser
      responses:
        '200':
          description: Current user
```

JSON 部署可以返回等价的完整对象：

```json
{"openapi":"3.0.3","info":{"title":"GitHub API","version":"1"},"servers":[{"url":"https://api.github.com"}],"paths":{"/user":{"get":{"operationId":"getUser","responses":{"200":{"description":"Current user"}}}}}}
```

参考实现按受信任规范文件的格式返回固定 Content-Type（JSON/YAML），不按 Accept 协商。它只读取配置指定的规范文件，禁止外部引用，不按请求打开任意路径。public_url 由部署者固定，不能信任 Host/X-Forwarded-* 来构造规范来源。规范与详情各自使用 ETag。

## 5. 导入一次，再选本地配置

配置对象与本机 JSON 使用相同格式。name/revision/description 是可选元数据；普通 {"providers":{...}} 保持可用。使用元数据时一并提供合法 name 与正整数 revision，description 可为空。配置可含一个或多个 Provider。

下面命令在 Bash 与 PowerShell 中相同。私有配置和同源规范下载先建立可信本地来源绑定；公开来源无需该步骤：

```bash
skill-cli auth set skill-source --from-env SKILL_SOURCE_TOKEN
skill-cli config source-auth set https://directory.example.com --keyring skill-source --header Authorization
skill-cli --config https://directory.example.com/api/v1/skills/weekly-report/skillconf describe
skill-cli --config https://directory.example.com/api/v1/skills/weekly-report/skillconf describe github
skill-cli --config https://directory.example.com/api/v1/skills/weekly-report/skillconf describe github.getUser
skill-cli --config https://directory.example.com/api/v1/skills/weekly-report/skillconf call github.getUser
```

无目标 describe 返回配置的安全摘要；Provider describe 返回简要投影；完整工具 schema 只在 Provider.operation describe 时获取。摘要不会解析秘密，也不保证打印完整原配置：命令、文件与模板等敏感值不作为原样回显。安全摘要示例只包含元数据与存在性/计数提示：

```json
{"name":"weekly-report","revision":3,"providers":{"github":{"name":"github","type":"openapi","has_url":true,"has_spec":true,"local_process":false,"auth_configured":false,"allowlist_count":0},"feishu":{"name":"feishu","type":"http","has_url":true,"has_spec":false,"local_process":false,"auth_configured":false,"allowlist_count":0}}}
```

需要完整规范化配置时明确导出到自行管理的私有目录文件：

```bash
skill-cli --config https://directory.example.com/api/v1/skills/weekly-report/skillconf --out ./weekly-report.json
skill-cli --config ./weekly-report.json describe
```

导出文件可能包含配置中的敏感字面值或引用，应按私有文件管理，不能把安全摘要当成完整快照。导出不等于安装。

call 直接使用已加载的完整 ProviderConfig；allow、headers、OAuth、pagination 不经来源建议转换，不静默丢失。远端配置仍受原生信任校验，不能指定本机环境/Keyring/命令来源或启动 stdio；不符合规则时明确拒绝。业务 token 与配置/spec 下载 token 是不同绑定，不自动转发到业务或其他来源。

直接用远端 URL 时，每条命令完整 GET 配置。重复使用时，安装整份配置与规范快照：

```bash
skill-cli import https://directory.example.com/api/v1/skills/weekly-report/skillconf --name weekly
skill-cli --conf weekly describe github.getUser
skill-cli update weekly
skill-cli update --force
```

安装后当前 profile 的默认命令即可发现 Provider。update 分别检查配置和规范的 ETag，服务端先重新授权再判断是否返回 304。升级 CLI 二进制使用 upgrade。

已知完整 spec URL 时可独立安装单个 OpenAPI，仍只取规范一次，无需先请求配置：

```bash
skill-cli import https://directory.example.com/api/v1/providers/github/openapi --name github --type openapi
```

单个规范导入生成一个 Provider。整份配置导入保留原有 allow、headers、OAuth 和 pagination；各依赖通过检查后才安装。

## 6. 独立的高级执行协议

v0.3 的 /api/v1/skills 高级执行协议已经占用规划中的 Skill 路由，并具有 operation/revision/invoke、旧版 sources 和可见性字段。它与未来真实 Skill 元数据语义冲突：启用未来 Skill API 前必须迁移旧实现或采用新的协议版本/路径，不能在同一路由混合解释。当前配置示例不启用未来 Skill 路由；旧执行协议不属于上表的五条新规划 API。
