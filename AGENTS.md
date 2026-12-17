# a2a-agent-hub 本地开发约定

## 开发完成后默认自动部署到 `.102`

- 视为「开发完成」：需求已实现，Go 与 Web 测试通过，改动已提交到当前分支。
- 默认动作（无需再逐次询问用户）：构建镜像 → 导入 `.102` containerd →
  更新 `deploy/k8s-test/40-deployment.yaml` 镜像 tag → `kubectl diff` 后
  `kubectl apply` → 等待 rollout → 验证健康检查、迁移版本与页面/接口。
- `.102` 的 kubeconfig：`/opt/stacks/headlamp/kube/k3s.yaml`；镜像导入方式：
  `docker save <image> | ssh root@192.168.188.102 'k3s ctr images import -'`。
- 每次自动部署后，把镜像 tag、迁移版本和验证结果记录到
  `docs/verification.md`。
- **生产 `.49` 不自动发布**：只有在用户明确要求时才发布；发布前须备份数据库与
  清单，并遵循 `/root/agent-for-dev/agent-deploy/a2a-agent-hub` 的 `kubectl diff`
  流程。
- 如果用户当次明确说「不部署」「只改代码」，以当次指令为准。
