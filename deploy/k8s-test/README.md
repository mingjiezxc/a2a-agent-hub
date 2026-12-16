# .102 测试/开发实例（承接 .101 公网控制台）

本目录把 `a2a.majorc.eu.org` 从 `.101` 的 docker 实例切换到 `.102` k3s，并把
`.103:15432/a2a_hub` 的数据整库迁到 `.102` 的 TimescaleDB。**不使用 Kubernetes
Ingress**：`.11` Nginx → `.102` agentgateway（NodePort `32509`）→ HTTPRoute →
hub `Service:8788`。

## 0. 前置事实（实测）

- `.102` kagent 1.0.1 是**恢复出来的**，缺两样东西，必须先修：
  1. PostgreSQL 的 `kagent_readwrite` 没有表/序列权限 → controller CrashLoopBackOff；
  2. substrate 的 `ate-api-server` 没有把 `kagent-controller` 列为 authorization
     bootstrap owner → 每个 AgentTemplate reconcile 都 `lacks "can_get"`。
- `.102` 到 `.49`（`10.82.57.49`）不通；旧 3 个 Agent 迁移后指向不可达网关，
  按计划标记弃用、解绑，保留行/会话/审计，不删除。
- `.103` 源库：PostgreSQL 14.17 / TimescaleDB **2.11.1** / 13 MB；
  `schema_migrations` 1,2。
- 迁移库的 `APP_ENCRYPTION_KEY` 必须与 `.101` **完全一致**，否则飞书应用密钥
  与旧 Agent 凭据无法解密。

## 1. 修 `.102` kagent 并造测试 Agent

```bash
export KUBECONFIG=/opt/stacks/headlamp/kube/k3s.yaml
bash deploy/k8s-test/kagent/01-fix-db-grants.sh
bash deploy/k8s-test/kagent/00-fix-substrate-authz.sh
kubectl apply -f deploy/k8s-test/kagent/10-test-agents.yaml
kubectl -n kagent get agents -w   # test-echo / test-echo-2 期望 Ready=True

# 旧 Traefik Ingress 改为 agentgateway 路由（DNS 暂不变）
kubectl -n kagent delete ingress kagent-ui kagent-a2a --ignore-not-found
kubectl apply -f deploy/k8s-test/kagent/20-agentgateway-routes.yaml
```

> `00-fix-substrate-authz.sh` 用 `kubectl replace` 改运行中的 Deployment；Helm
> release 的 values 仍是旧值。永久修复是把 `.49` 的
> `ateApi.authorization.bootstrapOwners` 写回 `.102` 的 substrate values 后
> `helm upgrade`；本脚本只保证测试环境可用。

## 2. 准备 `.102` hub 与 PG

```bash
export KUBECONFIG=/opt/stacks/headlamp/kube/k3s.yaml
cd /root/github/a2a-agent-hub

# 2.1 镜像：.101 构建 → 导入 .102 containerd（.102 无 docker）
docker build --build-arg VERSION=<sha> -t a2a-agent-hub:test-<sha> .
docker save a2a-agent-hub:test-<sha> | ssh root@192.168.188.102 'k3s ctr images import -'

# 2.2 命名空间 + Secret（复用 .101 的 APP_ENCRYPTION_KEY；PG 口令为 URL-safe hex）
kubectl apply -f deploy/k8s-test/00-namespace.yaml
bash deploy/k8s-test/render-secrets.sh

# 2.3 TimescaleDB 必须用与源库同版本的镜像（2.11.1-pg14）：
ssh root@192.168.188.103 'docker tag timescale/timescaledb:latest-pg14 timescale/timescaledb:2.11.1-pg14 \
  && docker save timescale/timescaledb:2.11.1-pg14' \
  | ssh root@192.168.188.102 'k3s ctr images import -'
kubectl apply -f deploy/k8s-test/10-postgres.yaml
kubectl -n a2a-agent-hub rollout status statefulset/a2a-hub-postgres --timeout=300s

# 2.4 用 template0 建库并装 2.11.1 扩展（镜像默认版本是 2.19.3，不能直接用）
kubectl -n a2a-agent-hub exec a2a-hub-postgres-0 -- \
  psql -U a2a_hub -d postgres -c "DROP DATABASE IF EXISTS a2a_hub;"
kubectl -n a2a-agent-hub exec a2a-hub-postgres-0 -- \
  psql -U a2a_hub -d postgres -c "CREATE DATABASE a2a_hub TEMPLATE template0;"
kubectl -n a2a-agent-hub exec a2a-hub-postgres-0 -- \
  psql -U a2a_hub -d a2a_hub -c "CREATE EXTENSION timescaledb VERSION '2.11.1';"
```

> `10-postgres.yaml` 的镜像钉为 `timescale/timescaledb:latest-pg14` +
> `imagePullPolicy: Never`；`latest-pg14` 标签对应 `.103` 运行中的 2.11.1 镜像。
> 口令必须是 hex：它直接嵌进 `DATABASE_URL`，base64 的 `+`/`/` 会破坏 DSN。

## 3. 迁移 `.103` → `.102`

```bash
# 3.1 用源库超级用户导出（应用用户无法读取 TimescaleDB 内部表）
ssh root@192.168.188.103 'docker exec dev-pgdb pg_dump -U postgres -d a2a_hub -Fc' \
  > /tmp/a2a_hub.dump
scp /tmp/a2a_hub.dump root@192.168.188.102:/tmp/

# 3.2 拷进 PG pod（在 .102 上执行 kubectl）
ssh root@192.168.188.102 \
  'k3s kubectl -n a2a-agent-hub cp /tmp/a2a_hub.dump a2a-hub-postgres-0:/tmp/a2a_hub.dump'

# 3.3 演练恢复到 a2a_hub_stage（可选但建议）
#    从 template0 建库 → CREATE EXTENSION timescaledb VERSION '2.11.1'
#    → timescaledb_pre_restore() → pg_restore → timescaledb_post_restore()

# 3.4 正式恢复
export KUBECONFIG=/opt/stacks/headlamp/kube/k3s.yaml
kubectl -n a2a-agent-hub exec a2a-hub-postgres-0 -- \
  psql -U a2a_hub -d a2a_hub -Atc "SELECT timescaledb_pre_restore();"
kubectl -n a2a-agent-hub exec a2a-hub-postgres-0 -- \
  pg_restore --no-owner --no-privileges -U a2a_hub -d a2a_hub /tmp/a2a_hub.dump
kubectl -n a2a-agent-hub exec a2a-hub-postgres-0 -- \
  psql -U a2a_hub -d a2a_hub -Atc "SELECT timescaledb_post_restore();"

# 3.5 行数/结构核对
# users=1 agents=3 lark_apps=1 conversations=8 messages=22
# audit_logs=40 usage_events=11 tool_calls=7；schema_migrations=1,2
# timescaledb_information.hypertables 必须有 audit_logs/usage_events/tool_calls
```

## 4. 起 hub 并切换域名

```bash
export KUBECONFIG=/opt/stacks/headlamp/kube/k3s.yaml
kubectl apply -f deploy/k8s-test/20-configmap.yaml
kubectl apply -f deploy/k8s-test/30-rbac.yaml
# Built-in cluster write allowlist (agentgateway-system/default) requires these
# per-namespace Roles; remove them to revoke Kube Admin writes again.
kubectl apply -f deploy/k8s-test/31-kube-admin-write-roles.yaml
kubectl apply -f deploy/k8s-test/40-deployment.yaml
kubectl apply -f deploy/k8s-test/50-service.yaml
kubectl apply -f deploy/k8s-test/55-httproute.yaml
kubectl -n a2a-agent-hub rollout status deploy/a2a-agent-hub --timeout=300s

# 域名切换前可 port-forward 冒烟
kubectl -n a2a-agent-hub port-forward deploy/a2a-agent-hub 18788:8788
# 另开终端：curl -fsS http://127.0.0.1:18788/healthz && curl -fsS http://127.0.0.1:18788/readyz

# 4.1 .11 Nginx 切流（备份 + 校验 + reload）
ssh root@192.168.188.11
cp /data/nginx/conf.d/a2a.majorc.eu.org.conf{,.bak-$(date +%Y%m%d-%H%M%S)}
# 仅改一行：proxy_pass http://192.168.188.101:8788; -> proxy_pass http://192.168.188.102:32509;
nginx -t && nginx -s reload
```

浏览器打开 `https://a2a.majorc.eu.org`：原管理员用飞书 OAuth 登录；核对历史会话/
审计/用户；`/kagent` 应已有 `kagent .102` 关联并同步出 `test-echo`/`test-echo-2`。

## 5. 停止 `.101`、接管机器人、弃用旧 Agent

```bash
# 5.1 停 .101 容器（只停 hub；主机与其他服务不受影响；镜像/卷保留）
cd /root/github/a2a-agent-hub
ENV_FILE=.deploy/env docker compose down

# 5.2 打开 .102 机器人（清单默认已是 "true"；分阶段切流时先设 "false"，
#     停掉 .101 后再 patch 回 "true"）
kubectl -n a2a-agent-hub patch configmap a2a-hub-config --type merge \
  -p '{"data":{"LARK_BOT_ENABLED":"true"}}'
kubectl -n a2a-agent-hub rollout restart deploy/a2a-agent-hub
kubectl -n a2a-agent-hub rollout status deploy/a2a-agent-hub --timeout=180s
```

登录后（或直接在 `.102` 库执行）：

1. 飞书应用绑定改为 `test-echo`、`test-echo-2`，默认 `test-echo`。本次已用 SQL
   完成（避免机器人先启动到不可达的旧 Agent）：

```sql
UPDATE lark_apps SET
  agent_ids_json = (SELECT json_agg(id ORDER BY name)::text FROM agents WHERE source_id IS NOT NULL),
  default_agent_id = (SELECT id FROM agents WHERE name='test-echo' LIMIT 1),
  status='inactive', status_detail='',
  updated_at=(extract(epoch from now())*1000)::bigint
WHERE app_id='cli_a8d2473d27b0d00c';
```

2. 旧 3 个 Agent 标记弃用（保留行/会话/审计；不要删除，删除会级联删会话）：

```sql
UPDATE agents SET status='offline',
  status_detail='已弃用：.101 旧实例回收；原指向 .49 网关，.102 不可达',
  updated_at=(extract(epoch from now())*1000)::bigint
WHERE source_id IS NULL;
```

3. 机器人私聊验证：`/agents` 只列 2 个测试 Agent，发消息能收到模型回答。

## 6. 验收

```bash
curl -fsS https://a2a.majorc.eu.org/healthz
curl -fsS https://a2a.majorc.eu.org/readyz
kubectl -n a2a-agent-hub logs deploy/a2a-agent-hub --tail=100 | grep -iE "kagent|lark"

# 直连证据（容器自带 wget）
kubectl -n a2a-agent-hub exec deploy/a2a-agent-hub -- \
  wget -qO- --timeout=10 \
  http://kagent-controller.kagent.svc.cluster.local:8083/agents/kagent/test-echo/.well-known/agent-card.json | head -c 200

# 数据库
# schema_migrations=1,2,3；agent_sources=1（status=ok，agent_count=2）
# agents=5（3 弃用 + 2 测试）；测试行 source_ref 齐全、url 指向 controller、auth_type=none
# card_json 的 JSONRPC 接口必须是 controller 地址（不是 kagent.majorc.eu.org）

# .101 只保留回滚资产
docker ps -a --filter name=a2a-agent-hub   # 期望无容器
```

## 7. 回滚

1. 还原 `.11` vhost 备份并 `nginx -t && nginx -s reload`。
2. 启动 `.101`：`cd /root/github/a2a-agent-hub && ENV_FILE=.deploy/env docker compose up -d`。
3. `.102` 的机器人先停（configmap 设 `LARK_BOT_ENABLED=false` 并 rollout restart），
   避免两个长连接抢事件。
4. `.101` 的 `.103` 源库未改动，可直接恢复服务；`.102` 的 PG/数据可保留或删除；
   `.101` 镜像与 `.data` 卷在验收前不要删。
