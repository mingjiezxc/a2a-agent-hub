/** Central query keys so invalidations never drift. */
export const queryKeys = {
  me: ['me'] as const,
  authConfig: ['auth-config'] as const,
  agents: ['agents'] as const,
  agent: (id: string) => ['agents', id] as const,
  agentAccess: (agentId: string) => ['agents', agentId, 'access'] as const,
  mcpServers: (agentId: string) => ['agents', agentId, 'mcp-servers'] as const,
  conversations: (agentId: string) => ['conversations', agentId || 'all'] as const,
  conversation: (id: string) => ['conversation', id] as const,
  larkApps: ['lark-apps'] as const,
  credentials: ['credentials'] as const,
  users: (query: string) => ['users', query] as const,
  audit: (query: string) => ['audit', query] as const,
  usageSummary: (query: string) => ['usage-summary', query] as const,
  usageEvents: (query: string) => ['usage-events', query] as const,
  health: ['health'] as const,
  ready: ['ready'] as const,
}
