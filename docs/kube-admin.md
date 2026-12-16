# Kube Admin

Kube Admin 是管理员控制台里的 Kubernetes 管理区（`/kube`），把**多集群连接**、Kagent/Agentgateway 关联、ConfigMap/Secret 和 MCP 服务部署收敛到一个入口。连接由页面管理：内置的 `incluster` 使用 Hub Pod 的集群内 ServiceAccount；外部集群支持 **config.yaml（kubeconfig）** 与 **API Server + Token** 两种认证，凭据加密保存在服务端，只写不读。

页面路由：

| 路由 | 作用 |
|---|---|
| `/kube/clusters` | 集群连接管理：添加、编辑、测试、删除；编辑发现/写入命名空间与轮换凭据 |
| `/kube` | 当前集群的总览与关联：自动发现、建立/同步/解除关联 |
| `/kube/config` | 当前集群写入命名空间内的 ConfigMap 与 Secret |
| `/kube/mcp` | 当前集群写入命名空间内的 MCP 服务部署 |
| `/kube/associations/:kind/:id` | Kagent / Agentgateway 关联工作区 |

当前选中的集群保存在 URL 查询参数 `?cluster=<id>` 中，可分享/收藏。只有一个集群时会自动选中；有多个集群时必须显式选择，不会静默回退到第一个。切换集群会取消旧集群的请求、清掉旧集群缓存并重置未提交的表单/对话框。旧的 `/kagent` 页面路径继续重定向到 `/kube`。

## 1. 功能范围

- **集群连接**：内置集群（Hub 所在集群的 ServiceAccount）加页面添加的外部集群；支持连接测试、命名空间 allowlist、凭据轮换与删除保护。
- **自动发现**：按所选集群的发现命名空间列出 Service、kagent `Agent` CR 和 agentgateway `Gateway`，并读取集群级 `GatewayClass`，列出 kagent 与 agentgateway 候选，由管理员逐个确认关联。打开 kagent 关联概览时还会只读读取对应命名空间的 Deployment、HTTPRoute/Ingress 以展示 UI 信息。
- **Kagent 关联**：关联归属于某个集群；同步使用该集群的 kube 客户端和关联的 `controller_url`。继续沿用现有 Agent 同步（自动创建/接管/缺失标记/ACL 默认权限）；概览只读展示 Kagent UI Service、就绪状态、路由、oauth2-proxy 和 Helm 管理信息。可设置 Hub 侧跳转地址 `console_url`，管理 `ModelConfig`、`RemoteMCPServer`、`EgressPolicy`；kagent 定时任务（Scheduled runs）为只读标签页（见第 4 节）。
- **Agentgateway 关联**：以 Gateway 为锚点，管理 Models、Routers（HTTPRoute）、Rules（AgentgatewayPolicy）、vMCP（AgentgatewayBackend 的 `mcp`）。
- **配置与密钥**：在当前集群的写入命名空间内管理 ConfigMap 和 Secret。Secret 只显示 key 名和类型，值只写不读。
- **MCP 部署**：在当前集群的写入命名空间部署 Deployment + ClusterIP Service，预览资源后写入；不自动创建 HTTPRoute/vMCP、不修改 kagent Agent 绑定。

## 2. 集群连接

### 2.1 内置集群

- 固定 ID 为 `incluster`，默认名称“当前集群”，认证方式 `in_cluster`，没有 `api_server` 和保存的凭据（`credential_configured` 固定为 `true`）。
- 使用 Hub Pod 投影的 ServiceAccount 与集群内 RBAC；不接受手动提交的 token/kubeconfig/CA，只能编辑名称与命名空间 allowlist。
- 不能删除（409）。
- Hub 不在 Kubernetes 集群内（未检测到 ServiceAccount）时，内置集群不可用：`overview.available=false`，`availability_error` 给出原因；此时外部集群连接仍可通过页面添加和使用。

### 2.2 外部集群：config.yaml（kubeconfig）

1. 在 `/kube/clusters` 点击“添加集群”，选择 **config.yaml**，粘贴或上传标准 kubeconfig YAML（`.yaml`/`.yml`/`.kubeconfig`）。
2. 先调用预览接口解析上下文（`POST /api/kube/kubeconfig/preview`）；页面列出每个 context 的名称、cluster、user、API Server、认证类型（Bearer Token / 客户端证书 / Token + 客户端证书）、是否含 CA、是否为当前上下文。
3. 勾选一个或多个 context，必要时修改集群名称（默认取 context 名；名称唯一且不超过 64 个字符）；所选 context 共用一组发现/写入命名空间。
4. 提交导入（`POST /api/kube/clusters/import-kubeconfig`）：Hub 会对每个选中的 context 实际测试连接，**任一 context 失败都不会创建任何集群**；全部通过后原子写入。

支持的最小 kubeconfig 子集：

- `server` 必须是 HTTPS 根地址（不允许用户名/密码、路径、查询参数或片段；端口需有效）。
- 认证只支持静态 Bearer Token、客户端证书 + 私钥（`client-certificate-data` + `client-key-data`，必须成对）、或两者同时使用。
- 可选 CA（`certificate-authority-data`，支持多证书 bundle）和 `tls-server-name`。
- 每个 context 必须引用存在的 cluster 与 user；重复的 context/cluster/user 名称、多文档 YAML 会被拒绝。
- **整份文件都会被校验**（包括未选中的 context）；只要任一 context 使用了不支持的能力，整份 kubeconfig 都会被拒绝，而不是静默忽略。输入上限 1 MiB，token 上限 64 KiB。
- 明确拒绝：`exec`、`auth-provider`、`username`/`password`、`insecure-skip-tls-verify: true`、文件引用（`certificate-authority`、`client-certificate`、`client-key`、`tokenFile`/`token-file`）、`proxy-url`、impersonation、非法 base64/PEM、证书与私钥不匹配。错误信息经过脱敏，不回显 kubeconfig 中的凭据内容。

导入后每个 context 对应一个 `auth_type=kubeconfig` 的连接，保存规范化后的 API Server 地址和所选 context 名称。

### 2.3 外部集群：API Server + Token

1. 在 `/kube/clusters` 选择 **API + Token**。
2. 填写集群名称、API Server（HTTPS 根地址，例如 `https://10.0.0.1:6443`）、Bearer Token（密码框）、可选 CA PEM（也接受 base64 编码的 PEM，例如 kubeconfig 的 `certificate-authority-data`；自签 CA 时填写，留空使用系统根证书）、发现/写入命名空间。
3. 可先点击“测试连接”调用 `POST /api/kube/clusters/test` 验证未保存的候选凭据（不持久化、不写审计）。候选体只包含凭据相关字段（以及可选的 `cluster_id` 引用）；轮换已有 API + Token 连接时，可额外带 `cluster_id`，在省略 `ca_pem` 时复用该连接已保存的 CA，以便只测试新 Token。
4. 创建时调用 `POST /api/kube/clusters`；服务端会再次测试连接，**测试不通过不会保存**。Token 与 CA 不会回显，输入框在提交后清空。

`POST /api/kube/clusters` 只接受 `api_token`（省略 `auth_type` 时也按 `api_token` 处理），kubeconfig 连接必须走导入接口。

### 2.4 连接测试与状态

- 创建 API + Token 连接、导入 kubeconfig 的每个 context、以及**轮换凭据**时，测试都是强制的；失败不会覆盖旧凭据或创建新连接。
- 测试会向 API Server 发起 SelfSubjectAccessReview 检查 `get namespaces`：能连通但凭据无权 `get namespaces` 时，返回“连接成功：API Server 可达；凭据受命名空间 RBAC 限制”；若集群禁止该身份创建 SelfSubjectAccessReview（403，但认证已通过），同样按“连接成功、受限权限”处理；只有无法建连、TLS/证书失败、凭据无效（如 401）或其他 API 错误时才返回 `error`。
- 测试结果写入 `last_test_status`（`unknown`/`ok`/`error`）、`last_test_detail`、`last_tested_at`；列表页可随时点击“测试连接”调用 `POST /api/kube/clusters/{clusterId}/test` 重新测试已保存连接。
- 注意：连接测试只验证 API Server 可达性与凭据有效，**不验证 CRD 是否安装，也不验证具体命名空间/资源的读写 RBAC**；这些在发现或写入时由 Kubernetes API 返回 403/404。

### 2.5 不可变字段、凭据轮换与删除

- `auth_type` 与 `api_server` 创建后不可修改；`PATCH /api/kube/clusters/{clusterId}` 只接受 `name`、`discovery_namespaces`、`write_namespaces` 及凭据轮换字段（`token`、`ca_pem`、`kubeconfig`、`context`）。如需更换 API Server，请新建集群连接。
- **API + Token 轮换**：提交新 `token`（可同时提交新 `ca_pem`）后服务端先测试，通过才替换；测试失败保留原凭据。页面要求先点“测试新凭据”并通过才启用保存；只轮换 Token 时页面会带上 `cluster_id` 复用已保存的 CA，仅更换 CA 时页面要求同时填写新 Token 以便在保存前测试。
- **kubeconfig 轮换**：必须提交完整 kubeconfig（并选择 context；未提供时使用 `current-context`），且解析出的 API Server 必须与当前连接一致；指向其他 API Server 会被拒绝。
- **删除**：内置连接不可删除；仍有 Kagent/Agentgateway 关联的连接返回 409，需先解除关联。删除连接只删除 Hub 保存的连接元数据与加密凭据，**不会删除任何集群对象**（也不会删除已解绑后保留的 Agent 行、会话或 ACL）。

## 3. 命名空间 allowlist 与 RBAC

### 3.1 每集群 allowlist

每个集群连接都有两组命名空间 allowlist，在 `/kube/clusters` 的添加/编辑对话框里维护（输入逗号或空格分隔，服务端会去空、去重、排序并校验为小写 Kubernetes 标签）：

| 字段 | 留空含义 | 作用范围 |
|---|---|---|
| `discovery_namespaces` | 凭据可见的**所有**命名空间（执行集群级 list） | 自动发现（Service、kagent Agent 计数、Gateway 候选、agentgateway 发现）与候选命名空间 |
| `write_namespaces` | **只读**（`overview.can_write=false`） | ConfigMap/Secret（列出/读取/写入）、MCP 部署/预览/列表/更新/删除、关联 CR 的预检/应用/删除 |

具体语义：

- 发现列表非空时，Hub 会按命名空间逐个执行 list 调用，因此只有命名空间级权限的凭据也能完成发现；`GatewayClass` 是集群级资源，agentgateway 发现仍需要读取它的权限（无权限时返回 warning 并跳过 agentgateway 发现）。`Gateway` 候选按 `discovery_namespaces` 过滤。
- `discovery_namespaces` 只限定自动发现扫描与候选列表；管理员通过 API 在凭据本来可读的其他命名空间建立或管理工作区对象不会因此被拦截（凭据自身的 Kubernetes RBAC 仍是边界，写入另受 `write_namespaces` 限制）。
- 写入列表为空时页面进入只读模式：ConfigMap/Secret 页面不查询也不可写；MCP 部署、CR 的 dry-run 预检、应用与删除均返回 403。**只读模式仍可使用自动发现、建立/编辑/同步/解除关联，以及查看关联工作区中的资源**（这些操作不改集群对象）。
- 写入请求的命名空间必须在该集群的 `write_namespaces` 内，否则返回 403（`命名空间 <ns> 不在该集群的写入白名单中`）。allowlist 是服务端额外限制，不授予权限；真实权限仍由目标集群的 Kubernetes RBAC 决定。
- **立即生效**：每次请求都会按连接当前保存的 allowlist 校验。从 `write_namespaces` 移除一个命名空间后，下一次请求立刻被拒绝；不会删除集群里的任何对象，重新加回即可恢复访问。修改 `discovery_namespaces` 后下一次发现按新范围执行。
- 内置集群的 allowlist 通过页面编辑；外部集群的 allowlist 只影响 Hub 侧行为，不改变外部集群里 ServiceAccount/用户自身的权限。

### 3.2 已废弃的环境变量

`KUBE_DISCOVERY_NAMESPACES` 与 `KUBE_WRITE_NAMESPACES` **已废弃**，不再是权威配置：

- 它们只在迁移 `0008_kube_clusters.sql` 之后**第一次启动**时，被拷贝到内置 `incluster` 连接并标记为已初始化；如果当时变量为空，内置连接就是空列表。
- 初始化之后，页面保存的值是唯一权威来源；再修改环境变量不会覆盖页面设置，也不会影响任何外部集群。
- 需要调整内置集群的发现/写入范围时，请在 `/kube/clusters` 编辑；需要调整外部集群时，编辑对应连接。

`KAGENT_*` 启动引导配置仍然只作用于内置集群（见 [kagent-integration.md](kagent-integration.md)）。

### 3.3 RBAC 与部署

- **内置集群（Hub 所在集群）**：给 Hub 的 ServiceAccount 授予只读发现权限（[`deploy/k8s-test/30-rbac.yaml`](../deploy/k8s-test/30-rbac.yaml) 中的 `a2a-agent-hub-kube-reader`）；需要写入的命名空间，逐个复制并修改 [`deploy/kube-admin/write-role-example.yaml`](../deploy/kube-admin/write-role-example.yaml) 后 apply，再把命名空间加入 `/kube/clusters` 中内置集群的写入 allowlist。`.102` 的内置集群写入 allowlist 为 `agentgateway-system`、`default`，对应权限由 [`deploy/k8s-test/31-kube-admin-write-roles.yaml`](../deploy/k8s-test/31-kube-admin-write-roles.yaml) 提供（共享 ClusterRole 仅通过这两个 RoleBinding 生效）；删除这两个 RoleBinding 即撤销写入权限。
- **外部集群**：权限来自该连接保存的凭据（ServiceAccount Token 或客户端证书对应的用户）。在该集群中为这个身份授予等价的只读/命名空间写权限，并在 Kube Admin 中配置对应的发现/写入 allowlist。`write-role-example.yaml` 的 Role 规则可复用到外部集群，但其中的 ServiceAccount subject 需要换成目标集群里实际使用的身份。
- 写 Role 包含 ConfigMap/Secret、Service、Deployment、agentgateway CR、kagent ModelConfig/RemoteMCPServer/EgressPolicy 以及 HTTPRoute。**不包含 cluster-wide Secret 权限、Secret watch、Pod exec/logs 或 RBAC 写权限**。
- Hub 不会创建 Namespace 或 RBAC，不自动补权限。

### 3.4 存储与迁移

迁移 [`migrations/postgres/0008_kube_clusters.sql`](../migrations/postgres/0008_kube_clusters.sql)：

- 新建 `kube_clusters`（连接元数据与命名空间列表）和 `kube_cluster_credentials`（每个集群一条加密凭据信封，随连接级联删除）。
- 插入内置 `incluster` 行（`namespaces_initialized=0`，供首次启动一次性导入旧 `KUBE_*` 变量）。
- 给 `agent_sources`、`agentgateway_sources` 增加 `cluster_id`（默认并回填 `incluster`），唯一约束改为按集群划分（名称、命名空间+目标地址在集群内唯一，不同集群可重复）。
- 凭据信封包含 token、客户端证书/私钥、CA PEM 与 `tls-server-name`，只在服务端解密使用。

## 4. 关联与资源配置

1. 在 `/kube/clusters` 确认至少有一个可用集群；在 `/kube` 顶部选择当前集群（`?cluster=`）。
2. 等待自动发现完成，在 Kagent/Agentgateway 候选上点击“关联”。
   - **Kagent 关联**：内置集群使用自动发现并与当前 Service 一致的集群内 controller 地址（提交不一致的地址会被拒绝，需刷新发现结果）；**外部集群必须填写 Hub 可访问的 `controller_url`**（页面会预填发现的集群内 Service DNS 地址作为建议并给出警告，需管理员确认/修改）。该地址保存为关联的 `controller_url`，之后可在关联设置中修改。Hub 运行时仍需要网络可达该地址才能同步/对话；**只有 kubeconfig API 权限不等于 Hub 能访问 controller**。
   - **Agentgateway 关联**：选择 Gateway 后创建，服务端会当场校验 Gateway 与 GatewayClass。
3. 进入关联工作区。kagent 工作区包含概览与 UI、Agents、Models、MCP 工具、Egress 策略、定时任务（只读）；agentgateway 工作区包含 Models、Routers、Rules、vMCP。
4. 新建资源时填写名称和 **spec JSON**，先点击“校验 spec”让服务端执行 dry-run；校验通过后才允许应用。API 只接受各资源类型声明的 spec 字段，目标 kind/apiVersion、命名空间和 `parentRefs` 由服务端构造。
5. **Kagent UI 的访问边界**：Hub 不代理、不在 Hub 同源路径下提供、也不内嵌 Kagent UI；`console_url` 只用于“打开 Kagent UI”的新标签跳转。Kagent UI 应由自己的 hostname/入口提供。Kagent 1.0 的 `ui.basePath` 属于 Kagent 自身反向代理配置，若使用路径前缀需同步调整其 OAuth 回调；Hub 不修改这些 Helm 参数，也不为自己的代理路径放宽 CSP / `X-Frame-Options`。
6. 集群里已有的外部资源默认只读。编辑时勾选“确认接管”后才能写入；Helm/Argo/Flux 标记的对象拒绝接管。被接管的资源可由 Hub 编辑但不能由 Hub 删除。
7. 删除关联只解除 Hub 关联，不删除集群资源、Agent、会话或 ACL。关联 ID 只在所属集群内有效：用另一个集群的路径读取/修改会得到 404；不同集群可以使用相同的关联名称和目标。

支持的资源类型：

| 类型 | 目标资源 | 说明 |
|---|---|---|
| `kagent.models` | `api.kagent.dev/v1alpha3` `ModelConfig` | provider/model、Secret 引用、provider 配置 |
| `kagent.tools` | `RemoteMCPServer` | url、protocol、description、headersFrom 等 |
| `kagent.egress` | `EgressPolicy` | destinations、Secret 引用的 header 注入 |
| `gateway.models` | `AgentgatewayModel`，旧集群回退 LLM `AgentgatewayBackend` | 具体 kind 由 `/api/kube/clusters/{clusterId}/catalog/{type}` 返回；AgentgatewayModel 的 parentRefs 固定到关联 Gateway |
| `gateway.routers` | `gateway.networking.k8s.io/v1` `HTTPRoute` | parentRefs 固定到关联 Gateway |
| `gateway.rules` | `agentgateway.dev/v1alpha1` `AgentgatewayPolicy` | targetRefs 及 traffic/backend/frontend 策略 |
| `gateway.vmcps` | `AgentgatewayBackend`（`spec.mcp`） | static target 或 selector |

`EgressPolicy` 使用 kagent API，因此由 kagent 关联管理；agentgateway 工作区的 Egress 标签页会跳转到 kagent 工作区。资源写入要求该关联命名空间位于当前集群的写入 allowlist 内。

### kagent 定时任务（只读）

- kagent 1.0 的定时任务（Scheduled runs，`ScheduledRunService`）保存在 kagent 自身的 PostgreSQL 中，不是 Kubernetes CR；Hub 无法通过 kube API 配置，工作区「定时任务（只读）」标签页只展示，不提供新建、编辑、暂停、触发或删除。
- 读取使用关联的 `controller_url` 在 **kagent controller 同一 gRPC 端口**（通常 8083）调用 `kagent.api.v1.ScheduledRunService/ListScheduledRuns`；不额外要求 kube RBAC，但 Hub 必须能访问该 controller 地址，且关联必须存在（凭据之外再检查同集群作用域）。`controller_url` 必须是 http(s) origin 根地址，带路径/查询/片段的地址无法读取定时任务（400）；gRPC 的 https 校验使用系统根证书。配置与操作请在 Kagent UI 的 Schedules 页面（或 kagent gRPC API）完成。
- Hub 不发送 `X-User-Id`、不伪造 kagent 用户。kagent 定时任务按创建者隔离：默认 `insecure` 模式下 Hub 读取 `admin@kagent.dev` 的定时任务；controller 开启认证/创建者校验时上游可能返回 401/403，页面显示 Hub 映射后的只读错误提示（不回显上游错误细节；上游细节仅截断后写入服务端 5xx 日志）。当前版本不支持时提示需要 kagent 1.0+。
- 返回字段：`id, name, creator, agent_namespace, agent_name, schedule, time_zone, prompt, paused, execution_timeout_seconds`（0 表示 controller 未报告时使用其默认值）、`next_execution_time, created_at, updated_at, deleted_at`；列表按已删除最后、已启用优先、下次执行时间升序排序。Prompt 仅管理员可见（响应设 `Cache-Control: no-store`）。最多读取 10 页（每页 100 条），达到上限后返回已读取部分并设 `truncated=true`，页面提示列表已截断。

## 5. ConfigMap 与 Secret

- `/kube/config` 只列出当前集群 `write_namespaces` 中的命名空间；其他命名空间不会出现，直接请求会被 403 拒绝。
- **ConfigMap**：`data` 可编辑；`binaryData` 只展示 key 并原样保留。编辑使用带 `resourceVersion` 的 JSON merge patch，只修改变化/删除的 key。
- **Secret**：列表使用 Kubernetes PartialObjectMetadata，只取 metadata；打开具体 Secret 时用 key-only 响应返回类型和 key 名。创建/轮换按 key 提交写入值，服务端 base64 编码为 `data`；更新使用 JSON merge patch，只包含新增/替换/删除的 key，不读取现有值来计算新 data。系统管理的 Secret 类型（如 `kubernetes.io/service-account-token`、`bootstrap.kubernetes.io/token`）只读。
- Secret 值不会出现在 API 响应、YAML/diff 预览、日志、审计或数据库中；Secret 接口设置 `Cache-Control: no-store`。前端编辑框是密码输入框，保存后清空，不保存到浏览器存储。
- Kubernetes API 没有“只返回 Secret key 名”的原生接口：为了返回 key 名，服务端必须读取该 Secret 对象。Hub 只解析 key 名并丢弃值，不构造也不返回包含值的对象。
- 删除被 Hub 管理的 MCP Deployment 引用的 Secret/ConfigMap key 或对象会被阻断；其他外部工作负载的引用不检查。
- ConfigMap 值对管理员可见，敏感内容应存放在 Secret 中。

## 6. MCP 服务部署

- 在 `/kube/mcp` 选择当前集群写入 allowlist 内已存在的命名空间、模板/镜像、端口/路径/协议、副本数和资源配置。
- 支持 env 字面量、ConfigMapKeyRef、SecretKeyRef，以及 ConfigMap/Secret 文件的只读挂载。引用不存在或 key 不存在时预览阶段直接报错。
- env、文件挂载和 `imagePullSecrets` 的 ConfigMap/Secret 引用提供当前集群、当前命名空间的名称候选和 key 候选，同时始终允许直接输入。候选读取失败、为空或只有部分权限时不阻塞手输，最终仍由预览阶段的服务端校验兜底。ConfigMap/Secret 引用名称遵循 Kubernetes DNS subdomain 规则（允许点号，例如 `kube-root-ca.crt`，最长 253 字符）；MCP 服务名本身仍必须是 63 字符内的小写 DNS 标签。Secret 只读取名称和 key，不读取值；ConfigMap key 候选通过只返回 key 名的 `/configmaps/{namespace}/{name}/keys` 获取，响应不包含 ConfigMap 值，前端也不会为候选拉取 ConfigMap 详情。
- 生成 Deployment + ClusterIP Service；Service 端口带 `agentgateway.dev/mcp` 或 `agentgateway.dev/mcp-sse` appProtocol，便于 vMCP selector 发现。
- 安全约束：`runAsNonRoot`、seccomp `RuntimeDefault`、禁止提权、drop ALL；禁止 hostPath/hostNetwork/hostPID/privileged；只允许受限镜像、端口、路径和资源数量。
- 必须先“预览资源”（服务端 dry-run）才能部署。创建 MCP 时若 Deployment 创建失败，会补偿删除本次新建的 Service；更新按对象报告失败，修复后可重试。
- 删除 MCP 部署只删除 Hub 创建的 Deployment/Service，不删除引用的 ConfigMap/Secret。

## 7. 安全边界与限制

- **凭据加密与只写**：外部集群凭据（token、客户端证书/私钥、CA、`tls-server-name`）以 AES-256-GCM 加密后存入 `kube_cluster_credentials`，密钥来自 `APP_ENCRYPTION_KEY`（32 字节 base64，启动必需）。集群 DTO 只暴露 `credential_configured` 等元数据，绝不返回 token、证书、私钥、CA 或原始 kubeconfig；测试、预览、错误信息、日志和审计记录同样不包含凭据明文。密钥变更/丢失后旧凭据无法解密，连接会报“集群凭据无法解密，请重新录入凭据”，需要重新录入后才能使用。
- **传输安全**：API Server 必须是 HTTPS 根地址；客户端强制 TLS 1.2+ 并校验证书，不允许跳过 TLS 验证；支持自定义 CA 与 `tls-server-name`；禁止重定向，避免 Bearer Token 被转发到其他地址。Kubeconfig 中会执行外部命令、读取 Hub 本地文件、走代理、使用基础认证或跳过 TLS 的配置一律拒绝。
- **浏览器侧**：Token/CA/kubeconfig 输入不会写入浏览器存储；密码框/文本框在提交后清空；页面不展示已保存凭据。
- **审计**：集群连接的创建/更新/删除/测试（`kube.cluster.*`）、关联操作（`kube.association.*`）、资源预检/应用/接管/删除（`kube.resource.*`）、ConfigMap（`kube.configmap.*`）、Secret（`kube.secret.*`）与 MCP（`kube.mcp.*`）都会写审计；集群作用域内的操作会附带 `cluster_id`/`cluster_name`。集群更新只记录名称与 `credentials_rotated` 布尔值，不记录凭据内容；Secret 审计只记录命名空间、名称、类型与 key 名称（新增/删除的 key 名），不记录值。
- **权限模型**：所有 Kube Admin 接口要求 `admin`；外部集群凭据本身是目标集群的高权限凭据，应使用最小权限的 ServiceAccount/用户并妥善保护 `APP_ENCRYPTION_KEY` 与数据库访问。
- **不支持**：通用 Kubernetes 资源 YAML 编辑器（资源编辑使用受控 spec JSON）、Namespace/RBAC 创建、Pod exec/logs、MCP 商城、自动修改 Agent/vMCP 绑定、自动修改 Helm 管理的 Kagent UI Deployment/ConfigMap、kagent 定时任务的创建/修改/暂停/触发/删除（只读展示）。仅支持受支持的 CRD 版本和上述受控字段。
- **关联创建不做 controller 连通性探测**：外部集群的 `controller_url` 在保存时只校验 http(s) 绝对地址；是否可达由后续同步/对话体现（Controller 不可达通常表现为 Agent 卡片刷新失败、同步 `errors`/Agent `status=error`）。Kubeconfig API 可达不代表 kagent Controller 可达。
- **旧接口兼容**：除连接管理路由 `/api/kube/clusters*` 外，未带集群作用域的工作区 `/api/kube/*` 与 `/api/kagent/sources*` 仅作为兼容别名，固定绑定内置 `incluster` 连接；外部集群的工作区操作必须使用 `/api/kube/clusters/{clusterId}/...`（`/api/kagent/config` 只返回内置引导默认值）。

## 8. 故障排查

| 现象 | 检查 |
|---|---|
| 内置集群显示不可用 / `未检测到 ServiceAccount` | Hub 是否运行在 Kubernetes 集群内并挂载了 ServiceAccount token；不在集群内时内置不可用，但可添加外部集群 |
| 创建/导入/轮换报连接测试失败 | 查看 `last_test_detail`：401 为 Token 无效/过期，404 为地址或集群版本不对；TLS/网络错误检查 Hub 到 API Server 的网络/DNS/防火墙与 CA 是否匹配；若 SelfSubjectAccessReview 被 403 拒绝，连接测试按“可达但 RBAC 受限”通过 |
| 连接测试通过但自动发现为空或报 403 | 凭据缺少 Service/Deployment/GatewayClass 等只读 list 权限；或 `discovery_namespaces` 不在凭据可读范围。仅命名空间级凭据需要按命名空间 list 权限 |
| 页面提示只读 / 写入返回 403 `不在该集群的写入白名单中` | 当前集群 `write_namespaces` 为空或未包含该命名空间；在 `/kube/clusters` 编辑该集群添加命名空间，并在目标集群授予对应命名空间 RBAC。移除命名空间立即生效，不会删除已有对象 |
| 外部集群 Kagent 关联创建后同步失败 / 连接被拒 | `controller_url` 必须是 Hub 能访问的地址（Ingress/NodePort/隧道等）；`.svc.cluster.local` 只在 Hub 集群内可解析。Kubeconfig 只能访问 kube API，不会打通 controller 网络；同时检查目标集群 `api.kagent.dev` 只读 RBAC |
| 切换集群后访问关联返回 404 | 关联 ID 只属于其所在集群；确认 URL 的 `?cluster=` 与列表来源集群一致 |
| 删除集群返回 409 | 内置集群不可删除；外部集群仍有 Kagent/Agentgateway 关联时需先在总览中解除关联 |
| `集群凭据无法解密，请重新录入凭据` | `APP_ENCRYPTION_KEY` 被更换、丢失或数据库中的密文损坏；重新录入凭据（API + Token 连接可提交新 Token，必要时同时提交新 CA；kubeconfig 连接重新提交完整 config.yaml），或恢复原密钥 |
| 修改 `KUBE_*` 环境变量后内置集群命名空间没变化 | 预期行为：变量只在首次启动时一次性导入；请在 `/kube/clusters` 编辑内置集群 |
| 资源保存 409 | 对象已被其他操作修改（`resourceVersion` 不匹配）、不由 Hub 管理需确认接管、或由 Helm/Argo/Flux 管理拒绝接管；刷新后重试 |
| 同步或资源请求 502 | Hub 到集群 API 或 kagent Controller 的上游请求失败；查看 `status_detail`、集群可达性与网络策略 |
| 定时任务标签页报 502 / 不支持 / 拒绝访问 | Hub 到 controller 的 gRPC 接口（与 A2A 同端口）不可达、kagent 版本低于 1.0，或 controller 开启认证/创建者校验；确认 `controller_url` 为 Hub 可达地址，且 Hub 网络可访问该端口的 h2c/TLS gRPC。定时任务只读，配置请到 Kagent UI 的 Schedules 页面 |
| 旧 `/api/kube/*`、`/api/kagent/*` 看不到外部集群的数据 | 兼容接口固定绑定内置集群；改用 `/api/kube/clusters/{clusterId}/...` 或 Kube Admin 页面 |

## 9. 接口总览

所有接口都要求 `admin` 会话；响应使用统一信封（见 [api-contract.md](api-contract.md)）。**规范路径**：连接管理是 `/api/kube/clusters*`，工作区以 `/api/kube/clusters/{clusterId}` 为前缀；未带集群作用域的工作区 `/api/kube/*` 是绑定内置集群的兼容别名（连接 CRUD 无兼容别名）。

集群连接管理：

- `GET /api/kube/clusters`：列出连接（`ClusterDTO[]`，含 `id,name,auth_type,api_server,built_in,discovery_namespaces,write_namespaces,credential_configured,last_test_status,last_test_detail,last_tested_at,association_count,created_at,updated_at`）
- `POST /api/kube/clusters`：创建 API + Token 连接（仅 `api_token`，创建前测试）
- `POST /api/kube/clusters/test`：测试未保存候选（`auth_type=kubeconfig|api_token`），不持久化
- `POST /api/kube/clusters/import-kubeconfig`：按选中的 context 批量导入 kubeconfig，原子创建
- `POST /api/kube/kubeconfig/preview`：解析 kubeconfig，返回非敏感 context 列表
- `GET/PATCH/DELETE /api/kube/clusters/{clusterId}`：读取、修改（名称/命名空间/凭据轮换）、删除
- `POST /api/kube/clusters/{clusterId}/test`：测试已保存连接并记录结果

集群作用域接口（`/api/kube/clusters/{clusterId}` + 后缀；兼容别名 `/api/kube` + 后缀绑定内置集群）：

- `GET /overview`（返回 `cluster_id,cluster_name,auth_type,built_in,available,availability_error,can_write,write_namespaces,discovery_namespaces`；兼容旧客户端的 `in_cluster` 字段保留，当前与 `available` 同值）、`GET /discovery`
- `GET/POST /associations`、`GET/PATCH/DELETE /associations/{kind}/{id}`、`POST /associations/{kind}/{id}/sync`、`GET /associations/{kind}/{id}/scheduled-runs`（仅 kagent，只读）
- `GET /catalog/{type}`、`GET /resources/{type}?association=`、`GET|PUT|DELETE /resources/{type}/{namespace}/{name}`、`POST /resources/{type}/preview`
- `GET/POST /configmaps`、`GET/PUT/DELETE /configmaps/{namespace}/{name}`、`POST /configmaps/preview`
- `GET/POST /secrets`、`GET /secrets/{namespace}/{name}/keys`、`PATCH|DELETE /secrets/{namespace}/{name}`
- `GET/POST /mcp-services`、`GET /mcp-templates`、`POST /mcp-services/preview`、`GET|PUT|DELETE /mcp-services/{namespace}/{name}`

旧 `/api/kagent/config` 保留用于读取内置引导默认值；`/api/kagent/sources*` 保留兼容并绑定内置集群。完整请求/响应形状见 [api-contract.md](api-contract.md) 的 Kube Admin 与 Kagent sources 章节。
