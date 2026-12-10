# 飞书应用保存修复、飞书多 Agent 绑定、Agent 用户黑白名单与全页面功能核验实施计划

> 执行方式：Agent Teams 分任务并行/串行；每个任务先写失败测试，再实现，再验证并独立提交。

**Goal:** 修复「编辑飞书应用→直接保存」报 `json: unknown field "app_id"` 的缺陷；让飞书应用必须绑定一个或多个 Agent 才能使用并支持 `/agents`、`/agent` 切换；为每个 Agent 增加用户级黑白名单并在 Web、飞书、MCP 三入口统一生效；同时对控制台全部页面做功能核验并补齐已知缺口。

**Architecture:** Go 单体制 `cmd/server` + `internal/*` + 嵌入式 React 控制台。新增迁移 `0002`：`agents.access_mode`、`agent_access_entries`、`lark_apps.agent_ids_json`。飞书绑定沿用 `api_tokens.agent_ids_json` 的 JSON 数组惯例；ACL 使用关系表（外键级联、按用户过滤）。访问检查统一由 `agents.Service` 提供，chat / lark / mcp 各定义窄接口，`cmd/server/main.go` 注入同一实现，管理员统一放行。

**Tech Stack:** Go 1.27、SQLite（modernc.org/sqlite，WAL）、net/http、Lark OAPI SDK、React 19 + TypeScript + TanStack Query + zod、Vitest、Playwright。

---

## 0. 根因与已确认语义

### 0.1 `app_id` 报错根因

1. `web/src/components/lark/LarkAppDialog.tsx` 新增/编辑共用 body，始终包含 `app_id`。
2. `internal/lark/dto.go` 的 `updateAppRequest` 没有 `AppID` 字段。
3. `internal/httpx/httpx.go` 的 `DecodeJSON` 使用 `DisallowUnknownFields()`，返回 `请求体格式错误: json: unknown field "app_id"`。
4. `internal/db/lark_apps.go` 的 `LarkAppRepo.Update` SQL 也没有更新 `app_id`。

修复必须同时覆盖 DTO、服务校验、仓储 SQL，并补「前端真实 body 打 PATCH」的回归测试。

### 0.2 产品语义

| 主题 | 决定 |
|---|---|
| ACL 模型 | 每个 Agent 显式 `access_mode`：`open`（全员可用，黑名单例外）/ `restricted`（仅白名单可用）；黑名单始终优先 |
| ACL 范围 | Web 对话、飞书机器人、MCP 网关统一生效；管理员始终放行 |
| 飞书绑定 | 必须绑定 Agent 才能使用；一个应用可绑定多个 Agent；`/agents` 列出、`/agent` 切换；未绑定不启动、不回复业务消息 |

### 0.3 要移除的旧行为

- `internal/lark/handler.go` 的 `resolveAgent` 在应用未绑定 `default_agent_id` 时回退全局默认 Agent；`/agents`、`/agent` 也列全部 Agent。全部移除。
- `README.md` 的「no per-agent ACL beyond token allowlists」改写。
- 飞书页面补齐「发送测试消息」。
- 会话重命名、MCP Server 编辑后端已有接口但页面无入口，补齐。

---

## Global Constraints

- 统一响应包络 `{code,data,message,trace_id}`，错误走 `apperr`。
- 请求体继续用 `httpx.DecodeJSON`（严格未知字段）；新增前端字段必须同步后端 DTO 与契约测试。
- 密钥只以 `*_enc` 落库；响应用 `has_*`；日志/审计不得出现明文 Secret。
- 角色只有 `admin` / `member`；管理写接口必须 `auth.RequireAdmin`；不改 CSRF。
- 数据库只通过 `migrations/*.sql` 演进；编号 `0002`；不改 `0001`，不做破坏性删列。
- UI 中文、现有组件风格；不引入新 UI 框架。
- 每任务 TDD：失败测试 → 实现 → 通过 → 提交。提交前缀：`fix(lark):`、`feat(agents):`、`feat(lark):`、`feat(web):`、`test(e2e):`、`docs:`。
- 不做生产部署。
- 交付前：`go test -race ./...`、`make web-check`、`make web`、`cd e2e && pnpm test`、`E2E_UI=1 pnpm test` 全绿；`/usr/local/bin/ocr` Error/Warning 清零或闭环。

## Review Focus

1. 编辑时 App ID 未改、Secret 留空必须正常保存；App ID 改了、Secret 留空必须 400；改了并带新 Secret 必须落库并重启连接。
2. 未绑定 / 绑定被删空的飞书应用绝不回退全局默认 Agent；启用状态与运行状态区分并显示错误。
3. ACL 管理员放行、黑名单优先、同一用户同在两份名单、用户被删除后的残留权限，必须有确定行为与测试。
4. 飞书机器人 JIT 用户与 OAuth 用户按同一 `open_id` 落到同一 `users.id`；ACL 对该 ID 生效。
5. 绑定变更与运行中消息的竞争：每聊绑定指向已移除/已禁用的 Agent 时必须忽略并回退。

---

## 1. 文件结构

**新增**
- `migrations/0002_agent_access_and_lark_bindings.sql`
- `internal/db/agent_access.go`、`internal/db/agent_access_test.go`
- `web/src/components/agents/AgentAccessPanel.tsx`、`AgentAccessPanel.test.tsx`
- `web/src/components/lark/LarkTestMessageDialog.tsx`、`LarkAppDialog.test.tsx`
- `web/src/hooks/use-users.ts`
- `e2e/tests/console.spec.ts`
- `docs/page-audit.md`
- `docs/superpowers/plans/2026-12-10-lark-app-acl-page-audit.md`（本文件）

**修改**
- `internal/lark/{dto,service,manager,handler,lark}.go` + 测试
- `internal/db/lark_apps.go`、`internal/agents/{service,handlers,dto,repo}.go` + 测试
- `internal/chat/{service,conversations}.go`、`internal/mcp/{gateway,core}.go` + 测试
- `internal/auth/{handlers,service}.go`、`internal/audit/contract.go`
- `cmd/server/main.go`
- `web/src/pages/{LarkAppsPage,AgentDetailPage,AgentsPage,ChatPage}.tsx`
- `web/src/components/lark/{LarkAppDialog,LarkSetupChecklist}.tsx`
- `web/src/components/chat/ConversationPanel.tsx`、`web/src/components/agents/McpServersPanel.tsx`
- `web/src/lib/{schemas,labels,query-keys,audit}.ts`
- `docs/{api-contract,lark-setup,verification}.md`、`README.md`、`e2e/README.md`、`e2e/tests/hub.spec.ts`

---

## 2. 任务

### T1 飞书应用 PATCH `app_id`（P0）

- `internal/lark/dto.go`：`updateAppRequest` 增加 `AppID *string`。
- 规则：App ID 非空且变化 → 同请求必须带非空 `app_secret`，否则 `apperr.Invalid("修改 App ID 时需同时填写新的 App Secret")`；未变忽略。
- `internal/lark/service.go` `handleUpdate` 处理 `AppID`，审计记 `app_id_changed: true`（新旧 ID，不记 secret）。
- `internal/db/lark_apps.go` `Update` SQL 增加 `app_id = ?`，唯一冲突仍映射 409「该 App ID 已存在」。
- 测试：`internal/lark/service_test.go` 前端真实 body → 200；改 ID 无 secret → 400；改 ID 带 secret → 落库。
- 提交：`fix(lark): accept and persist app_id on app update`

### T2 迁移与持久层

- `migrations/0002_agent_access_and_lark_bindings.sql`：
```sql
ALTER TABLE agents ADD COLUMN access_mode TEXT NOT NULL DEFAULT 'open'
    CHECK (access_mode IN ('open','restricted'));
CREATE TABLE agent_access_entries (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    effect TEXT NOT NULL CHECK (effect IN ('allow','deny')),
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (agent_id, user_id, effect)
);
CREATE INDEX idx_agent_access_user ON agent_access_entries(user_id, agent_id);
ALTER TABLE lark_apps ADD COLUMN agent_ids_json TEXT NOT NULL DEFAULT '[]';
```
- `internal/domain/entities.go`：`Agent.AccessMode`、`LarkApp.AgentIDsJSON json:"-"`、常量 `AgentAccessOpen/Restricted/Allow/Deny`、`AgentAccessEntry`、`UserBrief`、`Brief(u User)`。
- `internal/db/agent_access.go`：
```go
func ListAgentAccess(ctx, q DBTX, agentID) (mode string, entries []domain.AgentAccessEntry, err error)
func ListAgentAccessForAgents(ctx, q DBTX, agentIDs []string) (map[string][]domain.AgentAccessEntry, error)
func ReplaceAgentAccess(ctx, sqlDB *sql.DB, agentID, mode string, entries []domain.AgentAccessEntry) error
```
- `internal/agents/repo.go`：`agentColumns` 增加 `access_mode`，`scanAgent` 对应。
- `internal/db/lark_apps.go`：列/scan/insert/update 增加 `agent_ids_json`。
- 测试：往返、迁移幂等、级联删除、`agent_ids_json` 往返。
- 提交：`feat(db): add agent access mode and lark multi-agent bindings`

### T3 Agent ACL 服务与 API

- `internal/agents/service.go`：
```go
type AccessInput struct { Mode string `json:"mode"`; Allow []string `json:"allow_user_ids"`; Deny []string `json:"deny_user_ids"` }
type AccessView struct { Mode string `json:"mode"`; Allow []domain.UserBrief `json:"allow"`; Deny []domain.UserBrief `json:"deny"` }
func (s *Service) AccessPolicy(ctx, agentID) (AccessView, error)
func (s *Service) SetAccess(ctx, actor Actor, agentID string, in AccessInput) error
func (s *Service) CanUseAgent(ctx, userID, agentID string) (bool, error)
func (s *Service) FilterAllowed(ctx, userID string, agents []domain.Agent) ([]domain.Agent, error)
```
- 语义：管理员（role=admin 且 status=active）允许；用户不存在/非 active 拒绝；open 仅 deny 拒绝；restricted 需 allow 且 deny 优先。
- 校验：mode 必须 open|restricted；allow/deny ≤500、trim/去重、用户必须存在；同一用户同在两名单 → 400「同一用户不能同时出现在白名单和黑名单中」。
- 审计：`audit.ActionAgentAccessUpdate`（target_type=agent，detail 含 mode/counts/user ids）。
- 路由：`GET /api/agents` 成员过滤+`access_mode`；`GET /api/agents/{id}` 成员无权限 403「无权访问该 Agent」；`GET/PUT /api/agents/{id}/access` admin；`GET /api/users?q=&limit=` admin（默认 200、最大 500）。
- 提交：`feat(agents): add per-agent user allow and deny lists`

### T4 Web 对话与 MCP 强制 ACL

- `internal/chat/service.go`：`Deps.Access AgentAccess`；`CreateConversation` 与 `begin`（写消息前）检查；拒绝 `apperr.Forbidden("无权使用该 Agent，请联系管理员授权")`。
- `internal/mcp/gateway.go`：`Options.Access`；`allowedAgents` = token ∩ 用户 ACL；`internal/mcp/core.go` 四个工具统一 `ensureAgentAccess`，错误「无权访问该 Agent（用户未被授权）」；上游工具继承。
- `cmd/server/main.go` 注入同一个 `agentSvc`。
- `Access == nil` 保持旧行为。
- 提交：`feat(chat,mcp): enforce agent user access`

### T5 飞书多 Agent 绑定（服务/管理器/状态）

- `internal/lark/lark.go`：
```go
func BoundAgentIDs(app domain.LarkApp) []string // agent_ids_json 为空时回退 [DefaultAgentID]（仅旧数据兼容）
func SetBoundAgentIDs(app *domain.LarkApp, ids []string)
var ErrNoBoundAgent
```
- DTO 请求：`AgentIDs *[]string json:"agent_ids"`；响应新增 `AgentIDs []string`、`Agents []LarkAppAgentDTO{ID,Name,Missing}`、`WebhookURL`（`cfg.PublicBaseURL + "/api/lark/events/" + app_id`）。
- 校验：agent_ids trim/去重/≤50、必须存在（400「agent_ids 包含不存在的 Agent」）；default_agent_id 必须在集合内（400「default_agent_id 必须包含在 agent_ids 中」）；集合非空且未给默认取第一个；显式 enabled:true 且集合为空 → 400「启用前请先绑定至少一个 Agent」；enable 同样。
- manager：`startApp` 未绑定 → `persistStatus(error,"未绑定 Agent，机器人不会启动")` 且不建连；DTO 状态覆盖未绑定/绑定全部失效。
- 提交：`feat(lark): require and support multiple bound agents`

### T6 飞书运行时 ACL + 命令

- `HandlerOptions.Access AgentAccess`；`resolveAgent(ctx, app, chatID, user)`。
- 顺序：bound 空→ErrNoBoundAgent；available=bound∩存在∩ACL 空→ErrNoAgentAccess；每聊绑定→默认→第一个。
- `/agents` 只列 available；`/agent` 只在 available；未绑定/无权限明确文案；移除全局默认回退（原测试反转为不回退）。
- 提交：`feat(lark): resolve bound agents with user access control`

### T7 前端飞书页

- `LarkAppDialog.tsx`：`agentIds[]`、`defaultAgentId`、`brand`；编辑 body 含 `app_id`；App ID 改动 + Secret 空 → 字段错误且不请求；`agent_ids` 始终发送（清空发 `[]`）；`default_agent_id` 非空时发送。
- 可搜索多选 Agent；默认 Agent 只能从已选集合选；未绑定提示；卡片显示绑定 Agent 与警告；`status=error` 显示 detail。
- `LarkTestMessageDialog.tsx`：chat_id → `POST /test-message`；成功显示 message_id，失败显示后端 message；入口在配置清单第 4 步。
- `webhook_url` 用服务端 DTO；品牌选择飞书/Lark；未绑定时启用按钮禁用。
- 测试 `LarkAppDialog.test.tsx`。
- 提交：`feat(web): edit lark apps with multi-agent bindings`

### T8 前端 Agent 访问控制

- 新增 `AgentAccessPanel.tsx`、`use-users.ts`、`AgentAccessPanel.test.tsx`。
- `AgentDetailPage` 增加 admin tab「访问控制」；模式单选；白/黑名单用户搜索/添加/移除，加入一方自动移出另一方；说明管理员放行、黑名单优先。
- `AgentsPage` 显示「受限」Badge；`ChatPage` 对被撤销 Agent 的会话显示提示并禁用发送；无可用 Agent 文案更新。
- 提交：`feat(web): manage agent user access and surface denials`

### T9 全页面核验与缺口

- 页面矩阵：`/login`、`/`、`/agents`、`/agents/:id`、`/lark`、`/credentials`、`/audit`、`/observability`、`/settings`、`/404`。
- Playwright `e2e/tests/console.spec.ts`：逐路由无 `pageerror`/`console.error`；Agents 增删改；Chat 发送/重命名/删除；Lark 假应用编辑保存（PATCH 200+toast）、访问控制、测试消息（route 桩错误）；凭证；审计；可观测；设置。
- 补齐会话重命名（`ConversationPanel`/`ChatPage`）与 MCP Server 编辑（`McpServersPanel`）；审计标签加 `agent.access.update`。
- 结果写 `docs/page-audit.md`。
- 提交：`test(e2e): cover every console page and close gaps`

### T10 契约、文档、回归与交付

- 更新 `docs/api-contract.md`、`docs/lark-setup.md`、`docs/verification.md`、`README.md`、`e2e/README.md`。
- `e2e/tests/hub.spec.ts`：创建 `enabled:false` 假应用；前端真实 body PATCH 200；写入绑定；未绑定 enable 400；审计出现 `agent.access.update`。
- 验收命令：`go test -race ./...`、`make web-check`、`make web`、`cd e2e && pnpm test`、`E2E_UI=1 pnpm test`、`make build`；`ocr` 清零。
- 提交：`docs: document lark bindings and agent access control`

---

## 3. API 变更汇总

| 接口/结构 | 变化 |
|---|---|
| `PATCH /api/lark/apps/{id}` | 新增 `app_id`（需配新 secret）、`agent_ids` |
| `GET /api/lark/apps` | 新增 `agent_ids`、`agents`（{id,name,missing}）、`webhook_url`；未绑定/失效状态 error |
| `POST /api/lark/apps` | 支持 `agent_ids`、`brand` |
| `POST /api/lark/apps/{id}/enable` | 未绑定 → 400 |
| `GET /api/agents` | 成员按 ACL 过滤；新增 `access_mode` |
| `GET /api/agents/{id}` | 成员无权限 → 403 |
| `GET/PUT /api/agents/{id}/access` | 新增，admin |
| `GET /api/users` | 新增，admin |
| 会话/轮次 | ACL 拒绝 403，不落消息/轮次 |
| `/mcp` | 核心工具叠加用户 ACL |
| 飞书消息 | 绑定集合 ∩ ACL；未绑定/无权限明确文案，不回退全局默认 |
| SQLite | agents.access_mode、agent_access_entries、lark_apps.agent_ids_json |

## 4. 边界

| 场景 | 期望 |
|---|---|
| App ID 未变、Secret 空 | 正常保存 |
| App ID 改、Secret 空 | 400 提示新 Secret |
| App ID 重复 | 409 |
| enabled 但未绑定 | 不启动；状态 error；webhook 回复绑定提示 |
| 绑定 Agent 被删 | 过滤；全没 → error 提示重新绑定 |
| 默认被 deny、其他绑定允许 | 用第一个允许的 |
| 所有绑定无权限 | 无权限提示，不调 runner |
| 每聊绑定已移除 | 忽略并回退 |
| 同用户同在两名单 | 400；黑名单优先 |
| admin 被 deny | 仍允许 |
| 用户删除/禁用 | 级联删除/拒绝 |
| 成员访问受限 Agent | 列表不出现；详情/聊天/MCP 403/IsError |
| 旧会话所属 Agent 被撤销 | 历史可读；新 turn 403；Web 提示禁发 |

## 5. 验收

1. 截图路径保存成功（200、toast、无 unknown field）。
2. 飞书多 Agent 绑定生效；未绑定不可用；不回退全局默认。
3. ACL 三入口一致；管理员放行；黑名单优先；审计有记录。
4. 全部页面无 console error；矩阵可复验。
5. 全量测试/构建/ocr 通过。

## 6. 发布注意

- `make web` 重建 `internal/webui/dist`（未跟踪，部署需重建）。
- 迁移 0002 只增列/增表；回滚旧二进制 ACL 不生效。
- 线上飞书应用很可能未绑定（截图「不绑定」）。发布前用旧 API `PATCH /api/lark/apps/{id}` body `{"default_agent_id":"ag_..."}` 预绑定，或发布后立即在新 UI 绑定，否则机器人不启动。
- 顺序：备份 SQLite → 构建含新 web 的镜像 → 预绑定旧应用 → 启动 → 验证 `/lark` → 再启用多 Agent。

## 7. 不做

- 不做用户管理页/角色修改 UI（只做 ACL 用户选择器）。
- 不做复杂策略、A2A 入站 ACL。
- 不改飞书 OAuth 登录/租户白名单。
- 不做生产部署、域名/证书变更。
- 不引入新前端框架。
