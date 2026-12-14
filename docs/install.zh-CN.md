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

`upgrade --check` 只检查是否有新版本，不替换程序。`upgrade` 只安装最新版本，不接受指定版本号，也不会重装相同版本或降级。

默认从线上版本清单 `https://skill.miaoda.cn/api/v1/skill-cli/latest` 读取最新版本号和压缩包地址，不访问 GitHub。可用 `SKILL_CLI_UPDATE_URL` 指定其他版本清单的完整 HTTP(S) 地址，例如：

```bash
SKILL_CLI_UPDATE_URL=https://gateway.example/api/v1/skill-cli/latest skill-cli upgrade --check
```

未设置、空字符串或全为空白时使用线上地址。地址不能包含用户名、密码或片段（`#`）；地址无效时直接报 `INVALID_ARGUMENT`，不回退到线上。`SKILL_CLI_CATALOG_URL` 不影响升级，版本清单请求不携带 `SKILL_CLI_CATALOG_TOKEN`。

升级器只从 `skill-cli.bj.bcebos.com` 的 HTTPS 地址下载压缩包（包括跳转后的地址），取出当前平台的 `skill-cli_<os>_<arch>`。如果压缩包提供 `checksums.txt`，升级器会校验 SHA-256。升级器还会检查可执行文件的平台和架构，并运行 `version`，确认自报版本与版本清单一致。网关从对象存储的 `x-bce-meta-version` 读取版本号。旧文件保留为备份，安装后校验失败会尝试回滚。升级成功后，新启动的进程使用新版本；已有 serve 进程需要在合适时间重启。

`version` JSON 中的 `installation_method` 表示安装来源。官方独立发行包和普通源码构建为 `standalone`；版本化 `go install` 为 `go`，应使用下面的原安装渠道更新：

```bash
go install github.com/wolvever/skill-cli/cmd/skill-cli@latest
```

识别到 Homebrew、Scoop 等包管理器目录时，也交还原管理器升级。程序不会自动调用包管理器、提权或覆盖其文件。

版本检查和升级不需要提供方凭据；普通 API 的认证与 CLI 的安装升级是独立流程。
