# GLM-5.3 medium：工具选择、实际调用与 token

测量日期：2026-12-02。模型由用户配置的 OneAPI 提供，实际响应模型名为 `glm-5.3`，请求 `reasoning_effort=medium`。以下是开发样本上的实测，不是独立留出集或生产准确率保证。所有 token 均来自服务端 usage，不用本地分词估算替代。

## 工具选择：20 题，三种接口

同一个冻结目录：**10 个 MCP 服务、2 个 OpenAPI 来源、46 个操作**。从 80 题开发集按 seed=7 抽取 20 题，包含 17 个正例、3 个不支持操作的负例，每题三种接口各一次，共完成 **60/60** 组。每题重新开始对话，接口顺序随机；最大 8 轮，每次输出上限 2,048 token。

| 指标 | 原生完整目录 | 原生渐进发现 | skill-cli |
|---|---:|---:|---:|
| 精确选择正确 | 18/20（90%） | 20/20（100%） | 20/20（100%） |
| Micro precision / recall | 94.74% / 94.74% | 100% / 100% | 100% / 100% |
| 负例正确拒答 | 2/3 | 3/3 | 3/3 |
| 有效答案格式 | 19/20 | 20/20 | 20/20 |
| 输入 token | 249,269 | 72,990 | 117,192 |
| 其中缓存输入 token | 223,488 | 39,360 | 94,976 |
| 输出 token（含推理） | 5,130 | 6,044 | 8,703 |
| 输入 + 输出 token | 254,399 | 79,034 | 125,895 |
| 每题耗时 P50 | 5.10 秒 | 9.35 秒 | 11.75 秒 |
| 每题耗时 P95 | 11.27 秒 | 16.49 秒 | 18.84 秒 |

CLI 比完整目录少 **53.0% 输入 token**、少 **50.5% 总 token**；但比原生渐进发现多 **60.6% 输入 token**。这里的节省来自按需发现，不能归因于 CLI 字符串本身。CLI 还需支付 skill 指令、命令语法和多轮发现的上下文开销。完整目录单轮选择更快；CLI 不是延迟最小的接口。

原生完整目录一次把全部 schema 注册为模型函数；渐进发现只注册 discover/describe，由官方 Go MCP SDK peer 执行；CLI 提供完整 skill 和受限 argv shell，实际执行 list/search/describe。两种渐进接口使用相同 BM25 排名，但展示格式并不完全相同。这不是模型供应商托管 MCP 产品的对比。

原生完整目录的两个失败分别是把 Svelte 完整文档读取选成章节列表，以及一个负例没有产生可接受的唯一 JSON 选择。CLI 相对完整目录的精确选择提升为 10 个百分点，按任务配对 bootstrap 的 95% 区间为 **0～25 个百分点**；样本不足以证明普遍更准确。

计入表格的 60 组都有完整 usage，共 **148 次有 usage 的模型请求**。执行环境曾在两个检查点之间中断，保存完成组后继续了剩余任务；中断中未记录请求及另行诊断试验的费用不在表内。因此这些数字描述保留轨迹的 token，**不是完整账号账单**。缓存命中率也不同，不能直接把总输入 token 降幅解释成费用降幅。未提供核实后的单价，美元字段保持 `null`。

数据：[glm53-selection.json](artifacts/glm53-selection.json)，含逐题选择、分数、usage、延迟、目录/skill/二进制摘要；不含密钥、私有地址、响应 ID 或原始模型轨迹。

## 端到端：实际执行参数、纠错与依赖调用

另外运行 **6 题 × 3 接口 = 18/18 组**，共 62 次模型请求。五个本地 MCP 工具提供加法、乘法、反转文本、三位数字字符串校验、订单事实查询。三个接口执行同一服务；CLI 和官方 SDK peer 都实际发出 MCP 调用，不是模拟执行结果。

题目包含原始字符串 `"7"` 被拒后根据结构化错误改成 `"007"`、查询订单后使用返回的单价/数量计算，以及没有邮件工具时拒答。依赖调用和纠错必须发生在后续模型轮次；同一轮预先猜出后续参数不算成功。未知操作尝试会被计为错误，不允许先尝试不存在的邮件工具再用拒答掩盖。

| 指标 | 原生完整目录 | 原生渐进发现 | skill-cli |
|---|---:|---:|---:|
| 工具 precision / recall | 100% / 100% | 100% / 100% | 100% / 100% |
| 参数、顺序、轮次及业务错误判断 | 6/6 | 6/6 | 6/6 |
| 字符串格式纠错 | 通过 | 通过 | 通过 |
| 严格最终 JSON + 正确结果 | 6/6 | 5/6 | 2/6 |
| 输入 token | 7,948 | 15,190 | 40,147 |
| 输出 token | 553 | 794 | 1,433 |

**严格格式失败不能隐藏。** CLI 有四题、渐进发现有一题在正确 JSON 前加了说明文字，违反“只返回一个 JSON 对象”的要求。其工具调用和事实答案正确，但主评分仍判最终输出失败。事后单独提取“唯一、schema 有效的 JSON 对象”作为诊断，三组都能得到 6/6 正确事实；这个宽松诊断不能替代预定的严格主分数。

因此，本轮支持“CLI 能正确调用、按错误反馈修正参数”的结论，不能支持“CLI 让模型更遵守最终回答格式”。需要机器消费最终答案的宿主应使用自己的结构化输出约束。五工具的小目录中，完整目录成本最低；大目录上的节省不应外推到小目录。

数据：[glm53-e2e.json](artifacts/glm53-e2e.json)。独立评审修正了未知操作计数与依赖轮次检查后，对保存轨迹重新评分，没有为修正评分规则重做付费推理。现有脚本直接使用修正后的评分器。

## 真实插件网关只读检查

组合功能的源码构建，经独立 chi 网关与常驻 Runtime，最终 **8/8 用例通过**：

| 服务 | 操作 |
|---|---|
| GitHub | get_me、search_repositories |
| 飞书 | tenant_v2_tenant_query |
| 钉钉 | getDepartmentDetail，dept_id=1 |
| DeepWiki | read_wiki_structure |
| Microsoft Learn | microsoft_docs_search |
| Cloudflare | search_cloudflare_documentation |
| APIs.guru（OpenAPI） | getMetrics |

钉钉先验证凭据，再开通并发布 `qyapi_get_department_list` 后完成业务检查。飞书使用应用身份的 `tenant:tenant:readonly`。检查同时判断 MCP 与服务 JSON 的业务状态，不能把 `ok:true` 当作权限已满足。这里只验证基础契约和可用性，不是内容语义评分、并发压测或稳定性 SLA。

数据：[live-gateway-contracts.json](artifacts/live-gateway-contracts.json)。账号资料、企业信息、正文和原始日志不公开。部署与调用：[真实服务网关说明](../examples/service-gateway/README.md)。

## 复现

先按 [benchmark README](README.md) 编译 CLI / peer 并安装 Python 依赖。通过环境变量提供自己的兼容 API 密钥，端点保持用户配置，不在命令中放密钥：

```bash
python benchmarks/model_runner.py --model GLM-5.3 --reasoning-effort medium \
  --snapshot benchmarks/artifacts/catalog-10.json --task-limit 20 --repeats 1 \
  --max-turns 8 --max-output-tokens 2048 --max-requests 200 --request-spacing 2 \
  --output local-only/model-selection.json
python benchmarks/e2e_runner.py --model GLM-5.3 --reasoning-effort medium \
  --max-output-tokens 2048 --max-requests 100 --request-spacing 2 \
  --output local-only/model-e2e.json
```

PowerShell 使用相同参数，将换行续接符改成反引号或写成一行。API/网络失败不自动重试；未知 usage 会停止实验。每次运行的模型、缓存和网络条件可能改变结果。速率间隔不计入表中延迟，模型 API 与 CLI/peer 调度耗时仍计入。原始轨迹留在忽略目录，发布前只导出脱敏指标。
