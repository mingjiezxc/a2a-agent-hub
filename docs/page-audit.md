# 控制台页面核验矩阵

> 范围：`web/` 控制台全部路由与主要交互。本文件记录**当前已实现能力、后端 API、权限、自动化覆盖**以及已知 P2 缺口。
> 状态：T18（2026-12-10）基线，叠加 2026-12-15 的 Kube Admin 多集群更新与入站 A2A CLI 接入（`0009_a2a_cli`、`/a2a/*`、`/api/agents/{id}/a2a-cli`）。T18 时的完整 `E2E_UI=1 pnpm test` 为 **37 passed (35.4s)**（hub API 14 例、console 11 例），多集群与 A2A CLI 更新后尚未重跑 E2E；Web 单测当前为 **26 文件 / 118 用例通过**（2026-12-15，含 A2A CLI 面板与设置页说明卡）。

## 1. 环境与命令

| 项 | 命令 | 状态 |
|---|---|---|
| 组件/单元测试 | `cd web && pnpm test` | ✅ 26 文件 / 118 用例通过（2026-12-15） |
| 类型检查 | `cd web && pnpm typecheck` | ✅ `tsc -b` 无错误 |
| 代码规范 | `cd web && pnpm lint` | ✅ ESLint 0 error / 0 warning |
| 页面 e2e（需浏览器 + 后端） | `make web` + `cd e2e && E2E_UI=1 pnpm test` | T18 基线 37 passed（35.4s）；2026-12-15 多集群更新新增 `/kube/clusters` 路由用例后尚未重跑 |

> e2e 说明：`console.spec.ts` 默认 `test.skip`，仅在 `E2E_UI=1` 且 Chromium 已安装时执行；所有写操作使用专用 PostgreSQL 测试库/schema（`E2E_DATABASE_URL`，`e2e/playwright.config.ts`），不触碰生产数据。

## 2. 页面矩阵

| 路由 | 页面能力 | 主要 API | 权限 | 自动化覆盖 | 缺口 / P2 |
|---|---|---|---|---|---|
| `/login` | 飞书 OAuth 启动、开发登录、错误/过期提示 | `GET /api/auth/config`、`POST /api/auth/dev-login`、`GET /api/auth/lark/start` | 公开 | `App.test`（未登录跳转/登录页）、`console.spec`（未登录守卫 + 无 console 错误） | — |
| `/` 对话 | Agent 选择、发送/流式回复、停止/取消、会话新建/**重命名**/删除、撤销访问提示、空态文案 | `GET /api/agents`；`GET/POST /api/conversations`；`GET/PATCH/DELETE /api/conversations/{id}`；`POST /api/conversations/{id}/turns`；`POST /api/turns/{id}/cancel` | 成员（管理员额外看到受限 Agent） | `App.test`；`ConversationPanel.test`（重命名 5 例）；`AgentAccessPanel.test`（撤销提示/空态/无可用 Agent）；`console.spec`（发送/重命名/删除） | 重命名仅行内键盘（Enter 保存 / Esc 取消）；P2：双击标题、右键菜单、移动端长按。成员被撤销时的 banner/禁发是成员视角（管理员 ACL 放行），浏览器 e2e 不造 member 会话，由 `AgentAccessPanel.test` + Go chat 403 测试覆盖 |
| `/agents` | 列表、搜索、状态筛选、新增、编辑、刷新卡片、删除、**受限徽标** | `GET/POST /api/agents`；`PATCH/DELETE /api/agents/{id}`；`POST /api/agents/{id}/refresh` | 读取：成员；增删改：管理员 | `console.spec`（Agents 增删改 + 受限徽标）；受限徽标另有 `AgentAccessPanel.test` 覆盖 | — |
| `/agents/:id` | 概览/技能/接口/原始 Card/能力；MCP Servers 增删改、刷新缓存；**访问控制 tab**；**A2A CLI tab（管理员）：按 Agent 开关、Card/RPC URL、所需 scope 与命令示例** | `GET /api/agents/{id}`；`GET/POST /api/agents/{id}/mcp-servers`；`PATCH/DELETE /api/mcp-servers/{id}`；`POST /api/mcp-servers/{id}/refresh`；`GET/PUT /api/agents/{id}/access`；`GET/PUT /api/agents/{id}/a2a-cli` | 详情读取：成员；MCP/访问控制/A2A CLI：管理员 | `McpServersPanel.test`；`AgentAccessPanel.test`；`A2ACLIPanel.test`（开关请求、URL/命令展示、令牌占位、异常卡片提示）；`console.spec` 访问控制 tab | 入站 A2A 仅文本输入、仅 JSON-RPC；不提供 push/extended card（见 `docs/a2a-cli.md`） |
| `/kube/clusters` | 集群连接管理（管理员）：内置集群 + 外部集群列表；添加 config.yaml（解析 context、多选、可改名称、共用命名空间）或 API + Token（候选测试）；编辑名称/发现与写入命名空间、轮换凭据（必须先测试新凭据）；测试连接；内置或有关联的集群禁删；凭据只写不回显 | `GET/POST /api/kube/clusters`；`POST /api/kube/clusters/test`；`POST /api/kube/kubeconfig/preview`；`POST /api/kube/clusters/import-kubeconfig`；`GET/PATCH/DELETE /api/kube/clusters/{clusterId}`；`POST /api/kube/clusters/{clusterId}/test` | 管理员（AdminGate） | `KubeClustersPage.test`（列表/命名空间语义、Token 添加与候选测试、config.yaml 多 context 导入、Token/kubeconfig 轮换测试、删除保护）；`internal/kubecluster` 测试（加密、轮换、原子导入、删除） | kubeconfig 仅支持静态 Token/客户端证书子集；连接测试只验证可达性与凭据，不验证 CRD/命名空间 RBAC |
| `/kube` | Kube Admin 总览与关联（管理员）：集群选择器（`?cluster=`，单集群自动选中、多集群必须选择、过期 id 提示）、自动发现 kagent/agentgateway 候选、一键/确认关联、关联列表、同步/解除、不可用/只读提示；外部集群 Kagent Controller URL 需填写/确认 | `GET /api/kube/clusters/{clusterId}/overview`；`GET /api/kube/clusters/{clusterId}/discovery`；`GET/POST /api/kube/clusters/{clusterId}/associations`；`GET/PATCH/DELETE /api/kube/clusters/{clusterId}/associations/{kind}/{id}`；`POST /api/kube/clusters/{clusterId}/associations/{kind}/{id}/sync` | 管理员（AdminGate）；写操作另受该集群写入 allowlist + 目标集群 RBAC | `KubeAdminPage.test`（选择/切换重置/无集群/过期选择/不可用提示）；`KubeOverviewPage.test`（cluster 作用域关联、外部集群 Controller URL 确认）；`internal/kubeadmin` 测试 | 发现依赖目标集群凭据 RBAC；关联创建不探测 controller 网络可达性；旧无作用域 `/api/kube/*` 工作区仅兼容内置集群 |
| `/kube/associations/:kind/:id` | Kagent/Agentgateway 工作区：集群上下文、UI 只读信息、Agents、Models/Tools/Egress 或 Models/Routers/Rules/vMCP 资源编辑（spec JSON + dry-run 预览 + 接管/所有权）、kagent 定时任务（只读）、设置（外部集群可编辑 Hub 可达 Controller URL） | `/api/kube/clusters/{clusterId}/associations/*`；`/api/kube/clusters/{clusterId}/associations/{kind}/{id}/scheduled-runs`（仅 kagent，GET 只读）；`/api/kube/clusters/{clusterId}/catalog/{type}`；`/api/kube/clusters/{clusterId}/resources/{type}/*` | 管理员；写操作另受当前集群写入 allowlist + 目标集群 RBAC；定时任务读取仅受 controller gRPC/创建者权限约束 | `KubeAssociationPage.test`（集群上下文、外部 Controller URL 保存、只读提示、定时任务只读列表/错误提示）；`internal/kubeadmin` 测试（发现、关联、所有权、router parentRefs、跨集群隔离、定时任务只读与集群隔离）；`internal/kagent/scheduled` 测试（gRPC 分页/字段映射/错误分类） | 复杂 CR spec 使用受控字段的 JSON 输入，非表单化嵌套编辑器；跨集群关联 id 返回 404；kagent 定时任务只展示，配置在 Kagent UI |
| `/kube/config` | 当前集群写入命名空间内的 ConfigMap（key/value）与 Secret（只读 key 名称、只写值、增删/轮换）管理；空写入列表时只读且不查询 | `/api/kube/clusters/{clusterId}/configmaps*`；`/api/kube/clusters/{clusterId}/secrets*`（Secret 含 `/keys` 端点） | 管理员；仅当前集群 `write_namespaces` | `KubeConfigPage.test`（Secret 值不回显/不预填；空写入列表只读）；Go Secret 专项测试；`internal/kubeadmin` 集群隔离测试 | Secret 值在 Kubernetes API 层仍会传输，Hub 只解析 key 并丢弃值 |
| `/kube/mcp` | 当前集群写入命名空间内的 MCP Deployment + Service 预览/部署/更新/删除，env/Secret/ConfigMap 引用与文件挂载 | `/api/kube/mcp-templates`；`/api/kube/clusters/{clusterId}/mcp-services*`（scoped templates 别名也可用） | 管理员；仅当前集群写入 allowlist 的命名空间 | `KubeMcpPage.test`（必须先预览、cluster 作用域端点）；Go MCP 重建/引用/删除测试 | 不自动创建 HTTPRoute/vMCP/Agent 绑定，不提供日志/exec |
| `/lark` | 应用列表/添加/编辑（多 Agent、默认 Agent、品牌、`app_id`）/测试连接/**发送测试消息**/启用/停用/重启/配置清单 | `GET/POST /api/lark/apps`；`PATCH/DELETE /api/lark/apps/{id}`；`POST /api/lark/apps/{id}/{test,test-message,enable,disable,restart}` | 管理员（`AdminGate`） | `LarkAppDialog.test`（9 例）；`console.spec` 假应用编辑 + 绑定 Agent（PATCH body 含 `app_id`/`agent_ids`/`default_agent_id`）+ `test-message` 502 桩错误提示 | `/agents`、`/agent` 运行时属于飞书消息侧，浏览器 e2e 无法触达，由 `internal/lark` Go handler 测试覆盖；未绑定 `enable` 400 同样由 Go 测试覆盖 |
| `/credentials` | 创建令牌、一次性展示/复制、撤销、作用域说明 | `GET/POST /api/credentials`；`DELETE /api/credentials/{id}` | 成员（仅自己的令牌） | `TokenRevealDialog.test`（2 例）；`console.spec`（创建/一次性展示/撤销） | — |
| `/groups` | 用户组列表（成员数/引用 Agent 数/默认徽标）、新建/编辑（名称、描述、默认开关、成员选择）、表格内默认开关、删除（级联提示） | `GET/POST /api/groups`；`GET/PATCH/DELETE /api/groups/{id}`；`GET /api/users?q=` | 管理员（`AdminGate`） | `GroupsPage.test`（6 例：列表/默认徽标、新建含默认与成员、编辑保留成员、默认开关 PATCH、删除级联提示、重名 409）；`console.spec`（建组→加入 Agent 白名单→删除） | 成员选择为搜索式（无分页浏览）；默认组只影响新建用户，不回填 |
| `/users` | 用户列表（角色/状态/最近登录）、升/降角色、禁用/启用、本人保护、最后管理员保护 | `GET /api/users`；`PATCH /api/users/{id}` | 管理员（`AdminGate`） | `UsersPage.test`（5 例：渲染与本人保护、升角色、禁用确认、启用、最后管理员 400）；`hub.spec` 用户管理 API 用例 | 列表上限 500、无分页；不提供删除用户 |
| `/audit` | 动作/结果/操作者/日期筛选、分页、详情展开、CSV 导出 | `GET /api/audit`；`GET /api/audit/export.csv` | 管理员（`AdminGate`） | `AuditFilterBar.test`（2 例）；`console.spec`（筛选 + CSV href 携带筛选） | 筛选/分页未写入 URL 深链接（P2） |
| `/observability` | 时间范围预设、Agent/用户筛选、KPI、按 Agent/工具/用户聚合、事件表 | `GET /api/usage/summary`；`GET /api/usage/events` | 成员（服务端按权限过滤） | `console.spec`（预设切换 + 聚合区渲染） | 事件游标未写入 URL（P2） |
| `/settings` | 账号信息、版本与健康（`/healthz`、`/readyz`）、MCP 接入片段、**A2A CLI 接入说明（Card URL 模板/认证/scope）**、Grafana 地址（本地配置）、主题切换、快捷入口 | `GET /api/me`、`GET /healthz`、`GET /readyz` | 成员 | `SettingsPage.test`（身份字段）；`console.spec`（主题切换 + 健康区） | Grafana 基础地址仅存浏览器本地，缺服务端下发（P2） |
| `/404`（未匹配路由） | 未匹配地址回退页、返回对话 | — | 公开 | `console.spec` 路由矩阵 | — |

## 3. 审计动作标签覆盖

后端契约 `internal/audit/contract.go` 共 54 个 action；前端 `web/src/lib/labels.ts` 的 `AUDIT_ACTION_OPTIONS` 已全部覆盖，审计页筛选下拉与列表标签复用同一份映射。

| Action | 前端标签 | 触发入口 |
|---|---|---|
| `auth.login.start` | 登录发起 | `/login` 飞书 OAuth 启动 |
| `auth.login.success` / `auth.login.failure` | 登录成功 / 登录失败 | 飞书回调 |
| `auth.logout` | 退出登录 | 顶栏用户菜单 |
| `auth.admin.bootstrap` | 管理员初始化 | 首次管理员引导 |
| `credential.create` / `credential.revoke` | 创建访问令牌 / 撤销访问令牌 | `/credentials` |
| `agent.create` / `agent.update` / `agent.delete` | 新增/更新/删除 Agent | `/agents` 与 `/agents/:id` |
| `agent.refresh` | 刷新 Agent 卡片 | Agents 列表/详情“刷新卡片” |
| `agent_source.create` / `update` / `delete` / `sync` | 新建/更新/删除/同步 Kagent 关联 | `/kube`（旧 `/api/kagent` 仅绑定内置集群） |
| `kube.cluster.create` / `update` / `delete` / `test` | 新建/更新/删除/测试集群连接 | `/kube/clusters` |
| `kube.association.create` / `update` / `delete` / `sync` | 新建/更新/解除/同步 Kube 关联 | `/kube`、`/kube/associations/:kind/:id` |
| `kube.resource.preview` / `apply` / `adopt` / `delete` | 校验/写入/接管/删除 Kube 资源 | `/kube/associations/:kind/:id` |
| `kube.configmap.create` / `update` / `delete` | 新建/更新/删除 ConfigMap | `/kube/config` |
| `kube.secret.create` / `update` / `delete` | 新建/更新/删除 Secret | `/kube/config` |
| `kube.mcp.deploy` / `update` / `delete` | 部署/更新/删除 MCP 服务 | `/kube/mcp` |
| `agent.access.update` | 更新 Agent 访问控制 | `/agents/:id` → 访问控制 tab |
| `agent.a2a_cli.update` | 更新 A2A CLI 接入 | `/agents/:id` → A2A CLI tab |
| `group.create` / `update` / `delete` | 新建/更新/删除用户组 | `/groups` |
| `user.role.update` / `user.status.update` | 修改用户角色 / 启用或禁用用户 | `/users` |
| `lark_app.create` / `update` / `delete` | 新建/更新/删除飞书应用 | `/lark` |
| `lark_app.enable` / `disable` / `test` | 启用/停用/测试飞书应用 | `/lark` 配置清单 |
| `mcp.authenticate.success` / `failure` | MCP 认证成功 / 失败 | `/mcp` |
| `mcp.tool.call` | MCP 工具调用 | `/mcp` |
| `lark.bot.message` | 飞书机器人消息 | 飞书消息入口 |
| `lark.card.error` | 飞书卡片错误 | 飞书卡片渲染 |

## 4. 自动化覆盖清单

### Vitest（15 文件 / 77 用例）

| 文件 | 用例 | 覆盖点 |
|---|---|---|
| `src/App.test.tsx` | 2 | 未登录重定向、登录页、登录后外壳与空态 |
| `src/components/lark/LarkAppDialog.test.tsx` | 9 | `app_id` 回传、改 App ID 无 Secret 拦截、多 Agent/默认序列化、测试消息成功/失败、服务端 `webhook_url`、未绑定禁用启用 |
| `src/components/agents/AgentAccessPanel.test.tsx` | 10 | 访问模式保存（含四个数组的请求体）、黑白名单互斥、组白/黑名单分配与移动、组目录无匹配提示、管理员放行/黑名单优先文案、切换 Agent 重置、身份标签、受限徽标、撤销会话提示与禁用发送、无可用 Agent 文案 |
| `src/components/chat/ConversationPanel.test.tsx` | 5 | 行内重命名（Enter/Esc/空标题）、ChatPage PATCH + 列表/详情刷新、失败 toast |
| `src/components/agents/McpServersPanel.test.tsx` | 2 | 编辑名称/URL/enabled、Headers 留空保留、Headers 覆盖 |
| `src/components/audit/AuditFilterBar.test.tsx` | 2 | 筛选草稿与统一应用、重置 |
| `src/components/credentials/TokenRevealDialog.test.tsx` | 2 | 一次性令牌展示/复制、列表不回显 |
| `src/lib/schemas.test.ts` | 4 | 用户组列表/详情的兼容解析、带组条目的 ACL、缺省字段默认值 |
| `src/pages/GroupsPage.test.tsx` | 6 | 列表与默认徽标、新建（默认 + 成员）、编辑保留成员、表格默认开关、删除级联提示、重名 409 |
| `src/pages/UsersPage.test.tsx` | 5 | 角色/状态渲染与本人保护、升角色、禁用确认、启用、最后管理员 400 |
| `src/lib/{api,audit,sse}.test.ts` | 9 / 4 / 11 | 请求信封与错误、审计查询串、SSE 解析 |

### Playwright（`e2e/tests/console.spec.ts`，`E2E_UI=1`）

| 用例 | 覆盖 |
|---|---|
| 路由矩阵无页面错误 | `/`、`/agents`、`/agents/:id`、`/lark`、`/credentials`、`/groups`、`/users`、`/audit`、`/observability`、`/settings`、`/404` 逐路由断言无 `pageerror` / `console.error` |
| 未登录守卫 | `/login` 渲染、访问受保护路由跳转 `/login` |
| Agents 增删改 | UI 创建 → 编辑名称 → 删除，均校验列表变化 |
| Chat 发送/重命名/删除 | 发送消息收到 echo、行内重命名（PATCH）、删除会话 |
| 访问控制 | Agent 详情 →「访问控制」tab → 切 `restricted` → 搜索并加入当前管理员 → `PUT /api/agents/{id}/access` 200 + toast；后台恢复 `open` 保持夹具干净；返回 Agents 列表断言「受限」徽标 |
| 用户组生命周期 | `/groups` 建组（默认开关 + 成员）→ Agent 访问控制把组加入白名单（`PUT …/access` 含 `allow_group_ids`）→ 回 `/groups` 删除（确认框显示 `1 个 Agent` 级联提示）→ 恢复 Agent `open` |
| 飞书假应用编辑 + 绑定 | API 创建 `enabled:false` 假应用 → UI 编辑改名并勾选绑定 Agent → PATCH 200 + toast，请求体含 `app_id`、`agent_ids`、`default_agent_id` |
| 飞书测试消息错误 | `page.route` 桩 `test-message` 返回 502 → 断言界面展示后端 `message` |
| 凭证 | 创建令牌、一次性展示 `ahub_…`、撤销后消失 |
| 审计 | 按 `agent.create` 过滤、CSV 链接携带筛选参数 |
| 可观测 / 设置 | 时间范围预设切换、主题深色切换与健康区渲染 |

## 5. 已知缺口 / TODO（P2）

默认组的自动授权在浏览器 e2e 中用一次 dev 登录验证「新用户 → 默认组成员」；成员视角的 Agent 403 仍由 Go service/handler 测试与 Vitest 覆盖（管理员会话绕过 ACL）。


1. ~~ACL e2e 断言~~ **已补（T9b）**：访问控制 tab 保存 `PUT /api/agents/{id}/access` 200 + toast、Agents 列表「受限」徽标已加入 `console.spec`。成员访问受限 Agent 的 403 空态、撤销后 Chat 提示/禁发属成员视角（管理员放行），由 `AgentAccessPanel.test`（Vitest）+ Go chat/MCP 403 测试覆盖，不再造 member 浏览器会话。
2. ~~飞书多 Agent e2e~~ **已补（T9b）**：`agent_ids` PATCH 往返、绑定 Agent、`test-message` 502 错误提示已加入 `console.spec`。`/agents`、`/agent` 命令与未绑定 `enable` 400 在飞书消息侧，由 `internal/lark` Go handler 测试覆盖，浏览器 E2E 不可达。
3. ~~完整 e2e 待执行~~ **已完成**：`make web` + `cd e2e && E2E_UI=1 pnpm test` → **37 passed (35.4s)**。首跑捕获 CSP 内联脚本错误（已改为 `/theme-boot.js`），另修正 toast/审计标签定位歧义；全量结果见 `docs/verification.md` 的 T10 收尾节。
4. **MCP Headers 显式清空**：当前“留空 = 保留”，无法清空已配置 Headers；后续可加“清除 Headers”开关。
5. **会话重命名交互**：仅行内 Enter/Esc；未提供双击/右键/移动端长按入口。
6. **筛选状态不可分享**：`/audit` 与 `/observability` 的筛选/游标未写入 URL，刷新后丢失。
7. **Grafana 基础地址**：仅浏览器本地存储，缺少服务端配置端点；`VITE_GRAFANA_BASE_URL` 需构建期注入。
8. **用户管理页**：按实施计划第 7 节不做角色修改 UI，仅 ACL 用户选择器。
9. **不做**：生产部署、域名/证书变更、A2A 入站 ACL、飞书 OAuth 登录/租户白名单改造。
