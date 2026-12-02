# OpenAPI：快照、引用与独立地址更新

命令从仓库根目录执行，适用于 Bash / PowerShell。使用仓库程序时，把 skill-cli 替换为 `./bin/skill-cli` 或 `.\bin\skill-cli.exe`。本地 demo 不需要账户；使用包含新 import 参数的源码构建，不要假定旧的 v0.2.0 文件已有这些新增参数。

终端 A：

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

终端 B：

```bash
# 首次导入，省略 --url：跟随 pets.json 的 servers
skill-cli import pets --type=openapi --spec examples/openapi-import/pets.json --out providers.json
skill-cli --config providers.json call pets.getPet --string id=42

# 仅保存业务地址覆盖，不替换 spec，不需要 --replace
skill-cli import pets --type=openapi --url http://127.0.0.1:8080 --out providers.json

# 仅确认更新规范，保留已有业务地址覆盖
skill-cli import pets --type=openapi --spec examples/openapi-import/pets.json --out providers.json --replace

# 删除地址覆盖，重新跟随 servers；省略 --url 本身不等于清除
skill-cli import pets --type=openapi --clear-url --out providers.json

# 生成另一提供方，直接引用原始文件，不创建规范快照
skill-cli import pets_live --type=openapi --spec examples/openapi-import/pets.json --reference --out providers.json
skill-cli --config providers.json describe pets_live.getPet

# 已有 Provider 配置不需要 import
skill-cli --config examples/openapi-import/reference.json call pets.getPet --string id=42
```

默认规范快照写入 providers.json 旁边的 `.skill-cli-specs/<SHA-256>.json`，内容是原始 JSON/YAML 字节。编辑原始文件不会改变已导入快照。`--reference` 保存原始 URL 或绝对本地路径；下一次加载提供方时读取该来源当前内容。常驻 Runtime 仍按其加载/缓存生命周期工作，需要立即重读时使用 `--refresh`、plan/guard 或显式重载。

首次必须有 `--spec`；`--url` 始终可选。有覆盖时优先用覆盖，没有时选 spec 中首个可用 HTTP(S) server，支持 server 变量默认值。没有可解析的 server 时返回 OPENAPI_URL_REQUIRED，提示补充 --url。本地文件内的相对 servers 无法确定远端 origin，必须补地址；远程 spec 的相对 servers 按原始 spec URL 解析，快照通过自动保存的 spec_base_url 保留这个语义。

已有提供方提交 --spec 就需要 --replace；单改 --url 或 --clear-url 不需要它。--clear-url 与 --url 不能同时使用。规范和地址全部校验成功后，才原子发布 Provider 配置。失败时旧配置和业务地址不变；旧快照不自动删除。导入仅解析元数据，不调用业务 API。

远程来源与业务地址可以不同，均支持 HTTP/HTTPS、域名/IP、IPv6 与端口。下载凭据由 `config source-auth` 按源 origin 绑定，业务凭据由 Provider headers 配置，互不替代。若使用引用并跟随 servers，来源更新可能改变业务目标；需要固定目标时保留 --url，或用 plan / --expect-contract 检查包括已解析目标在内的契约。
