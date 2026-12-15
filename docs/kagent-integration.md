# Kagent 关联

> Kube Admin 将 kagent 与 agentgateway 关联、ConfigMap/Secret 和 MCP 部署统一在 `/kube`。kagent 自动发现、关联设置与资源管理见 [kube-admin.md](kube-admin.md)；旧的 `/api/kagent` 接口和 `/kagent` 路径继续兼容（页面重定向到 `/kube`）。

控制台可以在 **Kube Admin** 中自动发现并关联一个 **kagent 目录**：Hub 通过集群内 ServiceAccount 只读发现 `Agent` /
`AgentTemplate` / `ModelConfig` / `RemoteMCPServer`，自动注册或接管对应
Agent，并把 kagent 侧信息展示在 Agent 详情页。Kube Admin 还提供 kagent 的 UI 只读信息、console_url、Models/Tools/Egress 配置；旧的 `/api/kagent` 接口和 `/kagent` 路径继续兼容。

## 1. 为什么是“集群内直连”

kagent 的 A2A 入口通常挂在 agentgateway 上，每个 Agent 一把 Bearer Key。
本功能面向**与 kagent 同集群部署**的 Hub：发现走 kube API，对话直连
`kagent-controller:8083`，不需要任何 A2A key，也不落库长期凭据。

有一个必须处理的细节：kagent 的 Agent Card 永远宣告
`gateway.publicUrl`（例如 `https://kagent.majorc.eu.org/a2a/...`），而 Hub 的
A2A 客户端默认按卡片里的 JSON-RPC 接口建连。直连 controller 时，Hub 会在
解析卡片后把 JSON-RPC 接口地址**钉定**为 Agent 自己的 URL（来源 Agent 的
`url`），并在建客户端时强制使用该地址。GRPC 接口保持原样（仅展示）。

## 2. 前置条件

- Hub 部署在 kagent 所在集群（或至少能访问 kube API 与 controller）。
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

- 若 controller 有 NetworkPolicy，放行 Hub namespace 到 `8083/tcp`（`.49`
  生产需要；`.102` 测试没有 controller ingress 策略）。
- 不需要 Secret 读权限。

## 3. 配置

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `KAGENT_SYNC_ENABLED` | `true` | 后台发现循环；关闭后仍可手动同步 |
| `KAGENT_SOURCE_NAME` | 空 | 非空时启动时创建该来源（只补缺失，不覆盖控制台编辑） |
| `KAGENT_SOURCE_NAMESPACE` | `kagent` | 发现的命名空间 |
| `KAGENT_SOURCE_CONTROLLER_URL` | `http://kagent-controller.kagent.svc.cluster.local:8083` | A2A 地址前缀 |
| `KAGENT_SOURCE_SYNC_INTERVAL` | `5m` | 最小 60s |

来源对象里**没有** token/key 字段：in-cluster 模式使用 kubelet 投影的
ServiceAccount，令牌自动轮换。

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

同步结果在 API/UI 里以
`{scanned, created, adopted, updated, missing, refreshed, url_changed, auth_cleared, warnings, errors}` 返回。

**新 Agent 默认权限**：来源有 `default_access_mode`（`restricted` 默认，或
`open`）。它只在同步**新建** Agent 时写入 `agents.access_mode`；接管/已存在的
Agent 保留自己的 ACL，重新同步不会覆盖人工策略。默认受限意味着新发现
的 kagent Agent 先只有管理员能用，管理员在 Agent 的「访问控制」里授权用户/组，
或把来源默认改为开放。

## 5. 展示什么

- Agent 列表：`kagent` 来源徽标（tooltip 显示 `ref`；`missing` 用 warning）。
- Agent 详情「信息」卡：来源名称、`kagent/<ns>/<name>`、源端就绪/缺失。
- 用量：Hub 读取 kagent 的 token-usage 扩展
  （`https://kagent.dev/extensions/usage/v1`，结束任务的状态更新 metadata）
  并在卡片声明该扩展时于 A2A 请求中激活它；聊天页与观测页因此能显示
  kagent Agent 上报的 Token。推理 Token 计入输出，Hub 仍不做估算；扩展是
  任务生命周期累计值，`input-required` 续跑时包含前一轮的 Token；写入消息、
  用量与 OTLP 前 Hub 会按同一任务的前序轮次做差，避免重复计数。
- 管理员「Kagent」tab：Ready 条件、期望/成功 revision、workload image、模型、
  MCP Server（URL/协议/Accepted/已发现工具数/工具选择/审批）、子 Agent、
  技能（OCI/Git）、Harness、controller warnings。
- **不展示**：systemPrompt、环境变量、headers、Secret 引用、输出 schema。

## 6. 安全边界

- kagent 发现与 Agent 同步路径只读，不读取 Secret；Kube Admin 的资源配置和 Secret 管理使用单独的写权限与 allowlist，且不会修改 Helm 管理的 kagent UI Deployment/ConfigMap。
- 不读任何 Secret；来源配置不包含凭据。
- 来源 Agent 的 kube/controller 地址来自管理员配置，Hub 仍对 Agent URL 做
  SSRF 校验，卡片接口钉定后的地址也会再校验。
- controller 是 insecure 的，真正的边界是 NetworkPolicy + 只读 RBAC。把 Hub
  放进同一集群意味着信任 Hub 进程；它只服务控制台/机器人/MCP 的合法调用。

## 7. 部署与切换

- `.102` 测试/开发实例：见 [`deploy/k8s-test/README.md`](../deploy/k8s-test/README.md)
  （含 kagent 恢复环境的两处修复、TimescaleDB 同版本恢复、域名切流、`.101` 回收）。
- `.49` 生产：在 `agent-deploy/a2a-agent-hub` 增加 ServiceAccount + 只读 Role/
  RoleBinding、`automountServiceAccountToken: true`，并在 controller 的
  NetworkPolicy 放行 Hub namespace；configmap 加 `KAGENT_SOURCE_*`，
  不设 `LARK_BOT_ENABLED`。

## 8. 排障

| 现象 | 检查 |
|---|---|
| 创建来源报“仅支持部署在 Kubernetes 集群内” | Hub 不在集群内（没有 ServiceAccount token） |
| 同步 403 | Hub SA 缺少 `api.kagent.dev` 的 `list`；对照上面的 Role |
| 同步 404 | 命名空间或 CRD 不存在；确认 kagent 已安装 |
| 同步成功但 Agent `status=error` | 看 `status_detail`：controller 不通、卡片 401、或 URL 不对 |
| Agent 卡片显示网关地址但对话打不通 | 来源 Agent 必须走接口钉定；确认行 `source_id` 非空、`card_json` 的 JSONRPC URL 是 controller |
| 上游删了但控制台还在 | 预期：行保留为 `missing`，不是 bug |
| kagent controller 日志 `lacks can_get` | `.102` 恢复环境的 substrate 授权缺失；跑 `deploy/k8s-test/kagent/00-fix-substrate-authz.sh` |
| controller CrashLoop `permission denied for table` | 跑 `deploy/k8s-test/kagent/01-fix-db-grants.sh` |

## 9. 限制

- 一个来源对应一个 namespace；多集群/多 namespace 需要后续扩展。
- 只读：创建/更新/停用 kagent Agent 不在本功能内。
- 上游删除不会级联删除 Hub Agent（为了保留会话/审计）。
- 只支持 in-cluster ServiceAccount；外部集群（如 `.101` docker）需要后续的
  token/kubeconfig 模式。
