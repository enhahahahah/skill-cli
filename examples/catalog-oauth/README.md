# 目录 OAuth 与短期令牌

[../catalog-oauth.json](../catalog-oauth.json) 是可信本地配置模板，issuer 域名和 client_id 必须替换为自己的身份服务配置。授权服务器需提供所选流程的标准 metadata；不能把这个模板直接用于只实现 Bearer 验证的最小 chi 网关。

## 无账号本地演示

从仓库根目录运行。脚本启动临时本地授权服务器与三个目录接口，创建独立临时配置，使用真实系统凭据库保存合成 token，并在退出时清理，不访问真实提供方。

**Bash：**

```bash
python3 scripts/catalog_oauth_smoke.py ./bin/skill-cli
```

**PowerShell：**

```powershell
python scripts/catalog_oauth_smoke.py .\bin\skill-cli.exe
```

需要 Python 3 和可用的系统凭据库：Windows Credential Manager、macOS Keychain，或 Linux Secret Service 会话。凭据库不可用时不降级到明文。macOS 的登录钥匙串被锁定，或其密码与登录密码不一致时，在命令末尾加 `--isolated-keychain`：脚本临时创建一个用完即删的独立钥匙串，结束后恢复原来的默认钥匙串。也可以改用 `--secret-store file`，会话保存在临时设置目录的文件中，完全不访问钥匙串。演示覆盖设备授权、短期 token 刷新、搜索/描述/调用、401 不重放，以及 refresh/access token 撤销；输出只含通过状态，不显示 token。

## 对接自己的 OAuth 网关

在模板中填写真实 issuer、预注册 client_id、redirect_url 和所需 scopes。以下 URL 是部署占位符，替换后才可运行；两个 shell 的命令相同：

```bash
skill-cli catalog use https://gateway.example.com/api/v1/skills --oauth-config examples/catalog-oauth.json
skill-cli catalog auth discover
skill-cli catalog auth login --browser
skill-cli catalog auth status
skill-cli search github
skill-cli list github
skill-cli catalog auth logout --revoke
skill-cli catalog clear
```

服务公布设备授权时，可将 login 换成 `catalog auth login --device`。配置作为本地快照保存，远端 skill 不能选择本机密钥或修改授权策略。普通调用只在请求前刷新并固定当前身份，不自动发起浏览器登录；401 不刷新后重放业务调用。`status` 离线查看本地状态。`logout --revoke` 先请求上游撤销，失败时保留本地会话供恢复；普通 logout 只删除本地会话，clear 只清除目录选择。

完整配置与网络策略见[使用手册](../../docs/usage.zh-CN.md)和[OAuth 说明](../../docs/oauth.md)。
