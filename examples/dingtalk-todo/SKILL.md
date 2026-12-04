---
name: dingtalk-todo
description: 查询、创建和更新钉钉待办事项。用户请求管理钉钉待办时使用。
---

# 钉钉待办

使用 skill-cli 根据用户意图操作钉钉待办。用户需要查询时读取待办，用户要求创建或修改时只提交其要求的内容。

## 接入服务

首次使用，或者调用结果显示 Provider 尚未安装时，导入管理员提供的 Skill Conf URL。下面的 URL 为示意地址，部署时应替换为实际地址：

```bash
skill-cli import 'http://skill.miaoda.cn/api/v1/skills/dingtalk-todo/skillconf'
```

导入成功后使用返回的 Provider 名称。网关令牌由运行环境提供；遇到鉴权错误时，检查环境中的令牌和钉钉应用权限，不在对话中索取或输出令牌。

## 检查操作并调用

以下 `dingtalk.listTodos`、`dingtalk.createTodo` 和参数仅用于说明。先根据实际配置及导入结果确定 Provider 名称，再调用 `describe` 获取操作定义。钉钉待办操作名称和参数必须以部署的服务返回值为准。

```bash
skill-cli describe dingtalk.listTodos
skill-cli call dingtalk.listTodos
```

创建待办的示例，只有实际 schema 确认匹配时才能使用：

```bash
skill-cli describe dingtalk.createTodo
skill-cli call dingtalk.createTodo --args '{"body":{"title":"准备周会材料"}}'
```

根据 `describe` 结果填写准确的参数、类型和必填字段。缺少完成用户请求所必需的信息时，向用户询问。

如果名称不存在，查看错误中的 `candidates` 和 `hint`。使用候选中的准确名称重新 `describe`；没有可确认的候选时，说明当前配置未提供可确认的操作。

检查钉钉返回的业务状态。CLI 外层 `ok: true` 后仍需检查响应内容中的业务错误。写入请求超时且结果不确定时，先核对待办状态，再决定是否重试。向用户报告查询或修改结果，并给出服务返回的待办标题、状态和标识。
