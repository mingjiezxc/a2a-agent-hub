# PostgreSQL + TimescaleDB 迁移实施计划

> 目标：把 a2a-agent-hub 从 SQLite 迁移到 `pgdb`（PostgreSQL 14 + TimescaleDB），并把审计、用量、工具调用等日志类数据放入 TimescaleDB hypertable。保留现有数据迁移路径与回滚能力。

## 已确认环境

- `pgdb`：`192.168.188.103:15432`，PostgreSQL 14.17，TimescaleDB 已安装（库内扩展可用）。
- 已创建专用角色/数据库：`a2a_hub` / `a2a_hub`（生产）、`a2a_hub_test`（测试）；DSN 已用 genc 加密保存在 `.deploy/pg_dsn.genc`、`.deploy/pg_test_dsn.genc`。
- 生产 SQLite：`.101:/root/github/.a2a-agent-hub-data/a2a.db`（约 324 KB）。
- 现有代码：`database/sql` + 原生 SQL，约 152 处调用，占位符全部为 `?`；SQLite 专属语法仅 `INSERT OR IGNORE`、`COLLATE NOCASE` 和测试里的 `PRAGMA`。

## 架构决策

1. **单库双用**：核心关系数据与日志都在 `a2a_hub` 库；日志表用 TimescaleDB hypertable（`audit_logs`、`usage_events`、`tool_calls`），不引入第二套 TSDB，降低运维面。
2. **时间列保持 BIGINT 毫秒**：不改 Go 的 time 处理；PG 侧所有 `*_at` 用 `BIGINT`（不是 32 位 `INTEGER`）。hypertable 用 BIGINT 时间列 + `chunk_time_interval => 86400000`。
3. **占位符兼容层**：实现一个包装 `database/sql` driver，在 `Prepare` 时把 `?` 重写为 `$n`，避免手改 152 处 SQL；重写器跳过字符串/注释/dollar-quote，并有单元测试。SQL 仍用 `?`，SQLite 旧路径/数据迁移工具不受影响。
4. **迁移文件分方言**：保留 `migrations/*.sql` 作为 SQLite 历史；新增 `migrations/postgres/0001_init.sql`（合并 0001+0002+0003 的 PG 版），`db.Migrate` 按驱动选择。PG 版含 hypertable 创建语句。
5. **测试跑 PG**：`testutil.NewDB` 使用 `TEST_DATABASE_URL`，为每个测试建独立 schema、`search_path=schema,public`，迁移后测试，结束时 drop schema；不再以 SQLite 作为默认测试后端。
6. **数据迁移**：新增 `cmd/migrate-sqlite-to-pg`，从 SQLite 读表按 FK 顺序写入 PG；`-truncate` 显式允许清空；按 0003 规则去重 union_id；打印每表行数校验。
7. **日志表结构**：`audit_logs`、`usage_events`、`tool_calls` 用 `(id, created_at)` 复合主键（Timescale 要求唯一键包含时间列），保留原有查询索引。`lark_events` 是去重/ TTL 表，保持普通表。
8. **切换**：新代码先同时支持 `DATABASE_URL`（PG）和 `DB_PATH`（旧 SQLite）以便回滚；生产 `.env` 切到 `DATABASE_URL` 后重启。切换前备份 SQLite，切换后保留备份与旧镜像。

## 任务

### T20 驱动/配置/PG 迁移/测试骨架（backend-core）

- `go.mod` 增加 `github.com/jackc/pgx/v5`。
- `internal/config`：`DatabaseURL`（`DATABASE_URL`）、`DBDSN()`（优先 URL，回退 DB_PATH）。
- `internal/db/db.go`：
  - `Open(dsn)` 识别 `postgres://`/`postgresql://`，使用包装 driver；否则 SQLite。
  - 包装 driver：`Prepare` 重写 `?`→`$n`；`Dialect()` 暴露 `postgres`；单元测试覆盖引号/注释/dollar quote/多参数。
  - `Migrate` 按 dialect 选 `migrations/postgres`；PG 运行器建 `schema_migrations` 并在 `search_path` 当前 schema 内执行。
- `migrations/postgres/0001_init.sql`：全量 schema（BIGINT 时间、复合日志主键、hypertable、索引、CHECK、部分唯一索引）。
- `internal/testutil/testutil.go`：`TEST_DATABASE_URL` 必填；建唯一 schema、`SET search_path`、`SetMaxOpenConns(1)`、迁移、cleanup drop schema。
- `cmd/server/main.go` 用 `cfg.DBDSN()`。
- 先写 driver/migration 测试，跑 `TEST_DATABASE_URL=$(genc dec ...) go test ./internal/db`。
- 提交 `feat(db): add postgres and timescale support`。

### T21 方言修正与全量 Go 测试（backend-core，依赖 T20）

- `internal/db/lark_events.go`：`INSERT OR IGNORE` → `INSERT ... ON CONFLICT DO NOTHING`。
- `internal/agents/repo.go`：`COLLATE NOCASE` → `LOWER(name)=LOWER(?)`。
- `internal/db/usage.go`：`SUM(...)::BIGINT`；`GROUP BY` 补齐 `a.name`/`u.name`（或 `MAX(...)`）；`UsageByUser/Agent` 扫描保持 int64。
- `internal/db/audit.go`：`LIKE` 大小写改为 `LOWER(...) LIKE LOWER(?)`（PG 区分大小写）。
- 唯一冲突检测：同时识别 SQLite `unique constraint failed` 与 PG `duplicate key value violates unique constraint` / SQLSTATE 23505（`isLarkUniqueError`、`isUserUniqueConflict`）。
- `internal/db/agent_access_test.go` 的 PRAGMA 改用 information_schema/pg_catalog；`internal/db/users_test.go` 的 pre-0003 模拟改为 PG 最小 schema 或删除（记录理由）。
- 跑 `TEST_DATABASE_URL=... go test ./...`，修到全绿；提交 `fix(db): port queries to postgres`。

### T22 数据迁移工具（backend-lark，依赖 T20/T21）

- 新增 `cmd/migrate-sqlite-to-pg/main.go`：`-sqlite`、`-postgres`、`-truncate`、`-batch`。
- 表顺序：users → agents → oauth_states/sessions（可后）→ lark_apps → conversations → messages → turns → api_tokens → lark_chat_bindings → lark_events → mcp_servers → credentials? → tool_calls/usage_events/audit_logs。
- union_id 去重（保留最早 hub id，其余 NULL）；空 union 存 NULL；复制加密字段原样。
- 每表计数校验；目标非空且无 `-truncate` 时拒绝。
- 在 `a2a_hub_test` 造一个 staging schema 试跑生产 SQLite 副本；提交 `feat(db): add sqlite to postgres data migration`。

### T23 E2E/CI/部署（verifier 或 backend-core，依赖 T20/T21）

- `e2e/playwright.config.ts`：默认 `DB_PATH` 改为 `E2E_DATABASE_URL`；提供唯一 schema 或专用测试库重置脚本；E2E 不依赖 SQLite。
- CI `go` job 增加 TimescalePG service + `TEST_DATABASE_URL` + extension 初始化。
- `Dockerfile`/`compose.yaml`/`.env.example`：`DATABASE_URL`（PG）为默认，`DB_PATH` 仅迁移/回滚用；文档写 DSN 用 genc。
- `readme`/`docs/deployment.md`/`docs/verification.md` 更新。
- 提交 `ci: run tests against postgres`、`docs: document the postgres deployment`。

### T24 最终验证与生产切换（lead，人工确认后）

- 本地全量 `go test -race`、web-check、E2E 全绿。
- 拷贝生产 SQLite → staging 迁移演练 → 校验行数/抽样。
- 生产：备份 SQLite 和当前镜像 → 停容器 → 执行迁移工具到 `a2a_hub` → 更新 `.env` `DATABASE_URL`（genc 解密后写入受管 env）→ 启动 → `/readyz`、登录、对话、审计、用量验证 → 保留回滚路径。
- 生产切换属于高风险操作，需用户确认时间窗口。

## 验收

- `TEST_DATABASE_URL` 下 `go test -race ./...` 全绿。
- PG 中 `timescaledb_information.hypertables` 包含 `audit_logs`、`usage_events`、`tool_calls`。
- 数据迁移后各表行数与 SQLite 一致；抽样用户/会话/审计可读。
- E2E 37 例通过。
- 切换后 `/readyz` 正常，历史数据可查，日志写入 hypertable。
