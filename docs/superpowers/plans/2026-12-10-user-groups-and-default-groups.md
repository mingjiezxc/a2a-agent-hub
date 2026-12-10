# 用户组管理、默认组自动授权与按组访问控制实施计划

> **执行方式**：任务级 TDD（先写失败测试、再实现、每任务独立提交）。门禁含 Go（PostgreSQL 测试 DSN）、Web（lint/typecheck/vitest）、E2E（Playwright）与 `ocr` 评审。

**目标：** 新增「用户组」与「用户」管理；Agent 黑白名单从「仅按人」扩展为「组 + 个人」联合判定；支持把组标记为**默认组**，使飞书新用户首次登录/首次会话即自动入组，从而直接获得该组所在的 Agent 授权。

**架构：** 新增 `user_groups`（含 `is_default`）/ `user_group_members` / `agent_group_access_entries` 三张表；ACL 判定仍集中在 `internal/agents.Service.CanUseAgent` / `FilterAllowed`，只把读取换成「用户条目 ∪ 组条目（按成员展开）」的统一 effect 查询，chat / lark / mcp 三入口零改动。组 CRUD 放新包 `internal/groups`；用户管理挂在既有 `internal/auth`；默认组自动加入由 `db.UpsertUser` 报告 `created`，`auth.Service` 的三个 upsert 方法在新建用户时执行。

## 已确认的产品决策

| 决策 | 取值 |
|---|---|
| ACL 模型 | 组 + 个人混合：保留按人条目，新增组条目；并集判定，**任一处 deny 即拒绝**；现网数据零迁移成本 |
| 本次范围 | 用户组 + 用户管理 + 默认组自动加入 |
| 组管理入口 | 侧边栏 `/groups`（管理员）；Agent 访问控制 tab 只做组选择 |
| 默认组配置 | 组上的开关 `user_groups.is_default`（可多个），在 `/groups` 页面切换；不引入环境变量 |
| 默认组生效 | 仅在用户行被创建时（OAuth 首次登录 / 机器人首次会话 / dev 登录）加入；不回填已有用户；被移出后再次登录不会重加 |
| 默认组与授权 | 入组只产生成员关系；新用户能否使用某 Agent 取决于该组是否已在该 Agent 的 `allow` 名单 |
| 组删除 | 级联移除其在所有 Agent 的名单条目；UI 用 `agent_count` 告知 |
| 管理员豁免 | `role=admin 且 status=active` 始终放行，即使在黑名单组 |

## 判定语义

```
admin(active)                      -> allow
user 不存在 / status != active      -> deny
deny  = (kind=user, subject=该用户) 或 (kind=group, subject ∈ 该用户的组) 且 effect=deny
allow = 同一条件且 effect=allow
否则 deny ? false : (allow ? true : mode == open)
```

## 数据模型

SQLite `migrations/0004_user_groups.sql`（PG `migrations/postgres/0002_user_groups.sql` 同构，时间列 BIGINT，布尔沿用 INTEGER 0/1，唯一索引用 `lower(name)`）：

```sql
CREATE TABLE user_groups (
    id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
    is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0,1)),
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_user_groups_name ON user_groups(name COLLATE NOCASE);

CREATE TABLE user_group_members (
    group_id TEXT NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL, PRIMARY KEY (group_id, user_id)
);
CREATE INDEX idx_user_group_members_user ON user_group_members(user_id, group_id);

CREATE TABLE agent_group_access_entries (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    group_id TEXT NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
    effect TEXT NOT NULL CHECK (effect IN ('allow','deny')),
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL, PRIMARY KEY (agent_id, group_id, effect)
);
CREATE INDEX idx_agent_group_access_group ON agent_group_access_entries(group_id, agent_id);
```

## API

| Method | Path | 权限 | 说明 |
|---|---|---|---|
| GET | `/api/groups` | admin | `{items:[GroupView]}`，name 升序 |
| POST | `/api/groups` | admin | `{name, description?, is_default?, member_ids?}` → 201 |
| GET | `/api/groups/{id}` | admin | `GroupView`（含 `members`） |
| PATCH | `/api/groups/{id}` | admin | `{name?, description?, is_default?, member_ids?}`，`member_ids` 出现即整体替换 |
| DELETE | `/api/groups/{id}` | admin | `{deleted:true, agents_affected:N}` |
| PATCH | `/api/users/{id}` | admin | `{role?, status?}` → UserBrief |
| GET/PUT | `/api/agents/{id}/access` | admin | 增加 `allow_groups`/`deny_groups` 与 `allow_group_ids`/`deny_group_ids` |

`GroupView`：`{id, name, description, is_default, member_count, agent_count, members?, created_at, updated_at}`。

审计动作：`group.create` / `group.update` / `group.delete` / `user.role.update` / `user.status.update`。自动入组不单独审计（登录已记 `auth.login.success`，自动加入的成员行 `created_by IS NULL`）。

## 任务清单

1. **T1** 迁移 0004/PG 0002 + 领域类型 + `migrate_tool` 新表与缺失源表容错 + 双方言 schema 测试。
2. **T2** `internal/db/user_groups.go`：组 CRUD、成员、`ListUserGroupIDs`、`JoinDefaultGroups`（PG + SQLite 测试）。
3. **T3** ACL 存储层：`AccessEffect`、`ListAgentAccessEffects(ForAgents)`、`ListAgentGroupAccess`、`ReplaceAgentAccess`（含组条目）。
4. **T4** `agents.Service`：`accessFacts.allowed`、`CanUseAgent`/`FilterAllowed` 接入组、`AccessPolicy`/`SetAccess` 组字段与校验、审计。
5. **T5** `internal/groups` 服务与路由（`is_default` 支持），`cmd/server` 接线。
6. **T6** `internal/auth` 用户管理 API（角色/状态、自保护、最后管理员保护、禁用踢会话）。
7. **T7** `db.UpsertUser` 返回 `created`，三个 upsert 方法在新建时 `JoinDefaultGroups`（失败告警不阻断）。
8. **T8** 前端数据层：group schemas、query keys、审计标签、`use-groups`、`useUserDirectoryQuery`。
9. **T9** `/groups` 页面与弹窗（含默认组开关）。
10. **T10** `/users` 页面（角色/启用禁用）。
11. **T11** 访问控制面板接入组（含 `console.spec` 断言同步）。
12. **T12** E2E：组 CRUD 驱动 ACL、默认组自动授权闭环、用户管理、console 路由。
13. **T13** 文档：`docs/api-contract.md`、`README.md`、`docs/page-audit.md`。
14. **T14** 全量门禁 + `ocr` 评审 + `docs/verification.md` 证据。

## 边界与失败模式

- 删除组 → 级联移除 ACL 条目；`agents_affected` 明示；默认组删除后新用户不再加入。
- 删除用户 → 成员行与个人 ACL 条目级联删除。
- 同名组大小写变体 → 409（SQLite `NOCASE` / PG `lower(name)` 各测）。
- `restricted` 且白名单为空 → 仅管理员可用。
- 同一组同时进两名单 → 400；个人 allow + 所在组 deny → 拒绝（deny 优先，不是配置冲突）。
- `PUT access` 缺组字段 → 清空组条目（整策略替换，前后端同版本发布）。
- 禁用用户 → 既有会话立即失效 + 显式 `RevokeUserSessions`。
- 取消自己管理员 / 禁用自己 / 移除最后启用管理员 → 400。
- 默认组加入失败只记 warn（`UpsertUser` 的重试逻辑不能放进调用侧事务，PG abort 语义会破坏它）。
- 默认组成员数可超 500（上限只约束手工请求体）。
- 旧 SQLite 快照跑迁移工具：源表缺失记 0 行并告警。

## 验证门禁

1. `gofmt -l` 无输出、`go vet ./...` 干净。
2. `TEST_DATABASE_URL="$(genc dec - < .deploy/pg_test_dsn.genc)" go test -race ./...`。
3. `pnpm -C web lint && pnpm -C web typecheck && pnpm -C web test`。
4. `make web` 后 `E2E_DATABASE_URL="$(genc dec - < ../.deploy/pg_e2e_dsn.genc)" E2E_UI=1 pnpm test`。
5. `/usr/local/bin/ocr` Error/Warning 清零或闭环说明。

## 假设 / 不做 / 回滚风险

- 假设：单二进制内嵌前端同版本发布；用户目录 ≤ 500 不分页；组成员扁平、不支持嵌套或部门同步。
- 不做：`DEFAULT_GROUP_IDS` 环境变量、飞书部门同步、已有用户回填默认组、组内个人例外可视化。
- 回滚风险：新表是纯增量，但旧二进制看不到组条目 —— 组黑名单会「拒绝变放行」、`restricted` 的组白名单会「放行变仅管理员」；回滚前应把受影响 Agent 改回 `open` 并清空组条目。旧二进制也不再自动入默认组。
