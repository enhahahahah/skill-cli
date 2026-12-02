# 本地 HTTP 文件传输

使用 [config.json](config.json) 连接本仓库 demo-server，无需账号或 Node。命令从仓库根目录执行，`skill-cli` 应已加入 PATH；仓库二进制在 Bash 中用 `./bin/skill-cli`，PowerShell 中用 `.\bin\skill-cli.exe`。

## 终端 A：启动服务

两个 shell 都执行：

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

三个接口只接收或返回本地演示字节，不创建外部服务记录：`POST /files/raw`、`POST /files/multipart`、`GET /files/download`。演示结束 Ctrl+C。

## 终端 B：准备附件

**Bash：**

```bash
echo 'hello skill-cli' > attachment.txt
```

**PowerShell：**

```powershell
'hello skill-cli' | Set-Content attachment.txt -Encoding utf8
```

## 上传和下载

下面的命令在两个 shell 中相同。先确认目标文件路径是自己希望提供的附件。

```bash
# 原始字节上传，响应 body 给出收到的字节数和 SHA-256
skill-cli --config examples/http-files/config.json request rest POST /files/raw --upload-file attachment.txt --content-type application/octet-stream

# multipart：一个文件和一个普通文本字段
skill-cli --config examples/http-files/config.json request rest POST /files/multipart --file attachment=@attachment.txt --form title=demo

# 原始响应下载到本地；JSON 信封中返回 bytes、sha256、saved
skill-cli --config examples/http-files/config.json request rest GET /files/download --download download.bin

# 同名文件默认拒绝覆盖；只有明确需要时使用 --overwrite
skill-cli --config examples/http-files/config.json request rest GET /files/download --download download.bin --overwrite

# 超出 1 字节限制会失败，不发布半成品 too-small.bin
skill-cli --config examples/http-files/config.json request rest GET /files/download --download too-small.bin --transfer-max-bytes 1
```

默认传输上限为 64 MiB。`--max-bytes` 管 JSON 输入/结果，`--transfer-max-bytes` 管文件传输。`--output-file` 保存 JSON 信封，`--download` 保存原始响应字节，不能混用这两个输出目标。下载采用私有临时文件与原子发布，默认不覆盖。

这是原生 `request` 的显式文件接口，不是 schema 驱动的 `call` 文件绑定。Gateway/catalog、任务及分页不接受此文件模式。本地文件路径不发给远端执行网关；上传中断或执行后本地输出失败时，不自动重放请求，应先核对上游状态。
