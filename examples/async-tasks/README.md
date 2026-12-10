# 异步任务：demo server + skill-cli

`demo.slow_add` 等待指定秒数，再返回两数之和。它是普通 MCP 工具，可以用 `call` 前台执行，也可以交给本机 CLI worker 或现有的 `skill-cli serve --tasks` 执行。

## 本机 worker

在仓库根目录启动业务 demo：

```bash
go run ./examples/demo-server --listen 127.0.0.1:8080
```

在另一终端运行以下命令。Bash 和 PowerShell 的命令相同，`skill-cli` 应指向已安装的二进制。

```bash
skill-cli --conf examples/demo.json call demo.slow_add a=2 b=3 seconds=4
skill-cli --conf examples/demo.json task start demo.slow_add a=2 b=3 seconds=4
skill-cli task status <task_id>
skill-cli task wait <task_id> --wait-timeout 1s
skill-cli task wait <task_id> --follow
```

用 `task start` 输出的 `data.task_id` 替换占位符。短等待可返回 `running`，完成结果在 `data.result`。本机 worker 无需新增端口。以上端口由示例业务服务器使用。

## 经已有的 skill-cli 服务执行

```text
终端 3：task start/status/wait/cancel
                 ↓ 经过认证的本机 HTTP
终端 2：skill-cli serve --tasks（队列、任务 ID、状态、结果）
                 ↓ MCP tools/call
终端 1：demo-server（slow_add 等普通工具）
```

以下命令均从仓库根目录运行。使用本地构建版本；如果已加入 PATH，可以把二进制路径替换为 `skill-cli`。Token 是公开的本地演示值。

## PowerShell

先构建：

```powershell
go build -o bin/skill-cli.exe ./cmd/skill-cli
go build -o bin/demo-server.exe ./examples/demo-server
```

终端 1，启动 MCP demo：

```powershell
.\bin\demo-server.exe --listen 127.0.0.1:8080
```

终端 2，启动单 worker 的任务网关，方便观察排队：

```powershell
$env:SKILL_CLI_GATEWAY_TOKEN = 'local-async-demo-token-0123456789'
.\bin\skill-cli.exe --config examples/async-tasks.json serve --tasks --task-workers 1 --listen 127.0.0.1:7331
```

终端 3，提交一个等待 10 秒的任务，自动保存真实 ID：

```powershell
$env:SKILL_CLI_GATEWAY_TOKEN = 'local-async-demo-token-0123456789'
$job = .\bin\skill-cli.exe --gateway http://127.0.0.1:7331 task start demo.slow_add a=2 b=3 seconds=10 | ConvertFrom-Json
$taskId = $job.data.id
.\bin\skill-cli.exe --gateway http://127.0.0.1:7331 task status $taskId --pretty
.\bin\skill-cli.exe --gateway http://127.0.0.1:7331 task wait $taskId --follow --timeout 1m --wait-timeout 5s --select /result/structuredContent --pretty
```

最终筛选结果为：

```json
{"ok":true,"data":{"sum":5,"waited_seconds":10}}
```

## Bash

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

终端 3，下面用 Python 标准库读取接收回执中的 ID，无需安装 jq：

```bash
export SKILL_CLI_GATEWAY_TOKEN=local-async-demo-token-0123456789
task_id=$(./bin/skill-cli --gateway http://127.0.0.1:7331 task start demo.slow_add a=2 b=3 seconds=10 | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"]["id"])')
./bin/skill-cli --gateway http://127.0.0.1:7331 task status "$task_id" --pretty
./bin/skill-cli --gateway http://127.0.0.1:7331 task wait "$task_id" --follow --timeout 1m --wait-timeout 5s --select /result/structuredContent --pretty
```

也可直接运行 start，手动复制返回的 `data.id` 给 status/wait，不必使用 Python。

## 等待超时与再次查询

提交后立即执行 `task wait <实际ID> --wait-timeout 1s`，通常会得到 `TASK_PENDING` 和非零退出码。这只结束本次等待，任务仍在运行。再次 wait **同一个 ID** 即可，不要重新 start。

加 `--follow` 可持续观察同一个 ID，直到任务终态或总 `--timeout` 到期。上面的示例每轮最多等 5 秒，总共最多观察 1 分钟；每次 TASK_PENDING 后至少暂停 250ms，再查询同一个 ID。默认不加 `--follow` 仍只等待一轮。持续观察只输出一个最终 JSON；原始工具失败保留非零退出码。

观察超时、中断、鉴权或网络错误会停止等待，错误保留 `data.task_id`；继续 `task wait <该ID> --follow` 即可。观察停止不会取消任务，也不会重新提交工具调用。取消必须显式执行 `task cancel`。使用 `--select` 时若选择路径错误，输出错误回执仍保留任务 ID。

status 返回元数据：`state`、`invocation_attempted`、`result_available` 等；wait 才读取结果。去掉 `--select` 可以同时查看 `data.task` 和完整 MCP `data.result`。每次 start 创建新的任务 ID，示例中的 ID 不应硬编码。

## 排队取消与运行中取消

单 worker 模式下，先启动一个 30 秒任务，再紧接着提交第二个：

```text
skill-cli --gateway http://127.0.0.1:7331 task start demo.slow_add a=1 b=2 seconds=30
skill-cli --gateway http://127.0.0.1:7331 task start demo.slow_add a=10 b=20 seconds=30
skill-cli --gateway http://127.0.0.1:7331 task status <第二个任务ID>
skill-cli --gateway http://127.0.0.1:7331 task cancel <第二个任务ID>
skill-cli --gateway http://127.0.0.1:7331 task cancel <第一个任务ID>
```

第二个仍为 queued 时取消，终态是 `cancelled`，`invocation_attempted:false`，没有调用上游。第一个进入 running 后取消，会请求停止；可能先看到 `cancelling`，随后为 `unknown`，即使此 demo 配合停止，也不能把该状态当成通用业务撤销保证。若操作已完成，取消仍返回其真实终态。

## 工具失败

```text
skill-cli --gateway http://127.0.0.1:7331 task start demo.fail
skill-cli --gateway http://127.0.0.1:7331 task wait <返回的任务ID>
```

wait 返回原始工具错误、`TOOL_ERROR` 及非零退出码；查询请求成功不等于工具成功。

## 范围

任务只保存在这次 serve 的内存中，默认终态保留 1 小时；网关停止、重启或记录到期后 ID 可能返回 `TASK_UNKNOWN`，不能自动重发修改操作。默认执行截止时间为接收后 30 分钟。此示例不使用远端目录的 `/api/v1/skills` 服务，也没有新增生产网关或持久化任务系统。用 Ctrl+C 停止两个服务。

构建两个程序后，也可用 `python3 scripts/async_task_smoke.py` 自动启动临时服务、演示成功/等待/排队取消/运行中取消/工具失败，并在完成后清理进程与临时配置。它使用随机端口和随机 Token，不影响上述三个终端中的服务。
