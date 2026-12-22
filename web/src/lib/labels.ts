/** Chinese labels and badge variants for contract enums. */

export type BadgeVariant = 'neutral' | 'accent' | 'success' | 'warning' | 'danger' | 'outline'

export function agentStatus(status: string): { label: string; variant: BadgeVariant } {
  switch (status) {
    case 'online':
      return { label: '在线', variant: 'success' }
    case 'offline':
      return { label: '离线', variant: 'neutral' }
    case 'error':
      return { label: '异常', variant: 'danger' }
    default:
      return { label: '未知', variant: 'warning' }
  }
}

export function kagentSourceStatus(status: string): { label: string; variant: BadgeVariant } {
  switch (status) {
    case 'ok':
      return { label: '同步正常', variant: 'success' }
    case 'error':
      return { label: '同步异常', variant: 'danger' }
    default:
      return { label: '未同步', variant: 'warning' }
  }
}

export function kagentSourceState(state: string): { label: string; variant: BadgeVariant } {
  switch (state) {
    case 'active':
      return { label: '正常', variant: 'success' }
    case 'missing':
      return { label: '源端已不存在', variant: 'warning' }
    default:
      return { label: '未知', variant: 'neutral' }
  }
}

/** Badge for an agent's source: missing wins over ready/not-ready. */
export function agentSourceBadge(source: { state: string; ready: boolean }): {
  label: string
  variant: BadgeVariant
} {
  if (source.state === 'missing') {
    return kagentSourceState('missing')
  }
  return source.ready
    ? { label: '源端就绪', variant: 'success' }
    : { label: '源端未就绪', variant: 'warning' }
}

export function larkStatus(status: string): { label: string; variant: BadgeVariant } {
  switch (status) {
    case 'active':
      return { label: '运行中', variant: 'success' }
    case 'connecting':
      return { label: '连接中', variant: 'warning' }
    case 'error':
      return { label: '异常', variant: 'danger' }
    case 'inactive':
      return { label: '未启用', variant: 'neutral' }
    default:
      return { label: status || '未知', variant: 'neutral' }
  }
}

export function turnState(state: string): { label: string; variant: BadgeVariant } {
  switch (state) {
    case 'submitted':
      return { label: '已提交', variant: 'neutral' }
    case 'queued':
      return { label: '排队中', variant: 'warning' }
    case 'working':
    case 'streaming':
    case 'running':
      return { label: '生成中', variant: 'accent' }
    case 'input_required':
      return { label: '等待输入', variant: 'warning' }
    case 'completed':
      return { label: '已完成', variant: 'success' }
    case 'failed':
      return { label: '失败', variant: 'danger' }
    case 'canceled':
      return { label: '已取消', variant: 'neutral' }
    default:
      return { label: state || '未知', variant: 'neutral' }
  }
}

export function toolStatus(status: string): { label: string; variant: BadgeVariant } {
  switch (status) {
    case 'ok':
    case 'success':
      return { label: '成功', variant: 'success' }
    case 'error':
    case 'failed':
      return { label: '失败', variant: 'danger' }
    case 'running':
      return { label: '运行中', variant: 'accent' }
    case 'called':
      return { label: '已调用', variant: 'accent' }
    default:
      return { label: status || '未知', variant: 'neutral' }
  }
}

export function toolSource(source: string): string {
  switch (source) {
    case 'mcp':
      return 'MCP'
    case 'agent':
      return 'Agent'
    case 'lark':
      return '飞书'
    default:
      return source || '未知来源'
  }
}

export function authTypeLabel(type: string, headerName = ''): string {
  switch (type) {
    case 'none':
      return '无认证'
    case 'bearer':
      return 'Bearer Token'
    case 'header':
      return headerName ? `Header · ${headerName}` : '自定义 Header'
    default:
      return type || '未知'
  }
}

export function roleLabel(role: string): string {
  return role === 'admin' ? '管理员' : '成员'
}

export function actorTypeLabel(type: string): string {
  switch (type) {
    case 'user':
      return '用户'
    case 'token':
      return '访问令牌'
    case 'system':
      return '系统'
    case 'anonymous':
      return '匿名'
    default:
      return type || '未知'
  }
}

export function usageSourceLabel(source: string): string {
  return source === 'reported' ? 'Agent 上报' : '未上报'
}

export function modeLabel(mode: string): string {
  return mode === 'webhook' ? 'Webhook' : '长连接'
}

export function sourceLabel(source: string): string {
  switch (source) {
    case 'web':
      return '网页'
    case 'lark':
      return '飞书'
    case 'mcp':
      return 'MCP'
    case 'a2a':
      return 'A2A CLI'
    case 'dev':
      return '开发'
    default:
      return source || '—'
  }
}

export const CREDENTIAL_SCOPE_OPTIONS = [
  { value: 'agents:read', label: 'agents:read', description: '读取 Agent 列表与卡片' },
  { value: 'chat:write', label: 'chat:write', description: '发起对话、发送消息' },
  { value: 'tasks:read', label: 'tasks:read', description: '查询与取消任务' },
  { value: 'mcp:tools', label: 'mcp:tools', description: '调用上游 MCP 工具（使用 MCP 工具时必需）' },
] as const

export const AUDIT_ACTION_OPTIONS = [
  { value: 'auth.login.start', label: '登录发起' },
  { value: 'auth.login.success', label: '登录成功' },
  { value: 'auth.login.failure', label: '登录失败' },
  { value: 'auth.logout', label: '退出登录' },
  { value: 'auth.admin.bootstrap', label: '管理员初始化' },
  { value: 'credential.create', label: '创建访问令牌' },
  { value: 'credential.revoke', label: '撤销访问令牌' },
  { value: 'virtual_token.create', label: '创建虚拟令牌' },
  { value: 'virtual_token.update', label: '更新虚拟令牌' },
  { value: 'virtual_token.revoke', label: '撤销虚拟令牌' },
  { value: 'agent.create', label: '新增 Agent' },
  { value: 'agent.update', label: '更新 Agent' },
  { value: 'agent.delete', label: '删除 Agent' },
  { value: 'agent.refresh', label: '刷新 Agent 卡片' },
  { value: 'agent.access.update', label: '更新 Agent 访问控制' },
  { value: 'agent.a2a_cli.update', label: '更新 A2A CLI 接入' },
  { value: 'agent_source.create', label: '新建 Kagent 关联' },
  { value: 'agent_source.update', label: '更新 Kagent 关联' },
  { value: 'agent_source.delete', label: '删除 Kagent 关联' },
  { value: 'agent_source.sync', label: '同步 Kagent 关联' },
  { value: 'kube.cluster.create', label: '新建集群连接' },
  { value: 'kube.cluster.update', label: '更新集群连接' },
  { value: 'kube.cluster.delete', label: '删除集群连接' },
  { value: 'kube.cluster.test', label: '测试集群连接' },
  { value: 'kube.association.create', label: '新建 Kube 关联' },
  { value: 'kube.association.update', label: '更新 Kube 关联' },
  { value: 'kube.association.delete', label: '解除 Kube 关联' },
  { value: 'kube.association.sync', label: '同步 Kube 关联' },
  { value: 'kube.resource.preview', label: '校验 Kube 资源' },
  { value: 'kube.resource.apply', label: '写入 Kube 资源' },
  { value: 'kube.resource.adopt', label: '接管 Kube 资源' },
  { value: 'kube.resource.delete', label: '删除 Kube 资源' },
  { value: 'kube.configmap.create', label: '新建 ConfigMap' },
  { value: 'kube.configmap.update', label: '更新 ConfigMap' },
  { value: 'kube.configmap.delete', label: '删除 ConfigMap' },
  { value: 'kube.secret.create', label: '新建 Secret' },
  { value: 'kube.secret.update', label: '更新 Secret' },
  { value: 'kube.secret.delete', label: '删除 Secret' },
  { value: 'kube.mcp.deploy', label: '部署 MCP 服务' },
  { value: 'kube.mcp.update', label: '更新 MCP 部署' },
  { value: 'kube.mcp.delete', label: '删除 MCP 部署' },
  { value: 'group.create', label: '新建用户组' },
  { value: 'group.update', label: '更新用户组' },
  { value: 'group.delete', label: '删除用户组' },
  { value: 'user.role.update', label: '修改用户角色' },
  { value: 'user.status.update', label: '启用或禁用用户' },
  { value: 'lark_app.create', label: '新建飞书应用' },
  { value: 'lark_app.update', label: '更新飞书应用' },
  { value: 'lark_app.delete', label: '删除飞书应用' },
  { value: 'lark_app.enable', label: '启用飞书应用' },
  { value: 'lark_app.disable', label: '停用飞书应用' },
  { value: 'lark_app.test', label: '测试飞书应用' },
  { value: 'mcp.authenticate.success', label: 'MCP 认证成功' },
  { value: 'mcp.authenticate.failure', label: 'MCP 认证失败' },
  { value: 'mcp.tool.call', label: 'MCP 工具调用' },
  { value: 'lark.bot.message', label: '飞书机器人消息' },
  { value: 'lark.card.error', label: '飞书卡片错误' },
  { value: 'lark.attachment.save', label: '飞书附件保存' },
] as const

const AUDIT_ACTION_LABELS = new Map<string, string>(
  AUDIT_ACTION_OPTIONS.map((option) => [option.value, option.label]),
)

export function auditActionLabel(action: string): string {
  return AUDIT_ACTION_LABELS.get(action) ?? action
}

export function auditOutcome(outcome: string): { label: string; variant: BadgeVariant } {
  return outcome === 'failure'
    ? { label: '失败', variant: 'danger' }
    : { label: '成功', variant: 'success' }
}

export const LARK_DEFAULT_SCOPES = [
  'contact:user.base:readonly',
  'im:message',
  'im:message:send_as_bot',
  'cardkit:card:write',
]

export const LARK_DEFAULT_EVENTS = ['im.message.receive_v1']
