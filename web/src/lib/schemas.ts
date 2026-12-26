import './zod-config'
import { z } from 'zod'

/**
 * Zod schemas for every API DTO in docs/api-contract.md.
 *
 * The Go side stores timestamps as UTC milliseconds and serializes
 * `time.Time` as RFC3339; the UI accepts both shapes and normalizes to an ISO
 * string (or null). List endpoints are accepted as a bare array or a named
 * wrapper object because the contract only fixes the item shape.
 */

function jsonValue(value: unknown): unknown {
  if (typeof value !== 'string') return value
  const trimmed = value.trim()
  if (!trimmed) return undefined
  try {
    return JSON.parse(trimmed)
  } catch {
    return undefined
  }
}

const timestamp = z
  .union([z.string(), z.number()])
  .nullish()
  .transform((value): string | null => {
    if (value === null || value === undefined || value === '') return null
    const date = typeof value === 'number' ? new Date(value) : new Date(value)
    if (Number.isNaN(date.getTime())) return null
    return date.toISOString()
  })

const boolField = z
  .union([z.boolean(), z.number(), z.string()])
  .nullish()
  .transform((value): boolean => value === true || value === 1 || value === '1' || value === 'true')

const count = z.coerce.number().catch(0)


export const usageSchema = z.object({
  input_tokens: count.default(0),
  output_tokens: count.default(0),
  total_tokens: count.default(0),
  source: z.string().default('unknown'),
})

export type Usage = z.infer<typeof usageSchema>

// A tool payload is kept as raw JSON text: the agent may send an object, an
// array or a scalar, and the web console must render all of it verbatim.
export const toolPayloadSchema = z
  .union([z.string(), z.record(z.string(), z.unknown()), z.array(z.unknown())])
  .optional()

export const toolCallSchema = z.object({
  id: z.string().default(''),
  name: z.string().default('tool'),
  status: z.string().default('ok'),
  source: z.string().default(''),
  duration_ms: z.coerce.number().nullish().transform((value) => value ?? null),
  args: toolPayloadSchema,
  result: toolPayloadSchema,
  error: z.string().optional(),
})

export type ToolCall = z.infer<typeof toolCallSchema>

export const artifactSchema = z.object({
  name: z.string().default(''),
  mime: z.string().default(''),
  text: z.string().default(''),
  url: z.string().default(''),
})

export type Artifact = z.infer<typeof artifactSchema>

export const attachmentPartSchema = z.object({
  type: z.literal('attachment'),
  id: z.string().default(''),
  name: z.string().default(''),
  kind: z.string().default('file'),
  mime: z.string().default(''),
  size_bytes: z.coerce.number().default(0),
  sha256: z.string().default(''),
  url: z.string().default(''),
})

export type AttachmentPart = z.infer<typeof attachmentPartSchema>

const toolsField = z.preprocess(jsonValue, z.array(toolCallSchema).default([]))
const usageField = z.preprocess(jsonValue, usageSchema.nullable()).nullable().default(null)

export const toolApprovalRequestSchema = z.object({
  id: z.string().default(''),
  call_id: z.string().default(''),
  name: z.string().default(''),
  args: z.unknown().optional(),
})

export type ToolApprovalRequest = z.infer<typeof toolApprovalRequestSchema>

export const askUserQuestionSchema = z.object({
  question: z.string().default(''),
  choices: z.preprocess((value) => value ?? [], z.array(z.string()).default([])),
  multiple: boolField,
})

export type AskUserQuestion = z.infer<typeof askUserQuestionSchema>

export const pendingInputSchema = z.object({
  id: z.string(),
  turn_id: z.string().default(''),
  conversation_id: z.string().default(''),
  kind: z.enum(['tool_approval', 'ask_user', 'unknown']).catch('unknown'),
  hint: z.string().default(''),
  text: z.string().default(''),
  asked_by: z.string().default(''),
  tools: z.array(toolApprovalRequestSchema).default([]),
  questions: z.array(askUserQuestionSchema).default([]),
  created_at: timestamp,
})

export type PendingInput = z.infer<typeof pendingInputSchema>

export const hitlDecisionSchema = z.object({
  kind: z.enum(['tool_approval', 'ask_user', 'unknown']).catch('unknown'),
  approvals: z
    .array(
      z.object({
        id: z.string().default(''),
        approved: boolField,
        rejection_reason: z.string().optional(),
      }),
    )
    .default([]),
  answers: z.array(z.array(z.string())).default([]),
  note: z.string().default(''),
})

export type HitlDecision = z.infer<typeof hitlDecisionSchema>

export const hitlPartSchema = z.object({
  type: z.literal('hitl'),
  status: z.string().default('answered'),
  request: pendingInputSchema,
  decision: hitlDecisionSchema.nullish().transform((value) => value ?? null),
  answered_at: timestamp,
})

export type HitlPart = z.infer<typeof hitlPartSchema>

/** Returns the structured HITL record carried by a message's parts, if any. */
export function findHitlPart(parts: unknown): HitlPart | null {
  if (!Array.isArray(parts)) return null
  for (const item of parts) {
    if (!item || typeof item !== 'object') continue
    if ((item as { type?: unknown }).type !== 'hitl') continue
    const parsed = hitlPartSchema.safeParse(item)
    if (parsed.success) return parsed.data
  }
  return null
}

export interface InputDecisionPayload {
  kind: 'tool_approval' | 'ask_user'
  approvals?: { id: string; approved: boolean; rejection_reason?: string }[]
  answers?: string[][]
  note?: string
}

export const skillSchema = z.object({
  id: z.string().default(''),
  name: z.string().default(''),
  description: z.string().default(''),
  tags: z.preprocess(jsonValue, z.array(z.string()).default([])),
})

export type AgentSkill = z.infer<typeof skillSchema>

export const capabilitiesSchema = z.object({
  streaming: boolField,
  pushNotifications: boolField,
  extendedAgentCard: boolField,
})

export type AgentCapabilities = z.infer<typeof capabilitiesSchema>

export const agentInterfaceSchema = z.object({
  url: z.string().default(''),
  transport: z.string().default(''),
  protocolVersion: z.string().default(''),
})

export type AgentInterface = z.infer<typeof agentInterfaceSchema>

export const agentSchema = z.object({
  id: z.string(),
  name: z.string().default(''),
  description: z.string().default(''),
  url: z.string().default(''),
  card_url: z.string().default(''),
  protocol_version: z.string().default(''),
  transport: z.string().default(''),
  status: z.string().default('unknown'),
  status_detail: z.string().default(''),
  access_mode: z.enum(['open', 'restricted']).catch('open'),
  a2a_cli_enabled: boolField,
  auth_type: z.string().default('none'),
  auth_header_name: z.string().default(''),
  has_auth: boolField,
  skills: z.preprocess(jsonValue, z.array(skillSchema).default([])),
  capabilities: z.preprocess(
    jsonValue,
    capabilitiesSchema.default({
      streaming: false,
      pushNotifications: false,
      extendedAgentCard: false,
    }),
  ),
  interfaces: z.preprocess(jsonValue, z.array(agentInterfaceSchema).default([])),
  mcp_server_count: count.default(0),
  source: z
    .object({
      id: z.string().default(''),
      name: z.string().default(''),
      kind: z.string().default(''),
      cluster_id: z.string().default(''),
      ref: z.string().default(''),
      state: z.string().default(''),
      ready: boolField,
    })
    .nullish()
    .transform((value) => value ?? null),
  created_at: timestamp,
  updated_at: timestamp,
  last_checked_at: timestamp,
})

export type Agent = z.infer<typeof agentSchema>

export const agentDetailSchema = agentSchema.extend({
  card: z.unknown().optional(),
  kagent: z
    .object({
      v: count.default(1),
      namespace: z.string().default(''),
      name: z.string().default(''),
      template: z.string().default(''),
      inline_template: boolField,
      harness: z.string().default(''),
      description: z.string().default(''),
      ready: boolField,
      conditions: z
        .array(
          z.object({
            type: z.string().default(''),
            status: z.string().default(''),
            reason: z.string().default(''),
            message: z.string().default(''),
          }),
        )
        .default([]),
      model: z
        .object({
          config: z.string().default(''),
          provider: z.string().default(''),
          model: z.string().default(''),
        })
        .nullish()
        .transform((value) => value ?? null),
      skills: z
        .array(z.object({ name: z.string().default(''), source: z.string().default('') }))
        .default([]),
      tools: z
        .array(
          z.object({
            server: z.string().default(''),
            namespace: z.string().default(''),
            url: z.string().default(''),
            protocol: z.string().default(''),
            accepted: boolField,
            discovered_count: count.default(0),
            tools: z.array(z.string()).default([]),
            require_approval: boolField,
          }),
        )
        .default([]),
      sub_agents: z
        .array(
          z.object({
            name: z.string().default(''),
            description: z.string().default(''),
            template: z.string().default(''),
          }),
        )
        .default([]),
      desired_revision: z.string().default(''),
      latest_successful_revision: z.string().default(''),
      workload_image: z.string().default(''),
      warnings: z.array(z.string()).default([]),
    })
    .nullish()
    .transform((value) => value ?? null),
})

export type AgentDetail = z.infer<typeof agentDetailSchema>

export const a2aCliConfigSchema = z.object({
  enabled: boolField,
  card_url: z.string().default(''),
  rpc_url: z.string().default(''),
  required_scopes: z.array(z.string()).default([]),
})

export type A2ACLIConfig = z.infer<typeof a2aCliConfigSchema>

export const userSummarySchema = z.object({
  id: z.string(),
  // open_id remains for API compatibility but is no longer an identity in the UI.
  open_id: z.string().default(''),
  union_id: z.string().default(''),
  lark_user_id: z.string().default(''),
  name: z.string().default(''),
  email: z.string().default(''),
  avatar_url: z.string().default(''),
  role: z.string().default('member'),
  source: z.string().default(''),
  status: z.string().default('active'),
  created_at: timestamp,
  last_login_at: timestamp,
})

export type UserSummary = z.infer<typeof userSummarySchema>

export const groupBriefSchema = z.object({
  id: z.string(),
  name: z.string().default(''),
  member_count: count.default(0),
})

export type GroupBrief = z.infer<typeof groupBriefSchema>

export const groupSchema = groupBriefSchema.extend({
  description: z.string().default(''),
  // Default groups receive every newly created hub user.
  is_default: boolField,
  agent_count: count.default(0),
  members: z.preprocess(jsonValue, z.array(userSummarySchema).default([])),
  created_at: timestamp,
  updated_at: timestamp,
})

export type GroupSummary = z.infer<typeof groupSchema>

export const groupListSchema = z.union([
  z.array(groupSchema),
  z.object({ items: z.array(groupSchema) }).transform((value) => value.items),
  z.object({ groups: z.array(groupSchema) }).transform((value) => value.groups),
])

export const agentAccessSchema = z.object({
  mode: z.enum(['open', 'restricted']).catch('open'),
  allow: z.preprocess(jsonValue, z.array(userSummarySchema).default([])),
  deny: z.preprocess(jsonValue, z.array(userSummarySchema).default([])),
  allow_groups: z.preprocess(jsonValue, z.array(groupBriefSchema).default([])),
  deny_groups: z.preprocess(jsonValue, z.array(groupBriefSchema).default([])),
})

export type AgentAccess = z.infer<typeof agentAccessSchema>

export const mcpServerSchema = z.object({
  id: z.string(),
  agent_id: z.string().default(''),
  name: z.string().default(''),
  url: z.string().default(''),
  enabled: boolField,
  tools: z.preprocess(
    jsonValue,
    z
      .array(
        z.object({
          name: z.string().default(''),
          description: z.string().default(''),
        }),
      )
      .default([]),
  ),
  tools_refreshed_at: timestamp,
})

export type MCPServer = z.infer<typeof mcpServerSchema>

export const turnSummarySchema = z.object({
  turn_id: z.string().default(''),
  state: z.string().default(''),
  text: z.string().default(''),
  queue_position: z.coerce.number().default(0),
  created_at: timestamp,
})

export type TurnSummary = z.infer<typeof turnSummarySchema>

export const queuedTurnSchema = turnSummarySchema
export type QueuedTurn = z.infer<typeof queuedTurnSchema>

export const conversationSchema = z.object({
  id: z.string(),
  agent_id: z.string().default(''),
  agent_name: z.string().default(''),
  title: z
    .string()
    .nullish()
    .transform((value) => (value && value.trim()) || '新对话'),
  source: z.string().default('web'),
  context_id: z.string().nullish().transform((value) => value ?? null),
  task_id: z.string().nullish().transform((value) => value ?? null),
  last_message: z.string().default(''),
  created_at: timestamp,
  updated_at: timestamp,
  pending_input: pendingInputSchema
    .nullish()
    .transform((value) => value ?? null),
  waiting_for_input: boolField,
  active_turn: turnSummarySchema.nullish().transform((value) => value ?? null),
  queued_turns: z.preprocess(jsonValue, z.array(queuedTurnSchema).default([])),
})

export type Conversation = z.infer<typeof conversationSchema>

export const messageSchema = z.object({
  id: z.string(),
  conversation_id: z.string().default(''),
  role: z.string().default('assistant'),
  content: z.string().default(''),
  parts: z.unknown().optional(),
  thoughts: z.string().default(''),
  usage: usageField,
  tools: toolsField,
  trace_id: z.string().nullish().transform((value) => value ?? ''),
  error_code: z.string().nullish().transform((value) => value ?? ''),
  error_message: z.string().nullish().transform((value) => value ?? ''),
  created_at: timestamp,
})

export type ChatMessage = z.infer<typeof messageSchema>

const conversationWithMessages = z.object({
  messages: z.preprocess(jsonValue, z.array(messageSchema).default([])),
})

export const conversationDetailSchema = z.union([
  conversationSchema.and(conversationWithMessages),
  z
    .object({
      conversation: conversationSchema,
      messages: z.preprocess(jsonValue, z.array(messageSchema).default([])),
    })
    .transform((value) => ({ ...value.conversation, messages: value.messages })),
])

export type ConversationDetail = z.infer<typeof conversationDetailSchema>

export const larkAppAgentSchema = z.object({
  id: z.string(),
  name: z.string().default(''),
  missing: boolField,
})

export type LarkAppAgent = z.infer<typeof larkAppAgentSchema>

export const larkAppSchema = z.object({
  id: z.string(),
  name: z.string().default(''),
  app_id: z.string().default(''),
  mode: z.string().default('ws'),
  brand: z.string().default('feishu'),
  use_for_login: boolField,
  default_agent_id: z.string().nullish().transform((value) => value ?? ''),
  default_agent_name: z.string().default(''),
  agent_ids: z.preprocess(jsonValue, z.array(z.string()).default([])),
  agents: z.preprocess(jsonValue, z.array(larkAppAgentSchema).default([])),
  webhook_url: z.string().default(''),
  bot_name: z.string().default(''),
  bot_open_id: z.string().default(''),
  enabled: boolField,
  status: z.string().default('inactive'),
  status_detail: z.string().default(''),
  redirect_url: z.string().default(''),
  required_scopes: z.preprocess(jsonValue, z.array(z.string()).default([])),
  event_keys: z.preprocess(jsonValue, z.array(z.string()).default([])),
  created_at: timestamp,
  updated_at: timestamp,
})

export type LarkApp = z.infer<typeof larkAppSchema>

export const larkTestMessageSchema = z.object({
  ok: boolField,
  message_id: z.string().default(''),
})

export type LarkTestMessage = z.infer<typeof larkTestMessageSchema>

export const credentialSchema = z.object({
  id: z.string(),
  name: z.string().default(''),
  prefix: z.string().default(''),
  scopes: z.preprocess(jsonValue, z.array(z.string()).default([])),
  agent_ids: z.preprocess(jsonValue, z.array(z.string()).default([])),
  created_at: timestamp,
  expires_at: timestamp,
  last_used_at: timestamp,
  revoked_at: timestamp,
})

export type Credential = z.infer<typeof credentialSchema>

export const createdCredentialSchema = credentialSchema.extend({
  token: z.string().default(''),
})

export type CreatedCredential = z.infer<typeof createdCredentialSchema>

export const virtualTokenSchema = z.object({
  id: z.string(),
  name: z.string().default(''),
  prefix: z.string().default(''),
  agent_ids: z.preprocess(jsonValue, z.array(z.string()).default([])),
  created_at: timestamp,
  updated_at: timestamp,
  last_used_at: timestamp,
  revoked_at: timestamp,
})

export type VirtualToken = z.infer<typeof virtualTokenSchema>

export const createdVirtualTokenSchema = virtualTokenSchema.extend({
  token: z.string().min(1, '响应缺少虚拟令牌'),
})

export type CreatedVirtualToken = z.infer<typeof createdVirtualTokenSchema>

export const auditItemSchema = z.object({
  id: z.string(),
  created_at: timestamp,
  actor_user_id: z.string().default(''),
  actor_name: z.string().default(''),
  actor_type: z.string().default('user'),
  action: z.string().default(''),
  target_type: z.string().default(''),
  target_id: z.string().default(''),
  outcome: z.string().default('success'),
  reason: z.string().default(''),
  ip: z.string().default(''),
  user_agent: z.string().default(''),
  trace_id: z.string().default(''),
  detail: z.preprocess(jsonValue, z.unknown()).optional(),
})

export type AuditItem = z.infer<typeof auditItemSchema>

export const auditPageSchema = z.object({
  items: z.array(auditItemSchema).default([]),
  next_cursor: z.string().default(''),
})

export type AuditPage = z.infer<typeof auditPageSchema>

export const usageByAgentSchema = z.object({
  agent_id: z.string().default(''),
  agent_name: z.string().default(''),
  turns: count.default(0),
  total_tokens: count.default(0),
  tool_calls: count.default(0),
})

export const usageByToolSchema = z.object({
  tool: z.string().default(''),
  calls: count.default(0),
})

export const usageByUserSchema = z.object({
  user_id: z.string().default(''),
  user_name: z.string().default(''),
  turns: count.default(0),
  total_tokens: count.default(0),
})

export const usageSummarySchema = z.object({
  turns: count.default(0),
  input_tokens: count.default(0),
  output_tokens: count.default(0),
  total_tokens: count.default(0),
  tool_calls: count.default(0),
  reported_turns: count.default(0),
  by_agent: z.preprocess(jsonValue, z.array(usageByAgentSchema).default([])),
  by_tool: z.preprocess(jsonValue, z.array(usageByToolSchema).default([])),
  by_user: z.preprocess(jsonValue, z.array(usageByUserSchema).default([])),
})

export type UsageSummary = z.infer<typeof usageSummarySchema>

export const usageEventSchema = z.object({
  id: z.string().default(''),
  kind: z.string().default(''),
  created_at: timestamp,
  user_id: z.string().default(''),
  user_name: z.string().default(''),
  agent_id: z.string().default(''),
  agent_name: z.string().default(''),
  conversation_id: z.string().default(''),
  turn_id: z.string().default(''),
  source: z.string().default(''),
  input_tokens: count.default(0),
  output_tokens: count.default(0),
  total_tokens: count.default(0),
  usage_source: z.string().default('unknown'),
  tool_name: z.string().default(''),
  status: z.string().default(''),
  duration_ms: z.coerce.number().nullish().transform((value) => value ?? null),
  trace_id: z.string().default(''),
})

export type UsageEvent = z.infer<typeof usageEventSchema>

export const authConfigSchema = z.object({
  dev_login: boolField,
  oauth_enabled: boolField,
  version: z.string().default(''),
})

export const meSchema = z.object({
  user: z.object({
    id: z.string().default(''),
    open_id: z.string().default(''),
    union_id: z.string().default(''),
    user_id: z.string().default(''),
    name: z.string().default(''),
    avatar_url: z.string().default(''),
    email: z.string().default(''),
    role: z.string().default('member'),
  }),
  csrf_token: z.string().default(''),
  features: z
    .object({
      dev_login: boolField,
      oauth_enabled: z
        .union([z.boolean(), z.number(), z.string()])
        .nullish()
        .transform((value) => value !== false && value !== 0 && value !== 'false' && value !== '0'),
    })
    .default({ dev_login: false, oauth_enabled: true }),
  version: z.string().default(''),
})

export type Me = z.infer<typeof meSchema>

export const healthSchema = z.object({
  status: z.string().default('unknown'),
})

/* ── list envelopes ─────────────────────────────────────────────────────── */

function listSchema<T extends z.ZodType>(item: T) {
  const array = z.array(item)
  return z.union([
    array,
    z.object({ items: array }).transform((value) => value.items),
    z.object({ total: z.coerce.number().optional(), items: array }).transform((value) => value.items),
  ])
}

export const agentListSchema = z.union([
  z.array(agentSchema),
  z.object({ items: z.array(agentSchema) }).transform((value) => value.items),
  z.object({ agents: z.array(agentSchema) }).transform((value) => value.agents),
])

export const kagentConfigSchema = z.object({
  in_cluster: boolField,
  default_namespace: z.string().default('kagent'),
  default_controller_url: z.string().default(''),
})

export type KagentConfig = z.infer<typeof kagentConfigSchema>

export const agentSourceSchema = z.object({
  id: z.string(),
  name: z.string().default(''),
  kind: z.string().default('kagent'),
  namespace: z.string().default('kagent'),
  controller_url: z.string().default(''),
  sync_interval: count.default(300),
  default_access_mode: z.enum(['open', 'restricted']).catch('restricted'),
  enabled: boolField,
  status: z.string().default('unknown'),
  status_detail: z.string().default(''),
  last_synced_at: timestamp,
  agent_count: count.default(0),
  missing_count: count.default(0),
  created_at: timestamp,
  updated_at: timestamp,
})

export type AgentSource = z.infer<typeof agentSourceSchema>

export const agentSourceItemSchema = z.object({
  ref: z.string().default(''),
  name: z.string().default(''),
  template: z.string().default(''),
  model: z.string().default(''),
  ready: boolField,
  state: z.string().default(''),
  agent_id: z.string().default(''),
  agent_name: z.string().default(''),
  agent_url: z.string().default(''),
  agent_status: z.string().default(''),
})

export type AgentSourceItem = z.infer<typeof agentSourceItemSchema>

export const agentSourceDetailSchema = z.object({
  source: agentSourceSchema,
  items: z.array(agentSourceItemSchema).default([]),
})

export type AgentSourceDetail = z.infer<typeof agentSourceDetailSchema>

export const agentSourceListSchema = z.union([
  z.array(agentSourceSchema),
  z.object({ items: z.array(agentSourceSchema) }).transform((value) => value.items),
  z.object({ sources: z.array(agentSourceSchema) }).transform((value) => value.sources),
])

export const kagentSyncResultSchema = z.object({
  scanned: count.default(0),
  created: count.default(0),
  adopted: count.default(0),
  updated: count.default(0),
  missing: count.default(0),
  refreshed: count.default(0),
  url_changed: count.default(0),
  auth_cleared: count.default(0),
  warnings: z.array(z.string()).default([]),
  errors: z.array(z.string()).default([]),
})

export type KagentSyncResult = z.infer<typeof kagentSyncResultSchema>

export const kagentSourceResponseSchema = z.object({
  source: agentSourceSchema,
  sync: kagentSyncResultSchema.nullish().transform((value) => value ?? null),
})

export type KagentSourceResponse = z.infer<typeof kagentSourceResponseSchema>

// Client-side validation mirrors the server rules so an empty name or a bad
// interval fails in the dialog instead of as a 400 after the request.
export const kagentSourceFormSchema = z.object({
  name: z.string().trim().min(1, '请输入关联名称').max(64, '最多 64 个字符'),
  namespace: z
    .string()
    .trim()
    .min(1, '请输入命名空间')
    .max(63, '最多 63 个字符')
    .regex(/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/, '命名空间必须是小写 Kubernetes 标签'),
  controller_url: z
    .string()
    .trim()
    .min(1, '请输入 controller 地址')
    .refine((value) => /^https?:\/\/[^\s/]+/i.test(value), '只支持 http(s) 绝对地址'),
  sync_interval: z.coerce
    .number()
    .int('请输入整数秒')
    .min(60, '最小 60 秒')
    .max(86400, '最大 86400 秒'),
  default_access_mode: z.enum(['open', 'restricted']),
})

export type KagentSourceForm = z.infer<typeof kagentSourceFormSchema>

export const userListSchema = z.union([
  z.array(userSummarySchema),
  z.object({ items: z.array(userSummarySchema) }).transform((value) => value.items),
  z.object({ users: z.array(userSummarySchema) }).transform((value) => value.users),
])

export const mcpServerListSchema = z.union([
  z.array(mcpServerSchema),
  z.object({ items: z.array(mcpServerSchema) }).transform((value) => value.items),
  z.object({ servers: z.array(mcpServerSchema) }).transform((value) => value.servers),
])

export const conversationListSchema = z.union([
  z.array(conversationSchema),
  z.object({ items: z.array(conversationSchema) }).transform((value) => value.items),
  z.object({ conversations: z.array(conversationSchema) }).transform((value) => value.conversations),
])

export const larkAppListSchema = z.union([
  z.array(larkAppSchema),
  z.object({ items: z.array(larkAppSchema) }).transform((value) => value.items),
  z.object({ apps: z.array(larkAppSchema) }).transform((value) => value.apps),
])

export const credentialListSchema = z.union([
  z.array(credentialSchema),
  z.object({ items: z.array(credentialSchema) }).transform((value) => value.items),
  z.object({ credentials: z.array(credentialSchema) }).transform((value) => value.credentials),
])

export const virtualTokenListSchema = z.union([
  z.array(virtualTokenSchema),
  z.object({ items: z.array(virtualTokenSchema) }).transform((value) => value.items),
  z.object({ virtual_tokens: z.array(virtualTokenSchema) }).transform((value) => value.virtual_tokens),
])

export const usageEventListSchema = listSchema(usageEventSchema)

/* ── form schemas ───────────────────────────────────────────────────────── */

export const httpUrlSchema = z
  .string()
  .trim()
  .min(1, '请输入 URL')
  .refine((value) => {
    try {
      const parsed = new URL(value)
      return parsed.protocol === 'http:' || parsed.protocol === 'https:'
    } catch {
      return false
    }
  }, '请输入 http(s) 开头的有效地址')

export const agentFormSchema = z
  .object({
    name: z.string().trim().max(80, '名称最多 80 个字符'),
    description: z.string().trim().max(500, '描述最多 500 个字符'),
    url: httpUrlSchema,
    authType: z.enum(['none', 'bearer', 'header']),
    headerName: z.string().trim(),
    token: z.string(),
  })
  .superRefine((value, ctx) => {
    if (value.authType === 'header' && !value.headerName) {
      ctx.addIssue({
        code: 'custom',
        path: ['headerName'],
        message: '自定义 Header 认证需要填写 Header 名称',
      })
    }
  })

export type AgentFormValues = z.infer<typeof agentFormSchema>

export const larkAppFormSchema = z.object({
  name: z.string().trim().min(1, '请输入应用名称').max(80, '名称最多 80 个字符'),
  appId: z.string().trim().min(1, '请输入 App ID'),
  appSecret: z.string(),
  mode: z.enum(['ws', 'webhook']),
  brand: z.enum(['feishu', 'lark']),
  verificationToken: z.string(),
  encryptKey: z.string(),
  useForLogin: z.boolean(),
  agentIds: z.array(z.string()),
  defaultAgentId: z.string(),
})

export type LarkAppFormValues = z.infer<typeof larkAppFormSchema>

export const credentialFormSchema = z.object({
  name: z.string().trim().min(1, '请输入名称').max(60, '名称最多 60 个字符'),
  scopes: z.array(z.string()).min(1, '请至少选择一个 scope'),
  agentIds: z.array(z.string()),
  expiresInDays: z
    .string()
    .trim()
    .refine(
      (value) => value === '' || (/^\d+$/.test(value) && Number(value) > 0 && Number(value) <= 3650),
      '请输入 1–3650 之间的天数，留空表示永不过期',
    ),
})

export type CredentialFormValues = z.infer<typeof credentialFormSchema>

export const virtualTokenFormSchema = z.object({
  name: z.string().trim().min(1, '请输入名称').max(100, '名称最多 100 个字符'),
  agentIds: z.array(z.string()).min(1, '请至少选择一个 Agent'),
})

export type VirtualTokenFormValues = z.infer<typeof virtualTokenFormSchema>
