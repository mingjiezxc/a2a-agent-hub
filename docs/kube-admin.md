# Kube Admin

Kube Admin 是管理员控制台里的集群管理区（`/kube`），把 Kagent、Agentgateway、ConfigMap/Secret 和 MCP 服务部署收敛到一个入口。它使用 Hub Pod 的集群内 ServiceAccount，不保存 kubeconfig 或集群凭据。

## 1. 功能范围

- **自动发现**：扫描 Service、Deployment、HTTPRoute/Ingress、kagent CRD 和 agentgateway GatewayClass/Gateway，列出 kagent 与 agentgateway 候选，由管理员逐个确认关联。
- **Kagent 关联**：继续使用现有 Agent 同步（自动创建/接管/缺失标记/ACL 默认权限）；概览只读展示 Kagent UI Service、就绪状态、路由、oauth2-proxy 和 Helm 管理信息。可设置 Hub 侧跳转地址 `console_url`，管理 `ModelConfig`、`RemoteMCPServer`、`EgressPolicy`。
- **Agentgateway 关联**：以 Gateway 为锚点，管理 Models、Routers（HTTPRoute）、Rules（AgentgatewayPolicy）、vMCP（AgentgatewayBackend 的 `mcp`）。
- **配置与密钥**：在 `KUBE_WRITE_NAMESPACES` 内管理 ConfigMap 和 Secret。Secret 只显示 key 名和类型，值只写不读。
- **MCP 部署**：在指定命名空间部署 Deployment + ClusterIP Service，预览资源后写入；不自动创建 HTTPRoute/vMCP、不修改 kagent Agent 绑定。

## 2. 前置条件与 RBAC

- Hub 必须运行在 Kubernetes 集群内，并挂载投影的 ServiceAccount token。
- 集群管理员先授予只读发现权限（`deploy/k8s-test/30-rbac.yaml` 中的 `a2a-agent-hub-kube-reader`）。
- 需要写入的命名空间，逐个复制并修改 [`deploy/kube-admin/write-role-example.yaml`](../deploy/kube-admin/write-role-example.yaml) 后 apply；同一命名空间写入 Hub 的 `KUBE_WRITE_NAMESPACES`。
- 写 Role 包含 ConfigMap/Secret、Service、Deployment、agentgateway CR、kagent ModelConfig/RemoteMCPServer/EgressPolicy，以及 HTTPRoute。**不包含 cluster-wide Secret 权限、Secret watch、Pod exec/logs 或 RBAC 写权限**。
- Hub 不会创建 Namespace 或 RBAC；不自动补权限。真实权限仍由 Kubernetes RBAC 决定，allowlist 只是服务端额外限制。

## 3. 配置

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `KUBE_DISCOVERY_NAMESPACES` | 空 | 逗号分隔；空表示扫描 ServiceAccount 能读到的所有命名空间 |
| `KUBE_WRITE_NAMESPACES` | 空 | 逗号分隔；空表示所有集群写操作（关联创建/删除除外）和 ConfigMap/Secret 功能关闭 |

`KAGENT_*` 配置保持兼容。旧 `/api/kagent/*` 管理接口与 `/kagent` 页面路径保留兼容（页面重定向到 `/kube`）。

## 4. 关联与资源配置

1. 打开 **Kube Admin**，等待自动发现完成，在 Kagent/Agentgateway 候选上点击“关联”。
2. 进入关联工作区。kagent 工作区包含概览与 UI、Agents、Models、MCP 工具、Egress 策略；agentgateway 工作区包含 Models、Routers、Rules、vMCP。
3. 新建资源时填写名称和 **spec JSON**，先点击“校验 spec”让服务端执行 dry-run；校验通过后才允许应用。API 只接受各资源类型声明的 spec 字段，目标 kind/apiVersion、命名空间和 `parentRefs` 由服务端构造。
4. 集群里已有的外部资源默认只读。编辑时勾选“确认接管”后才能写入；Helm/Argo/Flux 标记的对象拒绝接管。被接管的资源可由 Hub 编辑但不能由 Hub 删除。
5. 删除关联只解除 Hub 关联，不删除集群资源、Agent、会话或 ACL。

支持的资源类型：

| 类型 | 目标资源 | 说明 |
|---|---|---|
| `kagent.models` | `api.kagent.dev/v1alpha3` `ModelConfig` | provider/model、Secret 引用、provider 配置 |
| `kagent.tools` | `RemoteMCPServer` | url、protocol、description、headersFrom 等 |
| `kagent.egress` | `EgressPolicy` | destinations、Secret 引用的 header 注入 |
| `gateway.models` | `AgentgatewayModel`，旧集群回退 LLM `AgentgatewayBackend` | 具体 kind 由 `/api/kube/catalog/{type}` 返回；AgentgatewayModel 的 parentRefs 固定到关联 Gateway |
| `gateway.routers` | `gateway.networking.k8s.io/v1` `HTTPRoute` | parentRefs 固定到关联 Gateway |
| `gateway.rules` | `agentgateway.dev/v1alpha1` `AgentgatewayPolicy` | targetRefs 及 traffic/backend/frontend 策略 |
| `gateway.vmcps` | `AgentgatewayBackend`（`spec.mcp`） | static target 或 selector |

`EgressPolicy` 使用 kagent API，因此由 kagent 关联管理；agentgateway 工作区的 Egress 标签页会跳转到 kagent 工作区。

## 5. ConfigMap 与 Secret

- 只有 `KUBE_WRITE_NAMESPACES` 中的命名空间会在 `/kube/config` 出现。
- **ConfigMap**：`data` 可编辑；`binaryData` 只展示 key 并原样保留。编辑使用带 `resourceVersion` 的 JSON merge patch，只修改变化/删除的 key。
- **Secret**：列表使用 Kubernetes PartialObjectMetadata，只取 metadata；打开具体 Secret 时用 key-only 响应返回类型和 key 名。创建/轮换按 key 提交写入值，服务端 base64 编码为 `data`；更新使用 JSON merge patch，只包含新增/替换/删除的 key，不读取现有值来计算新 data。
- Secret 值不会出现在 API 响应、YAML/diff 预览、日志、审计或数据库中；Secret 接口设置 `Cache-Control: no-store`。前端编辑框是密码输入框，保存后清空，不保存到浏览器存储。
- Kubernetes API 没有“只返回 Secret key 名”的原生接口：为了返回 key 名，服务端必须读取该 Secret 对象。Hub 只解析 key 名并丢弃值，不构造也不返回包含值的对象。
- 删除被 Hub 管理的 MCP Deployment 引用的 Secret/ConfigMap key 或对象会被阻断；其他外部工作负载的引用不检查。
- ConfigMap 值对管理员可见，敏感内容应存放在 Secret 中。

## 6. MCP 服务部署

- 在 `/kube/mcp` 选择 allowlist 内已存在的命名空间、模板/镜像、端口/路径/协议、副本数和资源配置。
- 支持 env 字面量、ConfigMapKeyRef、SecretKeyRef，以及 ConfigMap/Secret 文件的只读挂载。引用不存在或 key 不存在时预览阶段直接报错。
- 生成 Deployment + ClusterIP Service；Service 端口带 `agentgateway.dev/mcp` 或 `agentgateway.dev/mcp-sse` appProtocol，便于 vMCP selector 发现。
- 安全约束：`runAsNonRoot`、seccomp `RuntimeDefault`、禁止提权、drop ALL；禁止 hostPath/hostNetwork/hostPID/privileged；只允许受限镜像、端口、路径和资源数量。
- 必须先“预览资源”（服务端 dry-run）才能部署。创建 MCP 时若 Deployment 创建失败，会补偿删除本次新建的 Service；更新按对象报告失败，修复后可重试。
- 删除 MCP 部署只删除 Hub 创建的 Deployment/Service，不删除引用的 ConfigMap/Secret。

## 7. 故障与限制

- 非集群内实例：页面只显示提示，所有 Kube Admin 写操作不可用。
- 403：检查 ClusterRole 只读权限或命名空间写 Role；页面会给出只读/失败原因。
- CRD 版本不支持：该资源类型显示不可用，不能写入；server-side dry-run 仍会返回 API 字段错误。
- 409：对象已被其他操作修改、所有权冲突或需要接管；刷新后重新校验。
- 仅支持 in-cluster 单集群、受支持 CRD 版本和上述受控字段；不提供通用 YAML 编辑器、多集群/kubeconfig、Namespace/RBAC 创建、MCP 商城、日志/exec 或自动修改 Agent/vMCP 绑定。
- Kagent UI 自身的 basePath/externalUrl 等运行参数由 Helm 管理，Hub 不 patch 其 Deployment/ConfigMap；要修改这些参数请使用 Helm/GitOps。

## 8. 接口

管理接口前缀为 `/api/kube`，全部要求 `admin`：

- `GET /overview`、`GET /discovery`
- `GET/POST /associations`、`GET/PATCH/DELETE /associations/{kind}/{id}`、`POST /associations/{kind}/{id}/sync`
- `GET /catalog/{type}`、`GET /resources/{type}?association=`、`GET|PUT|DELETE /resources/{type}/{namespace}/{name}`、`POST /resources/{type}/preview`
- `GET/POST /configmaps`、`GET/PUT/DELETE /configmaps/{namespace}/{name}`、`POST /configmaps/preview`
- `GET/POST /secrets`、`GET /secrets/{namespace}/{name}/keys`、`PATCH|DELETE /secrets/{namespace}/{name}`
- `GET/POST /mcp-services`、`GET /mcp-templates`、`POST /mcp-services/preview`、`GET|PUT|DELETE /mcp-services/{namespace}/{name}`

完整请求/响应形状见 [api-contract.md](api-contract.md) 的 Kube Admin 章节。
