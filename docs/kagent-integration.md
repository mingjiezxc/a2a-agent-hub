# Kagent 关联

> Kube Admin 将多集群连接、kagent 与 agentgateway 关联、ConfigMap/Secret 和 MCP 部署统一在 `/kube`。kagent 自动发现、关联设置与资源管理见 [kube-admin.md](kube-admin.md)；旧的 `/api/kagent` 接口和 `/kagent` 路径继续兼容（页面重定向到 `/kube`）。

控制台可以在 **Kube Admin** 中为所选集群自动发现并关联一个 **kagent 目录**：Hub 通过该集群连接解析出的 kube 客户端只读发现 `Agent` /
`AgentTemplate` / `ModelConfig` / `RemoteMCPServer`，自动注册或接管对应 Agent，并把 kagent 侧信息展示在 Agent 详情页。内置集群使用 Hub Pod 的 ServiceAccount；外部集群使用页面保存的加密 kubeconfig / API Token 凭据。Kube Admin 还提供 kagent 的 UI 只读信息、console_url、Models/Tools/Egress 配置和定时任务（Scheduled runs）只读视图；旧 `/api/kagent/sources*` 管理接口仅作为兼容别名绑定内置集群（`/api/kagent/config` 仍返回内置引导默认值）。

## 1. 关联属于集群，Controller 必须 Hub 可达

- 每个 kagent 关联（来源）属于一个 Kube Admin 集群连接，来源对象记录 `cluster_id`。同一关联名称或 `namespace + controller_url` 可以在不同集群重复；关联 ID 只在所属集群内有效，用其他集群的路径访问会得到 404。
- 发现与同步使用**所属集群连接**的 kube 客户端：内置集群走 ServiceAccount，外部集群走加密保存的 kubeconfig / Token。
- Agent 的 A2A 地址由关联的 `controller_url` + `/agents/<ns>/<name>` 组成；同步刷新 Agent Card 与聊天也走这个地址。
- 内置集群默认使用自动发现的集群内 controller Service 地址（`http://kagent-controller.<ns>.svc.cluster.local:<port>`）。**外部集群**的关联必须在关联表单中填写或确认一个 Hub 可访问的 `http://`/`https://` `controller_url`；自动发现的集群内 Service DNS 地址只作为建议并会被前端警告。该地址保存在来源行里，之后可在关联设置中修改。
- **kubeconfig API 可达不等于 controller 可达**：Hub 运行时仍需要网络能到达 controller（Ingress、NodePort、隧道、路由与 NetworkPolicy）。关联创建时不会主动探测 controller 连通性，是否可达由后续同步/对话体现。
- kagent 的 A2A 入口通常挂在 agentgateway 上，每个 Agent 一把 Bearer Key。本功能面向 Hub 能直接访问 controller 的部署：发现走 kube API，对话直连 `kagent-controller`，不需要任何 A2A key，也不把 kagent 的 token/key 落库到来源行；外部集群的 kube API 凭据只保存在集群连接中（加密、只写）。

有一个必须处理的细节：kagent 的 Agent Card 永远宣告
`gateway.publicUrl`（例如 `https://kagent.example.com/a2a/...`），而 Hub 的
A2A 客户端默认按卡片里的 JSON-RPC 接口建连。直连 controller 时，Hub 会在
解析卡片后把 JSON-RPC 接口地址**钉定**为 Agent 自己的 URL（来源 Agent 的
`url`），并在建客户端时强制使用该地址。GRPC 接口保持原样（仅展示）。

## 2. 前置条件

### 内置集群（Hub 所在集群）

- Hub 部署在 Kubernetes 集群内并挂载投影的 ServiceAccount token；否则内置集群连接不可用（外部集群连接仍可使用）。
- Hub 的 ServiceAccount 有以下只读权限（namespace 按来源填写）：

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: a2a-agent-hub-kagent-reader
  namespace: kagent
rules:
  - apiGroups: ["api.kagent.dev"]
    resources: ["agents", "agenttemplates", "modelconfigs", "remotemcpservers", "harnesses"]
    verbs: ["get", "list"]
```

- 若 controller 有 NetworkPolicy，放行 Hub namespace 到 `8083/tcp`。
- 不需要 Secret 读权限。

### 外部集群

- 先在 `/kube/clusters` 添加并通过连接测试：支持 config.yaml（kubeconfig）或 API Server + Token（详见 [kube-admin.md](kube-admin.md)）。
- 该连接使用的 ServiceAccount/用户需要在目标集群拥有等价的只读权限：`api.kagent.dev` 的 `get/list`（至少 `agents`、`agenttemplates`、`modelconfigs`、`remotemcpservers`、`harnesses`，用于发现/同步）；Kube Admin 自动发现还需要列出 Service、GatewayClass/Gateway，查看 kagent UI 信息或 MCP 部署还会读取 Deployment、HTTPRoute/Ingress 等。
- 目标集群的 kagent Controller 必须能被 **Hub Pod** 访问（填写 Hub 可访问的 `controller_url`，并配置目标集群的 NetworkPolicy/路由）。仅能访问 kube API 不够。
- 不需要 Secret 读权限；如需 Kube Admin 的资源写入，在目标集群为连接配置的写入命名空间 allowlist 内授予命名空间级 RBAC。

## 3. 配置

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `KAGENT_SYNC_ENABLED` | `true` | 后台同步循环（对全部集群来源生效）；关闭后仍可手动同步 |
| `KAGENT_SOURCE_NAME` | 空 | 非空且 Hub 在集群内时，启动时在内置集群创建该来源（只补缺失，不覆盖控制台编辑） |
| `KAGENT_SOURCE_NAMESPACE` | `kagent` | 内置引导来源发现的命名空间 |
| `KAGENT_SOURCE_CONTROLLER_URL` | `http://kagent-controller.kagent.svc.cluster.local:8083` | 内置引导来源的 A2A 地址前缀 |
| `KAGENT_SOURCE_SYNC_INTERVAL` | `5m` | 最小 60s |

`KAGENT_*` 启动引导配置**只作用于内置 `incluster` 集群连接**：`KAGENT_SOURCE_NAME` 只在内置集群缺少同名来源时创建，绝不覆盖页面上的关联设置；不会给外部集群创建来源。外部集群的 Kagent 关联在 Kube Admin 页面创建，使用该集群连接的凭据和表单里的 `controller_url`。

`GET /api/kagent/config` 仍返回 `{ in_cluster, default_namespace, default_controller_url }`，用于旧版对话框展示默认值；其中 `in_cluster` 只表示 Hub 自身是否运行在集群内。

每个集群的发现/写入命名空间 allowlist 在 Kube Admin 的「集群」页维护，不使用 `KAGENT_*` 或已废弃的 `KUBE_*` 环境变量（见 [kube-admin.md](kube-admin.md) 第 3 节）。

来源对象里**没有** token/key 字段：内置集群使用 kubelet 投影的 ServiceAccount，令牌自动轮换；外部集群的凭据保存在对应集群连接中，来源只保存 `cluster_id`、`namespace`、`controller_url`、`console_url`、同步间隔与默认 ACL。

## 4. 同步语义

| 场景 | 行为 |
|---|---|
| 同 `source_id+source_ref` | 更新 kagent 快照，按需刷新卡片 |
| 未按 ref 匹配、URL 相同 | 接管 |
| URL 以 `/agents/<ns>/<name>` 结尾（seed/手工行） | 接管：写来源、URL 改为来源地址、清空网关凭据、失效 A2A 客户端缓存 |
| 无匹配 | 新建（`auth=none`）后刷新卡片 |
| 属于另一来源 | 跳过并记 warning |
| 上游消失 | `source_state=missing`、`status=offline`，保留行/会话/ACL |
| 上游恢复 | 恢复 `active` 并刷新卡片 |
| kube API/列表失败 | 中止写入，来源 `status=error`，已有 Agent 不动 |
| 单卡刷新失败 | 单 Agent `status=error`，继续其余 |

同步时先解析所属集群的 kube 客户端（`cluster_id`），再以来源的 `namespace` 列出 kagent CR；列表/鉴权失败会把来源标记为 `error` 并写入 `status_detail`。`controller_url` 不可达通常表现为 Agent 卡片刷新失败（per-agent `errors`、Agent `status=error`，来源 detail 提示未完全刷新），而不是 kube API 列表失败。

同步结果在 API/UI 里以
`{scanned, created, adopted, updated, missing, refreshed, url_changed, auth_cleared, warnings, errors}` 返回。

**新 Agent 默认权限**：来源有 `default_access_mode`（`restricted` 默认，或
`open`）。它只在同步**新建** Agent 时写入 `agents.access_mode`；接管/已存在的
Agent 保留自己的 ACL，重新同步不会覆盖人工策略。默认受限意味着新发现
的 kagent Agent 先只有管理员能用，管理员在 Agent 的「访问控制」里授权用户/组，
或把来源默认改为开放。

## 5. 展示什么

- Agent 列表：`kagent` 来源徽标（tooltip 显示 `ref`；`missing` 用 warning）。
- Agent 详情「信息」卡：来源名称、`kagent/<ns>/<name>`、源端就绪/缺失；来源链接带 `cluster_id`，会打开所属集群的关联工作区。
- 关联列表/详情显示 `cluster_id` / `cluster_name`，工作区显示当前集群；Kagent 概览只读展示 controller 地址、UI Service、外部入口、就绪状态与 Helm 管理信息。Hub 只读展示 UI 信息并用 `console_url` 提供独立入口跳转，不代理或内嵌 Kagent UI；Kagent UI 应由自己的 hostname/入口提供，`ui.basePath` 等 Helm 参数由 Kagent 部署自行管理（见 [kube-admin.md](kube-admin.md) 第 4 节）。
- 用量：Hub 读取 kagent 的 token-usage 扩展
  （`https://kagent.dev/extensions/usage/v1`，结束任务的状态更新 metadata）
  并在卡片声明该扩展时于 A2A 请求中激活它；聊天页与观测页因此能显示
  kagent Agent 上报的 Token。推理 Token 计入输出，Hub 仍不做估算；扩展是
  任务生命周期累计值，`input-required` 续跑时包含前一轮的 Token；写入消息、
  用量与 OTLP 前 Hub 会按同一任务的前序轮次做差，避免重复计数。
- 管理员「Kube Admin」关联工作区：Ready 条件、期望/成功 revision、workload image、模型、
  MCP Server（URL/协议/Accepted/已发现工具数/工具选择/审批）、子 Agent、
  技能（OCI/Git）、Harness、controller warnings；「定时任务（只读）」通过 controller gRPC
  `ScheduledRunService/ListScheduledRuns` 展示 kagent 1.0 保存在数据库中的定时任务
  （名字、Agent、cron/时区、启用/暂停/已删除、下次执行、创建者、Prompt），不提供写操作。
- **不展示**：systemPrompt、环境变量、headers、Secret 引用、输出 schema。

## 人工确认（HITL）

Hub 现在实现 kagent 1.0.x 的 A2A HITL 扩展
（`https://kagent.dev/extensions/hitl/v1`），用于在 Agent 写集群前要求人工
批准或回答问题：

- 仅当 Agent Card 声明该扩展、且本轮来自 **Web / Lark** 时，Hub 在
  `A2A-Extensions` 请求头里激活它；入站 A2A CLI、MCP 回合不请求，保持原有
  `INPUT_REQUIRED` 纯文本续聊。usage 扩展的激活保持不变。
- Agent 暂停时，状态消息的 `metadata[URI]` 里带
  `tool_approval_request`（工具 id/名称/参数）或 `ask_user_request`
  （问题/选项/单选多选），消息的 `extensions` 也列出该 URI。Hub 在 Web 显示
  表单、在 Lark 把 Card 2.0 表单（`form` + `select_static`/
  `multi_select_static`/`input` + `form_action_type: submit`）直接插入原流式
  卡片（不再另发第二张确认卡）；表单下方不再重复 Agent 正文，页脚精简为
  状态/耗时、Tokens 与 Trace。Lark 卡片顶部有“停止”（等价 `/cancel`）和
  “在网页中查看”。未知类型只允许取消。1.1 的 `url_elicitation_request` /
  `AUTH_REQUIRED` 暂不启用。
- 用户提交后，Hub 以同一 `taskId/contextId` 发送 user 消息，消息 `extensions`
  声明 HITL URI、`metadata[URI]` 放 `tool_approval_response` 或
  `ask_user_response`，并附可读摘要；工具审批必须对每个工具恰好给出一个
  批准/拒绝决定，拒绝可带原因，ask_user 按问题顺序全量回答。重复点击或过期
  提交会得到 409/“已处理”，不会二次执行。
- 确认表单（Web 与 Lark）支持可选的 `note` 备注（可多行；API 与 Web 最多
  2000 字，Lark 卡片输入框受 CardKit 单字段上限约束最多 1000 字），
  存入 Hub 的决策记录并追加到用户消息摘要（`备注：…`）。kagent HITL v1 没有
  备注字段，Hub 按以下兼容方式传递：工具被拒绝时追加到该工具
  `rejection_reason`（保留已有原因并换行）；`ask_user` 追加到第一个回答；
  全部批准的工具审批则在决策回合成功后自动追加一个优先的普通跟进回合
  （`确认备注：…`），模型可据此继续调整。备注不会出现在 kagent 不认识的
  协议字段里。
- 待处理请求持久化在 `turn_input_requests`；只有发起该回合的用户能提交
  （Lark 群聊中其他成员会收到“仅发起人”提示）。Web/Lark 在结构化请求未提交
  前拒绝普通文本（避免误当普通续聊），A2A CLI/MCP 的文本仍可覆盖旧请求。
  Web 刷新后仍可看到表单；Lark 卡片发送失败或内容超过 30 KB 时降级为 Web
  链接，不提供看不到完整参数的盲批按钮。
- 若 kagent 暂停时 Hub 没有请求该扩展，状态里只有说明文字、没有 id，无法
  补答；升级 Hub 后需要重新发起该任务，旧的中断任务不会恢复 payload。

### 让 Agent 真正停下来（sre-dev-agent 等）

Hub 支持只是客户端一侧；Agent 必须通过 HITL 暂停，不能只在最终文本里写“请
确认”：

1. **工具审批（推荐，硬约束）**：给会写集群的 MCP 工具绑定设置
   `requireApproval: true`（kagent 1.0 AgentTemplate：
   `spec.tools[].mcp.requireApproval`）。Agent 每次调用这些工具前都会产生
   `tool_approval_request`，由用户在卡片中批准/拒绝；批准后恢复的是同一个工具
   调用，不是让模型重新猜测。
2. **ask_user**：如果写入走的是内建 shell/kubectl，无法设置工具绑定审批，
   在提示词中要求改集群前调用内置 `ask_user`（问题里写清命名空间、镜像、影响
   范围），并确认 kagent harness 支持（`kagent`/`codex` 支持，`claude` 不
   支持 ask_user；`byo` 由镜像决定）。纯提示词不是硬约束。
3. **核对卡片**：执行前确认 sre-dev-agent 的 `card_json` 的
   `capabilities.extensions` 含
   `https://kagent.dev/extensions/hitl/v1`；没有声明的 Agent，Hub 不会发送
   激活头，也不会显示表单。

## 6. 安全边界

- kagent 发现与 Agent 同步路径只读，不读取 Secret；Kube Admin 的资源配置和 Secret 管理使用单独的写入 allowlist 与命名空间 RBAC，且不会修改 Helm 管理的 kagent UI Deployment/ConfigMap。
- 来源配置不包含 kube 凭据或每 Agent 的 A2A key；外部集群的 kubeconfig / Token 存在 Kube Admin 集群连接中，使用 `APP_ENCRYPTION_KEY` 加密，只写不读。
- 来源 Agent 的 controller 地址来自管理员配置（外部集群需显式填写 Hub 可达地址），Hub 仍对 Agent URL 做 SSRF 校验，卡片接口钉定后的地址也会再校验。
- controller 是 insecure 的，真正的边界是 NetworkPolicy + 只读 RBAC。把 Hub 放进同一集群意味着信任 Hub 进程；它只服务控制台/机器人/MCP 的合法调用。外部集群的 controller 同样应通过受控网络入口暴露给 Hub，而不是直接暴露公网。
- 所有 kagent/Kube Admin 接口都要求管理员会话并受 CSRF/权限中间件保护；跨集群访问按集群作用域隔离。

## 7. 部署与切换

- 内置集群：为 Hub 的 ServiceAccount 授予只读发现权限（见第 2 节），开启
  `automountServiceAccountToken`，并在 controller 的 NetworkPolicy 中放行 Hub
  namespace。设置 `KAGENT_SOURCE_*` 可在启动时创建内置集群来源；如需管理其他
  集群，在 `/kube/clusters` 添加连接后为对应集群建立关联。
- 外部集群：通过 Kube Admin 集群连接页面添加，确保 Hub 能访问目标 API Server
  与 controller，并为该连接使用的身份授予等价的只读/写入权限。

## 8. 排障

| 现象 | 检查 |
|---|---|
| 内置集群提示 `未检测到 ServiceAccount` / 内置不可用 | Hub 是否运行在 Kubernetes 集群内并挂载 ServiceAccount token；不在集群内时改用外部集群连接 |
| 外部集群创建关联报 `外部集群必须填写 Hub 可访问的 kagent Controller 地址` | 外部集群必须显式填写 `controller_url`（不能留空等自动发现） |
| 外部集群同步超时/连接被拒 | `controller_url` 是否 Hub 可达：`.svc.cluster.local`/localhost 通常只有集群内可访问；改用 Ingress/NodePort/隧道，并检查目标集群 NetworkPolicy。kubeconfig API 能连通不代表 controller 可达 |
| 同步 403 | 所属集群连接凭据缺少 `api.kagent.dev` 的 `list`：内置集群查 Hub SA Role；外部集群查该连接使用的 ServiceAccount/用户 RBAC |
| 同步 404 | 命名空间或 CRD 不存在；确认 kagent 已安装。若用旧 `/api/kagent/sources/{id}` 访问外部集群来源，会因兼容接口只绑定内置集群而得到 404，请用 `/api/kube/clusters/{clusterId}/associations/{kind}/{id}` |
| 同步成功但 Agent `status=error` | 看 `status_detail`：controller 不通、卡片 401、或 URL 不对 |
| Agent 卡片显示网关地址但对话打不通 | 来源 Agent 必须走接口钉定；确认行 `source_id` 非空、`card_json` 的 JSONRPC URL 是 controller；同时确认 Hub 能访问 `controller_url` |
| 上游删了但控制台还在 | 预期：行保留为 `missing`，不是 bug |
| 删除集群返回 409 | 该集群仍有 Kagent/Agentgateway 关联；先解除关联 |
| kagent controller 日志 `lacks can_get` | controller 的 ServiceAccount 缺少所需 RBAC；检查 substrate 的授权配置 |
| controller CrashLoop `permission denied for table` | controller 的数据库用户缺少表权限；检查数据库 role 与 grant |

## 9. 限制

- 一个来源对应一个 namespace 和一个集群；多集群通过添加多个集群连接并分别创建关联实现，不会自动跨集群汇总发现；单个来源内的多 namespace 需要后续扩展。
- 只读：创建/更新/停用 kagent Agent 不在本功能内。
- 只读：kagent 定时任务（Scheduled runs）由 kagent 数据库承载，不属于 Kubernetes 资源；Kube Admin 只通过 controller gRPC 读取，创建/修改/暂停/触发/删除请在 Kagent UI 的 Schedules 页面完成。Hub 不转发或伪造 kagent 用户身份（`X-User-Id`），默认 `insecure` 模式下读取 `admin@kagent.dev` 的定时任务；controller 开启认证或创建者权限时可能拒绝读取。
- 上游删除不会级联删除 Hub Agent（为了保留会话/审计）。
- 内置集群只支持 in-cluster ServiceAccount；外部集群通过 Kube Admin 集群连接支持 kubeconfig（静态 Token 或客户端证书）与 API Server + Token。
- Controller 的连通性由 Hub 与目标集群网络决定；关联创建不探测、不自动修复网络策略。
