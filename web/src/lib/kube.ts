import './zod-config'
import { z } from 'zod'

const bool = z.boolean().catch(false)
const num = z.number().catch(0)
const text = z.string().catch('')
const optionalText = z.string().nullish().transform((value) => value ?? '')
const record = z.record(z.string(), z.string())
const nullableTimestamp = z
  .union([z.string(), z.number()])
  .nullish()
  .transform((value): string | null => {
    if (value === null || value === undefined || value === '') return null
    const date = typeof value === 'number' ? new Date(value) : new Date(value)
    if (Number.isNaN(date.getTime())) return null
    return date.toISOString()
  })

export const kubeAuthTypeSchema = z.enum(['in_cluster', 'kubeconfig', 'api_token']).catch('in_cluster')
export type KubeAuthType = z.infer<typeof kubeAuthTypeSchema>

export const kubeTestStatusSchema = z.enum(['unknown', 'ok', 'error']).catch('unknown')
export type KubeTestStatus = z.infer<typeof kubeTestStatusSchema>

export const kubeClusterSchema = z.object({
  id: text,
  name: text,
  auth_type: kubeAuthTypeSchema,
  api_server: text,
  built_in: bool,
  discovery_namespaces: z.array(z.string()).default([]),
  write_namespaces: z.array(z.string()).default([]),
  credential_configured: bool,
  last_test_status: kubeTestStatusSchema,
  last_test_detail: text,
  last_tested_at: nullableTimestamp,
  association_count: num,
  created_at: nullableTimestamp,
  updated_at: nullableTimestamp,
})
export type KubeCluster = z.infer<typeof kubeClusterSchema>

export const kubeClusterListSchema = z.union([
  z.array(kubeClusterSchema),
  z.object({ items: z.array(kubeClusterSchema) }).transform((value) => value.items),
  z.object({ clusters: z.array(kubeClusterSchema) }).transform((value) => value.clusters),
])

export const kubeTestResultSchema = z.object({
  status: z.enum(['ok', 'error']).catch('error'),
  detail: text,
  tested_at: nullableTimestamp,
})
export type KubeTestResult = z.infer<typeof kubeTestResultSchema>

export const kubeconfigContextSchema = z.object({
  name: text,
  cluster: text,
  user: text,
  api_server: text,
  auth_kind: text,
  has_ca: bool,
  is_current: bool,
})
export type KubeconfigContext = z.infer<typeof kubeconfigContextSchema>

export const kubeconfigPreviewSchema = z.object({
  contexts: z.array(kubeconfigContextSchema).default([]),
})
export type KubeconfigPreview = z.infer<typeof kubeconfigPreviewSchema>

export const kubeOverviewSchema = z.object({
  cluster_id: text,
  cluster_name: text,
  auth_type: kubeAuthTypeSchema,
  built_in: bool,
  available: bool,
  availability_error: optionalText,
  can_write: bool,
  write_namespaces: z.array(z.string()).default([]),
  discovery_namespaces: z.array(z.string()).default([]),
})
export type KubeOverview = z.infer<typeof kubeOverviewSchema>

export const discoveryCandidateSchema = z.object({
  kind: text,
  namespace: text,
  name: text,
  associable: bool,
  detail: text,
  associated_id: optionalText,
  controller_url: optionalText,
  ui_service: optionalText,
  gateway_name: optionalText,
  gateway_class: optionalText,
  ready: bool,
  agent_count: num,
})
export type DiscoveryCandidate = z.infer<typeof discoveryCandidateSchema>

export const discoverySchema = z.object({
  kagent: z.array(discoveryCandidateSchema).default([]),
  agentgateway: z.array(discoveryCandidateSchema).default([]),
  warnings: z.array(z.string()).default([]),
})
export type Discovery = z.infer<typeof discoverySchema>

export const associationSchema = z.object({
  id: text,
  kind: text,
  name: text,
  cluster_id: text,
  cluster_name: text,
  namespace: text,
  status: text,
  status_detail: text,
  enabled: bool,
  controller_url: optionalText,
  console_url: optionalText,
  gateway_name: optionalText,
  gateway_class: optionalText,
  sync_interval: num,
  default_access_mode: text,
  agent_count: num,
  missing_count: num,
  last_synced_at: z.string().nullish(),
  created_at: z.string().nullish(),
  updated_at: z.string().nullish(),
})
export type Association = z.infer<typeof associationSchema>

export const associationItemSchema = z.object({
  ref: text,
  name: text,
  template: text,
  model: text,
  ready: bool,
  state: text,
  agent_id: text,
  agent_name: text,
  agent_url: text,
  agent_status: text,
})

export const kagentUiSchema = z.object({
  service_name: optionalText,
  cluster_url: optionalText,
  external_url: optionalText,
  ready: bool,
  auth_proxy: bool,
  helm_managed: bool,
  read_only_note: text,
})
export type KagentUi = z.infer<typeof kagentUiSchema>

export const associationDetailSchema = z.object({
  association: associationSchema,
  items: z.array(associationItemSchema).default([]),
  kagent_ui: kagentUiSchema.nullish().transform((value) => value ?? null),
})
export type AssociationDetail = z.infer<typeof associationDetailSchema>

export const associationListSchema = z.array(associationSchema)

export const kagentScheduledRunSchema = z.object({
  id: text,
  name: text,
  creator: optionalText,
  agent_namespace: text,
  agent_name: text,
  schedule: text,
  time_zone: text,
  prompt: text,
  paused: bool,
  execution_timeout_seconds: num,
  next_execution_time: nullableTimestamp,
  created_at: nullableTimestamp,
  updated_at: nullableTimestamp,
  deleted_at: nullableTimestamp,
})
export type KagentScheduledRun = z.infer<typeof kagentScheduledRunSchema>

export const kagentScheduledRunsSchema = z.object({
  runs: z.array(kagentScheduledRunSchema).default([]),
  read_only: bool,
  note: text,
  truncated: bool,
})
export type KagentScheduledRuns = z.infer<typeof kagentScheduledRunsSchema>

export const catalogEntrySchema = z.object({
  type: text,
  label: text,
  api_version: text,
  kind: text,
  association_kind: text,
  allowed_keys: z.array(z.string()).default([]),
  required_keys: z.array(z.string()).default([]),
})
export type CatalogEntry = z.infer<typeof catalogEntrySchema>

export const resourceSummarySchema = z.object({
  name: text,
  namespace: text,
  api_version: text,
  kind: text,
  managed: bool,
  origin: optionalText,
  association: optionalText,
  resource_type: optionalText,
  external_manager: bool,
  status: optionalText,
  conditions: z.array(z.string()).default([]),
})
export type ResourceSummary = z.infer<typeof resourceSummarySchema>

export const resourceDetailSchema = resourceSummarySchema.extend({
  spec: z.record(z.string(), z.unknown()).default({}),
  resource_version: text,
  status_detail: optionalText,
})
export type ResourceDetail = z.infer<typeof resourceDetailSchema>

export const resourcePreviewSchema = z.object({
  valid: bool,
  error: optionalText,
  action: text,
  api_version: text,
  kind: text,
  namespace: text,
  name: text,
  spec: z.record(z.string(), z.unknown()).default({}),
  resource_version: optionalText,
})
export type ResourcePreview = z.infer<typeof resourcePreviewSchema>

export const resourceListSchema = z.array(resourceSummarySchema)

export const configMapSummarySchema = z.object({
  name: text,
  namespace: text,
  managed: bool,
  origin: optionalText,
  external_manager: bool,
})

export const configMapDetailSchema = configMapSummarySchema.extend({
  data: record
    .nullish()
    .transform((value) => value ?? {})
    .default({}),
  binary_keys: z
    .array(z.string())
    .nullish()
    .transform((value) => value ?? [])
    .default([]),
  resource_version: text,
})
export type ConfigMapDetail = z.infer<typeof configMapDetailSchema>
export const configMapListSchema = z.array(configMapSummarySchema)
export type ConfigMapSummary = z.infer<typeof configMapSummarySchema>
export const configMapKeysSchema = z.object({
  name: text,
  namespace: text,
  keys: z
    .array(z.string())
    .nullish()
    .transform((value) => value ?? [])
    .default([]),
})
export type ConfigMapKeys = z.infer<typeof configMapKeysSchema>

export const secretSummarySchema = z.object({
  name: text,
  namespace: text,
  managed: bool,
  origin: optionalText,
  external_manager: bool,
})
export type SecretSummary = z.infer<typeof secretSummarySchema>
export const secretListSchema = z.array(secretSummarySchema)

export const secretDetailSchema = secretSummarySchema.extend({
  type: text,
  keys: z
    .array(z.string())
    .nullish()
    .transform((value) => value ?? [])
    .default([]),
  resource_version: text,
})
export type SecretDetail = z.infer<typeof secretDetailSchema>

export const mcpTemplateSchema = z.object({
  id: text,
  name: text,
  description: text,
  protocol: text,
  port: num,
  path: text,
})
export type MCPTemplate = z.infer<typeof mcpTemplateSchema>
export const mcpTemplateListSchema = z.array(mcpTemplateSchema)

export const mcpEnvSchema = z.object({
  kind: optionalText,
  name: text,
  value: optionalText,
  config_map_name: optionalText,
  config_map_key: optionalText,
  secret_name: optionalText,
  secret_key: optionalText,
})
export type MCPEnv = z.infer<typeof mcpEnvSchema>

export const mcpFileMountSchema = z.object({
  kind: text,
  name: text,
  key: text,
  mount_path: text,
})
export type MCPFileMount = z.infer<typeof mcpFileMountSchema>

export const mcpInputSchema = z.object({
  namespace: text,
  name: text,
  template: text,
  image: text,
  protocol: text,
  port: num,
  path: text,
  replicas: num,
  env: z
    .array(mcpEnvSchema)
    .nullish()
    .transform((value) => value ?? [])
    .default([]),
  file_mounts: z
    .array(mcpFileMountSchema)
    .nullish()
    .transform((value) => value ?? [])
    .default([]),
  image_pull_secrets: z
    .array(z.string())
    .nullish()
    .transform((value) => value ?? [])
    .default([]),
  cpu_request: text,
  cpu_limit: text,
  memory_request: text,
  memory_limit: text,
  resource_version: optionalText,
})
export type MCPInput = z.infer<typeof mcpInputSchema>

export const mcpSummarySchema = z.object({
  name: text,
  namespace: text,
  image: text,
  path: text,
  port: num,
  protocol: text,
  desired_replicas: num,
  ready_replicas: num,
  status: text,
  status_detail: optionalText,
  service_url: text,
  resource_version: text,
  managed: bool,
  origin: optionalText,
})
export type MCPSummary = z.infer<typeof mcpSummarySchema>

export const mcpDetailSchema = mcpSummarySchema.extend({ spec: mcpInputSchema })
export type MCPDetail = z.infer<typeof mcpDetailSchema>
export const mcpListSchema = z.array(mcpSummarySchema)

export const mcpManifestSchema = z.object({
  kind: text,
  name: text,
  object: z.record(z.string(), z.unknown()),
})
export type MCPManifest = z.infer<typeof mcpManifestSchema>
export const mcpManifestListSchema = z.array(mcpManifestSchema)

export function kubeStatusVariant(status: string): 'success' | 'warning' | 'neutral' {
  if (status === 'ok') return 'success'
  if (!status || status === 'unknown') return 'neutral'
  return 'warning'
}

export function mcpStatusVariant(status: string): 'success' | 'warning' | 'danger' {
  if (status === 'ok') return 'success'
  if (status === 'error') return 'danger'
  return 'warning'
}

export const SYSTEM_SECRET_TYPES = ['kubernetes.io/service-account-token', 'bootstrap.kubernetes.io/token']

export function isSystemSecretType(type: string): boolean {
  return SYSTEM_SECRET_TYPES.includes(type)
}

/** Canonical cluster-scoped API path under `/api/kube/clusters/{clusterId}`. */
export function kubeClusterAPI(clusterId: string, suffix: string): string {
  const base = `/api/kube/clusters/${encodeURIComponent(clusterId)}`
  const cleaned = suffix.replace(/^\/+/, '')
  return cleaned ? `${base}/${cleaned}` : base
}

export function kubeClusterOverviewPath(clusterId: string): string {
  return kubeClusterAPI(clusterId, 'overview')
}

export function kubeAssociationPath(kind: string, id: string, clusterId: string): string {
  const base = `/kube/associations/${encodeURIComponent(kind || 'kagent')}/${encodeURIComponent(id)}`
  return clusterId ? `${base}?cluster=${encodeURIComponent(clusterId)}` : base
}

export function kubeAuthTypeLabel(authType: string): string {
  switch (authType) {
    case 'in_cluster':
      return '集群内'
    case 'kubeconfig':
      return 'Kubeconfig'
    case 'api_token':
      return 'API + Token'
    default:
      return authType || '未知'
  }
}

export function kubeTestStatusLabel(status: string): string {
  switch (status) {
    case 'ok':
      return '连接正常'
    case 'error':
      return '连接失败'
    default:
      return '未测试'
  }
}

export function kubeTestStatusVariant(status: string): 'success' | 'danger' | 'neutral' {
  if (status === 'ok') return 'success'
  if (status === 'error') return 'danger'
  return 'neutral'
}

export function kubeconfigAuthKindLabel(kind: string): string {
  switch (kind) {
    case 'token':
      return 'Bearer Token'
    case 'client_certificate':
      return '客户端证书'
    case 'token+client_certificate':
      return 'Token + 客户端证书'
    default:
      return kind || '未知'
  }
}

const KUBE_NAMESPACE_PATTERN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/

/**
 * Parses a comma/space separated namespace allowlist. Empty input is valid and
 * stays empty: for write_namespaces that means read-only, for
 * discovery_namespaces it means every namespace the credential can see.
 */
export function parseNamespaceInput(raw: string): { namespaces: string[]; error: string } {
  const parts = raw
    .split(/[\s,，;；]+/)
    .map((item) => item.trim())
    .filter(Boolean)
  const seen = new Set<string>()
  const namespaces: string[] = []
  for (const part of parts) {
    if (part.length > 63 || !KUBE_NAMESPACE_PATTERN.test(part)) {
      return { namespaces: [], error: `命名空间不合法: ${part}` }
    }
    if (!seen.has(part)) {
      seen.add(part)
      namespaces.push(part)
    }
  }
  namespaces.sort()
  return { namespaces, error: '' }
}

export function formatNamespaces(namespaces: string[]): string {
  return namespaces.map((ns) => `ns/${ns}`).join('、')
}

export function writeNamespacesSummary(namespaces: string[]): string {
  return namespaces.length ? formatNamespaces(namespaces) : '只读（未配置写入命名空间）'
}

export function discoveryNamespacesSummary(namespaces: string[]): string {
  return namespaces.length ? formatNamespaces(namespaces) : '凭据可见的所有命名空间'
}

export function validateClusterNameInput(raw: string): { value: string; error: string } {
  const value = raw.trim()
  if (!value) return { value, error: '请输入集群名称' }
  if ([...value].length > 64) return { value, error: '集群名称不能超过 64 个字符' }
  if (/[\r\n\t]/.test(value)) return { value, error: '集群名称不能包含控制字符' }
  return { value, error: '' }
}

export function normalizeAPIServerInput(raw: string): { value: string; error: string } {
  const value = raw.trim()
  if (!value) return { value, error: '请输入 API Server 地址' }
  if (/\s/.test(value)) return { value, error: 'API Server 必须是 https 绝对地址' }
  const afterScheme = value.includes('://') ? value.slice(value.indexOf('://') + 3) : value
  if (afterScheme.split(/[/?#]/)[0].endsWith(':')) {
    return { value, error: 'API Server 必须是 https 绝对地址' }
  }
  let url: URL
  try {
    url = new URL(value)
  } catch {
    return { value, error: 'API Server 必须是 https 绝对地址' }
  }
  if (
    url.protocol !== 'https:' ||
    !url.host ||
    !url.hostname ||
    url.host.endsWith(':') ||
    (url.port !== '' && (Number(url.port) < 1 || Number(url.port) > 65535))
  ) {
    return { value, error: 'API Server 必须是 https 绝对地址' }
  }
  if (url.username || url.password) {
    return { value, error: 'API Server 地址不允许携带凭据' }
  }
  if (url.search || url.hash || (url.pathname && url.pathname !== '/')) {
    return { value, error: 'API Server 只接受根地址，不支持路径、查询参数或片段' }
  }
  return { value: `https://${url.host}`, error: '' }
}

export function normalizeControllerURLInput(raw: string): { value: string; error: string } {
  const value = raw.trim().replace(/\/+$/, '')
  if (!value) return { value, error: '请输入 Hub 可访问的 Controller 地址' }
  if (/\s/.test(value)) {
    return { value, error: 'Controller 地址必须是 http(s) 绝对地址' }
  }
  try {
    const url = new URL(value)
    if (
      (url.protocol !== 'http:' && url.protocol !== 'https:') ||
      !url.host ||
      url.username ||
      url.password
    ) {
      return { value, error: 'Controller 地址必须是 http(s) 绝对地址' }
    }
  } catch {
    return { value, error: 'Controller 地址必须是 http(s) 绝对地址' }
  }
  return { value, error: '' }
}

/** Heuristic used only to warn that a discovered URL is cluster-local. */
export function looksClusterLocalControllerURL(value: string): boolean {
  const lower = value.trim().toLowerCase()
  if (!lower) return false
  return (
    lower.includes('.svc.') ||
    lower.includes('.svc:') ||
    lower.includes('localhost') ||
    lower.includes('127.0.0.1')
  )
}

/** Non-in_cluster connections need a controller URL the Hub itself can reach. */
export function needsHubReachableControllerURL(
  cluster: Pick<KubeCluster, 'auth_type' | 'built_in'> | null | undefined,
): boolean {
  if (!cluster) return false
  return !cluster.built_in && cluster.auth_type !== 'in_cluster'
}

export interface KubeResourceType {
  key: string
  label: string
  description: string
  specHint: string
  example: (kind: string) => unknown
}

export const KUBE_RESOURCE_TYPES: Record<string, KubeResourceType> = {
  'kagent.models': {
    key: 'kagent.models',
    label: 'Models',
    description: 'Kagent ModelConfig；Secret 只填写名称与 key。',
    specHint: 'provider、model、apiKeySecret、apiKeySecretKey，以及可选 provider 子配置。',
    example: () => ({
      provider: 'OpenAI',
      model: 'gpt-4o-mini',
      apiKeySecret: 'kagent-openai',
      apiKeySecretKey: 'OPENAI_API_KEY',
      openAI: {},
    }),
  },
  'kagent.tools': {
    key: 'kagent.tools',
    label: 'MCP 工具',
    description: 'Kagent RemoteMCPServer。',
    specHint: 'url、protocol、description、headersFrom、tools 等。',
    example: () => ({
      url: 'http://my-mcp.namespace.svc.cluster.local:8080/mcp',
      protocol: 'STREAMABLE_HTTP',
      description: '',
    }),
  },
  'kagent.egress': {
    key: 'kagent.egress',
    label: 'Egress 策略',
    description: 'Kagent EgressPolicy；只允许 HTTP(S) origin。',
    specHint: 'destinations[]，每项包含 origin，可选 authentication.secretKeyRef/actorJwt。',
    example: () => ({
      destinations: [{ origin: 'https://example.com' }],
    }),
  },
  'gateway.models': {
    key: 'gateway.models',
    label: 'Models',
    description: 'Agentgateway 模型配置。',
    specHint: '按集群实际提供的 CRD 选择 AgentgatewayModel 或 LLM AgentgatewayBackend。',
    example: (kind) =>
      kind === 'AgentgatewayModel'
        ? { provider: 'OpenAI' }
        : { ai: { provider: { openai: {} } } },
  },
  'gateway.routers': {
    key: 'gateway.routers',
    label: 'Routers',
    description: '绑定到当前 Gateway 的 HTTPRoute。',
    specHint: 'hostnames、rules（matches、backendRefs、filters、timeouts）。parentRefs 由 Hub 固定。',
    example: () => ({
      hostnames: ['gateway.example.com'],
      rules: [
        {
          matches: [{ path: { type: 'PathPrefix', value: '/mcp' } }],
          backendRefs: [{ group: 'agentgateway.dev', kind: 'AgentgatewayBackend', name: 'my-vmcp', port: 80 }],
        },
      ],
    }),
  },
  'gateway.rules': {
    key: 'gateway.rules',
    label: 'Rules',
    description: 'AgentgatewayPolicy 策略。',
    specHint: 'targetRefs 必填；traffic/backend/frontend 为策略内容。',
    example: () => ({
      targetRefs: [{ group: 'agentgateway.dev', kind: 'AgentgatewayBackend', name: 'my-vmcp' }],
      backend: { mcp: { authorization: { action: 'Allow' } } },
    }),
  },
  'gateway.vmcps': {
    key: 'gateway.vmcps',
    label: 'vMCP',
    description: 'Agentgateway Virtual MCP 后端。',
    specHint: 'mcp.targets[]，可包含 static 目标或 selector；另有 failureMode、prefixMode。',
    example: () => ({
      mcp: {
        targets: [
          {
            name: 'my-mcp',
            static: { host: 'my-mcp.namespace.svc.cluster.local', port: 8080, protocol: 'STREAMABLE_HTTP' },
          },
        ],
        failureMode: 'FailClosed',
      },
    }),
  },
}
