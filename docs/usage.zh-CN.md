# skill-cli 使用手册

skill-cli 为智能体与脚本提供统一工具入口：通过配置加载 MCP、OpenAPI 和 HTTP 服务，按需搜索、检查、调用。插件目录独立发布，通用 skill 保持稳定，CLI 通过配置同步和自身升级取得更新。

本文按安装、配置、搜索、调用、认证、升级组织，包含 Bash 与 PowerShell 示例。快速开始使用本地演示服务；`example.com` 地址表示需要替换的部署模板。

## 1. 安装与版本

可以从 [GitHub Releases](https://github.com/wolvever/skill-cli/releases) 下载匹配系统和架构的程序与 checksums.txt，核对 SHA-256 后安装。完整下载、校验与用户目录安装命令见[二进制安装与升级](install.zh-CN.md)，包含 Bash 和 PowerShell；独立发行包不需要 Go。

以下是源码构建方式，需要 Git 和 Go 1.25+。生成的程序不需要 Go 运行时；stdio 提供方可能需要自己的 Node/Python 环境。

### Bash

```bash
git clone https://github.com/wolvever/skill-cli.git
cd skill-cli
go build -o bin/skill-cli ./cmd/skill-cli
export PATH="$PWD/bin:$PATH"
skill-cli version
```

### PowerShell

```powershell
git clone https://github.com/wolvever/skill-cli.git
Set-Location skill-cli
go build -o bin/skill-cli.exe ./cmd/skill-cli
$env:PATH = "$(Join-Path $PWD 'bin');$env:PATH"
skill-cli version
```

已有仓库直接构建，不必重复克隆。PATH 设置仅影响当前终端。`version` 返回 JSON 版本、平台、架构与 installation_method；官方独立包和普通源码构建为 standalone，版本化 go install 为 go。`--version` 返回纯文本。

### 按需查询命令接口

```bash
skill-cli capabilities
skill-cli capabilities call
skill-cli capabilities auth login
```

该接口返回当前可执行文件的 interface schema 版本、命令和所选命令的参数定义。它不读取配置/凭据，不连接提供方，配置损坏时仍可使用；返回声明的参数默认值，不返回本次命令行输入或保存的秘密。它描述 CLI 语法，不证明某个插件的权限或功能。较早发行版若没有该命令，可使用 version 与 --help 查询。

## 2. 快速开始

终端 A 启动本地服务，Bash 与 PowerShell 命令相同：

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

保持服务运行。在终端 B 设置 PATH 后：

```bash
skill-cli config use examples/demo.json
skill-cli --pretty list
skill-cli list demo
skill-cli describe demo.add
skill-cli call demo.add a=2 b=3
skill-cli call legacy.add a=2 b=3
```

这些命令在两种 shell 中相同，不需要变量或 JSON 管道。预期 `ok:true`，`data.structuredContent.sum` 为 `5`。`demo` 走 Streamable HTTP，`legacy` 走旧版 SSE。

服务终端按 Ctrl+C 停止；更新代码后需要重启。体验完成可执行 `skill-cli config unset config_source` 清除保存的默认来源。

### 配置档案：按工作环境切换

`default` 保留已有配置与 OAuth 登录。可以创建空白的命名档案，分别保存默认配置来源、远端目录与凭据别名、代理及绕过规则。新档案不复制当前设置，也不复制令牌。

**Bash：**

```bash
skill-cli config profiles create work
skill-cli --profile work config use providers.json
skill-cli --profile work proxy set http://127.0.0.1:7890
skill-cli config profiles list
skill-cli config profiles use work
skill-cli list
skill-cli --profile default list
skill-cli config profiles use default
skill-cli config profiles delete work
```

**PowerShell：**

```powershell
skill-cli config profiles create work
skill-cli --profile work config use providers.json
skill-cli --profile work proxy set http://127.0.0.1:7890
skill-cli config profiles list
skill-cli config profiles use work
skill-cli list
skill-cli --profile default list
skill-cli config profiles use default
skill-cli config profiles delete work
```

`--profile NAME` 只选择本次命令的档案；`config profiles use NAME` 明确更改后续命令的默认档案。名称必须以小写字母开头，只能含小写字母、数字、下划线、短横线，最多 32 字符；最多 64 个命名档案。未知名称不会自动创建。`list` 标出 active（保存的默认）与 selected（本次选择）。

档案内的 `config use`、`catalog use/status/clear`、`config get/set/list` 和 `proxy` 管理只影响该档案。显式 `--config` 仍优先于保存的来源和目录；显式 `--gateway` 使用本机执行网关而不采用保存的远端目录。`--catalog` 不能与显式 `--config` 或 `--gateway` 混用。

每个命名档案有独立的 OAuth 登录空间：即使配置文件路径、提供方名、服务地址完全相同，也需要在选中的档案中执行 `auth login`。直接调用、常驻 Runtime 与 `auth status/logout` 使用同一空间。旧 `default` 登录保持可用；切换档案不会替用户选择另一个上游账号。命名凭据仍是宿主的 OS 凭据库条目，若两个档案显式引用同一别名，就会使用同一个条目；需要不同账号时，应配置不同凭据别名并分别授权。

删除档案只删除其设置，不删除或撤销命名凭据与 OAuth 令牌。不能删除 `default`，删除当前 active 档案前必须明确切换到其他档案。删除后重新创建同名档案会分配新身份，不会恢复旧 OAuth 登录；需要清理旧会话时先在原档案执行 `auth logout`。设置集中保存在同一 `settings.json`，写入使用文件锁与原子替换；一条命令执行期间不会因别的命令切换 active 而写入其他档案。档案是配置组织方式，同一 OS 用户之间的进程隔离仍由操作系统负责。

## 3. 设置配置

### 本地文件与远程地址

```bash
skill-cli config use examples/demo.json
skill-cli config validate
skill-cli config get config_source
skill-cli config list
skill-cli --config examples/demo.json list
```

配置优先级：显式 `--config` → 保存的 `config_source` → 当前目录的 `skill-cli.json`。本地来源保存为绝对路径，切换工作目录后仍可使用。

远程配置也可作为默认来源：

```bash
skill-cli config use https://plugins.example.com/catalog/v1/config.json
skill-cli list
skill-cli --config https://plugins.example.com/catalog/v1/config.json list
```

这是部署模板。新命令每次下载远程配置，失败时明确报错，不静默回退旧副本。常驻网关只在启动时加载配置，目录更新后需重启。配置下载上限 16 MiB，最长 20 秒；业务调用传入的更短期限同样生效。

显式配置的配置来源、spec 来源与 --catalog 地址均支持 HTTP/HTTPS、域名或 IP（包括 IPv6）及自定义端口。来源不允许用户信息、查询参数或片段，不跟随重定向。受保护配置下载使用可信本地 `config source-auth` 来源绑定，不能从远端配置指定本机凭据；不支持 BOS 预签名查询 URL。配置内容不应包含秘密。

### 按需插件网关目录

本地体验可以先运行 [chi 插件网关最小示例](../examples/plugin-gateway/README.md)，再用 `catalog use` 连接。示例包含 Bash / PowerShell 的服务启动、搜索、describe 和 call 全流程。

已部署符合三接口契约的网关时，可以只搜索摘要、按需获取一个 skill，然后调用其中操作，不下载整个目录。以下 URL 为部署模板：

```bash
skill-cli auth set work-catalog --from-env SKILL_GATEWAY_TOKEN
skill-cli catalog use https://gateway.example.com/api/v1/skills --credential work-catalog
skill-cli catalog status
skill-cli search "在线文档" --limit 5
skill-cli list github
skill-cli describe github.get_me
skill-cli call github.get_me
skill-cli catalog clear
```

Bash 与 PowerShell 命令相同。Token 由可信环境预先提供，不作为命令参数或配置明文保存。也可不保存默认来源，单次使用 `--catalog URL --catalog-credential work-catalog`。显式 --config/--gateway 可继续选择原模式，不能与显式 --catalog 混用；config use 会清除保存的目录选择。

远端 search/list 无目标时返回 skill 摘要对象与 next_cursor，默认最多 5 项、上限 50；后续页用 --cursor。`search --provider github` 只读取该 skill 并本地搜索操作。`list --tools` 不在目录模式支持，避免连接所有插件。

单 skill 配置含其 operations，describe 只输出目标 schema；call 在本地校验后发送 operation、revision、arguments。plan、--dry-run 不执行业务调用；--expect-contract 可防止身份或契约变化。上游返回 REVISION_CHANGED 时仅重新读取定义并报告差异，不重放操作。

配置保存在 OS 用户缓存目录/skill-cli/registries/ 下，以网关和令牌摘要隔离，每个 skill 用 current.json 原子保存完整配置、visibility、revision 和 ETag。每次使用都向网关重新确认权限和版本；下载失败不静默使用旧副本。令牌轮换会产生新缓存分区，原始令牌不写入缓存。目录服务端需要自行部署，CLI 不内置生产插件网关。

### 网关短期令牌与 OAuth 登录

网关若提供标准 OAuth 授权，可让用户显式登录，再由 CLI 在新命令开始时刷新短期访问令牌。网关需要发布 RFC 9728 受保护资源元数据和授权服务器元数据；账号、权限、令牌签发与撤销仍由网关和授权服务器负责。CLI 不把 appSecret 换成任意网关身份，也不会在业务调用时自动打开登录页面。

把授权服务器提供的公开客户端信息保存到本机 `catalog-oauth.json`：

```json
{
  "client_id": "skill-cli-native",
  "redirect_url": "http://127.0.0.1:9876/callback",
  "issuer": "https://login.example.com",
  "scopes": ["skills:read", "skills:invoke"]
}
```

地址、客户端 ID 和 scope 是部署模板，须由网关运营方实际注册并提供。支持动态注册的服务也可使用 `{}`，由显式登录完成注册。只有已注册客户端且服务公布设备授权端点时才可使用 `--device`；配置中的回调仍需有效，设备流程不会启动本机回调监听。

以下命令在 Bash 和 PowerShell 中相同：

```bash
skill-cli catalog use https://gateway.example.com/api/v1/skills --oauth-config ./catalog-oauth.json
skill-cli catalog auth discover
skill-cli catalog auth login --browser
skill-cli catalog auth status
skill-cli search "读取文档" --limit 5
skill-cli describe docs.read
skill-cli call docs.read --string id=example
skill-cli catalog auth logout --revoke
```

无浏览器环境可将登录命令换成 `skill-cli catalog auth login --device --login-timeout 5m`，打开打印的链接并输入用户码。普通 `status` 只读本地会话，不探测服务端权限、不刷新令牌；`doctor --connect` 可做真实只读连接检查。

`--oauth-config` 只接受不超过 1 MiB 的可信本机常规 JSON 文件，拒绝远程地址、符号链接、未知字段和明文 token/client_secret 字段。它导入当前 profile 的 OAuth 配置快照，不保留对原 JSON 的动态引用；修改后重新运行 `catalog use --oauth-config`。设置只含公开客户端信息、网络策略和可选 `client_secret_credential` 的 OS 凭据库名称。已有的 OAuth 私网 CA、代理、设备码、PKCE 和撤销规则同样适用。密钥与 OAuth 会话保存在 OS 凭据库，不回退为明文文件。

`--oauth-config`、`--credential`、`--token-env` 三选一。由外部可信凭据代理供给临时令牌时，仍可使用：

```bash
skill-cli catalog use https://gateway.example.com/api/v1/skills --token-env SKILL_GATEWAY_TOKEN
```

保存的 OAuth 绑定仅作用于同一个 collection URL；显式指定其他 `--catalog` 不继承它。显式 `--catalog-credential` 或 `--catalog-token-env` 切换本次认证来源。每个新目录客户端先解析或刷新一次令牌，然后在该次元数据读取与调用期间固定令牌；不在调用中途切换身份。令牌轮换创建新的缓存分区和契约摘要，即使账号未变也保守地重新检查。401 不会自动刷新并重放操作，应先确认结果，再显式重新发起命令。OAuth 会话按 profile 隔离；修改地址、客户端、scope 或网络策略需重新登录。

`catalog auth logout` 只删除本地会话；加 `--revoke` 先撤销远端令牌，任一步失败保留本地会话且不报告撤销成功。`catalog clear` 只移除连接设置，不注销或撤销会话，清除前应先按需要 logout。目录服务端仍需自行部署；仓库中的本机测试服务不实现生产账号系统。

### 同步本地快照

```bash
skill-cli config sync https://plugins.example.com/catalog/v1/config.json --out plugins.json
skill-cli config use plugins.json
skill-cli config sync https://plugins.example.com/catalog/v1/config.json --out plugins.json --sha256 EXPECTED_HEX
```

`EXPECTED_HEX` 是发布者提供的摘要占位符。摘要针对经过解析、路径规范化和缩进序列化后的配置 JSON，不是原始下载字节。校验/解析失败不覆盖目标；成功后通过同目录临时文件与原子重命名发布。

同步配置不下载规范、不缓存结果。远程配置中的相对 spec 路径解析为来源地址下的绝对 URL。要取得规范快照，请使用导入命令。

### 配置格式：可直接运行的完整示例

下面就是仓库的 `examples/manual.json`。请保存在该路径，不要保存成其他目录下同名文件，否则相对 spec/skill 路径需要相应调整。无需账号、API Key 或占位地址；从仓库根目录运行，需要 Go，并先启动快速开始中的 8080 演示服务。

```json
{
  "schema_version": 1,
  "providers": {
    "demo": {
      "type": "mcp",
      "transport": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "description": "Local MCP tools: arithmetic, echo, issue search and format validation.",
      "keywords": [
        "add",
        "echo",
        "issues",
        "validation"
      ],
      "skill_descriptions": [
        "Inspect a tool schema and invoke it with typed arguments."
      ],
      "allow": [
        "add",
        "echo",
        "search_issues",
        "number_string",
        "fail"
      ]
    },
    "legacy": {
      "type": "mcp",
      "transport": "sse",
      "url": "http://127.0.0.1:8080/sse",
      "description": "The same local demo tools over legacy SSE."
    },
    "local": {
      "type": "mcp",
      "transport": "stdio",
      "command": [
        "go",
        "run",
        "./examples/demo-server"
      ],
      "description": "A subprocess demo server, started lazily by skill-cli.",
      "skill_files": [
        "../skills/skill-cli"
      ],
      "env": {
        "LOG_LEVEL": "warn"
      }
    },
    "issues": {
      "type": "openapi",
      "spec": "issues-api.json",
      "url": "http://127.0.0.1:8080",
      "description": "OpenAPI 3.0 JSON: search demo issues.",
      "allow": [
        "searchIssues"
      ]
    },
    "pets": {
      "type": "openapi",
      "spec": "petstore.yaml",
      "url": "http://127.0.0.1:8080",
      "description": "OpenAPI 3.0 YAML: retrieve a demo pet.",
      "allow": [
        "getPet"
      ]
    },
    "rest": {
      "type": "http",
      "url": "http://127.0.0.1:8080",
      "description": "Direct HTTP requests to the demo's /pets, /issues and /echo routes.",
      "headers": {
        "X-Client": "skill-cli"
      }
    }
  }
}
```

覆盖范围：`demo` 为 MCP HTTP，`legacy` 为 MCP SSE，`local` 为 stdio 子进程，`issues` 为 OpenAPI JSON，`pets` 为 OpenAPI YAML，`rest` 为直接 HTTP；同时演示白名单、提供方描述、关键词、技能摘要与本地 skill 文件。

```bash
skill-cli config validate examples/manual.json
skill-cli config use examples/manual.json
skill-cli list --tools
skill-cli call demo.add a=2 b=3
skill-cli call legacy.add a=2 b=3
skill-cli call local.add a=2 b=3
skill-cli call issues.searchIssues query=login limit=2
skill-cli call pets.getPet --string id=42
skill-cli request rest GET /pets/42
```

stdio 命令相对当前工作目录运行；spec 和 skill 文件相对配置文件解析。`local` 使用 `go run` 以便 Bash/PowerShell 共用配置。部署到不含 Go 的环境时，改为已经安装的服务器可执行文件及其真实路径。首次启动 stdio 较慢时可用 `--provider-timeout 0 --timeout 60s`。

本配置包含 stdio 和本地 skill，因此只适合本地文件，不能作为远程目录直接加载。发布到 BOS/远程来源时，应移除 `local` 提供方，保留服务端 HTTP/SSE/API 入口；相对规范 URL 会基于配置来源地址解析。

### 需要账号的配置：单独启用

凭据/OAuth 不塞入上述免登录示例。以下都是仓库内已有的独立配置，按需启用，不要直接混合互斥认证方式：

| 示例 | 配置位置与类型 | 启用条件 |
|---|---|---|
| 系统钥匙串、环境变量、秘密管理器 | `examples/credentials.json` 的 credentials 定义 | 配置中 github 可用真实 GitHub 令牌；private-docs 地址是私有服务模板，需要替换 |
| OAuth | `examples/oauth.json`，飞书和 Linear | 显式浏览器登录并满足组织授权策略 |
| 免登录公共 MCP | `examples/public-walkthrough.json`，DeepWiki、Context7、EdgeOne | 网络可用；匿名额度可能变化，EdgeOne 发布工具先 dry-run |

网络服务通过 `headers` 设置请求头，本地 stdio 服务通过 `env` 设置子进程环境变量。值可以是固定文本、`${VARIABLE}`、`${VARIABLE:-default}` 或 `${keyring:name}`。环境变量和系统凭据只允许由可信本地配置引用，不能从远程目录读取；同步后的目录保留相同限制。详见“凭据与 OAuth”。

`schema_version` 为 `1`，也可省略；未知版本和未知字段会被拒绝。发布端应维护版本化目录（如 `/catalog/v1/`）和稳定网关契约。

客户端设置保存在 OS 用户配置目录下的 `skill-cli/settings.json`。`SKILL_CLI_HOME` 可切换设置目录用于测试/部署，但不自动隔离系统钥匙串。`config set/unset` 支持 `config_source`、`proxy` 和 `no_proxy`；`config get-value` 是 `config get` 的别名。

### 从 MCP / OpenAPI 生成配置

MCP 保存连接信息，工具目录由服务实时提供；OpenAPI 解析指定的规范。两者导入都不调用业务操作。

```bash
skill-cli import wiki --type=mcp --url https://mcp.deepwiki.com/mcp --out providers.json
```

OpenAPI 的参数各自生效：

| 参数 | 行为 |
|---|---|
| --spec SOURCE | 本地文件或 HTTP(S) URL；首次必填，已有提供方可省略 |
| --url URL | 始终可选；传入就保存业务地址覆盖，省略就保留旧值；没有覆盖时跟随 servers |
| --replace | 确认替换已有 spec 引用或快照；只更新业务地址无需使用 |
| --clear-url | 删除业务地址覆盖，恢复跟随 servers；与 --url 互斥 |
| --reference | 保存原始文件/URL 引用，不创建快照；与 --spec 一起使用 |

下列远程地址是部署模板，两种 shell 的命令相同：

```bash
# 首次接入：业务地址从 spec 的 servers 推导
skill-cli import image --type=openapi --spec https://docs.example.com/openapi.json --out providers.json

# 只切换业务地址：保持原规范，不需要 --replace
skill-cli import image --type=openapi --url http://10.20.30.40:8080 --out providers.json

# 只更新规范：保留业务地址覆盖
skill-cli import image --type=openapi --spec https://docs.example.com/openapi.json --out providers.json --replace

# 同时更新规范与地址：两者验证成功后一起保存
skill-cli import image --type=openapi --spec https://docs.example.com/openapi.json --url https://api.example.com --out providers.json --replace

# 清除覆盖；省略 --url 不会执行这个操作
skill-cli import image --type=openapi --clear-url --out providers.json

# 将已有定义切换到引用方式，也需要确认替换
skill-cli import image --type=openapi --spec https://docs.example.com/openapi.json --reference --replace --out providers.json
```

默认快照导入在配置旁生成 `.skill-cli-specs/<SHA-256>.json`，保存原始规范字节，Provider 的 spec 指向该文件。只有重新导入并确认替换才会更新。引用导入的 spec 则直接指向原始 URL 或绝对本地文件，下一次加载提供方时读取当前定义，不增加另一套配置格式。常驻 Runtime 的现有缓存/会话生命周期仍适用；--refresh、plan/guard 或显式重载可触发重读。

业务地址优先级：本次 --url → 保留的 Provider url → spec 的首个可用 servers 条目。支持 server 变量默认值。远程 spec 中相对 servers 按原始 spec URL 解析；快照自动保存 spec_base_url，避免保存到本地后丢失基准。缺少可用 servers 会返回 OPENAPI_URL_REQUIRED 并提示 --url；本地 spec 的相对 servers 也需要明确地址。--clear-url 遇到不可用 servers 会失败并保留旧配置。

规范与地址在同一暂存配置中验证，全部通过才原子发布配置；任何一项失败都不切换地址或 spec。替换保留已有凭据绑定，旧快照不自动删除。使用 servers 作为目标时，凭据发给本次解析出的业务 origin；需要锁定凭据接收方时保留 --url。已解析业务地址也进入 plan 契约，servers 改变目标后旧 --expect-contract 会拒绝执行。

可直接运行的本地例子与配置见 [examples/openapi-import](../examples/openapi-import/README.md)，无需外部账户。已有 Provider JSON 可直接通过 --config 或 config use 使用，不必再 import：

```bash
skill-cli --config examples/openapi-import/reference.json describe pets.getPet
skill-cli config use examples/openapi-import/reference.json
skill-cli call pets.getPet --string id=42
```

本地 spec/skill_files 相对配置文件解析；远程配置中的相对 spec 按配置 URL 解析。显式选中的源 origin 可以是内网 HTTP。下载文档派生的其他目标仍执行来源策略：同 origin 可访问，包括所选私网地址；其他目标必须通过公网地址检查，不允许远端配置隐式指定另一私网目标。需要其他内网业务地址时，用可信本地 Provider 配置明确设置。远程配置仍禁止 stdio/command、本机凭据绑定和本地技能文件。

配置/spec 下载凭据由可信本地 config source-auth 按完整 origin（协议、主机、端口）绑定；业务凭据由 Provider headers 配置，目录调用用自己的 catalog 身份。不同 origin 不继承下载凭据，业务调用不继承 spec 下载令牌；重定向仍拒绝。HTTP 本身不加密，是否采用 HTTP 由调用方明确选择。OAuth 的授权与资源网络策略仍单独生效。

## 4. 搜索与检查

```bash
skill-cli list
skill-cli search "documentation" --providers
skill-cli list demo --limit 0
skill-cli list --tools --limit 0
skill-cli search "add" --provider demo --limit 3
skill-cli describe demo.add
skill-cli list --tools --best-effort
```

`list` 和 `search --providers` 只读配置摘要，不连接服务；工具搜索、提供方工具列表和完整契约检查会读取上游元数据。提供方搜索不自动限制后续搜索，需显式传 `--provider`。

搜索采用本地 BM25 词法排序，无模型/数据库依赖；中文使用相邻汉字二元片段补充召回，例如“读取文档”产生“读取、取文、文档”；不是词典分词或语义模型。中英文交界会拆开，完整工具 ID 仍优先。默认返回 10 个候选，`--limit 0` 不限数量，`--full` 恢复完整描述。缩短输出不会减少上游目录工作。

本地配置顶层 `search_aliases` 可补充团队术语。示例已包含在 `examples/demo.json`；启动第 1 节演示服务后，Bash 和 PowerShell 均可运行：

```bash
skill-cli --config examples/demo.json search "工单" --provider issues
skill-cli --config examples/demo.json search "加法" --provider demo
```

```json
"search_aliases": {"工单": ["issue"], "加法": ["add"]}
```

映射单向、只展开一次：查询“工单”会额外搜索 issue，不修改调用参数或工具权限。没有配置就不进行中英翻译。别名只允许来自可信本地配置；远程配置不能下发此字段。远端目录模式的全局搜索由网关排序，不使用本地别名；`search --provider <skill>` 的本地排序支持中文片段，但不读取原生配置中的别名。

多片段中文查询至少需要两个不同片段的重合，或原有完整词命中，才接纳片段候选；因此“人工智能”不会仅因“智能”匹配“智能手机”。短词或动作/对象组合仍可能歧义，应使用 `describe` 核对 schema。此搜索不保证理解否定词或区分所有相反动作。

`--best-effort` 返回 `{items,complete,failures}`，全部提供方失败仍非零退出。目录不完整不能证明某能力不存在；搜索部署文档的工具也不等于部署工具。

## 5. 调用方式

### 简单参数：两种 shell 相同

```bash
skill-cli call demo.add a=2 b=3
skill-cli call demo.echo "message=hello world"
skill-cli call issues.searchIssues query=login limit=2
skill-cli call pets.getPet --string id=42 verbose=true
skill-cli call demo.number_string --string value=1234
```

合法 JSON 数字、布尔值和 null 按原类型解析；其他文本保留为字符串。数字形状的字符串必须用 `--string`，shell 的 `id="42"` 通常会去掉引号，不保证字符串类型。重复字段会报错；`key=value`/`--string` 与显式 `--args` 互斥。点号字段不自动展开为嵌套对象。

### 复杂参数：JSON 文件

```bash
skill-cli call demo.add --args '@args.json'
```

文件内容为 `{"a":2,"b":3}`，保存成无 BOM 的 UTF-8。PowerShell 可把文件参数写为 `'@args.json'`。标准输入仍支持：

**Bash：**

```bash
printf '%s' '{"a":2,"b":3}' | skill-cli call demo.add --args -
```

**PowerShell：**

```powershell
'{"a":2,"b":3}' | skill-cli call demo.add --args -
```

### 复杂 JSON 实例：嵌套对象与数组

简单字段用 `key=value`；嵌套结构优先写入文件，避免 shell 对双引号、空格和特殊字符的处理。下面调用本地 `demo.echo`，原样返回数据，不会创建订单或访问真实客户。

**Bash：**

```bash
cat > nested-args.json <<'JSON'
{
  "message": "订单同步演示",
  "payload": {
    "customer": {"id": "00123", "name": "示例客户"},
    "orders": [
      {"id": "order-1", "items": [{"sku": "book", "quantity": 2}]},
      {"id": "order-2", "items": []}
    ],
    "tags": ["test", "中文", "contains spaces"],
    "dryRun": true,
    "cursor": null
  }
}
JSON
skill-cli --pretty --config examples/demo.json call demo.echo --args @nested-args.json
```

**PowerShell：**

```powershell
$json = @'
{
  "message": "订单同步演示",
  "payload": {
    "customer": {"id": "00123", "name": "示例客户"},
    "orders": [
      {"id": "order-1", "items": [{"sku": "book", "quantity": 2}]},
      {"id": "order-2", "items": []}
    ],
    "tags": ["test", "中文", "contains spaces"],
    "dryRun": true,
    "cursor": null
  }
}
'@
[System.IO.File]::WriteAllText(
  (Join-Path $PWD 'nested-args.json'),
  $json,
  [System.Text.UTF8Encoding]::new($false)
)
skill-cli --pretty --config examples/demo.json call demo.echo --args '@nested-args.json'
```

先按快速开始章节启动 demo。结果中 `data.structuredContent.payload.customer.id` 保持字符串 `"00123"`；`orders`/`tags` 保持数组，`dryRun` 为布尔值，`cursor` 为 JSON null。完整结果也可能包含 MCP 文本内容块。

同一个参数文件也可先验证或生成计划：

```bash
skill-cli --config examples/demo.json call demo.echo --args '@nested-args.json' --dry-run
skill-cli --config examples/demo.json plan demo.echo --args '@nested-args.json'
```

若调用的是有 JSON 请求体的 OpenAPI 操作，应按 describe 的实际结构，把 API 请求体放进调用参数的 `body` 字段。例如 `{"id":"42","body":{"items":[{"sku":"book","quantity":2}],"options":{"notify":false}}}` 是参数结构示意，不是当前 demo 的现成操作。

直接 HTTP 请求则使用 `--body` 而非 `--args`：`skill-cli --config examples/demo.json request rest POST /echo --body '@nested-args.json'`。前者是工具参数对象，后者是直接发送的 HTTP JSON 请求体。

### OpenAPI 与 HTTP

```bash
skill-cli --config examples/demo.json call issues.searchIssues query=login limit=2
skill-cli --config examples/demo.json request rest GET /issues --query query=login --query limit=2
skill-cli --config examples/demo.json request rest POST /echo --body '@body.json' --header X-Mode=demo
```

OpenAPI 操作使用 operationId，缺省时回退成 `get:/path`。JSON 请求体放在参数对象的 body 字段，以 describe 为准。HTTP 的 body 文件可为任意单个 JSON 值；重复 query 会保留同名值。认证头不能通过单次 header 覆盖，配置了操作白名单的提供方禁用原始 HTTP 请求以防绕过。

### OpenAPI 参数与请求体格式

支持 OpenAPI 3.0.x、3.1.x，以及规范化后的 Swagger 2.0 JSON/YAML；3.1 使用 kin-openapi 的 JSON Schema 2020-12 校验模式，实际检查 `const`、联合类型、`prefixItems`、布尔 schema、数值边界、`unevaluatedProperties` 和 `$ref` 同级约束。校验失败不调用上游，错误不回显请求体。`format` 不增加额外的自定义格式校验器。

| 位置 / 内容类型 | 支持格式 | 示例传输结果 |
|---|---|---|
| query / form | 标量、标量数组、平面对象；支持 explode | `tag=a&tag=b`；`tag=a,b`；`state=ok` |
| query / spaceDelimited、pipeDelimited | 标量数组，要求 explode=false | `tag=a%20b`；`tag=a|b`，元素先独立编码 |
| query / deepObject | 平面对象，要求 explode=true | `filter[city]=北京`（实际 URL 会编码） |
| path / simple | 标量、标量数组、平面对象 | `/items/a,b`；对象为 `a,1,b,2` 或 `a=1,b=2` |
| header / simple | 标量、标量数组、平面对象 | `X-Shape: a=1,b=2` |
| application/json | `body` 字段为规范声明的任意 JSON 值 | 对象、数组、字符串等，以 describe 为准 |
| multipart/form-data | `body` 为平面对象，值为标量或标量数组 | 数组产生多个同名文本 part；不读取本地文件 |

以下命令同时适用于 Bash 和 PowerShell。假定自己的 OpenAPI 已声明 `api.find` 有 `tag` 数组与 `filter` 对象参数；`api.submit` 有 multipart body。这些是参数格式示例，需要替换为实际提供方和操作名：

```bash
skill-cli describe api.find
skill-cli call api.find 'tag=["a,b","x y"]' 'filter={"city":"北京"}' --dry-run
skill-cli call api.find 'tag=["a,b","x y"]' 'filter={"city":"北京"}'
skill-cli describe api.submit
skill-cli call api.submit 'body={"title":"你好","tags":["one","two"]}' --dry-run
skill-cli call api.submit 'body={"title":"你好","tags":["one","two"]}'
```

复杂内容建议保存在 UTF-8 参数文件中，再执行 `skill-cli call api.submit --args @args.json`。multipart 参数文件同样使用 `{"body":{"title":"你好","tags":["one","two"]}}`。同时声明 JSON 和 multipart 时优先选择 JSON；multipart 总大小（包括边界与 part 头）受 `--max-bytes` 限制。字段名和值始终作为内联文本，文件路径不会被读取。

数组顺序保留，对象键按稳定顺序输出。URL 中每个元素先编码再加入分隔符，例如数组元素 `a,b` 会编码为 `a%2Cb`，不会被当成两个元素。多个参数展开为同一个查询键时报错。Header 不进行百分号解码，因此含逗号或等号的 header 元素会被拒绝，避免改变含义。

Swagger 2.0 使用同一导入命令，不需要更换 provider 类型。先启动快速上手中的演示服务，再运行以下命令（Bash 与 PowerShell 相同）：

```bash
skill-cli import swagger -type=openapi --spec examples/swagger2.yaml --url http://127.0.0.1:8080 --out swagger-config.json
skill-cli --config swagger-config.json describe swagger.getPet
skill-cli --config swagger-config.json call swagger.getPet --string id=42
```

转换使用已有 kin-openapi 的 openapi2/openapi2conv，不额外安装工具。Swagger 的 definitions、全局参数内部引用和 JSON body 统一转换后再校验。query 数组的 collectionFormat 支持 csv（未填写也按 csv）、multi、ssv、pipes；非 query 数组仅支持 csv。Swagger formData 不做隐式转换，请使用 OpenAPI 的 multipart 定义。外部引用仍被拒绝；securityDefinitions 只描述鉴权要求，不自动读凭据、登录或发送密钥。`--url` 明确指定服务地址时，调用继续绑定到这个地址。

不支持的格式会在调用前明确报错：Swagger formData、tsv/未知 collectionFormat、OpenAPI 3.2+、外部 `$ref`、自定义文档 schema dialect、cookie 参数、`allowReserved`、参数 `content`、matrix/label 样式、嵌套 URL/header 数组或对象、multipart 二进制文件和 `encoding` 覆盖。Cookie 等认证信息继续由配置中的 headers 和可信凭据绑定管理，不能通过工具参数覆盖。规范中的 `securitySchemes` 不会自动创建凭据。

### 显式上传与流式下载文件

文件传输使用本机配置的 `request`；HTTP 和具有明确 `url` 的 OpenAPI 提供方都可以使用。`call` 仍按 schema 调用，不解释本地文件路径；本功能不自动填充 OpenAPI binary 字段。`--gateway`、远端 `--catalog`、分页及后台任务不接收文件路径。

先按快速开始启动 demo-server，并使用 `examples/demo.json`。原始上传要求明确的 Content-Type；multipart 自动生成 Content-Type 和 boundary。`--form` 是字面文本，不读取文件；只有明确的 `--upload-file` 和 `--file field=@path` 打开本地文件。

**Bash：**

```bash
# 创建一个明确要上传的本地文件
printf 'hello skill-cli\n' > sample.txt
skill-cli --config examples/demo.json request rest POST /files/raw \
  --upload-file ./sample.txt --content-type text/plain
skill-cli --config examples/demo.json request rest POST /files/multipart \
  --file attachment=@./sample.txt --form title=demo
skill-cli --config examples/demo.json request rest GET /files/download \
  --download ./download.bin
# 只有确实需要替换已有普通文件时才加 --overwrite
skill-cli --config examples/demo.json request rest GET /files/download \
  --download ./download.bin --overwrite --transfer-max-bytes 1048576
```

**PowerShell：**

```powershell
Set-Content -Path ./sample.txt -Value 'hello skill-cli' -Encoding utf8
skill-cli --config examples/demo.json request rest POST /files/raw `
  --upload-file ./sample.txt --content-type text/plain
skill-cli --config examples/demo.json request rest POST /files/multipart `
  --file 'attachment=@./sample.txt' --form title=demo
skill-cli --config examples/demo.json request rest GET /files/download `
  --download ./download.bin
skill-cli --config examples/demo.json request rest GET /files/download `
  --download ./download.bin --overwrite --transfer-max-bytes 1048576
```

成功下载返回一条 JSON 信封，`data` 示例：

```json
{"status":200,"content_type":"application/octet-stream","invocation_attempted":true,"download":{"bytes":24,"sha256":"实际下载内容的 SHA-256"},"saved":true}
```

stdout 不输出原始二进制；回执不包含本地路径。上传回执的 `upload` 给出交给 HTTP 传输的请求 body 字节数与 SHA-256，不是服务端持久化确认；multipart 的摘要包含 boundary 和各部分头，不等于单个文件摘要。只有 2xx 响应且流完整、预算允许、原子发布成功才返回成功。`invocation_attempted` 表示已开始请求调用，不证明服务端一定收到或执行。

`--transfer-max-bytes` 默认 64 MiB，可设置为 1 到 1 GiB；上传计入整个 body，multipart 包括额外头和 boundary，超额在发送前拒绝。下载边读边计数和计算摘要，不把整个文件放入内存；文件内容不按 JSON 解释。JSON 请求/上传返回体仍受 `--max-bytes` 限制，JSON 回执另受 `--max-output-bytes` 限制。最多 32 个文件、64 个字面字段，字段名称不能重复；字面字段及 MIME 头总计不超过 1 MiB。

上传仅支持 POST/PUT/PATCH，不能同时指定 JSON `--args` / `--body`。上传源必须为明确的普通文件，拒绝符号链接；不要在上传期间修改源文件。打开文件后保留描述符，检查长度与修改时间，但这不是不可变快照，同尺寸、同修改时间的并发改写不保证被检测。下载忽略服务端文件名，只使用 `--download` 指定位置；目的父目录必须已存在，拒绝符号链接及非普通文件，不默认覆盖。

下载先写入同目录的私有临时文件，完成后原子发布；Unix 使用 0600，Windows 设置当前用户的受保护 ACL。失败清理本次临时文件，不发布半个结果；进程崩溃可能留下 `.skill-cli-transfer-*` 临时文件，需要操作者清理。父目录及本机同用户进程仍必须可信。`--output-file` 保存 JSON 信封，`--download` 保存原始响应，两者不能同时使用；`--store-result` 只保存回执，不保存二进制或延长其本地文件生命周期。

每次请求使用新的 HTTP/1 连接，拒绝重定向，不自动重试。鉴权使用同一提供方的 headers / 环境变量 / keyring 规则。非 2xx 只返回状态与通用错误，不展示上游错误正文；传输中断、源文件变化或本地发布失败时，请求可能已经执行，先检查上游状态，不能因为没有下载文件就直接重放写操作。下载已完成但回执字段选择或输出失败，也不应重放原请求。

### 选择字段、写文件与结果句柄

默认只向 stdout 输出一个 JSON envelope，不把业务结果保存到磁盘。native、本机 `--gateway` 和远端 `--catalog` 都可以在执行结束后使用同一组输出选项；这些选项不改变上游调用次数或权限。

启动演示服务并选择 examples/demo.json 后，以下命令在 Bash 与 PowerShell 中相同：

```bash
skill-cli call demo.add a=2 b=3 --select /structuredContent/sum
skill-cli --pretty call demo.add a=2 b=3 --select /structuredContent/sum
skill-cli call demo.add a=2 b=3 --output-file sum.json
skill-cli call demo.add a=2 b=3 --output-file sum.json --overwrite
skill-cli call demo.add a=2 b=3 --select /structuredContent/sum --store-result
skill-cli result list
```

`--select` 是相对于 envelope.data 的 JSON Pointer。例如 `/structuredContent/sum` 只返回和；`/body/name` 适用于 HTTP JSON body 的 name 字段；`/rows/0/id` 读取数组的第一项。重复 `--select` 时，data 为“指针 → 值”的对象。键中的 `/` 写成 `~1`，`~` 写成 `~0`；数组索引必须是规范的非负整数。缺失字段明确失败，存在且为 null 的字段保留 null。最多 32 个不同路径、每项 512 字节、深度 32、总长 4,096 字节；不执行脚本、jq、表达式或通配符。

筛选只改变 data，不会把工具错误变成成功：原来的 ok:false、code/error/hint 和非零退出状态仍然有效。MCP 的 content 文本不会被自动再次解析为 JSON；优先使用工具提供的 structuredContent。

`--output-file` 将筛选后的完整 envelope 原子写入指定文件，stdout 改为保存回执。父目录必须已经存在；默认拒绝覆盖，只有显式 `--overwrite` 才替换普通文件，符号链接目标会被拒绝。`--pretty` 也作用于保存的 JSON；格式化后的文件（含结尾换行）仍受 max-bytes 限制，先计算缩进膨胀再分配输出。文件采用私有权限；Windows 使用当前用户的受保护 ACL，Unix 使用 0600。文件系统不支持安全原子发布时明确失败，不降级为分段写目标文件。

`--store-result` 与 `--output-file` 互斥。它保存筛选后的完整 envelope，返回不含服务端路径的 `data.ref`，例如 `result_0123456789abcdef0123456789abcdef`。复制实际返回的 ref 到下列命令；此处的 ref 仅用于展示格式：

```bash
skill-cli result get result_0123456789abcdef0123456789abcdef
skill-cli result get result_0123456789abcdef0123456789abcdef --select /structuredContent/sum
skill-cli result delete result_0123456789abcdef0123456789abcdef
```

get 恢复原始 envelope；保存的是工具错误时，get 也返回 ok:false 和非零退出。句柄不是 URL、文件路径或可跨账号使用的授权令牌。结果按 OS 用户和当前 profile 的不可变身份隔离，不会因同名 profile 重建而自动转移。它们是本地副本，之后撤销服务端授权不会自动撤销已经保存的文件。

默认保留 24 小时，可用 `--result-ttl 1h` 设置 1 秒至 7 天；默认每 profile 配额 256 MiB，可用 `--result-quota` 指定字节上限（最多 1 GiB）。配额计入记录头、载荷和遗留的普通临时文件，最多 4,096 项；超额不淘汰尚未过期的结果。TTL 依据本机时钟，过期结果立即拒绝读取，在后续 list/get/store 操作中清理，不运行后台清理进程。清理只遍历当前被访问的 profile 分区；删除或重建 profile 后留下的旧 ID 文件不会被新 profile 自动清理，需要操作者按本地目录进行维护。配额是每个分区的限制，不是整个 results 根目录的总量上限，TTL 也不保证到时立刻擦除磁盘文件。list 只读取元数据，不加载完整载荷；get 才校验完整载荷的长度、SHA-256 和 envelope。损坏的记录头由 corrupt_refs 报告；遗留普通文件大小由 unmanaged_bytes 报告并计入配额。

默认目录为 `<UserCacheDir>/skill-cli/results/<profile-hash>/`；设置 `SKILL_CLI_HOME` 时为其 `results/<profile-hash>/`。目录是 0700/当前用户私有 ACL，存储不加密，当前 OS 用户和管理员仍可能读取。元数据只有随机 ref、大小、时间和完整性摘要，不保存提供方地址、参数或凭据标签；但结果载荷可能包含上游返回的敏感内容，显式保存前应了解其内容。

`--max-bytes` 仍限制输入、上游响应和筛选前的缓冲 envelope。`--max-output-bytes` 限制筛选后整个 stdout JSON（含格式化和结尾换行），0 表示沿用 max-bytes；有效输出预算至少 256 字节。若 max-bytes 小于 256，须显式设置至少 256 的输出预算。预算过小时只返回有界错误回执，不把大载荷重新塞回 stdout。当前实现仍在内存中缓冲 JSON；筛选节省的是发送给模型的内容，不是上游带宽或峰值内存，不宣称支持 100 MB 流式结果落盘。

已知的路径、私有文件暂存能力、损坏元数据及最低配额问题会在业务调用前检查。未知结果大小、磁盘故障或其他写入者造成的竞争仍可能在调用后发生。此时返回 ok:false，保留可用的原始失败状态，并标出 invocation_attempted/outcome；invocation_attempted 只表示曾尝试 call/request 命令，不证明请求一定到达上游。不要为重新取得输出而重复执行修改操作，应先查询实际业务状态。

### 显式读取多页结果

`--paginate` 只用于已配置分页映射的 HTTP/OpenAPI **GET**，默认仍只请求一页；不会从 MCP 工具注解或 API 返回值猜测分页。下面的配置和本机演示可以直接运行。

**Bash：**

```bash
# 终端一：启动本机演示服务
go run ./examples/demo-server --listen 127.0.0.1:8080
# 终端二：分别体验 HTTP cursor、HTTP Link、OpenAPI
skill-cli --config examples/pagination.json request records GET /paged-records --paginate
skill-cli --config examples/pagination.json request records GET /linked-records --paginate
skill-cli --config examples/pagination.json call recordsapi.listRecords --paginate
skill-cli --config examples/pagination.json plan recordsapi.listRecords --paginate --max-pages 3
skill-cli --config examples/pagination.json call recordsapi.listRecords --paginate --dry-run
```

**PowerShell：**

```powershell
# 终端一：启动本机演示服务
go run ./examples/demo-server --listen 127.0.0.1:8080
# 终端二
skill-cli --config examples/pagination.json request records GET /paged-records --paginate
skill-cli --config examples/pagination.json request records GET /linked-records --paginate
skill-cli --config examples/pagination.json call recordsapi.listRecords --paginate
skill-cli --config examples/pagination.json plan recordsapi.listRecords --paginate --max-pages 3
skill-cli --config examples/pagination.json call recordsapi.listRecords --paginate --dry-run
```

完整读取会在 `data` 中返回 `items`、`pages`、`bytes`、`complete:true`。演示服务有 5 条记录，每页 2 条，共读取 3 页。普通单页调用的输出格式保持不变；`plan` 和 `--dry-run` 只验证分页策略与参数，不发送业务请求。`plan` 显示选定的分页预算，契约摘要仍用于检查提供方配置与操作 schema 的变化。

`examples/pagination.json` 使用以下映射格式。HTTP 的键为精确的 `GET /path`（不含查询参数），OpenAPI 的键为操作 ID：

```json
{
  "providers": {
    "records": {
      "type": "http",
      "url": "http://127.0.0.1:8080",
      "pagination": {
        "GET /paged-records": {
          "mode": "cursor",
          "items_pointer": "/items",
          "cursor_pointer": "/next_cursor",
          "parameter": "cursor"
        },
        "GET /linked-records": {
          "mode": "link",
          "items_pointer": "",
          "parameter": "page"
        }
      }
    }
  }
}
```

指针相对于每页的 HTTP **响应正文**，使用 RFC6901，例如 `/data/items`；空的 `items_pointer` 选择根数组。cursor 模式要求 cursor 指针存在，值为字符串或数字，只有明确的 null 或空字符串表示结束；缺失或其他类型返回错误。Link 模式读取 `rel="next"`，没有 next 关系表示结束，多个 next 关系会报错。

| 预算 | 默认值 | 可设置范围 |
|---|---|---|
| `--max-pages` | 10 | 1–100 |
| `--max-items` | 1,000 | 1–100,000 |
| `--max-bytes` | 16 MiB | 与原有输入/响应限制相同；分页时也是累计响应正文预算 |

页数和条数预算仅在 `--paginate` 时可设置。所有页面共用一次命令的总超时；每页使用独立的 HTTP/1 连接，避免 Go 传输层在连接失效或 HTTP/2 流重置时自动重放 GET。服务端失败、断连或取消不会重试任何页面。为了检测字节溢出，读取器最多额外探测一个字节，超限页不加入结果。

```bash
# 此例故意只读一页，返回部分结果并以非零状态退出
skill-cli --config examples/pagination.json call recordsapi.listRecords --paginate --max-pages 1
```

当还有下一页却达到预算，或后续页面失败时，返回已收集的 `items`、`complete:false` 和 `reason`，同时 `ok:false`、非零退出。达到条数预算时可能只保留当前页的前几条记录；不能把部分结果当作完整集合。上游 401/403/429 等错误保留其错误码，并在 `page_error` 中保留失败页的 HTTP 状态与响应。返回的分页汇总不承诺提供自动续传位置。

下一页严格保留首次请求的协议、主机、端口和编码后的路径，只能更改映射中指定的一个查询参数，其他查询值和原始编码保留。Link 跳转到其他端点、增加签名/认证参数、改变过滤条件、携带用户信息或片段都会被拒绝；重复 cursor/页面也会停止。OpenAPI 分页参数必须是明确声明的 string/integer/number 查询参数，每个下一页值仍需通过参数 schema。分页不支持 POST、GET 请求体、MCP、远端插件目录调用或猜测 offset 规则；本机 `--gateway` 可使用同一 Runtime 分页能力。

### 显式后台任务

长调用可以交给可信本机网关的内存队列。必须显式启用 `serve --tasks`；普通调用不会自动排队。这是通用 call/request 包装，不是原生 MCP Tasks，不要求上游实现任务 API，不自动重试业务操作。

下面用 demo server 的 `slow_add` 工具演示完整流程：等待十秒后返回两数之和。所有终端均在仓库根目录操作，使用当前源码构建的程序。演示 Token 是公开测试值，仅用于本机；三个终端之间必须使用相同值。

```text
终端 3：task start / status / wait / cancel
                    ↓
终端 2：skill-cli serve --tasks（队列与结果）
                    ↓ MCP tools/call
终端 1：demo-server（slow_add 普通 MCP 工具）
```

**PowerShell**

先构建两个程序：

```powershell
go build -o bin/skill-cli.exe ./cmd/skill-cli
go build -o bin/demo-server.exe ./examples/demo-server
```

终端 1，启动 MCP 服务：

```powershell
.\bin\demo-server.exe --listen 127.0.0.1:8080
```

终端 2，启动任务网关；单 worker 方便观察排队：

```powershell
$env:SKILL_CLI_GATEWAY_TOKEN = 'local-async-demo-token-0123456789'
.\bin\skill-cli.exe --config examples/async-tasks.json serve --tasks --task-workers 1 --listen 127.0.0.1:7331
```

终端 3，提交任务并读取真实 ID：

```powershell
$env:SKILL_CLI_GATEWAY_TOKEN = 'local-async-demo-token-0123456789'
$job = .\bin\skill-cli.exe --gateway http://127.0.0.1:7331 task start demo.slow_add a=2 b=3 seconds=10 | ConvertFrom-Json
$taskId = $job.data.id
.\bin\skill-cli.exe --gateway http://127.0.0.1:7331 task status $taskId --pretty
.\bin\skill-cli.exe --gateway http://127.0.0.1:7331 task wait $taskId --follow --timeout 1m --wait-timeout 5s --select /result/structuredContent --pretty
```

**Bash**

先构建：

```bash
go build -o bin/skill-cli ./cmd/skill-cli
go build -o bin/demo-server ./examples/demo-server
```

终端 1：

```bash
./bin/demo-server --listen 127.0.0.1:8080
```

终端 2：

```bash
export SKILL_CLI_GATEWAY_TOKEN=local-async-demo-token-0123456789
./bin/skill-cli --config examples/async-tasks.json serve --tasks --task-workers 1 --listen 127.0.0.1:7331
```

终端 3，使用 Python 标准库提取任务 ID，无需 jq：

```bash
export SKILL_CLI_GATEWAY_TOKEN=local-async-demo-token-0123456789
task_id=$(./bin/skill-cli --gateway http://127.0.0.1:7331 task start demo.slow_add a=2 b=3 seconds=10 | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])')
./bin/skill-cli --gateway http://127.0.0.1:7331 task status "$task_id" --pretty
./bin/skill-cli --gateway http://127.0.0.1:7331 task wait "$task_id" --follow --timeout 1m --wait-timeout 5s --select /result/structuredContent --pretty
```

也可以不使用管道，手动复制 start 返回的 `data.id`。最终筛选结果为：

```json
{"ok":true,"data":{"sum":5,"waited_seconds":10}}
```

start 返回 id/state/generation 的简短接收回执；status 返回完整元数据。任务 ID 每次不同，不应硬编码。任务仍在运行时，`task wait <实际ID> --wait-timeout 1s` 可返回 `TASK_PENDING` 和非零退出码；再次 wait 同一个 ID 即可，不要重新 start。如果任务已经完成，wait 会直接返回已有结果。

取消任务使用同一个 ID：

```powershell
.\bin\skill-cli.exe --gateway http://127.0.0.1:7331 task cancel $taskId
```

```bash
./bin/skill-cli --gateway http://127.0.0.1:7331 task cancel "$task_id"
```

要观察排队取消，在单 worker 网关上连续提交两个 `seconds=30` 的任务，然后取消第二个仍处于 queued 的任务；运行中取消请求停止，但不证明上游业务撤销。若操作已经完成，取消保留其真实终态。工具失败可用 `task start demo.fail` 演示，随后 wait 返回 `TOOL_ERROR` 和非零退出码。

已构建程序后，运行 `python scripts/async_task_smoke.py` 可自动验证成功、等待超时、排队取消、运行中取消和工具失败。脚本使用临时配置、随机端口与随机 Token，并清理它启动的服务。更多逐步示例见 [异步任务演示](../examples/async-tasks/README.md)。手动演示完成后用 Ctrl+C 停止两个服务。

筛选、保存或输出预算失败时，接收回执仍优先保留 task_id 与结果 ref，避免丢失查询入口。

status 只返回有界元数据，不返回参数、提供方地址或完整结果。wait 显式返回 data.task 与 data.result；MCP 求和可用 `--select /result/structuredContent/sum`，也可配合 output-file/store-result。wait 保留原始工具错误、错误数据与非零退出。不加 `--follow` 时只等待一轮；TASK_PENDING 表示本轮等待尚未结束，可再次 wait 同一个 ID。加 `--follow` 后，只对同一个 ID 持续 wait，直到取得终态或达到总 `--timeout`；每轮 `--wait-timeout` 范围 1ms–30s，并受剩余总时间限制。收到 TASK_PENDING 后至少等待 250ms 再查询，最终只输出一个 JSON 信封。观察中断或超时不会取消任务；错误返回 `data.task_id`，可用该 ID 继续 wait。鉴权失败、未知 ID、网络或响应错误会停止观察，不自动重试或重新 start。原始工具失败仍保留原始错误和非零退出码。管理请求的 ok:true 只表示接收/查询成功，不证明业务成功。

| 状态 | 含义 |
|---|---|
| queued | 已接收，尚未尝试执行 |
| running | worker 已尝试执行，不证明请求已到上游 |
| cancelling | 已发停止信号，仍在等真实返回 |
| succeeded | 执行返回成功，还需检查 result_available |
| failed | 执行返回错误，不代表业务已回滚 |
| cancelled | 在执行前停止，没有尝试调用 |
| unknown | 开始后取消、超时或连接中断，业务结果不确定 |

queued 取消会移除任务并释放租约；running 取消仅传递 context 信号，不证明上游撤销。上游忽略取消时继续占用原 worker，不创建替代 worker。停止后仍返回真实成功时保留成功状态，不谎称已回滚。

默认 2 worker、16 等待项、128 记录，排队参数 JSON 共 8 MiB、保留结果 JSON 共 32 MiB。serve 支持 task-workers（1–16）、task-queue（1–256）、task-records（至少 workers+queue，最多 4,096）、task-queue-bytes、task-result-bytes。每条结果受 max-bytes 限制，并为任务 envelope 预留 2 KiB；启用任务的 max-bytes 至少 4,096。预算不是进程 RSS 上限。

task-timeout 默认 30 分钟（1 秒至 24 小时），从接收开始，包含排队。task-ttl 默认 1 小时（1 秒至 24 小时），终态后按本机时钟惰性清理；未过期记录继续占用容量。结果因预算未保留时 result_available=false，wait 返回 TASK_RESULT_UNAVAILABLE，不能为找回输出重放修改操作。

任务接收时即持有 Runtime 配置代次租约，排队期间 reload 不会把它转到新配置；旧 Runtime 等租约归零关闭。租约不冻结命名凭据轮换、动态 schema 或上游状态；start 可使用 call 的 expect-contract。停机先发取消和关闭信号，关闭等待有界，无法合作关闭的外部服务仍可能有副作用。

任务只在本次 serve 内存中，不持久化、不恢复、不重发。重启、崩溃、到期和其他实例 ID 统一 TASK_UNKNOWN，业务可能已经执行，应查上游状态。相同网关令牌代表同一个可信身份，不提供 agent 间或多租户隔离。task 仅支持 gateway，不支持 catalog。后台 context 只复制经过校验的 32hex 诊断 request_id，不继承 HTTP 断连取消、令牌或其他 context 数据。

## 6. 凭据与 OAuth

### 选择 headers 或 env

| 字段 | 用途 | 服务类型 |
|---|---|---|
| headers | 设置 HTTP 请求头 | MCP HTTP、SSE、OpenAPI、普通 HTTP |
| env | 设置子进程环境变量 | MCP stdio |

两者使用相同的值语法：

| 写法 | 含义 |
|---|---|
| `"skill-cli"` | 固定文本，原样使用 |
| `"${PLUGIN_TOKEN}"` | 从运行 skill-cli 的环境中读取变量 |
| `"Bearer ${PLUGIN_TOKEN}"` | 固定前缀与变量拼接 |
| `"${REGION:-cn}"` | 变量未设置或为空时使用 cn |
| `"${keyring:github}"` | 读取当前 OS 用户的系统凭据条目 github |

只解析上述占位符，不执行 shell 命令，不递归展开替换后的值。必填变量未设置或为空时返回 AUTH_FAILED，并在发送请求或启动子进程前停止。Header 不允许换行或控制字符；值上限为 64 KiB。缺少系统凭据时明确报错，不使用默认值替代令牌。

### HTTP：环境变量与固定请求头

将以下内容保存为 github.json：

```json
{
  "providers": {
    "github": {
      "type": "http",
      "url": "https://api.github.com",
      "headers": {
        "Authorization": "Bearer ${GITHUB_TOKEN}",
        "Accept": "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28"
      }
    }
  }
}
```

由可信宿主或 CI 提供 GITHUB_TOKEN 后执行，Bash 与 PowerShell 相同：

```bash
skill-cli --config github.json config validate
skill-cli --config github.json request github GET /user
```

config validate 检查配置结构和占位符语法，不读取秘密，也不验证账号权限。实际请求才读取变量并向 GitHub 验证令牌。不要把真实令牌写进配置文件或命令历史。MCP HTTP/SSE 与 OpenAPI 提供方采用相同的 headers 字段；OpenAPI 还需填写 spec，MCP 还需填写 transport。

HTTP Header 名称不区分大小写，重复绑定会报错。Host、Content-Length、连接控制头和 MCP 会话/版本头由客户端管理，不能覆盖。配置了 headers 的提供方必须显式指定 url，不能由 OpenAPI 规范决定凭据的接收地址。

### stdio：子进程环境

```json
{
  "providers": {
    "local": {
      "type": "mcp",
      "transport": "stdio",
      "command": ["my-mcp-server"],
      "env": {
        "API_KEY": "${PLUGIN_TOKEN}",
        "LOG_LEVEL": "warn",
        "REGION": "${REGION:-cn}"
      }
    }
  }
}
```

my-mcp-server 需替换为实际安装的程序。子进程继承宿主环境，env 覆盖指定变量；上例中 API_KEY 的值来自宿主的 PLUGIN_TOKEN。stdio 使用 env，不使用 headers。变量在启动子进程时解析，更新后需重启相关服务。

### 系统凭据：Keyring

Keyring 是操作系统凭据存储的统一称呼，不限于 macOS：

| 系统 | 存储位置 | 使用条件 |
|---|---|---|
| Windows | Credential Manager（凭据管理器） | 当前 Windows 用户可访问的系统凭据服务 |
| macOS | Keychain（钥匙串） | 当前用户的钥匙串可用且已解锁 |
| Linux / BSD | Secret Service，经 D-Bus 访问 | 例如 GNOME Keyring；需要可用、已解锁的用户会话 |

CLI 使用系统存储，不把令牌写入项目文件；无桌面的 Linux 环境可以使用环境变量。系统存储不可用时会返回 CREDENTIAL_STORE_UNAVAILABLE，不降级到明文文件。[跨平台存储实现](https://github.com/zalando/go-keyring)。

如果 GITHUB_TOKEN 已由可信环境提供，保存一次：

```bash
skill-cli auth set github --from-env GITHUB_TOKEN
skill-cli auth status github --check
```

上面两条命令在 Bash 和 PowerShell 中相同。github 是自己选择的凭据条目名称，不是 GitHub 用户名。条目位于当前 OS 用户的 skill-cli 命名空间，建议用 github-work、github-personal 区分账号。

将 github.json 中的 Authorization 改为：

```json
"headers": {
  "Authorization": "Bearer ${keyring:github}",
  "Accept": "application/vnd.github+json"
}
```

此后无需保留 GITHUB_TOKEN 环境变量，也不需要额外的 credentials 定义：

```bash
skill-cli --config github.json request github GET /user
skill-cli auth set github --from-env NEW_GITHUB_TOKEN --replace
skill-cli auth delete github
```

第一条读取系统凭据并调用 API；第二条用可信环境提供的新令牌替换条目；第三条删除本地副本，不撤销上游令牌。也可在 stdio 的 env 值中使用 `${keyring:github}`。系统条目上限为 2,560 字节；keyring 请求头可用于明确选择的 HTTP(S) 业务目标；只向本次解析的业务 origin 发送，不交给 spec 下载端点或跨 origin 重定向。

auth status 只报告本地来源就绪状态，不证明上游接受令牌。新 HTTP 请求重新读取凭据；已打开的流和 stdio 子进程需重启才能使用更新后的值。同一 OS 用户下的其他进程可能访问系统凭据，操作系统凭据存储不是 agent 的权限隔离边界。

需要接入已安装、已登录的秘密管理器时，参见[凭据管理参考](credentials.md)。

### 个人账号示例：腾讯文档与 GitHub

两个示例使用个人 Token 与系统凭据存储，不需要建立企业自建应用，也不执行浏览器 OAuth。服务端仍按账号权限与套餐决定可用操作。

仓库提供可直接加载的 `examples/personal-mcp.json`：

```json
{
  "schema_version": 1,
  "providers": {
    "tencent_docs": {
      "type": "mcp",
      "transport": "http",
      "url": "https://docs.qq.com/openapi/mcp",
      "description": "Tencent Docs: discover tools and read documents accessible to your personal account.",
      "headers": {
        "Authorization": "${keyring:tencent-docs}"
      }
    },
    "github": {
      "type": "mcp",
      "transport": "http",
      "url": "https://api.githubcopilot.com/mcp/",
      "description": "GitHub: inspect the current user and tools accessible with your personal access token.",
      "headers": {
        "Authorization": "Bearer ${keyring:github}"
      }
    }
  }
}
```

**第一步：在可信终端保存个人 Token。** 腾讯文档先访问[个人 Token 页面](https://docs.qq.com/open/auth/mcp.html)登录并获取 Token；GitHub 在[个人访问令牌设置](https://github.com/settings/tokens)创建 PAT，按要访问的资源选择权限。只做查询时选所需的只读权限。不要把 Token 发给 agent 或写进仓库。

Bash（输入时不显示内容）：

```bash
read -r -s -p "Tencent Docs Token: " TENCENT_DOCS_TOKEN
echo
export TENCENT_DOCS_TOKEN
skill-cli auth set tencent-docs --from-env TENCENT_DOCS_TOKEN
unset TENCENT_DOCS_TOKEN

read -r -s -p "GitHub PAT: " GITHUB_TOKEN
echo
export GITHUB_TOKEN
skill-cli auth set github --from-env GITHUB_TOKEN
unset GITHUB_TOKEN
```

PowerShell（输入时不显示明文）：

```powershell
$secret = Read-Host 'Tencent Docs Token' -AsSecureString
$env:TENCENT_DOCS_TOKEN = [System.Net.NetworkCredential]::new('', $secret).Password
skill-cli auth set tencent-docs --from-env TENCENT_DOCS_TOKEN
Remove-Item Env:\TENCENT_DOCS_TOKEN
$secret.Dispose()

$secret = Read-Host 'GitHub PAT' -AsSecureString
$env:GITHUB_TOKEN = [System.Net.NetworkCredential]::new('', $secret).Password
skill-cli auth set github --from-env GITHUB_TOKEN
Remove-Item Env:\GITHUB_TOKEN
$secret.Dispose()
```

可只配置正在体验的一个服务。已有同名条目时，确认要轮换再给 auth set 添加 `--replace`；写入失败时先处理错误，不继续调用。输入只用于这次保存，命令历史不包含 Token 本身。这个过程会短暂在终端进程环境中持有明文，因此应在可信终端操作。

**第二步：体验腾讯文档。** 以下命令两种 shell 通用：

```bash
skill-cli --config examples/personal-mcp.json config validate
skill-cli --config examples/personal-mcp.json auth status tencent-docs --check
skill-cli --config examples/personal-mcp.json list tencent_docs --limit 10
skill-cli --config examples/personal-mcp.json search "get_content" --provider tencent_docs --limit 3
skill-cli --config examples/personal-mcp.json describe tencent_docs.get_content
```

根据 describe 返回的输入 schema，将有权访问的文档标识等参数保存为 `tencent-read.json`，再执行：

```bash
skill-cli --config examples/personal-mcp.json call tencent_docs.get_content --args @tencent-read.json
```

工具名和参数以实际 list/describe 为准；若服务更新后没有 get_content，从目录选择当前的读取工具。这里不预填不确定的文档 ID 或参数名。腾讯文档的 Authorization 使用 Token 原值，不自行添加 Bearer 前缀；服务可能返回 400006（Token 无效）或 400007（VIP 权限不足）。[腾讯文档团队接入指南](https://developer.cloud.tencent.cn/mcp/server/11803)。

**第三步：体验 GitHub。** get_me 读取当前用户信息，不修改仓库：

```bash
skill-cli --config examples/personal-mcp.json auth status github --check
skill-cli --config examples/personal-mcp.json list github --limit 10
skill-cli --config examples/personal-mcp.json describe github.get_me
skill-cli --config examples/personal-mcp.json call github.get_me
```

GitHub 的 Authorization 需要 Bearer 前缀。PAT 方式适用于支持远程 MCP 的客户端；GitHub 远程 OAuth 还要求客户端应用配置，不能仅添加空的 oauth 对象就假定能登录。[GitHub MCP 官方说明](https://github.com/github/github-mcp-server)、[客户端 OAuth 要求](https://github.com/github/github-mcp-server/blob/main/docs/host-integration.md)。

两例的 auth status 只检查本地条目，list/call 才检验上游是否接受凭据。只对一个 provider 执行 list，不会连接另一个。体验结束按需删除本地副本：

```bash
skill-cli auth delete tencent-docs
skill-cli auth delete github
```

### 飞书：App ID / App Secret 应用身份

应用身份可通过飞书官方 OpenAPI MCP 调用已授权的 API。这里运行本地 stdio MCP，由官方 SDK 用 App ID/App Secret 换取 tenant_access_token；不需要用户浏览器登录。它与 `https://mcp.feishu.cn/mcp` 的用户 OAuth 是两条不同路径，不能把应用令牌直接当作该远程 MCP 的用户令牌。

开始前，在[飞书开发者后台](https://open.feishu.cn/app)确认应用属于目标租户，并给本例开通应用身份权限 `tenant:tenant:readonly`。按控制台要求完成发布和审批，使权限生效。这个权限允许读取租户信息，不代表可以读取用户私人文档；文档等 API 还需要对应权限和资源授权。

**安装官方 MCP。** 需要 Node.js 20+ 和 npm；以下命令在仓库根目录运行，两种 shell 相同。固定包版本便于复现，依赖放入已忽略的 .skill-cli-tools 目录：

```bash
npm install --prefix .skill-cli-tools --ignore-scripts --no-audit --no-fund @larksuiteoapi/lark-mcp@0.5.1
```

**保存应用凭据。** App ID 与 App Secret 只进入系统凭据库，不放进 MCP 命令参数或配置文件。以下用自己的应用值交互输入；不要复制其他示例的真实凭据。

Bash：

```bash
read -r -p "Feishu App ID: " FEISHU_APP_ID
export FEISHU_APP_ID
skill-cli auth set feishu-demo-app-id --from-env FEISHU_APP_ID
unset FEISHU_APP_ID

read -r -s -p "Feishu App Secret: " FEISHU_APP_SECRET
echo
export FEISHU_APP_SECRET
skill-cli auth set feishu-demo-app-secret --from-env FEISHU_APP_SECRET
unset FEISHU_APP_SECRET
```

PowerShell：

```powershell
$env:FEISHU_APP_ID = Read-Host 'Feishu App ID'
skill-cli auth set feishu-demo-app-id --from-env FEISHU_APP_ID
Remove-Item Env:\FEISHU_APP_ID

$secret = Read-Host 'Feishu App Secret' -AsSecureString
$env:FEISHU_APP_SECRET = [System.Net.NetworkCredential]::new('', $secret).Password
skill-cli auth set feishu-demo-app-secret --from-env FEISHU_APP_SECRET
Remove-Item Env:\FEISHU_APP_SECRET
$secret.Dispose()
```

已有同名条目需要轮换时，给 auth set 添加 `--replace`。确认保存成功后使用仓库内 `examples/feishu-app.json`：

```json
{
  "schema_version": 1,
  "providers": {
    "feishu_app": {
      "type": "mcp",
      "transport": "stdio",
      "description": "Official Feishu OpenAPI MCP using an application identity; exposes one read-only tenant query.",
      "command": [
        "node",
        ".skill-cli-tools/node_modules/@larksuiteoapi/lark-mcp/dist/cli.js",
        "mcp",
        "--token-mode",
        "tenant_access_token",
        "--tools",
        "tenant.v2.tenant.query",
        "--language",
        "zh"
      ],
      "env": {
        "APP_ID": "${keyring:feishu-demo-app-id}",
        "APP_SECRET": "${keyring:feishu-demo-app-secret}"
      },
      "allow": ["tenant_v2_tenant_query"]
    }
  }
}
```

APP_ID/APP_SECRET 是官方 MCP 子进程识别的环境变量名；feishu-demo-app-id/feishu-demo-app-secret 是 skill-cli 系统凭据条目名。配置只暴露一个只读工具，同时用 allow 限制调用范围。

**发现、检查、调用。** 两种 shell 相同：

```bash
skill-cli --config examples/feishu-app.json config validate
skill-cli --config examples/feishu-app.json auth status feishu-demo-app-secret --check
skill-cli --config examples/feishu-app.json list feishu_app
skill-cli --config examples/feishu-app.json describe feishu_app.tenant_v2_tenant_query
skill-cli --config examples/feishu-app.json call feishu_app.tenant_v2_tenant_query
```

这个工具没有必填参数。成功时顶层 ok=true，data.content 的 JSON 文本含 tenant 对象，包含 avatar、display_id、name、tenant_key、tenant_tag 等字段；不要把真实租户信息复制到公共示例。目录发现成功本身不证明应用权限已足够。若返回 TOOL_ERROR，检查 `data.content` 中的上游 JSON：`code:99991672` 且提示 `tenant:tenant:readonly`，表示缺少应用身份权限，应在后台开通并确认发布/审批生效，而不是反复更换 App Secret。应用权限已生效后再重跑调用。

官方 SDK 管理应用访问令牌的获取；配置中不保存短期令牌，也不依赖手工复制一个即将到期的 token。这条应用身份流程不使用 `skill-cli auth login`，后者用于远程 MCP OAuth。本机运行 stdio 时，明文凭据会进入该 MCP 进程环境，因此只应启动可信服务器。[飞书官方 OpenAPI MCP 与配置说明](https://github.com/larksuite/lark-openapi-mcp)、[官方环境变量定义](https://github.com/larksuite/lark-openapi-mcp/blob/main/src/utils/constants.ts)。

### MCP OAuth

需要浏览器授权的 MCP 服务使用 oauth，由 CLI 管理会话，不手工设置 Authorization：

```json
{
  "providers": {
    "linear": {
      "type": "mcp",
      "transport": "http",
      "url": "https://mcp.linear.app/mcp",
      "oauth": {}
    }
  }
}
```

保存为 oauth.json，然后执行：

```bash
skill-cli --config oauth.json auth discover linear
skill-cli --config oauth.json auth login linear --browser
skill-cli --config oauth.json auth status linear --oauth
skill-cli --config oauth.json list linear --limit 10
skill-cli --config oauth.json auth logout linear
```

| 命令 | 作用 |
|---|---|
| auth discover linear | 读取服务公开的 OAuth 元数据，不登录用户账号 |
| auth login linear --browser | 打开授权页，经本机回调保存 OAuth 会话 |
| auth status linear --oauth | 查看本地会话状态，不主动刷新 |
| list linear | 使用已授权会话连接服务并读取工具目录 |
| auth logout linear | 删除本地会话，不撤销服务端授权 |

账号需具备服务要求的权限。支持 PKCE S256、本机回调、state/issuer 检查和预请求刷新；普通调用不会自动弹出登录页或重放被拒绝的操作。OAuth 可搭配非 Authorization 的业务 headers，不可混用其他认证绑定。

会话绑定配置来源、提供方、服务地址和 OAuth 选项，改变这些信息后需重新登录。OAuth 发现、令牌交换和刷新保持直连。飞书等配置示例见 examples/oauth.json，实际可用操作取决于服务与组织授权。

### 预注册客户端、设备码与远端撤销

若服务要求客户端密钥，在可信本地配置的 oauth 对象中增加以下字段。`client_secret_credential` 是系统凭据库条目的名字，不是密钥正文；先由可信环境提供变量，再保存。Bash 与 PowerShell 使用同一条 skill-cli 命令：

```bash
skill-cli auth set service-client --from-env SERVICE_CLIENT_SECRET
```

```json
{
  "providers": {
    "service": {
      "type": "mcp",
      "transport": "http",
      "url": "https://mcp.example.com/mcp",
      "oauth": {
        "client_id": "YOUR_REGISTERED_CLIENT_ID",
        "redirect_url": "http://127.0.0.1:7332/oauth/callback",
        "client_secret_credential": "service-client",
        "token_endpoint_auth_method": "client_secret_basic",
        "scopes": ["read"]
      }
    }
  }
}
```

将上述内容保存为 `registered-oauth.json`，按服务提供方的控制台填写真实地址、客户端 ID、已注册的本机回调地址与 scope。例子展示配置格式，不代表 example.com 提供可调用服务。认证方法支持显式选择 `client_secret_basic` 或 `client_secret_post`。客户端密钥只从 OS 凭据库读取，远程配置不能指定本地密钥引用；刷新时重新读取当前密钥，轮换后不必复制到 OAuth 会话。

```bash
skill-cli --config registered-oauth.json auth discover service
skill-cli --config registered-oauth.json auth login service --browser
skill-cli --config registered-oauth.json auth login service --device
skill-cli --config registered-oauth.json auth logout service --revoke
```

`--device` 是替代浏览器回调的显式登录方式，仅在服务公布设备授权端点且已有注册客户端时使用；也可搭配 `--browser`。CLI 显示验证网址和用户码，不显示内部 device_code，按上游 interval 轮询，遇到 slow_down 延长间隔；超时、拒绝或取消不会保存新会话。设备登录不监听本机回调；当前预注册配置仍要求填写 redirect_url，设备流程不使用它。没有设备授权支持时明确报错，不自动切换认证。

普通 `auth logout` 只删除本地会话。`--revoke` 先向匹配 issuer 的撤销端点请求撤销 refresh/access token，再删除本地会话；服务端失败时保留本地会话并返回错误，不宣称已撤销。如果第一枚令牌已撤销、第二枚失败，服务端可能已发生部分撤销，可显式重试或在服务账号页面处理；保留本地数据不保证令牌仍有效。撤销成功表示服务接受请求，不等于撤销所有其他客户端/账号授权。


### 私有配置和规范下载

原始 config/OpenAPI spec 的下载认证，与提供方调用认证、远端三接口目录的 `--catalog-credential` 分开设置。先在可信终端提供 CONFIG_TOKEN，再把它保存到系统凭据库：

```bash
skill-cli auth set plugin-config --from-env CONFIG_TOKEN
skill-cli config source-auth set https://plugins.example.com --keyring plugin-config
skill-cli config use https://plugins.example.com/config.json
skill-cli list
skill-cli config source-auth list
```

这些命令同时适用于 Bash 和 PowerShell；环境变量应由可信环境预先提供，不要把令牌直接写进命令。默认使用 `Authorization: Bearer <凭据>`。也可以只引用环境变量，或使用原样值的自定义请求头：

```bash
skill-cli config source-auth set https://specs.example.com --env SPEC_API_KEY --header X-Api-Key
skill-cli import api -type=openapi --spec https://specs.example.com/openapi.json --url https://api.example.com --out plugins.json
skill-cli config source-auth delete https://specs.example.com
```

绑定保存在当前选定的 profile；显式 --profile 优先于 active profile。不同 profile 的来源绑定互不覆盖，但显式引用同一个 OS keyring 名称仍会共享该凭据。settings.json 只保存 origin、Header 名称和 keyring/env 引用，不保存解析后的密钥。set 会替换该 origin 的绑定；删除绑定不删除凭据库条目。匹配包含协议、主机和端口，默认 443 规范化；不是域名后缀匹配，不接受 URL 中的用户信息、查询或片段。生产来源要求 HTTPS；HTTP 回环 IP 仅用于本地测试。常驻 serve 在启动时固定来源绑定表：修改 origin、Header 或 keyring/env 引用后需重启 serve；gateway reload 不会重新读取这张表。已绑定的同一 env/keyring 凭据值仍在每次 GET 时重新读取。普通新 CLI 命令会读取最新绑定。不跟随重定向，不继承 provider 的 headers。绑定了私有来源的配置/spec 不进入匿名工具目录缓存；已解析的 spec 仍需 refresh 或重载才重新获取。配置/spec 下载沿用系统 TLS 信任与普通代理设置；下文 oauth.network 作用于该 OAuth MCP 提供方的认证与 HTTP/SSE 资源连接，不影响配置/spec 下载。若配置源本身使用私有 CA，需先按组织要求将它加入操作系统信任。

来自远端配置 A 的相对或同源 spec 可使用 A 的绑定。若 A 指向另一源 B，CLI 可以在既有目录网络限制下匿名获取 B，但不会读取或发送 B 的本地凭据，即便本机另有 B 的绑定。可信本地配置或用户显式 import 的 B URL 才可使用该绑定。config sync 保留 catalog_source，因此落盘不会把远端配置变成本地信任配置。私有来源的下载/解析错误不输出响应详情；源文件本身及成功返回的业务元数据仍由服务方负责内容安全。

### 私网 OAuth、企业代理和本地 CA

OAuth 默认继续直连并检查 DNS/IP，不自动继承 `proxy set` 或 HTTP_PROXY。仅可信本地 provider 配置可增加 `oauth.network`；远端配置和带 catalog_source 的快照不能声明网络例外或要求读取 CA 文件。以下是需要按企业部署替换的配置模板：

```json
{
  "providers": {
    "work": {
      "type": "mcp",
      "transport": "http",
      "url": "https://mcp.corp.example/mcp",
      "oauth": {
        "client_id": "registered-native-client",
        "redirect_url": "http://127.0.0.1:7333/oauth/callback",
        "issuer": "https://login.corp.example",
        "network": {
          "allowed_origins": ["https://mcp.corp.example", "https://login.corp.example"],
          "allowed_cidrs": ["10.20.0.0/16"],
          "ca_file": "./company-ca.pem",
          "proxy": "http://proxy.corp.example:3128"
        }
      }
    }
  }
}
```

```bash
skill-cli --config enterprise.json auth discover work
skill-cli --config enterprise.json auth login work --browser
skill-cli --config enterprise.json auth status work --oauth
```

allowed_origins 是 HTTPS origin 的精确白名单，包含端口；必须包含 MCP 资源、issuer 及实际使用的授权/令牌/注册/设备/撤销/验证页面来源。私网和回环 IP 还需要显式 CIDR 许可，CIDR 同时约束直接连接与代理地址。云元数据、链路本地、未指定、多播等地址不能通过 CIDR 放行。ca_file 相对本地配置文件解析，只读取最多 1 MiB 的普通 PEM 文件，加入系统信任根；不会关闭 TLS 证书或主机名验证。

默认代理模式先在客户端解析并核验目标 IP，再向 HTTP(S) 代理 CONNECT 到这个已核验 IP。内层 TLS SNI 和 HTTP Host 保持原主机名；HTTPS 代理的外层证书也会验证。同一策略应用于登录/刷新/撤销及实际 MCP list/call；资源始终绑定原 MCP origin，不把 Bearer 令牌发往策略中的其他 issuer origin。资源流不使用认证元数据的 1 MiB/20 秒限制，由 MCP/请求自己的大小和期限限制。代理 URL 不接受用户名/密码；代理认证、mTLS 和供应商私有授权扩展未实现。

只有企业 DNS 必须由代理解析时，才显式设置 `"proxy_dns": true`。此时仍要求精确 origin 白名单，拒绝元数据/链路本地 IP 字面量及已知元数据主机，但**CLI 无法核验代理背后实际解析的地址**。代理管理员必须通过 ACL 拒绝元数据等地址；不能把此模式描述为客户端 DNS/IP 绑定。浏览器使用自己的网络/CA 设置，CLI 不会替浏览器配置代理。

网络策略参与 OAuth 会话身份，改变策略后按新配置重新登录。PKCE、issuer/resource 绑定、设备码期限、刷新和撤销检查保持不变；普通调用不发起登录、不自动重放。该能力支持标准 OAuth 的网络部署需求，不代表完整企业授权协议支持。

### 远端网关：临时身份、审批与调用确认

网关仍只有搜索、获取单个 skill、调用操作三个接口，均使用 `/api/v1/skills` 前缀。上游密钥、租户权限、审批、审计与去重由独立网关负责。

可信凭据代理把临时令牌写入环境变量后，Bash 和 PowerShell 均可运行以下命令。命令只保存变量名；CLI 每次启动读取当前值，不自动获取或续签网关令牌。令牌轮换会生成新的目录缓存身份。

```text
skill-cli catalog use https://gateway.example/api/v1/skills --token-env PLUGIN_GATEWAY_TOKEN
skill-cli search "查询任务" --limit 5
skill-cli describe tasks.get
skill-cli call tasks.get id=42
```

也可使用 `catalog use URL --credential work` 引用系统凭据库；`--token-env` 与 `--credential` 二选一。临时令牌由你的可信环境提供，不应把令牌值写入参数或配置。

每次真正调用会生成 `inv_` 加 32 位十六进制调用 ID，输出在 `meta.gateway.invocation_id`。`deduplication: not_confirmed` 表示网关尚未确认去重；只有匹配的网关响应才能返回 `recorded` 或 `replayed`。发生网络中断时先核对业务结果；CLI 不会自动重放调用。需要明确重试相同操作时，可复用原调用 ID：

```text
skill-cli call tasks.get id=42 --invocation-id inv_0123456789abcdef0123456789abcdef
```

复用 ID 的参数、操作、版本和身份必须完全一致；是否能重试仍取决于网关的去重保留期限和业务规则。调用 ID 本身不保证只执行一次。

需要审批时，网关返回 `APPROVAL_REQUIRED`，可携带 `meta.gateway.approval_request_id`。在外部完成审批、由可信环境取得审批证明后，把它存入系统凭据库，再明确发起调用：

```text
skill-cli auth set plugin-approval --from-env PLUGIN_APPROVAL_TOKEN
skill-cli call tasks.get id=42 --approval-credential plugin-approval --invocation-id inv_0123456789abcdef0123456789abcdef
```

审批证明只在参数和契约检查通过后发送给 invoke，不发送给搜索、describe 或 dry-run；CLI 不会自动审批。`Retry-After` 转换为 `meta.gateway.retry_after_seconds`，仅供调度参考，不触发自动重试。`--select` 只筛选业务 data，保留这些调用元数据。

## 7. 参数验证与契约检查

```bash
skill-cli call demo.add a=2 b=3 --dry-run
skill-cli plan demo.add a=2 b=3
```

dry-run 返回 valid:true、invoked:false；plan 还返回完整契约和 contractHash。两者可能连接服务、下载规范或启动 stdio，但不执行业务操作。

**Bash（需要 jq）：**

```bash
plan=$(skill-cli plan demo.add a=2 b=3) || exit 1
hash=$(printf '%s' "$plan" | jq -er '.data.contractHash') || exit 1
skill-cli call demo.add a=2 b=3 --expect-contract "$hash"
```

**PowerShell：**

```powershell
$raw = skill-cli plan demo.add a=2 b=3
if ($LASTEXITCODE -ne 0) { throw $raw }
$plan = $raw | ConvertFrom-Json
skill-cli call demo.add a=2 b=3 --expect-contract $plan.data.contractHash
```

契约变化返回 CONTRACT_CHANGED 且停止操作。该机制不是签名审批、账号证明或远程事务锁。超时/断连后执行结果可能未知，重复有副作用操作前应确认结果。

错误体验：`skill-cli call demo.number_string value=1,234` 返回 TOOL_ERROR 和结构化 INVALID_NUMBER_STRING；改为 `skill-cli call demo.number_string --string value=1234` 即可成功。CLI 不自动修正或重试。

## 8. 代理设置

```bash
skill-cli proxy set http://127.0.0.1:7890
skill-cli config set no_proxy "localhost,.corp.example,10.0.0.0/8"
skill-cli proxy show
skill-cli --proxy http://127.0.0.1:7890 list --tools
skill-cli --proxy= list
skill-cli proxy clear
```

显式 HTTP(S) 代理用于配置下载、可信本地配置指定的规范和 MCP/API/网关请求，以及升级下载；始终绕过 localhost/回环 IP。排除列表支持主机、域后缀、CIDR 和 *。代理 URL 不接受用户名、密码、查询或路径。

无显式设置时沿用 Go 环境代理行为（HTTP_PROXY、HTTPS_PROXY、NO_PROXY）。清除设置不清除 shell 环境变量。保存的 no_proxy 配合显式代理使用。远程配置派生的服务与规范直接连接并校验目标地址；显式选择的源 origin 可访问自身，包括私网地址，回环测试来源也可访问回环服务，其他派生目标拒绝私网与保留地址。OAuth 保持直连；浏览器、stdio 子程序使用自身代理环境，不自动采用 CLI 保存的设置。

## 9. 常驻网关与缓存

先用现有秘密管理方式，在主机和调用端设置同一个随机 SKILL_CLI_GATEWAY_TOKEN，至少 24 字符。不要在共享终端打印令牌。

```bash
# 可信主机；事先使用 config use 选择配置
skill-cli --catalog-ttl 30s --discovery-concurrency 4 serve --listen 127.0.0.1:7331

# 另一终端，带同一个网关令牌
skill-cli --gateway http://127.0.0.1:7331 list
skill-cli --gateway http://127.0.0.1:7331 call demo.add a=2 b=3
skill-cli --gateway http://127.0.0.1:7331 list demo --refresh
```

网关保留 MCP 会话；匿名工具目录的内存缓存默认关闭，TTL 非零才启用。配置了 headers、凭据、OAuth、env 的提供方，以及 stdio 提供方，不进入该缓存。TTL、列表变更通知和 refresh 触发失效；刷新失败不静默使用旧目录。这里的“目录”指工具元数据集合，不是文件夹；没有跨 CLI 进程共享的磁盘工具缓存。实现与实际存储位置见“skill-cli 内部设计”。

一个网关对应一个配置与身份；配置/账号变化或连接损坏时重启，没有自动恢复、多租户连接池或完整审批引擎。auth/config/proxy/upgrade 都是在本机管理，不能远程管理可信网关宿主。

### 连接恢复

常驻 Runtime 中，已经连接的 MCP 会话若在读取工具目录时明确失效，会在原有超时时间内重建连接并再读取一次。认证失败、限流、工具错误和取消不会触发这个恢复。业务 call 从不自动重放；断连返回 CONNECTION_LOST，结果可能未知，应先查询服务端状态再决定是否再次调用。若会话在 describe/plan 期间切换，可能返回 CONTRACT_CHANGED；重新检查即可。

### 在不中断旧请求的情况下重载配置

由可信宿主提供两个不同的随机令牌，分别用于业务调用和管理。设置了管理令牌才开放重载接口；不要把管理令牌交给 agent。下面假设这两个环境变量已经通过秘密管理器设置，值均至少 24 字符：

```bash
# Bash：在可信宿主启动
skill-cli --config providers.json serve --listen 127.0.0.1:7331
# 修改同一份 providers.json 后，由管理员发起重载
skill-cli --gateway http://127.0.0.1:7331 gateway reload
```

```powershell
# PowerShell：在可信宿主启动
skill-cli --config providers.json serve --listen 127.0.0.1:7331
# 另一个管理员终端，已有管理令牌环境变量
skill-cli --gateway http://127.0.0.1:7331 gateway reload
```

业务令牌变量是 SKILL_CLI_GATEWAY_TOKEN，管理令牌变量是 SKILL_CLI_GATEWAY_ADMIN_TOKEN。可分别使用 serve --reload-token-env 和 gateway reload --admin-token-env 指定管理变量名。重载只读取服务启动时固定的配置来源，不能在请求中改路径、URL 或提交新配置。解析失败继续使用旧配置；成功后新请求使用新 Runtime，旧请求完成后关闭旧会话和缓存。提供方连接仍按需建立，重载成功不表示所有上游服务已连通。

监听地址、网关令牌、代理和超时参数需要重启服务才能修改。退出服务时先等待 HTTP 请求结束，超过关闭期限会取消仍在执行的请求；取消不代表上游业务已经撤销。这个本机管理接口与远端 /api/v1/skills 插件目录互相独立。

## 10. 自身升级

```bash
skill-cli version
skill-cli upgrade --check
skill-cli upgrade
skill-cli upgrade 0.2.0
skill-cli update v0.2.0
skill-cli upgrade --version v0.2.0
```

v0.2.0 已在 GitHub Releases 发布，提供 Windows、Linux、macOS 的 amd64/arm64 文件及 checksums.txt。update 是 upgrade 的别名；位置版本与 --version 二选一，也可用 latest 选择最新稳定版。检查模式不修改可执行文件；只安装更新的稳定版本，不降级。没有后台自动升级；升级后需重启 CLI/网关进程。

来源固定为 GitHub wolvever/skill-cli 的正式 Releases。独立二进制和本地 go build 的程序可直接升级：下载平台文件和 checksums.txt，验证 SHA-256、可执行格式及 CPU 架构，在同目录暂存并运行 version 验证，然后备份旧文件并替换。安装后再次验证，失败则尝试恢复旧版本。Windows 采用旧文件改名加替换，Unix 采用同目录原子替换；成功时输出 backup 路径，确认新版本正常后可自行清理备份。

go install 的版本化构建以及检测到 Homebrew、Scoop、Chocolatey、npm 管理路径的程序不会被直接覆盖，返回 UPDATE_MANAGED_INSTALL 和处理提示。Go 安装可使用 `go install github.com/wolvever/skill-cli/cmd/skill-cli@latest`。CLI 不自动执行包管理器、不提权；符号链接解析到实际可执行文件。

结果包含 current、latest、available、installed、installation_method、executable、platform 和 status。升级成功另有 backup 与 restart_required；并发更新或下载期间文件变化会停止替换。若返回 UPDATE_ROLLED_BACK，旧文件已恢复；UPDATE_ROLLBACK_FAILED 则需按 hint 中的备份路径手工恢复。

没有可用正式 Release 或平台文件时，命令返回 UPDATE_UNAVAILABLE；源码安装可重新构建。

发布维护者可推送稳定的 vMAJOR.MINOR.PATCH 标签，由工作流构建 Linux/macOS/Windows 的 amd64/arm64 二进制，生成校验和并创建 Release。SHA-256 用于检查文件完整性，不替代发布者签名。

## 11. 输出与故障排查

运行结果在 stdout 中为一个 JSON：成功 ok:true，失败 ok:false 并含 error/code/hint，保留可用的上游 data。pretty 只改变缩进。帮助与 --version 为纯文本；诊断和 OAuth 地址在 stderr。MCP 数据可在 structuredContent/content，HTTP 数据在 status/contentType/body。

| 命令或参数 | 用途 |
|---|---|
| config list/get/set/unset/use/validate/sync | 设置管理、来源与快照 |
| import NAME -type=mcp|openapi | 服务导入与规范快照 |
| version / upgrade --check | 版本查询 / 稳定更新检查 |
| proxy set/show/clear | 显式代理管理 |
| list / list --tools | 提供方 / 跨服务工具目录 |
| describe ID / call ID key=value | 查看参数 / 简化调用 |
| --timeout 30s | 整体业务请求期限 |
| --provider-timeout 10s | 单个服务元数据期限 |
| --discovery-concurrency 4 | 并发发现数，范围 1–32 |
| --max-bytes 16777216 | 输入输出/HTTP/规范等上限，不是总内存上限 |
| --catalog-max-bytes 16777216 | 目录缓存序列化预算 |

| 错误码 | 处理 |
|---|---|
| CONFIG_ERROR | config validate，检查来源、字段与 schema_version |
| INVALID_ARGUMENT | describe 后修正类型；数字字符串用 --string |
| AUTH_REQUIRED / AUTH_FAILED | 检查凭据来源或显式 OAuth 登录 |
| PERMISSION_DENIED | 检查白名单与上游 scope |
| TOOL_ERROR | 查看 data.structuredContent 和 data.content |
| CONTRACT_CHANGED | 重新 plan 并检查变化 |
| CHECKSUM_MISMATCH | 目标未替换，核对来源与预期摘要 |
| UPDATE_UNAVAILABLE | 检查正式平台 Release；源码安装可重新构建 |
| TIMEOUT / 断连 | 先确认业务执行结果，不能盲目重试 |

### 环境检查与连接诊断

```text
skill-cli doctor
skill-cli doctor pets --connect
skill-cli --gateway http://127.0.0.1:8787 doctor --connect
skill-cli stats --gateway http://127.0.0.1:8787
```

`doctor` 默认检查当前档案、本地配置和 stdio 可执行程序是否可找到，不读取凭据、不启动 MCP、不下载远程配置或规范。`--connect` 明确允许下载配置、读取身份并获取 MCP/OpenAPI 元数据；stdio 会启动已配置的程序，但不会调用业务工具。远端目录模式下检查摘要或选定 skill；本机网关模式下执行 list。普通 HTTP API 没有标准元数据接口，因此显示 `not_checked`，不会为了测试连接而发送业务 GET。

`data.checks` 逐项给出 ready / failed / not_checked；失败返回非零状态。`ready` 只表示已完成的检查通过，不证明业务权限；`not_checked` 仍需按实际用途验证。doctor 不自动登录、修复配置或重试调用。

`--trace` 把诊断 JSON 写到 stderr，业务输出保留在 stdout。诊断 request ID 会穿过本机网关传递到上游；网关只接受 32 位十六进制 ID，其余输入替换为本地随机 ID。它用于定位请求，不能作为身份、审批或幂等凭据。

`stats` 只读取常驻 Runtime 的内存快照：`actions` 包含次数、错误、进行中数量、总耗时、最大耗时和八个固定延迟桶；桶上界（毫秒）为 1、5、20、100、500、2000、10000、+Inf，每次完成请求仅计入一个桶。`catalog_cache` 给出内部缓存查找的命中、未命中、绕过、条目数和序列化字节数；一次操作可能因并发复查进行多次查找，不等于业务调用次数；不含提供方名称、参数或令牌。进程重启或更换 Runtime 后重新统计，它不替代生产网关的持久审计。

## 12. 插件发布架构与安全边界

建议流程：离线流水线从 plugin hub 生成版本化配置，发布到 BOS/配置服务；客户端读取目录，通过插件网关访问 API/MCP。通用 skill 只说明稳定命令，不嵌入每个插件的地址、schema 和令牌。

agent 能修改 skill、配置、CLI，甚至另写 HTTP 请求时，本地校验可以被绕过。真正的安全边界在插件网关：独立验证身份、tenant/principal、插件/操作授权、audience/scope、过期时间、路由和限流，并记录审计。不能信任客户端声称“已审批/已验证”。

临时凭据通过平台的凭据服务提供。CLI 不内置 broker 协议。建议可信宿主用工作负载身份换取短期、限 scope/audience 的网关令牌，agent 不接触长期 API 密钥。现有 command 来源可以调用已存在的可信取令牌程序，但 CLI 不定义其刷新/撤销协议，也没有部署该服务。

## 13. skill-cli 内部设计

skill-cli 是一个 Go 程序。一次性 CLI 在本进程完成配置、发现、验证与调用，结束时关闭会话；serve 模式把同一套 Runtime 留在可信宿主上，让多条命令复用会话。CLI 前端、协议适配、搜索和凭据管理是程序模块，不是需要分别部署的服务。

![skill-cli 内部模块、依赖和存储位置](assets/skill-cli-internals.svg)

### 核心概念

| 概念 | 代码中的含义 | 示例 |
|---|---|---|
| ProviderConfig | 一个服务入口的地址、协议、白名单和凭据引用；配置中的名称是本地别名 | github、tencent_docs、feishu_app |
| Provider | 运行时协议适配对象，提供 Discover、Invoke、Close；需要时增加参数验证能力 | MCP session、OpenAPI operation 映射 |
| Capability | 对外可发现的一项工具/操作，含 ID、描述、输入/输出 schema 和注解 | github.get_me、pets.getPet |
| Request | CLI 与网关共用的调用消息：action、target、args，以及 HTTP 等选项 | action=call，target=demo.add |
| Runtime | 单个配置、单个身份的执行上下文，管理 Provider、并发门闩、会话和元数据缓存 | serve 运行期间复用一个 Runtime |
| SearchIndex | 为一次搜索在内存构建的词项与文档统计，不落盘 | 词频、文档频率、加权文档长度 |
| CallPlan / contractHash | 检查工具契约与参数；摘要比较配置和 schema 是否变化 | plan、--expect-contract |
| Credential reference | 凭据名称或模板，不是密钥本身 | ${keyring:github}、${GITHUB_TOKEN} |

操作白名单限制本 Runtime 可以调用什么；计划摘要用于检测契约变化。两者不代表用户授权，也不能替代上游账号权限检查。

### 模块与实际依赖

| 模块 | 职责 | 实现/依赖 |
|---|---|---|
| internal/cli | 命令、类型化参数、配置管理、auth、网关入口、升级 | spf13/cobra；网关用 Go net/http |
| capability/config.go | 严格解析 JSON；加载本地/远程来源；处理 spec/skill 引用 | Go encoding/json；skill frontmatter 使用 go.yaml.in/yaml/v4 |
| capability/runtime.go | 分发 Request、白名单、Provider 生命周期、并发控制、统一结果 | Go map、sync、channel、context |
| capability/discovery.go | 并发发现、匿名元数据缓存、TTL/通知失效 | 自写 Go；JSON 字节与内存 map |
| capability/search.go | 分词、字段权重、BM25、拼写近似回退 | 自写 Go，仅标准库；没有 Bleve、Lucene、SQLite FTS 或向量库 |
| capability/mcp.go | stdio、Streamable HTTP、SSE；工具发现与调用 | modelcontextprotocol/go-sdk v1.8.0 |
| capability/openapi.go | 解析 OpenAPI 3.0/3.1、规范化 Swagger 2.0，映射操作与参数到 HTTP | getkin/kin-openapi v0.153.0 |
| capability/http.go | 请求构建、凭据注入、目标校验、重定向限制 | Go net/http |
| capability/plan.go + mcp.go | 参数验证、契约摘要、受保护调用 | santhosh-tekuri/jsonschema/v6 v6.0.3；Go SHA-256 |
| capability/bindings.go + internal/credentials | headers/env 模板；OS/env/command 凭据解析 | zalando/go-keyring v0.2.8 |
| internal/oauthclient | 元数据发现、PKCE、回调、刷新、会话存储 | golang.org/x/oauth2 v0.35.0；gofrs/flock v0.12.1 |
| internal/hostutil | 原子写文件、代理、远程目录目的地址和实际连接 IP 校验 | Go 标准库 |

版本对应仓库 go.mod。Node/Python 只可能是所配置 stdio MCP 自己的运行环境，例如飞书官方 Node MCP；skill-cli 本体不需要 Node/Python，也不附带数据库服务。

源码入口：[依赖清单](https://github.com/wolvever/skill-cli/blob/main/go.mod)、[Runtime](https://github.com/wolvever/skill-cli/blob/main/internal/capability/runtime.go)、[搜索](https://github.com/wolvever/skill-cli/blob/main/internal/capability/search.go)、[目录缓存](https://github.com/wolvever/skill-cli/blob/main/internal/capability/discovery.go)。

### BM25 怎样实现

BM25 是词法相关性排序算法。包含查询词、词比较少见、文档长度合适的工具得分更高；分数只用于排序，不是“调用正确的概率”。本项目在 search.go 直接实现公式和索引结构，没有调用第三方检索库，没有 SQLite，没有 embedding 模型或后台建库任务。

一次工具搜索按以下过程执行：

1. 从选定提供方取得工具目录，应用 allow 白名单。`search --providers` 只检索配置里的服务摘要，不连接业务服务器；工具级 search 会发现选定服务的工具。
2. 汇总工具 ID、描述、提供方/skill 描述、关键词和输入 schema 的局部文本。在本次进程中建立加权词频、文档频率和平均长度。
3. 先检查完整 ID/操作名的精确匹配。命中时优先返回这些工具；否则计算 BM25，参数为 k1=1.2、b=0.75。
4. 中文片段使用独立词频/长度统计，得分乘 0.35 后加入原有词法分数。多片段查询的纯片段候选至少匹配两个不同片段；不建立通用单字索引。别名展开词的查询权重为 0.6，不递归展开。完全没有词法命中时，才对不含汉字、长度至少 4 个字符的查询词做字符 trigram Jaccard 近似，阈值为 0.5。
5. 按分数排序，同分按 ID；按 limit 截断。输出时移除 schema 并缩短描述，完整 schema 通过 describe 取得。

| 搜索字段 | 词频权重 |
|---|---:|
| 工具完整 ID | 4.0 |
| 工具描述 | 1.0 |
| 提供方 description | 0.6 |
| keywords | 0.8 |
| skill_descriptions | 0.8 |
| 输入 schema 中的属性名和描述 | 0.35 |

schema 文本提取受大小、深度和属性数限制：序列化上限 1 MiB、递归深度最多 4、最多访问 128 个属性、单条描述最多取 256 个字符。这里不会把所有 schema 都塞入模型上下文，但上游 MCP 的 tools/list 本身仍可能返回完整 schema，不能把输出变短等同于上游只加载一个 schema。

分词会切分驼峰、符号和空白，转为小写，过滤内置英文停用词，并做保守的英文复数归一化。中文连续文本使用有界汉字二元片段补充召回，不使用词典分词；近似匹配也不是语义检索。跨语言同义词不会自动对齐，需要时在 description/keywords 中补充准确关键词，或在可信本地配置中提供 search_aliases。每次 search 都重建 SearchIndex，当前不跨请求持久复用检索索引。

### “公共目录缓存”到底是什么

准确说法是**匿名工具元数据的进程内缓存**。“公共”表示没有配置认证上下文的提供方，不表示跨用户共享；“目录”是 catalog，不是磁盘文件夹。每个 Runtime 单独保存，不存在公共 SQLite 数据库或公共工具缓存路径。

| 项目 | 实际行为 |
|---|---|
| 缓存条目 | 以提供方名称为键，值为 raw JSON 字节、expires 时间和 generation 版本号 |
| JSON 内容 | Capability 列表：工具名称、描述、输入/输出 schema、注解；不是工具执行结果 |
| 允许缓存 | 无 headers、凭据、OAuth、env 等绑定的 OpenAPI/MCP HTTP/SSE 提供方，且 URL 无查询参数 |
| 不进入缓存 | 配了任意 headers（即使只是固定 X-Client）、认证绑定或 env 的服务，以及 stdio 服务 |
| 默认状态 | catalog-ttl=0，关闭目录结果缓存；MCP 会话与 OpenAPI 解析对象仍可在 Runtime 内复用 |
| 失效条件 | TTL 过期、--refresh、MCP 工具列表变更通知、Runtime 关闭；失败结果不缓存 |
| 容量 | catalog-max-bytes 默认 16 MiB，约束所有条目的序列化总大小；不是整个进程 RSS 限额 |
| 超限处理 | 单条过大不缓存；总量不足时淘汰最早到期的条目，不是 LRU |
| 一次性 CLI | 命令结束就释放内存，不会让下一条独立命令命中这个缓存 |
| serve | 在同一 Runtime 生命周期中跨请求复用；默认仍关闭，需在网关宿主上设置 TTL |

缓存命中减少元数据拉取；不能绕过调用时的权限、schema 和契约检查。schema 已保存在缓存时，search 输出仍省略 schema；describe 才向 agent 展示完整定义。

### 本地究竟有哪些文件

| 位置 | 内容 | 是否保存密钥/结果 |
|---|---|---|
| OS 用户配置目录/skill-cli/settings.json | 默认 config_source、proxy、no_proxy | 不保存提供方密钥或业务结果 |
| 用户选择的配置文件、config sync 的 --out 文件 | 服务入口、白名单、描述、凭据引用；远程目录保留 catalog_source 标记 | CLI 不写入解析后的密钥；不要手工填写明文秘密 |
| 导入目标配置旁的 .skill-cli-specs/&lt;sha256&gt;.json | import -type=openapi 保存的规范原文快照；原文可能是 JSON 或 YAML | 是规范文件，不是工具结果或检索数据库 |
| OS 系统凭据库，service=skill-cli | 命名密钥和 OAuth 会话的分块与索引 | 保存真实秘密，由 OS 保护；不保存业务结果 |
| OS 用户缓存目录/skill-cli/oauth-locks/*.lock | 跨进程协调 OAuth 刷新、登录/退出的文件锁 | 不保存 token；不是工具目录缓存 |
| 当前可执行文件所在目录的升级临时文件/备份 | 经校验的 CLI 二进制、Windows 旧版本备份 | 不保存提供方凭据 |

Windows 设置通常位于 `%APPDATA%\skill-cli\settings.json`，OAuth 锁通常位于 `%LOCALAPPDATA%\skill-cli\oauth-locks\`。macOS 分别使用 `~/Library/Application Support/skill-cli/` 与 `~/Library/Caches/skill-cli/`；Linux 分别遵循 XDG_CONFIG_HOME（默认 ~/.config）与 XDG_CACHE_HOME（默认 ~/.cache）。SKILL_CLI_HOME 只切换 settings.json 的目录，不改变 OS 凭据库或 OAuth 锁的位置。

普通配置文件采用原子写入；新建目录/文件的目标权限为 0700/0600。Windows 的有效访问控制取决于 OS ACL，不能把 POSIX 模式位当作独立的 Windows 安全隔离。认证信息不自动写入规范快照；规范本身若含敏感示例，仍应由发布方清理。

### 凭据怎样保护、何时会成为明文

![配置引用、系统凭据存储与明文使用边界](assets/skill-cli-credentials.svg)

1. **保存时。** auth set 从 stdin 或指定环境变量接收密钥，使用 go-keyring 写入当前 OS 用户的系统凭据服务。Windows 使用 Credential Manager，macOS 使用 Keychain，Linux/BSD 使用 D-Bus Secret Service。CLI 没有自建加密数据库或自管主密钥，存储保护由 OS 机制提供；失败时不回退明文文件。
2. **引用时。** 配置只写 `${keyring:name}` 或 `${VARIABLE}`。环境变量来源没有额外加密；command 来源调用已配置的秘密管理器，直接启动程序、不添加隐含 shell。远程目录不能指定读取本机环境变量、系统密钥或凭据命令，同步成文件后限制仍保留。
3. **请求时。** Resolver 在进程内得到明文，填入指定目的地址的 Header；stdio 将明文放入可信子进程环境。HTTPS 保护传输；显式选择 HTTP 时不提供传输加密。客户端拒绝重定向和跨来源凭据转发；业务目标优先使用 url 覆盖，没有覆盖时按所选 spec 的 servers 解析。
4. **OAuth 时。** 使用 PKCE S256、回调 state/issuer 校验，并在请求前按需刷新。会话身份由配置来源/提供方、服务地址和 OAuth 配置派生 SHA-256 名称；这只是索引/隔离键，不是 token 加密。access/refresh token 和会话内容保存在 OS 凭据库。较大会话先做 Base64 编码再分块写入，最后发布索引；Base64 不是加密。
5. **输出时。** auth 管理命令不返回密钥，凭据后端失败不回传命令 stderr/失败 stdout；Header 值会检查控制字符。但服务端可能在工具结果中回显数据，stdio 子进程 stderr 也可能由其自身记录敏感内容，CLI 没有对所有业务响应与日志做通用秘密清洗。

普通命名 keyring 条目上限 2,560 字节。OAuth 会话原文上限 64 KiB，编码后按最多 2,000 字符一块存入 OS 凭据库；锁文件只用于并发协调。新 HTTP 请求重新解析当前凭据；已建立的流与子进程环境不会被自动重写。

密钥在使用期间会以明文存在进程内存。当前没有保证内存擦除、阻止调试器或隔离同 OS 用户进程的机制。删除本地凭据不等于撤销上游授权；不应把 Keyring 理解为“agent 无论如何都读不到密钥”。

使用 --gateway 时，agent 端只需要网关令牌，提供方凭据留在可信宿主。网关验证回环监听、Host、Origin、请求体限制与访问令牌，令牌比较使用常量时间比较；服务仍是单身份，不是多租户权限系统。若 agent 能直接读取宿主同一用户的环境或凭据库，应先由 OS/容器边界隔离，不能只依靠 CLI。

源码入口：[凭据存储与错误处理](https://github.com/wolvever/skill-cli/blob/main/internal/credentials/credentials.go)、[模板解析](https://github.com/wolvever/skill-cli/blob/main/internal/capability/bindings.go)、[OAuth 分块与锁](https://github.com/wolvever/skill-cli/blob/main/internal/oauthclient/store.go)、[网关限制](https://github.com/wolvever/skill-cli/blob/main/internal/cli/cli.go)。

### 调用诊断与运行统计

```bash
skill-cli --trace call demo.add a=2 b=3
skill-cli --gateway http://127.0.0.1:8765 stats
```

`--trace` 用于统一调用命令：stdout 仍为结果 JSON，stderr 增加一条 JSON，包含 request_id、action、code、duration_ms，不包含目标、参数、响应正文或错误原文。HTTP 请求编号使用 `X-Skill-CLI-Request-ID`；已配置同名 Header 时保留原值。stdio 不增加 Header。参数解析等进入调用前的错误不生成调用事件。

`stats` 必须通过 `--gateway` 和已有网关令牌访问，返回当前 Runtime 按动作的计数、错误数、执行中数量和累计耗时。没有操作名等无限标签；Runtime 更换会清零，不发送外部遥测。统计请求本身也计数，快照可能显示该请求仍在执行。

stdio 子进程 stderr 对 CLI 显式注入环境的值做跨写入边界脱敏；不覆盖继承的全部环境、stdout 工具结果或未知业务密钥。

## 14. 真实服务与功能示例

[examples 示例索引](../examples/README.md)收录完整配置与 Bash / PowerShell 步骤。以下命令默认从仓库根目录运行，使用已加入 PATH 的 skill-cli；仓库二进制在 Bash 中用 `./bin/skill-cli`，PowerShell 中用 `.\bin\skill-cli.exe` 替代。

### 独立配置：无需插件网关

每个服务一份 JSON，也可使用 [all.json 汇总配置](../examples/real-services/all.json)。单服务调用不要求其他服务的凭据已就绪。APIs.guru 的 OpenAPI 文件附带在 examples 内，无需获取 benchmarks 目录。

| 服务 | 可用配置文件 | 凭据 / 前置条件 | 操作 |
|---|---|---|---|
| GitHub | [github.json](../examples/real-services/github.json) | Keyring github，个人 PAT；只读远端 MCP | get_me、search_repositories |
| 飞书 | [feishu_app.json](../examples/real-services/feishu_app.json) | Keyring feishu-demo-app-id / feishu-demo-app-secret；tenant:tenant:readonly 发布生效 | tenant_v2_tenant_query |
| 钉钉 | [dingtalk.json](../examples/real-services/dingtalk.json) | Keyring dingtalk-app-key / dingtalk-app-secret；qyapi_get_department_list 发布生效 | getDepartmentDetail、listSubDepartments |
| DeepWiki | [deepwiki.json](../examples/real-services/deepwiki.json) | 无凭据 | read_wiki_structure |
| Microsoft Learn | [mslearn.json](../examples/real-services/mslearn.json) | 无凭据 | microsoft_docs_search |
| Cloudflare 文档 | [cloudflare.json](../examples/real-services/cloudflare.json) | 无凭据 | search_cloudflare_documentation |
| APIs.guru | [apisguru.json](../examples/real-services/apisguru.json) + [OpenAPI spec](../examples/real-services/specs/apisguru.yaml) | 无凭据 | getMetrics |

飞书和钉钉需要 Node 及固定版本的官方包。Bash / PowerShell 安装命令相同：

```bash
npm install --prefix .skill-cli-tools --ignore-scripts --save-exact @larksuiteoapi/lark-mcp@0.5.1 dingtalk-mcp@1.1.21
```

其余配置无需 Node。Node 脚本路径以仓库根目录为工作目录，spec 相对 JSON 文件解析。已有下列可信环境变量时，两个 shell 都可将其保存到系统凭据库：

```bash
skill-cli auth set github --from-env GITHUB_TOKEN
skill-cli auth set feishu-demo-app-id --from-env FEISHU_APP_ID
skill-cli auth set feishu-demo-app-secret --from-env FEISHU_APP_SECRET
skill-cli auth set dingtalk-app-key --from-env DINGTALK_APP_KEY
skill-cli auth set dingtalk-app-secret --from-env DINGTALK_APP_SECRET
```

只需要设置所使用服务的凭据。已保存的凭据可直接复用，不需要重复输入。安全输入环境变量的 Bash / PowerShell 写法见[真实服务示例说明](../examples/real-services/README.md)，凭据格式见第 9 章。

以下是逐个直接调用的完整命令，两种 shell 相同：

```bash
skill-cli --config examples/real-services/github.json list github
skill-cli --config examples/real-services/github.json describe github.search_repositories
skill-cli --config examples/real-services/github.json call github.get_me
skill-cli --config examples/real-services/github.json call github.search_repositories query=repo:wolvever/skill-cli perPage=1

skill-cli --config examples/real-services/feishu_app.json --timeout 90s --provider-timeout 30s describe feishu_app.tenant_v2_tenant_query
skill-cli --config examples/real-services/feishu_app.json --timeout 90s call feishu_app.tenant_v2_tenant_query

skill-cli --config examples/real-services/dingtalk.json --timeout 90s call dingtalk.getDepartmentDetail dept_id=1
skill-cli --config examples/real-services/dingtalk.json --timeout 90s call dingtalk.listSubDepartments dept_id=1

skill-cli --config examples/real-services/deepwiki.json call deepwiki.read_wiki_structure repoName=facebook/react
skill-cli --config examples/real-services/mslearn.json call mslearn.microsoft_docs_search 'query=Azure Functions timeout limits'
skill-cli --config examples/real-services/cloudflare.json call cloudflare.search_cloudflare_documentation 'query=Workers KV get text value'
skill-cli --config examples/real-services/apisguru.json describe apisguru.getMetrics
skill-cli --config examples/real-services/apisguru.json call apisguru.getMetrics
```

只在 setup 时选择一次配置，可简化后续命令。以下会修改当前 profile 的默认配置来源：

```bash
skill-cli config use examples/real-services/dingtalk.json
skill-cli call dingtalk.getDepartmentDetail dept_id=1
```

选择 all.json 可同时使用七个提供方。`list` / `search --providers` 先查看摘要，随后只检查和调用需要的工具；不必先加载所有工具 schema。

### 经插件网关调用

[完整部署与双终端说明](../examples/service-gateway/README.md)提供可直接使用的 Go + chi 参考网关、Runtime 配置和固定版本官方 MCP 启动方式。配置包括飞书、钉钉、GitHub、DeepWiki、Microsoft Learn、Cloudflare、APIs.guru。主机持有服务凭据；Agent 只获得插件网关令牌。

钉钉的 AppKey / AppSecret 在开发者后台应用的“凭证与基础信息”获取，需企业开发者权限。示例查询部门需要 `qyapi_get_department_list` 并发布生效。飞书使用自建应用身份，需要 `tenant:tenant:readonly`，不需要个人 OAuth；GitHub 示例使用个人令牌与只读 MCP。完整配置均引用系统凭据库，不把服务密钥发给 Agent。

网关与 Runtime 启动后，在 Agent 终端设置前端令牌，再逐个调用。以下命令适用于 Bash 和 PowerShell；环境变量设置方式见上述部署说明。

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

这里 `github` 是一个 skill，含两个 Capability。它们映射到主机上 GitHub Provider 的两个工具；skill 也能聚合多个 Provider 的操作。`call` 仍使用 `skill.operation`，Agent 无需处理上游地址或令牌。

服务可能把业务错误放在 `data.content[].text` 的 JSON 内，且未设置 MCP `isError`。例如钉钉缺少部门权限会返回 `errcode=88`、`sub_code=60011`。外层 `ok:true` 只表示 MCP 调用成功，必须同时检查服务业务状态。示例只读检查脚本会识别这种情况。钉钉启动器将官方实现的临时 token 缓存限制在进程内，并屏蔽可能含 token 的诊断日志。

### 文件、异步任务与目录 OAuth

| 功能 | 配置 | 可直接跟随的说明 |
|---|---|---|
| 原始文件 / multipart 上传，流式下载 | [http-files/config.json](../examples/http-files/config.json) | [Bash / PowerShell 完整示例](../examples/http-files/README.md)，配合本地 demo-server |
| 提交任务、wait --follow、超时恢复、取消 | [async-tasks.json](../examples/async-tasks.json) | [三个终端的完整步骤](../examples/async-tasks/README.md) |
| 目录 OAuth、短期 token 刷新与撤销 | [catalog-oauth.json](../examples/catalog-oauth.json) | [配置模板与本地可运行演示](../examples/catalog-oauth/README.md)；真实网关需填写自己的 issuer/client_id |
| MCP OAuth | [oauth.json](../examples/oauth.json) | 第 9 章与 [OAuth 说明](oauth.md)；需相应个人/组织授权 |
| GLM / 兼容模型评测 | OPENAI_API_KEY / OPENAI_BASE_URL 环境变量 | [评测命令](../benchmarks/README.md)，原始轨迹保存在忽略目录，配置不保存 API 密钥 |

例如，另一个终端先运行 `go run ./examples/demo-server --listen 127.0.0.1:8080`，准备自己的 attachment.txt 后，Bash / PowerShell 可使用相同命令：

```bash
skill-cli --config examples/http-files/config.json request rest POST /files/raw --upload-file attachment.txt --content-type application/octet-stream
skill-cli --config examples/http-files/config.json request rest POST /files/multipart --file attachment=@attachment.txt --form title=demo
skill-cli --config examples/http-files/config.json request rest GET /files/download --download download.bin
```

文件下载默认不覆盖。OAuth 模板中的 example.com 是部署占位符，不是可用公共授权服务；无账号演示使用说明中的本地 fixture。完整参数、权限边界与错误处理分别见本手册的 HTTP、异步任务和鉴权章节。

## 15. 支持范围

支持 MCP stdio/HTTP/旧版 SSE 的工具调用、OpenAPI 3.0.x/3.1.x 与 Swagger 2.0 JSON/YAML、内部引用、JSON body，以及直接 HTTP。OpenAPI 支持 query form 数组/平面对象、query deepObject 平面对象、query spaceDelimited/pipeDelimited 标量数组、path/header simple 数组/平面对象和有大小限制的 multipart 内联文本字段。Swagger formData、tsv/未知 collectionFormat、OpenAPI 3.2+、外部引用、cookie 参数、schema 驱动的二进制文件绑定和复杂 URL 序列化暂不支持；本机原始 HTTP request 支持显式文件上传与流式下载，详细限制见 OpenAPI 与 HTTP 章节。

GraphQL、gRPC、通用 JSON-RPC、SDK 生成及 MCP 资源/提示词/原生 Tasks/订阅命令未暴露。OAuth 支持显式设备授权、预注册客户端密钥和令牌撤销；代理/私网服务器可通过可信本地 network 策略显式配置；代理认证、mTLS 与供应商私有授权扩展未实现。搜索、schema 校验和契约摘要都不能证明业务意图或权限。


更多：[HTML 手册](expert-guide.html)、[技术设计与交互图 HTML](architecture.html)、[技术设计 Markdown](technical-design.zh-CN.md)、[OAuth](oauth.md)、[凭据](credentials.md)、[公共服务](public-mcp-walkthrough.md)、[历史实验](../benchmarks/DISCOVERY-RESULTS.md)。
