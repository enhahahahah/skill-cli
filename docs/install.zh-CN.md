# 安装与升级 skill-cli

发行包提供 Windows、Linux、macOS 的 amd64 和 arm64 独立程序，不需要安装 Go、Node 或 Python。提供方自身若是 stdio 程序，仍需要它自己的运行环境。

版本与文件从 [GitHub Releases](https://github.com/wolvever/skill-cli/releases) 获取。以下以 `v0.4.0` 为例：

| 系统 | 架构 | 文件 |
|---|---|---|
| Linux | amd64 | `skill-cli_linux_amd64` |
| Linux | arm64 | `skill-cli_linux_arm64` |
| macOS | Intel | `skill-cli_darwin_amd64` |
| macOS | Apple Silicon | `skill-cli_darwin_arm64` |
| Windows | x64 | `skill-cli_windows_amd64.exe` |
| Windows | ARM64 | `skill-cli_windows_arm64.exe` |

每个版本同时提供 `checksums.txt`。应先核对 SHA-256，再运行程序。校验和用于检查文件完整性，不是发布者数字签名；当前程序未提供 Apple notarization 或 Windows Authenticode 签名。

## Bash：Linux / macOS

选择表中适合本机的文件名。以下命令以 Linux amd64 为例，安装到当前用户目录，不需要 sudo；macOS 只需将 asset 改为对应的 darwin 文件名。

```bash
version=v0.4.0
asset=skill-cli_linux_amd64
download_dir=$(mktemp -d)
base="https://github.com/wolvever/skill-cli/releases/download/$version"
mkdir -p "$HOME/.local/bin"
curl -fL "$base/$asset" -o "$download_dir/$asset" &&
curl -fL "$base/checksums.txt" -o "$download_dir/checksums.txt" &&
(cd "$download_dir" &&
  if command -v sha256sum >/dev/null 2>&1; then
    awk -v name="$asset" '$2 == name {print}' checksums.txt | sha256sum -c -
  else
    awk -v name="$asset" '$2 == name {print}' checksums.txt | shasum -a 256 -c -
  fi) &&
install -m 755 "$download_dir/$asset" "$HOME/.local/bin/skill-cli" &&
"$HOME/.local/bin/skill-cli" version
export PATH="$HOME/.local/bin:$PATH"
```

PATH 设置只影响当前终端；需要持久生效时，将对应的 export 放入自己的 shell 启动配置。下载目录保留原始发行文件与校验清单，可供核对。

### macOS：浏览器下载与 Gatekeeper

上面的 curl 下载不带 quarantine 属性，可以直接运行。用浏览器下载时文件会带上该属性，`install` 会把它一并复制到新文件，Gatekeeper 会在首次运行时拦截未公证的程序。安装后、首次运行前移除该属性：

```bash
xattr -d com.apple.quarantine "$HOME/.local/bin/skill-cli"
```

如果 macOS 已经拦截过一次运行，对同一个文件移除属性仍不能解除；重新从下载文件安装到另一个文件名或另一个目录，再执行上面的命令。`skill-cli upgrade` 下载的替换程序不带该属性，不受影响。

## PowerShell：Windows

以下命令以 Windows x64 为例；ARM64 改用 `skill-cli_windows_arm64.exe`。

```powershell
$releaseVersion = 'v0.4.0'
$assetName = 'skill-cli_windows_amd64.exe'
$downloadDir = Join-Path $env:TEMP ('skill-cli-' + [guid]::NewGuid().ToString('N'))
$installDir = Join-Path $env:LOCALAPPDATA 'Programs\skill-cli'
$releaseBase = "https://github.com/wolvever/skill-cli/releases/download/$releaseVersion"
New-Item -ItemType Directory -Path $downloadDir -ErrorAction Stop | Out-Null
Invoke-WebRequest "$releaseBase/$assetName" -OutFile (Join-Path $downloadDir $assetName) -ErrorAction Stop
Invoke-WebRequest "$releaseBase/checksums.txt" -OutFile (Join-Path $downloadDir 'checksums.txt') -ErrorAction Stop
$checksumLines = @(Get-Content (Join-Path $downloadDir 'checksums.txt') | Where-Object { ($_ -split '\s+')[1] -ceq $assetName })
if ($checksumLines.Count -ne 1) { throw '校验清单缺失或重复' }
$expectedHash = ($checksumLines[0] -split '\s+')[0]
$actualHash = (Get-FileHash (Join-Path $downloadDir $assetName) -Algorithm SHA256).Hash
if ($actualHash -ne $expectedHash) { throw 'SHA-256 校验失败，停止安装' }
New-Item -ItemType Directory -Force -Path $installDir -ErrorAction Stop | Out-Null
Copy-Item -LiteralPath (Join-Path $downloadDir $assetName) -Destination (Join-Path $installDir 'skill-cli.exe') -ErrorAction Stop
$env:PATH = "$installDir;$env:PATH"
skill-cli version
```

PATH 设置只影响当前终端。不自动修改系统级 PATH，不申请管理员权限。

## 升级

```bash
skill-cli upgrade --check
skill-cli upgrade
skill-cli version
```

两种 shell 的命令相同。也可指定稳定版本，例如 `skill-cli upgrade 0.4.0`。相同版本不会重装，低版本不会覆盖高版本；`update` 是 `upgrade` 的别名。GitHub 草稿和预发布不会进入稳定升级通道。

`upgrade` 访问平台的版本清单，不访问 GitHub。版本清单地址按以下顺序确定，变量为空白时视为未设置：设置了 `SKILL_CLI_UPDATE_URL` 就直接用它，例如 `SKILL_CLI_UPDATE_URL=http://skill.miaoda-dev.baidu-int.com/api/v1/skill-cli/latest skill-cli upgrade --check`；否则设置了 `SKILL_CLI_CATALOG_URL` 时，用它的协议和主机（去掉路径）加 `/api/v1/skill-cli/latest`；都没设置时用线上地址 `https://skill.miaoda.cn/api/v1/skill-cli/latest`。选中的变量取值不合法时直接报错，不会退到下一档。`SKILL_CLI_CATALOG_TOKEN` 不会发给版本清单。它读取最新的版本号和压缩包地址，再下载压缩包（只接受 `skill-cli.bj.bcebos.com` 上的 HTTPS 地址，包括跳转后的地址）、取出当前平台的 `skill-cli_<os>_<arch>`，沿用下面的校验和替换流程。版本清单只提供最新版本，所以不能指定版本号；网关还没有提供这个接口时返回 `UPDATE_UNAVAILABLE`。发布包的版本号写在对象存储的 `x-bce-meta-version` 上，二进制自报的版本必须与它一致。地址必须是 HTTP(S) URL，不含凭据。

升级器校验固定仓库和版本、SHA-256、可执行文件平台及架构，执行受限的 version 启动检查，再替换当前程序。旧文件保留为备份，安装后校验失败会尝试回滚。升级成功后，新启动的进程使用新版本；已有 serve 进程需要在合适时间重启。

`version` JSON 中的 `installation_method` 表示安装来源。官方独立发行包和普通源码构建为 `standalone`；版本化 `go install` 为 `go`，应使用下面的原安装渠道更新：

```bash
go install github.com/wolvever/skill-cli/cmd/skill-cli@latest
```

识别到 Homebrew、Scoop 等包管理器目录时，也交还原管理器升级。程序不会自动调用包管理器、提权或覆盖其文件。

版本检查和升级不需要提供方凭据；普通 API 的认证与 CLI 的安装升级是独立流程。
