# A2A CLI 接入

Hub 可以把已开放的 Agent 作为 **A2A v1.0 JSON-RPC 服务端** 暴露给官方
[`a2a` CLI](https://github.com/a2aproject/a2a-cli)。CLI 的每条消息仍由 Hub
的对话服务执行，因此会进入现有会话历史、用量与 trace，并继续受 Agent ACL 和
个人访问令牌或虚拟令牌约束。

## 前置条件

1. 管理员可在 **Agents → 选择 Agent → A2A CLI** 管理「允许通过 a2a CLI 访问」。
   开关默认开启；已有 Agent 升级后也会启用。如需停止入站访问，关闭该开关即可。
2. 在 **访问令牌** 创建个人访问令牌，勾选 `agents:read`、`chat:write`、
   `tasks:read`。如只需要操作某个 Agent，可把令牌的 Agent 范围限制到它。机器集成
   也可以改由管理员在 **虚拟令牌** 页面创建并授权，见下文。
3. 部署的 `PUBLIC_BASE_URL` 必须是 CLI 可访问的外部地址。页面上的 Card URL
   由该地址生成。确保你的反向代理把 `/a2a/` 路径转发到 Hub。

### Ops / Webhook 虚拟令牌

机器集成不应使用某个管理员的个人访问令牌。管理员可在 **虚拟令牌** 页面创建
有名称的虚拟令牌，并显式授权一个或多个 Agent：

- 令牌密钥格式为 `ahubvt_<prefix>_<secret>`，只在创建时显示一次；服务端只保存
  前缀和哈希。令牌不属于创建者，创建者被降级或禁用不会使其失效。
- 虚拟令牌只能通过 A2A Card/RPC 使用，固定具备 `agents:read`、`chat:write`、
  `tasks:read`；不能调用 `/mcp` 或控制台管理 API。
- 管理员对令牌的 Agent 授权就是该令牌的权限：不检查用户的 `open`/`restricted`
  模式、用户直配 ACL 或用户组。Agent 的 A2A CLI 开关仍需开启，否则返回 404。
- 每个虚拟令牌有独立的隐藏服务身份，因此同一 Agent 上不同令牌的会话和任务互相
  隔离。撤销后新请求立即返回 401，已有运行中回合收尾，历史记录保留。
- 管理页支持修改名称、全量替换 Agent 授权和撤销；不支持 scope 配置、过期时间
  或密钥轮换。需要更换密钥时撤销后重建。

在下面的命令中把 `$A2A_TOKEN` 换成虚拟令牌，并选择其已授权的 Agent 的 Card URL
即可，无需另外配置用户 ACL。令牌只应保存在 Webhook 平台的密钥管理中。

## 命令

把下面示例中的 `<card_url>` 换成 Agent 页面显示的 **Agent Card URL**，
`$A2A_TOKEN` 换成 `ahub_...` 访问令牌：

```bash
export A2A_TOKEN='ahub_<prefix>_<secret>'
export CARD_URL='https://hub.example.com/a2a/agents/<agent-id>/.well-known/agent-card.json'

a2a card get -a "$CARD_URL" --auth "Bearer $A2A_TOKEN"
a2a send -a "$CARD_URL" --auth "Bearer $A2A_TOKEN" "总结一下这个仓库"

# 流式输出
a2a send -a "$CARD_URL" --auth "Bearer $A2A_TOKEN" --stream "运行一个长任务"

# 异步任务：立即返回 taskId，再用 task get --wait 等待
a2a send -a "$CARD_URL" --auth "Bearer $A2A_TOKEN" --async "分析全部日志"
a2a task list -a "$CARD_URL" --auth "Bearer $A2A_TOKEN"
a2a task get -a "$CARD_URL" --auth "Bearer $A2A_TOKEN" <task-id> --wait
a2a task cancel -a "$CARD_URL" --auth "Bearer $A2A_TOKEN" <task-id>
```

Card 请求同样需要认证；不要省略 `--auth`。令牌应通过环境变量或凭据助手传入，
不要写进脚本或仓库。

### 输入中断后继续

当 Agent 返回 `TASK_STATE_INPUT_REQUIRED` 时，用同一个 task id 再次发送：

```bash
a2a send -a "$CARD_URL" --auth "Bearer $A2A_TOKEN" --task-id <task-id> "北京"
```

Hub 会把续聊绑定到同一条上游任务。继续前不需要指定 `--context-id`；同一
`contextId` 下新发起的任务会开启新的 A2A 任务，不会误续上一个中断任务。

## 权限

| 操作 | 必需 scope | 额外校验 |
|---|---|---|
| 获取 Agent Card | `agents:read` | Agent 已开启、令牌 Agent 范围；个人令牌还检查用户 ACL，虚拟令牌只检查显式授权 |
| 发送消息 / 流式发送 | `chat:write` | 同上 |
| 查询任务 / 列出任务 / 订阅任务 | `tasks:read` | 同上；任务还必须属于当前调用身份（用户或虚拟令牌）和该 Agent 端点 |
| 取消任务 | `chat:write` | 同上 |

认证只接受 `Authorization: Bearer <PAT 或虚拟令牌>`，浏览器会话 Cookie 不适用于 `/a2a/`。
缺少或无效令牌返回 401；令牌 Agent 范围或 ACL 不通过返回 403；Agent 不存在或
未开启返回 404。Card 请求缺少 `agents:read` 返回 HTTP 403；JSON-RPC 方法缺少
所需 scope 时按 A2A 协议返回 JSON-RPC `UNAUTHORIZED` 错误（HTTP 200，消息包含
`缺少 scope: <scope>`）。任务 ID 在用户和 Agent 之间隔离，泄漏 ID 也不能跨
用户或跨 Agent 读取、查询、取消或订阅事件流。

## 执行语义

- 每次发送都会创建 A2A 任务；A2A `contextId` 对应 Hub 会话，CLI 对话会出现在
  控制台对话页，来源标记为「A2A CLI」。
- 文本增量写入任务 artifact；流式请求实时推送 artifact 更新。上游返回的非文本
  artifact（文件 URL）会继续透传。
- 客户端断开或请求超时不会自动取消服务端任务；需要停止时使用
  `a2a task cancel`。取消会同步取消 Hub 回合并触发既有上游取消逻辑。
- 取消 `INPUT_REQUIRED` 任务时，Hub 会取消对应的上游 A2A 任务并清除会话的续聊
  绑定，之后同一会话的新消息不会误续旧任务。
- 管理员关闭开关后，新的卡片、消息和任务请求返回 404；已经开始的 Hub 回合仍会
  在后台收尾并保留会话记录。重新开启后历史任务仍可查询。
- 任务记录持久化在数据库中；服务重启后 `task get` / `task list` 仍可用。只有
  `INPUT_REQUIRED` 且已保存上游任务 ID 的任务支持续聊；重启后的其他非终态任务
  不能继续，续聊会明确失败而不是误开新任务。
- 入口限制：JSON-RPC 请求体上限 4 MiB，`/a2a/` 的 GET/POST 各按 120 次/分钟
  （突发 30）限流，入站 A2A 全局并发执行上限为 64。

## 不支持

- 仅支持 A2A v1.0 的 JSON-RPC 传输，不提供 REST 或 gRPC 传输。
- 入站消息只接受文本 parts；file/data part 返回参数错误。上游返回的文件/URL
  artifact 不受此限制。
- 不支持 push notifications、扩展 Agent Card、OAuth 登录（使用 Hub PAT 代替）。
- 不支持结构化 HITL 交互：入站 A2A CLI 回合不会请求 kagent HITL 扩展，只保留
  `TASK_STATE_INPUT_REQUIRED` 的纯文本续聊；工具审批/提问表单仅在 Web 与 Lark
  提供。若上游 Agent 只在 HITL 扩展下才会发结构化暂停，CLI 调用方仍看到普通
  `INPUT_REQUIRED` 文本，不能代替用户提交审批。
- A2A 协议不提供 Agent 管理能力；Agent 增删改仍在控制台完成。

## 排障

| 现象 | 处理 |
|---|---|
| `401 Unauthorized` / 提示检查凭据 | 确认每条 a2a 命令都带 `--auth "Bearer $A2A_TOKEN"`，令牌未撤销/未过期 |
| Card 返回 `403` 或 RPC 返回 `UNAUTHORIZED` 并提示缺少 scope | 在访问令牌页面确认包含所需 scope |
| `403` 且提示 Agent | 个人令牌检查 Agent 范围、用户 ACL/用户组；虚拟令牌检查管理页的显式 Agent 授权。两者都要求 Agent 存在 |
| `404` | Agent 未开启 A2A CLI，或 Card URL 拼接错误；应使用页面显示的完整 `.well-known/agent-card.json` 地址 |
| `a2a send` 等待较久 | Hub 不设回合超时；任务结束后可 `a2a task get --wait`，或按需 `task cancel` |
| `a2a send` 报超时但任务仍在执行 | CLI 默认请求超时约 30 秒；长任务建议先用 `--async`，再用 `task get --wait`，或将 `--timeout` 调大。不要直接重试无 task/context 的 send，否则会新建任务 |
| 流式输出被缓冲 | 确认网关对 `/a2a/` 关闭 `proxy_buffering` 并允许较长的 SSE 连接 |
